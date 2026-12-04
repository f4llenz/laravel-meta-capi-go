package metacapi

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.laravel.com/date"
	"go.laravel.com/web"
	"golang.org/x/net/publicsuffix"
)

// Browser is what the capture middleware saw. It is plain data: an app may store it with an order
// and send the event later.
type Browser struct {
	IP        string `json:"ip,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
	FBP       string `json:"fbp,omitempty"`
	FBC       string `json:"fbc,omitempty"`
	URL       string `json:"url,omitempty"`
	Referrer  string `json:"referrer,omitempty"`
}

type browserKey struct{}

// BrowserOf returns the captured values, or the zero Browser when nothing was captured (capture
// off, consent refused, package not installed, or not in a request).
func BrowserOf(ctx context.Context) Browser {
	b, _ := ctx.Value(browserKey{}).(Browser)
	return b
}

// Event returns a website event named name with SourceURL, ReferrerURL and the four browser fields
// of User filled in.
func (b Browser) Event(name string) Event {
	return Event{
		Name:         name,
		ActionSource: SourceWebsite,
		SourceURL:    b.URL,
		ReferrerURL:  b.Referrer,
		User:         User{ClientIP: b.IP, UserAgent: b.UserAgent, FBC: b.FBC, FBP: b.FBP},
	}
}

// cookieMaxAge is how long the _fbp and _fbc cookies last: 90 days.
const cookieMaxAge = 90 * 24 * 60 * 60

// capture is the global middleware that reads the Pixel's cookies before the web group's
// EncryptCookies drops them, and creates or refreshes them as Meta's parameter builder does.
type capture struct{}

func (capture) Handle(r *web.Request, next web.Next) *web.Response {
	c := From(r)
	cfg := c.Config()
	if cfg.Consent != nil && !cfg.Consent(r) {
		return next(r)
	}
	out := captureRule(captureIn{
		host:         r.Host,
		query:        r.URL.RawQuery,
		referer:      r.Referer(),
		fbc:          r.CookieValue("_fbc"),
		fbp:          r.CookieValue("_fbp"),
		nowMS:        date.Now(r).UnixMilli(),
		random:       c.random(),
		cookieDomain: cfg.CookieDomain,
	})
	write := cfg.Enabled && out.domainOK && r.Method == http.MethodGet &&
		strings.Contains(strings.Join(r.Header.Values("Accept"), ","), "text/html")

	browser := Browser{IP: r.IP(), UserAgent: r.UserAgent(), FBC: out.fbc, URL: r.FullURL(), Referrer: referrer(r.Referer())}
	newFBP := slices.ContainsFunc(out.set, func(s setCookie) bool { return s.name == "_fbp" })
	if !newFBP || write {
		browser.FBP = out.fbp // a new ID the browser never receives matches nothing
	}

	res := next(r.WithContext(context.WithValue(r.Context(), browserKey{}, browser)))
	if write {
		for _, s := range out.set {
			res.WithCookie(&http.Cookie{
				Name:     s.name,
				Value:    s.value,
				Path:     "/",
				Domain:   out.domain,
				MaxAge:   cookieMaxAge,
				SameSite: http.SameSiteLaxMode,
			})
		}
	}
	return res
}

// captureIn is what the cookie rule reads from a request.
type captureIn struct {
	host, query, referer string
	fbc, fbp             string // the request's cookies
	nowMS                int64
	random               int64 // 0 to 2147483647
	cookieDomain         string
}

// captureOut is what the cookie rule decides.
type captureOut struct {
	fbc, fbp string // the values to send with events; "" for none
	index    int    // the subdomain index of new values
	domain   string // the cookies' Domain
	domainOK bool   // false when CookieDomain does not cover the host: no cookie is written
	set      []setCookie
}

type setCookie struct{ name, value string }

var (
	cookieShape    = regexp.MustCompile(`^fb\.[0-9]+\.[0-9]+\.([^.]+)(?:\.([^.]+))?$`)
	clickIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,1000}$`)
)

