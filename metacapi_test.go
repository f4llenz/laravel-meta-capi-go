package metacapi_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

var defaultBackoff = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute}

// startErr builds an application with pkg and env and returns the error of laravel.New.
func startErr(env map[string]string, pkg *metacapi.Package) error {
	_, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(env),
		Packages: []laravel.Package{pkg},
	})
	return err
}

func TestDefaults(t *testing.T) {
	t.Parallel()
	client, _ := newApp(t, metacapi.New())
	got := metacapi.From(client.Context()).Config()
	want := metacapi.Config{
		APIVersion: "v27.0",
		Enabled:    false,
		Timeout:    10 * time.Second,
		BatchSize:  500,
		Tries:      5,
		Backoff:    defaultBackoff,
		Capture:    true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Config() = %+v\nwant       %+v", got, want)
	}
}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	client, _ := newApp(t, metacapi.New(), laraveltest.Env(map[string]string{
		"META_PIXEL_ID":              testPixel,
		"META_CAPI_ACCESS_TOKEN":     testToken,
		"META_GRAPH_VERSION":         "v26.0",
		"META_CAPI_TEST_EVENT_CODE":  "TESTCODE-7Qx",
		"META_CAPI_ENABLED":          "true",
		"META_CAPI_QUEUE_CONNECTION": "database",
		"META_CAPI_QUEUE":            "meta",
		"META_CAPI_BATCH_SIZE":       "250",
		"META_CAPI_CAPTURE":          "false",
		"META_CAPI_COOKIE_DOMAIN":    "shop.example.com",
	}))
	got := metacapi.From(client.Context()).Config()
	want := metacapi.Config{
		PixelID:       testPixel,
		AccessToken:   testToken,
		APIVersion:    "v26.0",
		TestEventCode: "TESTCODE-7Qx",
		Enabled:       true,
		Timeout:       10 * time.Second,
		Connection:    "database",
		Queue:         "meta",
		BatchSize:     250,
		Tries:         5,
		Backoff:       defaultBackoff,
		Capture:       false,
		CookieDomain:  "shop.example.com",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Config() = %+v\nwant       %+v", got, want)
	}
}

