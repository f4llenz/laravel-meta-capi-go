package metacapi_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// cookieVectors is the cookie part of testdata/normalization-vectors.json.
type cookieVectors struct {
	Cookies []struct {
		ID      string            `json:"id"`
		Host    string            `json:"host"`
		Query   string            `json:"query"`
		Referer *string           `json:"referer"`
		Cookies map[string]string `json:"cookies"`
		NowMS   int64             `json:"now_ms"`
		Expect  struct {
			Index        int     `json:"subdomain_index"`
			CookieDomain *string `json:"cookie_domain"`
			FBC          *string `json:"fbc"`
			FBP          *string `json:"fbp"`
			FBPPattern   *string `json:"fbp_pattern"`
			Set          []struct {
				Name         string  `json:"name"`
				Domain       *string `json:"domain"`
				MaxAge       int     `json:"max_age"`
				Value        *string `json:"value"`
				ValuePattern *string `json:"value_pattern"`
			} `json:"set"`
		} `json:"expect"`
	} `json:"cookies"`
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestCookieVectors(t *testing.T) {
	t.Parallel()
	loadVectors(t) // schema and counts
	data, err := os.ReadFile("testdata/normalization-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v cookieVectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cookies {
		e := c.Expect
		got := metacapi.CaptureRule(metacapi.CaptureIn{
			Host: c.Host, Query: c.Query, Referer: deref(c.Referer), FBC: c.Cookies["_fbc"], FBP: c.Cookies["_fbp"],
			NowMS: c.NowMS, Random: 1116446470,
		})
		if got.Index != e.Index || got.Domain != deref(e.CookieDomain) || got.FBC != deref(e.FBC) || !got.DomainOK {
			t.Errorf("%s: index %d, domain %q, fbc %q; want %d, %q, %q", c.ID, got.Index, got.Domain, got.FBC, e.Index, deref(e.CookieDomain), deref(e.FBC))
		}
		switch {
		case (e.FBP == nil) == (e.FBPPattern == nil):
			t.Errorf("%s: the case needs exactly one of fbp and fbp_pattern", c.ID)
		case e.FBP != nil && got.FBP != *e.FBP, e.FBPPattern != nil && !regexp.MustCompile(*e.FBPPattern).MatchString(got.FBP):
			t.Errorf("%s: fbp %q", c.ID, got.FBP)
		}
		if len(got.Set) != len(e.Set) {
			t.Errorf("%s: sets %v, want %d cookies", c.ID, got.Set, len(e.Set))
			continue
		}
		for i, s := range e.Set {
			name, value := got.Set[i][0], got.Set[i][1]
			ok := name == s.Name && deref(s.Domain) == got.Domain && s.MaxAge == 90*24*60*60
			if s.Value != nil {
				ok = ok && value == *s.Value
			} else {
				ok = ok && s.ValuePattern != nil && regexp.MustCompile(*s.ValuePattern).MatchString(value)
			}
			if !ok {
				t.Errorf("%s: set[%d] = %s=%s on %s", c.ID, i, name, value, got.Domain)
			}
		}
	}
}

func TestCookieDomainSetting(t *testing.T) {
	t.Parallel()
	tests := []struct {
		host, setting string
		domain        string
		index         int
		ok            bool
	}{
		{"shop.example.com", "example.com", "example.com", 1, true},
		{"example.com", "example.com", "example.com", 1, true},
		{"a.shop.example.co.uk", "shop.example.co.uk", "shop.example.co.uk", 3, true},
		{"SHOP.Example.com", "Example.COM", "example.com", 1, true},
		{"other.test", "example.com", "other.test", 1, false},
		{"notexample.com", "example.com", "notexample.com", 1, false},
		{"tenant.github.io", "github.io", "tenant.github.io", 2, false}, // a public suffix: browsers drop the cookie
		{"shop.example.co.uk", "co.uk", "example.co.uk", 2, false},
		{"github.io", "github.io", "github.io", 1, true}, // the host itself: kept as a host-only cookie
	}
	for _, tc := range tests {
		got := metacapi.CaptureRule(metacapi.CaptureIn{Host: tc.host, Query: "fbclid=abc", NowMS: 1, CookieDomain: tc.setting})
		if got.Domain != tc.domain || got.Index != tc.index || got.DomainOK != tc.ok {
			t.Errorf("%s with %s: domain %q, index %d, ok %v; want %q, %d, %v", tc.host, tc.setting, got.Domain, got.Index, got.DomainOK, tc.domain, tc.index, tc.ok)
		}
	}
}

// browserRoutes are the test routes: /page in the web group, /bare without one, and /buy, which
// queues a purchase from the captured browser.
func browserRoutes(t testing.TB, options *laravel.Options) {
	show := func(r *web.Request) *web.Response {
		return web.JSON(map[string]any{"browser": metacapi.BrowserOf(r), "handler_fbp": r.CookieValue("_fbp")})
	}
	options.Routes = laravel.Routes{
		Web: func(route *routing.Router, _ *config.Config) {
			route.Get("/page", show)
			route.Get("/consent/set", func(*web.Request) *web.Response {
				return web.Text("ok").WithCookie(&http.Cookie{Name: "consent", Value: "yes", Path: "/"})
			})
		},
		Bare: func(route *routing.Router, _ *config.Config) {
			route.Get("/bare", show)
			route.Post("/bare", show)
			route.Get("/buy", func(r *web.Request) *web.Response {
				e := metacapi.BrowserOf(r).Event(metacapi.Purchase)
				e.Custom.Currency, e.Custom.Value = "EUR", 10
				if err := metacapi.Queue(r, e); err != nil {
					return web.JSON(map[string]any{"error": err.Error()}).WithStatus(http.StatusUnprocessableEntity)
				}
				return web.Text("queued")
			})
		},
	}
}

// browserApp is an application with credentials, the test routes, a fixed random source and a
// fixed clock. Cookies are written only while sending is enabled.
func browserApp(t *testing.T, pkg *metacapi.Package, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	client, _ := newApp(t, pkg, append([]laraveltest.Option{laraveltest.OptionFunc(browserRoutes), laraveltest.Env(credentials)}, with...)...)
	metacapi.SetRandom(metacapi.From(client.Context()), func() int64 { return 42 })
	client.TravelTo(time.UnixMilli(1_700_000_000_000))
	return client
}

// page asks for an HTML page, as a browser does.
func page(client *laraveltest.Client) *laraveltest.Client {
	return client.WithHeader("Accept", "text/html,application/xhtml+xml").WithHeader("User-Agent", "Mozilla/5.0 (test)")
}

// seen returns what the handler saw: BrowserOf and its own r.CookieValue("_fbp").
func seen(t *testing.T, res *webtest.Response) (metacapi.Browser, string) {
	t.Helper()
	res.AssertOK()
	var body struct {
		Browser    metacapi.Browser `json:"browser"`
		HandlerFBP string           `json:"handler_fbp"`
	}
	if err := json.Unmarshal([]byte(res.Body), &body); err != nil {
		t.Fatalf("body %q: %v", res.Body, err)
	}
	return body.Browser, body.HandlerFBP
}

// setCookies returns the response's Set-Cookie headers by cookie name.
func setCookies(res *webtest.Response) map[string]string {
	out := map[string]string{}
	for _, line := range res.Header.Values("Set-Cookie") {
		name, _, _ := strings.Cut(line, "=")
		out[name] = line
	}
	return out
}

func TestCaptureFirstVisit(t *testing.T) {
	t.Parallel()
	client := browserApp(t, metacapi.New())
	res := page(client).Get("http://www.example.com/page?fbclid=AbC_1-x")
	b, _ := seen(t, res)
	const fbc, fbp = "fb.1.1700000000000.AbC_1-x", "fb.1.1700000000000.42"
	if b.FBC != fbc || b.FBP != fbp || b.UserAgent != "Mozilla/5.0 (test)" || b.URL != "http://www.example.com/page?fbclid=AbC_1-x" || b.IP == "" {
		t.Errorf("BrowserOf = %+v", b)
	}
	set := setCookies(res)
	for name, value := range map[string]string{"_fbc": fbc, "_fbp": fbp} {
		want := name + "=" + value + "; Path=/; Domain=example.com; Max-Age=7776000; SameSite=Lax"
		if got := set[name]; got != want {
			t.Errorf("Set-Cookie %s\n got %q\nwant %q (plain, no HttpOnly)", name, got, want)
		}
	}
}

func TestCaptureReadsPlainCookiesBeforeEncryptCookies(t *testing.T) {
	t.Parallel()
	client := browserApp(t, metacapi.New())
	const fbp, fbc = "fb.1.1596403881668.1116446470", "fb.1.1554763741205.AbCd"
	res := page(client).WithHeader("Cookie", "_fbp="+fbp+"; _fbc="+fbc).Get("http://www.example.com/page")
	b, handlerFBP := seen(t, res)
	if b.FBP != fbp || b.FBC != fbc {
		t.Errorf("BrowserOf = %+v, want both cookies", b)
	}
	if handlerFBP != "" {
		t.Errorf("the web handler read _fbp = %q; the header path is the encrypted-cookie path, which drops it", handlerFBP)
	}
	if set := setCookies(res); len(set) != 0 && (set["_fbp"] != "" || set["_fbc"] != "") {
		t.Errorf("Set-Cookie %v for valid cookies", set)
	}
}

func TestCaptureWritesOnPagesOnly(t *testing.T) {
	t.Parallel()
	const click = "fb.1.1700000000000.abc"
	tests := []struct {
		name   string
		send   func(c *laraveltest.Client, path string) *webtest.Response
		accept string
		write  bool
	}{
		{"GET HTML", func(c *laraveltest.Client, p string) *webtest.Response { return c.Get(p) }, "text/html", true},
		{"GET JSON", func(c *laraveltest.Client, p string) *webtest.Response { return c.Get(p) }, "application/json", false},
		{"POST", func(c *laraveltest.Client, p string) *webtest.Response { return c.Post(p, nil) }, "text/html", false},
		{"asset", func(c *laraveltest.Client, p string) *webtest.Response { return c.Get(p) }, "image/avif,image/webp,*/*", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := browserApp(t, metacapi.New())
			c := client.WithHeader("Accept", tc.accept).WithHeader("User-Agent", "test")
			res := tc.send(c, "http://www.example.com/bare?fbclid=abc")
			b, _ := seen(t, res)
			set := setCookies(res)
			if tc.write != (set["_fbp"] != "") || tc.write != (set["_fbc"] != "") {
				t.Errorf("Set-Cookie %v, want cookies written: %v", set, tc.write)
			}
			if wantFBP := map[bool]string{true: "fb.1.1700000000000.42"}[tc.write]; b.FBP != wantFBP {
				t.Errorf("FBP %q, want %q: a new ID only with its Set-Cookie", b.FBP, wantFBP)
			}
			if b.FBC != click {
				t.Errorf("FBC %q, want %q on every request", b.FBC, click)
			}

			existing := browserApp(t, metacapi.New())
			c = existing.WithHeader("Accept", tc.accept).WithHeader("Cookie", "_fbp=fb.1.5.6")
			if b, _ := seen(t, tc.send(c, "http://www.example.com/bare")); b.FBP != "fb.1.5.6" {
				t.Errorf("existing FBP %q, want fb.1.5.6 on every request", b.FBP)
			}
		})
	}
}

