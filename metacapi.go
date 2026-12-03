// Package metacapi sends events to the Meta Conversions API from a Laravel Go application.
package metacapi

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"sync"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/web"
)

// ErrDisabled is the error of a queued job that runs while sending is disabled.
var ErrDisabled = errors.New("metacapi: sending is disabled")

// Config is the package's settings. Register reads them from the environment, then the configure
// functions given to New may change them.
type Config struct {
	// PixelID is the dataset (pixel) ID: META_PIXEL_ID. Digits only.
	PixelID string
	// AccessToken is the Conversions API access token: META_CAPI_ACCESS_TOKEN. Set both PixelID
	// and AccessToken, or neither to disable sending.
	AccessToken string
	// APIVersion is the Graph API version: META_GRAPH_VERSION, default v27.0.
	APIVersion string
	// TestEventCode is sent with every request when set: META_CAPI_TEST_EVENT_CODE.
	TestEventCode string
	// Enabled is the kill switch: META_CAPI_ENABLED, default true. It is false whenever both
	// credentials are empty.
	Enabled bool
	// Timeout is the limit of one request to Meta, from 1s to 30s. Default 10s.
	Timeout time.Duration

	// Connection is the queue connection of queued events: META_CAPI_QUEUE_CONNECTION, empty for
	// the application's default connection.
	Connection string
	// Queue is the queue of queued events: META_CAPI_QUEUE, empty for the connection's default.
	Queue string
	// BatchSize is the most events in one request or job: META_CAPI_BATCH_SIZE, 1 to 1000,
	// default 500.
	BatchSize int
	// Tries is how many times a queued job runs before it fails. Default 5.
	Tries int
	// Backoff is the delay before each retry of a queued job; the last entry repeats.
	// Default 10s, 1m, 5m, 30m.
	Backoff []time.Duration

	// Capture installs the middleware that reads and writes the _fbp and _fbc cookies:
	// META_CAPI_CAPTURE, default true.
	Capture bool
	// CookieDomain is the Domain of the cookies the middleware writes: META_CAPI_COOKIE_DOMAIN.
	// Empty: the registrable domain of the request's host.
	CookieDomain string
	// Consent, when set, is asked on each request; false means the request is not captured.
	// Nil captures every request.
	Consent func(r *web.Request) bool
}

// Package is the value to list in laravel.Options.Packages.
type Package struct{ configure []func(cfg *Config) }

// Client is the package's service in one application.
type Client struct {
	cfg      Config
	endpoint string       // the Graph API's origin
	random   func() int64 // the random part of a new _fbp, 0 to 2147483647

	mu  sync.Mutex
	rec Recorder
}

// Recorder receives the events of Send and Queue instead of Meta. It is the hook metacapitest
// uses.
type Recorder interface {
	Record(events []Event, queued bool)
}

// Fake installs r for this application: Send and Queue check and copy their events, hand them to
// r, and send nothing. It reports false when a recorder is already installed.
func (c *Client) Fake(r Recorder) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec != nil {
		return false
	}
	c.rec = r
	return true
}

func (c *Client) recorder() Recorder {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rec
}

// New returns the package. Each configure function changes the settings read from the environment.
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: slices.Clone(configure)}
}

var (
	digitsOnly = regexp.MustCompile(`^[0-9]+$`)
	apiVersion = regexp.MustCompile(`^v[1-9][0-9]*\.[0-9]+$`)
	hostName   = regexp.MustCompile(`^(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?))*$`)
)

// Register implements laravel.Package.
func (p *Package) Register(app *laravel.Registrar) error {
	env := app.Env()
	draft := Config{
		PixelID:       env.String("META_PIXEL_ID", ""),
		AccessToken:   env.String("META_CAPI_ACCESS_TOKEN", ""),
		APIVersion:    env.String("META_GRAPH_VERSION", "v27.0"),
		TestEventCode: env.String("META_CAPI_TEST_EVENT_CODE", ""),
		Enabled:       env.Bool("META_CAPI_ENABLED", true),
		Timeout:       10 * time.Second,
		Connection:    env.String("META_CAPI_QUEUE_CONNECTION", ""),
		Queue:         env.String("META_CAPI_QUEUE", ""),
		BatchSize:     env.Int("META_CAPI_BATCH_SIZE", 500),
		Tries:         5,
		Backoff:       []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute},
		Capture:       env.Bool("META_CAPI_CAPTURE", true),
		CookieDomain:  env.String("META_CAPI_COOKIE_DOMAIN", ""),
	}
	for _, configure := range p.configure {
		configure(&draft)
	}
	cfg := draft
	cfg.Backoff = slices.Clone(draft.Backoff)
	if err := cfg.validate(); err != nil {
		return err
	}
	if cfg.PixelID == "" && cfg.AccessToken == "" {
		cfg.Enabled = false
	}
	app.Services(&Client{cfg: cfg, endpoint: "https://graph.facebook.com", random: func() int64 { return rand.Int64N(1 << 31) }})
	app.Jobs(SendEvents{})
	app.Commands(testCommand{})
	if cfg.Capture {
		// The middleware value is empty: it reads the settings of the request's application.
		app.Middleware(func(m *laravel.Middleware) { m.Global.Append(capture{}) })
	}
	return nil
}

// validate returns the first setting that cannot work, named as the environment names it.
func (cfg *Config) validate() error {
	switch {
	case (cfg.PixelID == "") != (cfg.AccessToken == ""):
		return errors.New("META_PIXEL_ID and META_CAPI_ACCESS_TOKEN must be set together: set both, or neither to disable sending")
	case cfg.PixelID != "" && !digitsOnly.MatchString(cfg.PixelID):
		return fmt.Errorf("the pixel ID (META_PIXEL_ID) %q isn't a dataset ID: use its digits only", cfg.PixelID)
	case !apiVersion.MatchString(cfg.APIVersion):
		return fmt.Errorf("the Graph API version (META_GRAPH_VERSION) %q isn't a version such as v27.0", cfg.APIVersion)
	case cfg.BatchSize < 1 || cfg.BatchSize > 1000:
		return fmt.Errorf("the batch size (META_CAPI_BATCH_SIZE) is %d: Meta takes 1 to 1000 events per request", cfg.BatchSize)
	case cfg.Tries < 1:
		return fmt.Errorf("the number of tries (Config.Tries) is %d: a queued job must run at least once", cfg.Tries)
	}
	for i, delay := range cfg.Backoff {
		if delay < 0 {
			return fmt.Errorf("the retry delay Config.Backoff[%d] is %s: a delay can't be negative", i, delay)
		}
	}
	switch {
	case cfg.Timeout < time.Second || cfg.Timeout > 30*time.Second:
		return fmt.Errorf("the request timeout (Config.Timeout) is %s: give a request 1s to 30s", cfg.Timeout)
	case cfg.CookieDomain != "" && (len(cfg.CookieDomain) > 253 || !hostName.MatchString(cfg.CookieDomain)):
		return fmt.Errorf("the cookie domain (META_CAPI_COOKIE_DOMAIN) %q isn't a host name: leave out the scheme, port and path", cfg.CookieDomain)
	}
	return nil
}

// From returns the client of the package that ctx's application installed.
// It panics if the application did not list the package.
func From(ctx context.Context) *Client {
	return laravel.ServicesOf[*Client](ctx)
}

// Config returns a copy of the client's settings.
func (c *Client) Config() Config {
	cfg := c.cfg
	cfg.Backoff = slices.Clone(c.cfg.Backoff)
	return cfg
}

var _ laravel.Package = (*Package)(nil)