func TestEnabled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"both credentials", credentials, true},
		{"no credentials", nil, false},
		{"no credentials, enabled set", map[string]string{"META_CAPI_ENABLED": "true"}, false},
		{"kill switch", map[string]string{"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken, "META_CAPI_ENABLED": "false"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _ := newApp(t, metacapi.New(), laraveltest.Env(tc.env))
			if got := metacapi.From(client.Context()).Config().Enabled; got != tc.want {
				t.Errorf("Enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStartupChecks(t *testing.T) {
	t.Parallel()
	with := func(change func(cfg *metacapi.Config)) *metacapi.Package {
		return metacapi.New(func(cfg *metacapi.Config) {
			cfg.PixelID, cfg.AccessToken = testPixel, testToken
			change(cfg)
		})
	}
	env := func(vars map[string]string) map[string]string {
		merged := map[string]string{"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken}
		for name, value := range vars {
			merged[name] = value
		}
		return merged
	}
	label63 := strings.Repeat("a", 63)
	tests := []struct {
		name string
		env  map[string]string
		pkg  *metacapi.Package
		want string // "" when the application starts
	}{
		{name: "pixel without token", env: map[string]string{"META_PIXEL_ID": testPixel}, want: "META_PIXEL_ID and META_CAPI_ACCESS_TOKEN must be set together"},
		{name: "token without pixel", env: map[string]string{"META_CAPI_ACCESS_TOKEN": testToken}, want: "META_PIXEL_ID and META_CAPI_ACCESS_TOKEN must be set together"},
		{name: "one credential, disabled", env: map[string]string{"META_PIXEL_ID": testPixel, "META_CAPI_ENABLED": "false"}, want: "META_PIXEL_ID and META_CAPI_ACCESS_TOKEN must be set together"},
		{name: "one credential by configure", pkg: metacapi.New(func(cfg *metacapi.Config) { cfg.AccessToken = testToken }), want: "META_PIXEL_ID and META_CAPI_ACCESS_TOKEN must be set together"},

		{name: "pixel with letters", env: env(map[string]string{"META_PIXEL_ID": "12ab"}), want: `the pixel ID (META_PIXEL_ID) "12ab"`},
		{name: "pixel with a sign", env: env(map[string]string{"META_PIXEL_ID": "-123"}), want: "META_PIXEL_ID"},
		{name: "pixel digits", env: env(nil)},

		{name: "version without v", env: env(map[string]string{"META_GRAPH_VERSION": "27.0"}), want: `the Graph API version (META_GRAPH_VERSION) "27.0"`},
		{name: "version without minor", env: env(map[string]string{"META_GRAPH_VERSION": "v27"}), want: "META_GRAPH_VERSION"},
		{name: "version zero major", env: env(map[string]string{"META_GRAPH_VERSION": "v0.1"}), want: "META_GRAPH_VERSION"},
		{name: "version checked while disabled", env: map[string]string{"META_GRAPH_VERSION": "27"}, want: "META_GRAPH_VERSION"},
		{name: "version empty by configure", pkg: with(func(cfg *metacapi.Config) { cfg.APIVersion = "" }), want: "META_GRAPH_VERSION"},
		{name: "version v1.0", env: env(map[string]string{"META_GRAPH_VERSION": "v1.0"})},

		{name: "batch size 0", env: env(map[string]string{"META_CAPI_BATCH_SIZE": "0"}), want: "the batch size (META_CAPI_BATCH_SIZE) is 0"},
		{name: "batch size 1001", env: env(map[string]string{"META_CAPI_BATCH_SIZE": "1001"}), want: "the batch size (META_CAPI_BATCH_SIZE) is 1001"},
		{name: "batch size many", env: env(map[string]string{"META_CAPI_BATCH_SIZE": "many"}), want: `config: META_CAPI_BATCH_SIZE is set to "many", which isn't a whole number`},
		{name: "batch size checked while disabled", pkg: metacapi.New(func(cfg *metacapi.Config) { cfg.BatchSize = 1001 }), want: "META_CAPI_BATCH_SIZE"},
		{name: "batch size 1", env: env(map[string]string{"META_CAPI_BATCH_SIZE": "1"})},
		{name: "batch size 1000", env: env(map[string]string{"META_CAPI_BATCH_SIZE": "1000"})},

		{name: "tries 0", pkg: with(func(cfg *metacapi.Config) { cfg.Tries = 0 }), want: "the number of tries (Config.Tries) is 0"},
		{name: "tries 1", pkg: with(func(cfg *metacapi.Config) { cfg.Tries = 1 })},

		{name: "negative backoff", pkg: with(func(cfg *metacapi.Config) { cfg.Backoff = []time.Duration{time.Second, -time.Second} }), want: "Config.Backoff[1] is -1s"},
		{name: "zero backoff", pkg: with(func(cfg *metacapi.Config) { cfg.Backoff = []time.Duration{0} })},
		{name: "no backoff", pkg: with(func(cfg *metacapi.Config) { cfg.Backoff = nil })},

		{name: "timeout under 1s", pkg: with(func(cfg *metacapi.Config) { cfg.Timeout = 999 * time.Millisecond }), want: "the request timeout (Config.Timeout) is 999ms"},
		{name: "timeout over 30s", pkg: with(func(cfg *metacapi.Config) { cfg.Timeout = 30*time.Second + 1 }), want: "Config.Timeout"},
		{name: "timeout 1s", pkg: with(func(cfg *metacapi.Config) { cfg.Timeout = time.Second })},
		{name: "timeout 30s", pkg: with(func(cfg *metacapi.Config) { cfg.Timeout = 30 * time.Second })},

		{name: "cookie domain with scheme", env: env(map[string]string{"META_CAPI_COOKIE_DOMAIN": "https://example.com"}), want: `the cookie domain (META_CAPI_COOKIE_DOMAIN) "https://example.com"`},
		{name: "cookie domain with port", env: env(map[string]string{"META_CAPI_COOKIE_DOMAIN": "example.com:8080"}), want: "META_CAPI_COOKIE_DOMAIN"},
		{name: "cookie domain with path", env: env(map[string]string{"META_CAPI_COOKIE_DOMAIN": "example.com/shop"}), want: "META_CAPI_COOKIE_DOMAIN"},
		{name: "cookie domain with leading dot", env: env(map[string]string{"META_CAPI_COOKIE_DOMAIN": ".example.com"}), want: "META_CAPI_COOKIE_DOMAIN"},
		{name: "cookie domain checked while disabled", env: map[string]string{"META_CAPI_COOKIE_DOMAIN": "example.com:8080"}, want: "META_CAPI_COOKIE_DOMAIN"},
		{name: "cookie domain host", env: env(map[string]string{"META_CAPI_COOKIE_DOMAIN": "shop.example.co.uk"})},
		{name: "cookie domain of 254 characters", pkg: with(func(cfg *metacapi.Config) {
			cfg.CookieDomain = label63 + "." + label63 + "." + label63 + "." + strings.Repeat("a", 62)
		}), want: "META_CAPI_COOKIE_DOMAIN"},
		{name: "cookie domain of 253 characters", pkg: with(func(cfg *metacapi.Config) {
			cfg.CookieDomain = label63 + "." + label63 + "." + label63 + "." + strings.Repeat("a", 61)
		})},
		{name: "cookie domain label of 64 characters", pkg: with(func(cfg *metacapi.Config) { cfg.CookieDomain = label63 + "a.com" }), want: "META_CAPI_COOKIE_DOMAIN"},

		{name: "enabled maybe", env: map[string]string{"META_CAPI_ENABLED": "maybe"}, want: `config: META_CAPI_ENABLED is set to "maybe", which isn't true or false`},
		{name: "capture maybe", env: map[string]string{"META_CAPI_CAPTURE": "maybe"}, want: `config: META_CAPI_CAPTURE is set to "maybe", which isn't true or false`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pkg := tc.pkg
			if pkg == nil {
				pkg = metacapi.New()
			}
			err := startErr(tc.env, pkg)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("laravel.New: %v, want no error", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("laravel.New: %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestStartupErrorNamesThePackage(t *testing.T) {
	t.Parallel()
	err := startErr(map[string]string{"META_PIXEL_ID": testPixel}, metacapi.New())
	if err == nil || !strings.HasPrefix(err.Error(), "laravel: the package *metacapi.Package: ") {
		t.Fatalf("laravel.New: %v, want the package's prefix", err)
	}
}

func TestConfigureOverridesEnvironment(t *testing.T) {
	t.Parallel()
	consent := func(*web.Request) bool { return false }
	client, _ := newApp(t, metacapi.New(
		func(cfg *metacapi.Config) { cfg.BatchSize, cfg.Queue = 100, "first" },
		func(cfg *metacapi.Config) {
			cfg.Queue = cfg.Queue + "-second"
			cfg.Tries, cfg.Backoff, cfg.Timeout = 3, []time.Duration{10 * time.Second, time.Minute}, 5*time.Second
			cfg.Consent = consent
		},
	), laraveltest.Env(map[string]string{"META_CAPI_BATCH_SIZE": "250", "META_CAPI_QUEUE": "meta"}))
	got := metacapi.From(client.Context()).Config()
	if got.BatchSize != 100 || got.Queue != "first-second" || got.Tries != 3 || got.Timeout != 5*time.Second ||
		!slices.Equal(got.Backoff, []time.Duration{10 * time.Second, time.Minute}) || got.Consent == nil {
		t.Errorf("Config() = %+v, want the callbacks' values, in order", got)
	}
}

func TestSettingsDoNotAlias(t *testing.T) {
	t.Parallel()

	t.Run("a callback that keeps the slice", func(t *testing.T) {
		t.Parallel()
		var kept *time.Duration
		client, _ := newApp(t, metacapi.New(func(cfg *metacapi.Config) { kept = &cfg.Backoff[0] }))
		*kept = time.Hour
		if got := metacapi.From(client.Context()).Config().Backoff; !slices.Equal(got, defaultBackoff) {
			t.Errorf("Backoff = %v after the callback's write, want %v", got, defaultBackoff)
		}
	})

	t.Run("the caller's slice", func(t *testing.T) {
		t.Parallel()
		caller := []time.Duration{time.Second, time.Minute}
		client, _ := newApp(t, metacapi.New(func(cfg *metacapi.Config) { cfg.Backoff = caller }))
		caller[0] = time.Hour
		if got := metacapi.From(client.Context()).Config().Backoff; !slices.Equal(got, []time.Duration{time.Second, time.Minute}) {
			t.Errorf("Backoff = %v after the caller's write, want [1s 1m0s]", got)
		}
	})

	t.Run("the copy Config returns", func(t *testing.T) {
		t.Parallel()
		client, _ := newApp(t, metacapi.New())
		c := metacapi.From(client.Context())
		got := c.Config()
		got.Backoff[0], got.BatchSize = time.Hour, 1
		if again := c.Config(); !slices.Equal(again.Backoff, defaultBackoff) || again.BatchSize != 500 {
			t.Errorf("Config() = %v, %d after a change to an earlier copy, want %v, 500", again.Backoff, again.BatchSize, defaultBackoff)
		}
	})
}

func TestNewKeepsItsOwnCallbacks(t *testing.T) {
	t.Parallel()
	callbacks := []func(*metacapi.Config){func(cfg *metacapi.Config) { cfg.Queue = "meta" }}
	pkg := metacapi.New(callbacks...)
	callbacks[0] = func(cfg *metacapi.Config) { cfg.Queue = "other" }
	client, _ := newApp(t, pkg)
	if got := metacapi.From(client.Context()).Config().Queue; got != "meta" {
		t.Errorf("Queue = %q after the caller replaced its callback, want meta", got)
	}
}

func TestPackageReusedByTwoApplications(t *testing.T) {
	t.Parallel()
	pkg := metacapi.New()
	first, _ := newApp(t, pkg, laraveltest.Env(map[string]string{"META_CAPI_QUEUE": "first"}))
	second, _ := newApp(t, pkg, laraveltest.Env(map[string]string{"META_CAPI_QUEUE": "second"}))
	a, b := metacapi.From(first.Context()), metacapi.From(second.Context())
	if a == b {
		t.Fatal("two applications share one *Client")
	}
	if a.Config().Queue != "first" || b.Config().Queue != "second" {
		t.Errorf("queues %q and %q, want first and second", a.Config().Queue, b.Config().Queue)
	}
}

func TestFromWithoutThePackage(t *testing.T) {
	t.Parallel()
	client := laraveltest.New(t, laravel.Options{})
	defer func() {
		msg, _ := recover().(string)
		if !strings.Contains(msg, "install the package that registers them") {
			t.Errorf("recover() = %q, want the framework's install message", msg)
		}
	}()
	metacapi.From(client.Context())
}