func TestCaptureHosts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		url    string
		domain string // the Domain attribute; "" for none
		index  string
	}{
		{"http://www.example.com/page", "example.com", "1"},
		{"http://shop.example.co.uk/page", "example.co.uk", "2"},
		{"http://app.test/page", "app.test", "1"},
		{"http://EXAMPLE.com./page", "example.com", "1"},
		{"http://foo.github.io/page", "foo.github.io", "2"},
		{"http://a.b.example.com/page", "example.com", "1"},
		{"http://localhost:8000/page", "localhost", "0"},
		{"http://127.0.0.1/page", "127.0.0.1", "0"},
		{"http://[::1]:8000/page", "", "0"},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()
			client := browserApp(t, metacapi.New(), laraveltest.Env(map[string]string{"SESSION_DOMAIN": "session.example"}))
			res := page(client).Get(tc.url)
			b, _ := seen(t, res)
			line := setCookies(res)["_fbp"]
			wantDomain := "; Domain=" + tc.domain + ";"
			switch {
			case tc.domain != "" && !strings.Contains(line, wantDomain):
				t.Errorf("Set-Cookie %q, want Domain=%s", line, tc.domain)
			case tc.domain == "" && (line == "" || strings.Contains(line, "Domain=")):
				t.Errorf("Set-Cookie %q, want a cookie without Domain (not the session domain)", line)
			}
			if !strings.HasPrefix(b.FBP, "fb."+tc.index+".") {
				t.Errorf("FBP %q, want index %s", b.FBP, tc.index)
			}
		})
	}
}