// captureRule applies the _fbc and _fbp rules of Meta's parameter builder to one request.
func captureRule(in captureIn) captureOut {
	out := captureOut{domainOK: true}
	host := strings.ToLower(strings.TrimSuffix(hostOnly(in.host), "."))
	out.domain, out.index = cookieDomain(host)
	if d := strings.ToLower(in.cookieDomain); d != "" {
		// A browser drops a cookie whose Domain is a public suffix other than the host itself.
		ps, _ := publicsuffix.PublicSuffix(d)
		if host == d || (strings.HasSuffix(host, "."+d) && ps != d) {
			out.domain, out.index = d, strings.Count(d, ".")
		} else {
			out.domainOK = false
		}
	}

	if validCookie(in.fbc) {
		out.fbc = in.fbc
	}
	if validCookie(in.fbp) {
		out.fbp = in.fbp
	}

	click := firstParam(in.query, "fbclid")
	if click == "" && in.referer != "" {
		if u, ok := webReferer(in.referer); ok {
			click = firstParam(u.RawQuery, "fbclid")
		}
	}
	if clickIDPattern.MatchString(click) && (out.fbc == "" || strings.Split(out.fbc, ".")[3] != click) {
		out.fbc = fmt.Sprintf("fb.%d.%d.%s", out.index, in.nowMS, click)
		out.set = append(out.set, setCookie{"_fbc", out.fbc})
	}
	if out.fbp == "" {
		out.fbp = fmt.Sprintf("fb.%d.%d.%d", out.index, in.nowMS, in.random)
		out.set = append(out.set, setCookie{"_fbp", out.fbp})
	}
	return out
}

// webReferer parses a Referer that is an http or https URL with a host, the form a browser sends.
// A browser keeps a % that starts no escape (/50%off), which url.Parse refuses, so such a % is
// read as %25.
func webReferer(referer string) (*url.URL, bool) {
	var b strings.Builder
	for i := 0; i < len(referer); i++ {
		if referer[i] == '%' && !(i+2 < len(referer) && isHex(referer[i+1]) && isHex(referer[i+2])) {
			b.WriteString("%25")
		} else {
			b.WriteByte(referer[i])
		}
	}
	u, err := url.Parse(b.String())
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, false
	}
	return u, true
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// referrer returns the Referer to send as referrer_url: "" unless it is valid UTF-8 and an http or
// https URL with a host. User info, which a browser never sends, is cut; the rest is kept as sent.
func referrer(referer string) string {
	u, ok := webReferer(referer)
	if !ok || !utf8.ValidString(referer) {
		return ""
	}
	if u.User == nil {
		return referer
	}
	scheme, rest, _ := strings.Cut(referer, "://")
	authority := len(rest)
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = i
	}
	return scheme + "://" + rest[strings.LastIndex(rest[:authority], "@")+1:]
}

// validCookie reports whether v is fb.<digits>.<digits>.<payload>, optionally followed by a
// parameter builder's appendix. A value that is not valid UTF-8 cannot be sent and counts as absent.
func validCookie(v string) bool {
	if !utf8.ValidString(v) {
		return false
	}
	m := cookieShape.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	appendix := m[2]
	if appendix == "" || slices.Contains(appendixTokens, appendix) {
		return true
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(appendix)
	return len(appendix) == 8 && err == nil && len(b) == 6 && b[0] == 1 && b[1] >= 1 && b[1] <= 6
}

// hostOnly returns host without its port; an IPv6 address keeps its brackets.
func hostOnly(host string) string {
	u, err := url.Parse("//" + host)
	if err != nil {
		return host
	}
	if h := u.Hostname(); strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return u.Hostname()
}

// cookieDomain returns the registrable domain of host and its number of dots, or, without one,
// the host itself: index 0 for an IP address or a host without a dot.
func cookieDomain(host string) (string, int) {
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && a.IsValid() {
		return host, 0
	}
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d, strings.Count(d, ".")
	}
	return host, strings.Count(host, ".")
}

// firstParam returns the first value of key in a raw query, unescaped.
func firstParam(query, key string) string {
	for pair := range strings.SplitSeq(query, "&") {
		k, v, _ := strings.Cut(pair, "=")
		if k, err := url.QueryUnescape(k); err == nil && k == key {
			if unescaped, err := url.QueryUnescape(v); err == nil {
				return unescaped
			}
			return v // a bad escape stays, and fails the click ID pattern
		}
	}
	return ""
}