func TestCaptureLongClickID(t *testing.T) {
	t.Parallel()
	client := browserApp(t, metacapi.New())
	res := page(client).Get("http://www.example.com/page?fbclid=" + strings.Repeat("a", 5000))
	b, _ := seen(t, res)
	if b.FBC != "" || setCookies(res)["_fbc"] != "" {
		t.Errorf("FBC %q, Set-Cookie %q; want no _fbc", b.FBC, setCookies(res)["_fbc"])
	}
}

func TestCaptureCookieDomain(t *testing.T) {
	t.Parallel()
	pkg := metacapi.New(func(cfg *metacapi.Config) { cfg.CookieDomain = "example.com" })

	matching := browserApp(t, pkg)
	res := page(matching).Get("http://shop.example.com/page")
	if line := setCookies(res)["_fbp"]; !strings.Contains(line, "Domain=example.com;") {
		t.Errorf("Set-Cookie %q, want Domain=example.com", line)
	}

	other := browserApp(t, pkg)
	res = page(other).Get("http://other.test/page?fbclid=abc")
	b, _ := seen(t, res)
	if len(res.Header.Values("Set-Cookie")) != 0 && (setCookies(res)["_fbp"] != "" || setCookies(res)["_fbc"] != "") {
		t.Errorf("Set-Cookie %v on another host", res.Header.Values("Set-Cookie"))
	}
	if b.FBC == "" || b.FBP != "" || b.UserAgent == "" {
		t.Errorf("BrowserOf = %+v, want the click ID and no new FBP", b)
	}
}

func TestCaptureConsent(t *testing.T) {
	t.Parallel()
	consent := func(r *web.Request) bool { return r.CookieValue("consent") == "yes" }
	pkg := metacapi.New(func(cfg *metacapi.Config) { cfg.Consent = consent })

	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		client := browserApp(t, pkg)
		res := page(client).Get("http://www.example.com/page?fbclid=abc")
		if b, _ := seen(t, res); b != (metacapi.Browser{}) {
			t.Errorf("BrowserOf = %+v, want the zero Browser", b)
		}
		if set := setCookies(res); set["_fbp"] != "" || set["_fbc"] != "" {
			t.Errorf("Set-Cookie %v without consent", set)
		}
	})

	t.Run("given in a plain cookie", func(t *testing.T) {
		t.Parallel()
		client := browserApp(t, pkg)
		res := page(client).WithHeader("Cookie", "consent=yes").Get("http://www.example.com/page?fbclid=abc")
		if b, _ := seen(t, res); b.FBC == "" || b.FBP == "" {
			t.Errorf("BrowserOf = %+v, want it captured", b)
		}
	})

	t.Run("given in a cookie the web group encrypted", func(t *testing.T) {
		t.Parallel()
		client := browserApp(t, pkg)
		set := page(client).Get("http://www.example.com/consent/set").AssertOK()
		if line := setCookies(set)["consent"]; line == "" || strings.HasPrefix(line, "consent=yes;") {
			t.Fatalf("Set-Cookie %q, want the consent cookie encrypted", line)
		}
		res := page(client).Get("http://www.example.com/page?fbclid=abc")
		if res.Request == nil || !strings.Contains(res.Request.Header.Get("Cookie"), "consent=") {
			t.Fatal("the second request did not carry the consent cookie; the case proves nothing")
		}
		if b, _ := seen(t, res); b != (metacapi.Browser{}) {
			t.Errorf("BrowserOf = %+v: the hook runs before EncryptCookies and cannot read the encrypted cookie", b)
		}
	})
}

func TestCaptureWhileDisabled(t *testing.T) {
	t.Parallel()
	client := browserApp(t, metacapi.New(), laraveltest.Env(map[string]string{
		"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken, "META_CAPI_ENABLED": "false",
	}))
	res := page(client).Get("http://www.example.com/page?fbclid=abc")
	if b, _ := seen(t, res); b.FBC == "" || b.UserAgent == "" {
		t.Errorf("BrowserOf = %+v, want the context filled", b)
	}
	if set := setCookies(res); set["_fbp"] != "" || set["_fbc"] != "" {
		t.Errorf("Set-Cookie %v while disabled", set)
	}

	page(client).Get("http://www.example.com/buy").AssertOK()
	twin := client.WithHeader("Accept", "text/html").Get("http://www.example.com/buy")
	twin.AssertUnprocessable()
	if !strings.Contains(twin.Body, "a website event needs a User.UserAgent") {
		t.Errorf("body %q, want the *EventError", twin.Body)
	}
}

func TestCaptureCookieNotUTF8(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"_fbp", "_fbc"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := browserApp(t, metacapi.New(), laraveltest.Env(map[string]string{"META_CAPI_ENABLED": "false"}))
			page(client).WithHeader("Cookie", name+"=fb.1.1700000000000.%FF").Get("http://www.example.com/buy").AssertOK()
		})
	}
}

func TestCaptureOff(t *testing.T) {
	t.Parallel()
	client := browserApp(t, metacapi.New(), laraveltest.Env(map[string]string{"META_CAPI_CAPTURE": "false"}))
	res := page(client).Get("http://www.example.com/page?fbclid=abc")
	if b, _ := seen(t, res); b != (metacapi.Browser{}) {
		t.Errorf("BrowserOf = %+v, want the zero Browser without the middleware", b)
	}
	if len(res.Header.Values("Set-Cookie")) != 0 && setCookies(res)["_fbp"] != "" {
		t.Errorf("Set-Cookie %v without the middleware", res.Header.Values("Set-Cookie"))
	}
}

func TestCaptureBehindProxy(t *testing.T) {
	t.Parallel()
	trust := func(headers ...string) laraveltest.Option {
		return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
			options.Middleware = func(m *laravel.Middleware, _ *config.Config) {
				m.TrustedProxies = []string{"10.0.0.1"}
				m.TrustedHeaders = headers
			}
		})
	}
	tests := []struct {
		name            string
		with            []laraveltest.Option
		ip, url, domain string
	}{
		{"untrusted peer", nil, "10.0.0.1", "http://www.example.com/page", "example.com"},
		{"trusted proxy", []laraveltest.Option{trust()}, "203.0.113.9", "https://shop.example.org/page", "example.org"},
		{"forwarded host left out", []laraveltest.Option{trust("X-Forwarded-For", "X-Forwarded-Proto")}, "203.0.113.9", "https://www.example.com/page", "example.com"},
		{"forwarded address and scheme left out", []laraveltest.Option{trust("X-Forwarded-Host")}, "10.0.0.1", "http://shop.example.org/page", "example.org"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := browserApp(t, metacapi.New(), tc.with...)
			res := page(client).WithIP("10.0.0.1").
				WithHeader("X-Forwarded-For", "203.0.113.9").
				WithHeader("X-Forwarded-Proto", "https").
				WithHeader("X-Forwarded-Host", "shop.example.org").
				Get("http://www.example.com/page")
			if b, _ := seen(t, res); b.IP != tc.ip || b.URL != tc.url {
				t.Errorf("IP %q, URL %q, want %q, %q", b.IP, b.URL, tc.ip, tc.url)
			}
			if got := setCookies(res)["_fbp"]; !strings.Contains(got, "; Domain="+tc.domain+";") {
				t.Errorf("Set-Cookie %q, want Domain=%s", got, tc.domain)
			}
		})
	}
}

func TestCaptureReferrer(t *testing.T) {
	t.Parallel()
	client := browserApp(t, metacapi.New())
	for referer, want := range map[string]string{
		"https://ads.example/p?q=1#top":            "https://ads.example/p?q=1#top",
		"http://ads.example/":                      "http://ads.example/",
		"https://ads.example/50%off/foo%2zbar?x=1": "https://ads.example/50%off/foo%2zbar?x=1",
		"https://user:secret@ads.example/x":        "https://ads.example/x",
		"HTTPS://@[2001:db8::1]:8443/p%2f?q=%23#":  "HTTPS://[2001:db8::1]:8443/p%2f?q=%23#",
		"https://u@ads.example?q=a@b":              "https://ads.example?q=a@b",
		"/landing?fbclid=abc":                      "",
		"www.example.com/x":                        "",
		"mailto:a@example.com":                     "",
		"ftp://ads.example/":                       "",
		"https:///x":                               "",
		"https://:443/x":                           "",
		"https://ads.example/\xff":                 "",
	} {
		b, _ := seen(t, page(client).WithHeader("Referer", referer).Get("http://www.example.com/page"))
		if b.Referrer != want {
			t.Errorf("Referer %q: Referrer %q, want %q", referer, b.Referrer, want)
		}
	}
	// A % that starts no escape does not stop the click ID capture either.
	b, _ := seen(t, page(client).WithHeader("Referer", "https://ads.example/50%off?fbclid=abc").Get("http://www.example.com/page"))
	if b.FBC != "fb.1.1700000000000.abc" {
		t.Errorf("FBC %q from a Referer with a bare %%", b.FBC)
	}
}

func TestBrowserValue(t *testing.T) {
	t.Parallel()
	b := metacapi.Browser{IP: "203.0.113.7", UserAgent: "Mozilla/5.0", FBP: "fb.1.2.3", FBC: "fb.1.2.abc", URL: "https://shop.example/p", Referrer: "https://ads.example/"}
	e := b.Event(metacapi.ViewContent)
	want := metacapi.Event{
		Name: metacapi.ViewContent, ActionSource: metacapi.SourceWebsite, SourceURL: b.URL, ReferrerURL: b.Referrer,
		User: metacapi.User{ClientIP: b.IP, UserAgent: b.UserAgent, FBC: b.FBC, FBP: b.FBP},
	}
	if e.Name != want.Name || e.ActionSource != want.ActionSource || e.SourceURL != want.SourceURL || e.ReferrerURL != want.ReferrerURL || e.User.ClientIP != b.IP ||
		e.User.UserAgent != b.UserAgent || e.User.FBC != b.FBC || e.User.FBP != b.FBP {
		t.Errorf("Event = %+v, want %+v", e, want)
	}

	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var back metacapi.Browser
	if err := json.Unmarshal(data, &back); err != nil || back != b {
		t.Errorf("round trip %s: %+v, %v", data, back, err)
	}
	if data, _ := json.Marshal(metacapi.Browser{}); string(data) != "{}" {
		t.Errorf("zero Browser JSON %s, want {}", data)
	}
	if got := metacapi.BrowserOf(context.Background()); got != (metacapi.Browser{}) {
		t.Errorf("BrowserOf(context.Background()) = %+v", got)
	}
}
