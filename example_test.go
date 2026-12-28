package metacapi_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

func Example() {
	// No META_PIXEL_ID or META_CAPI_ACCESS_TOKEN: the package checks events and sends nothing.
	app, err := laravel.New(laravel.Options{
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{metacapi.New()},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer app.Close()
	ctx := app.Context(context.Background())

	b := metacapi.Browser{IP: "203.0.113.7", UserAgent: "Mozilla/5.0", URL: "https://shop.example/checkout"}
	e := b.Event(metacapi.Purchase)
	e.ID = "order-1001"
	e.User.Email = "zelda@example.org"
	e.Custom.Value, e.Custom.Currency = 49.95, "EUR"
	fmt.Println(metacapi.Queue(ctx, e)) // <nil>

	e.Custom.Currency = ""
	fmt.Println(metacapi.Queue(ctx, e)) // metacapi: event 0 ("Purchase", ID "order-1001") is refused: a Purchase needs a Currency
	// Output:
	// <nil>
	// metacapi: event 0 ("Purchase", ID "order-1001") is refused: a Purchase needs a Currency
}

func ExampleNew() {
	pkg := metacapi.New(func(cfg *metacapi.Config) {
		cfg.Queue = "meta"
		cfg.Tries = 3
		cfg.Backoff = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute}
		cfg.CookieDomain = "shop.example"
		cfg.Consent = func(r *web.Request) bool { return r.CookieValue("consent") == "marketing" }
	})
	app, err := laravel.New(laravel.Options{Env: config.NewEnv(nil), Packages: []laravel.Package{pkg}})
	if err != nil {
		log.Fatal(err)
	}
	defer app.Close()
	cfg := metacapi.From(app.Context(context.Background())).Config()
	fmt.Println(cfg.Queue, cfg.Tries, cfg.Backoff, cfg.APIVersion, cfg.BatchSize, cfg.Enabled)
	// Output: meta 3 [10s 1m0s 5m0s] v27.0 500 false
}

func ExampleHash() {
	// The lowercase hex SHA-256 of the normalised value.
	email, _ := metacapi.Hash(metacapi.FieldEmail, "  Zelda@Example.org ")
	fmt.Println(email)

	// A value that is already a SHA-256 is sent lowercased, not hashed again.
	same, _ := metacapi.Hash(metacapi.FieldEmail, "B9C3A0E1B6E37B6C1C77A3E92A2E7A9DD8C0BC1F2A16A1B7E2E8A2D3BD8BA4F1")
	fmt.Println(same)

	// A value with no usable form is left out.
	_, ok := metacapi.Hash(metacapi.FieldState, "Nederland")
	fmt.Println(ok)
	// Output:
	// cdce7aacbc891faab1b6ae02e224eac083450a7ca0a03165abe98964cc7ce966
	// b9c3a0e1b6e37b6c1c77a3e92a2e7a9dd8c0bc1f2a16a1b7e2e8a2d3bd8ba4f1
	// false
}

func ExampleNormalize() {
	for _, in := range []struct {
		field metacapi.Field
		value string
	}{
		{metacapi.FieldPhone, "+44 (0)20 7946 0958"},
		{metacapi.FieldFirstName, "Mary-Jane"},
		{metacapi.FieldCity, "São Paulo"},
		{metacapi.FieldState, "California"},
		{metacapi.FieldCountry, "United States"},
		{metacapi.FieldZip, "M1 1AE"},
		{metacapi.FieldDateOfBirth, "01/15/1990"},
		{metacapi.FieldGender, "Female"},
		{metacapi.FieldExternalID, " User-42 "},
		{metacapi.FieldLastName, "Fitzgerald-Quux"},
	} {
		v, _ := metacapi.Normalize(in.field, in.value)
		fmt.Printf("%s %s\n", in.field, v)
	}
	// Output:
	// ph 4402079460958
	// fn maryjane
	// ct sopaulo
	// st ca
	// country us
	// zp m1 1ae
	// db 19900115
	// ge f
	// external_id user-42
	// ln fitzgeraldquux
}

func ExampleBrowser_Event() {
	b := metacapi.Browser{
		IP: "203.0.113.7", UserAgent: "Mozilla/5.0", FBP: "fb.1.1700000000000.42",
		FBC: "fb.1.1700000000000.IwAR2F4", URL: "https://shop.example/p/hat", Referrer: "https://www.facebook.com/",
	}
	e := b.Event(metacapi.ViewContent)
	fmt.Println(e.Name, e.ActionSource, e.SourceURL, e.ReferrerURL)
	fmt.Println(e.User.ClientIP, e.User.UserAgent, e.User.FBP, e.User.FBC)
	// Output:
	// ViewContent website https://shop.example/p/hat https://www.facebook.com/
	// 203.0.113.7 Mozilla/5.0 fb.1.1700000000000.42 fb.1.1700000000000.IwAR2F4
}

func ExampleNewEventID() {
	fmt.Println(len(metacapi.NewEventID()))
	// Output: 26
}

// The handler of a sign-up form: the browser's values come from the capture middleware.
func ExampleBrowserOf() {
	_ = func(r *web.Request) *web.Response {
		e := metacapi.BrowserOf(r).Event(metacapi.CompleteRegistration)
		e.User.Email = r.FormValue("email")
		e.User.ExternalID = "user-42"
		if err := metacapi.Queue(r, e); err != nil {
			return web.Fail(err)
		}
		return web.Text("Welcome")
	}
}

// An order from a shop's back office, sent now, with every error kind handled.
func ExampleSend() {
	_ = func(ctx context.Context) error {
		order := metacapi.Event{
			Name:         metacapi.Purchase,
			ID:           "order-1001", // the same ID on a repeated call: Meta drops the duplicate
			Time:         time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC),
			ActionSource: metacapi.SourcePhysicalStore,
			User: metacapi.User{
				Email: "zelda@example.org", Phone: "+447700900123",
				FirstName: "Zelda", LastName: "Quux", Country: "GB",
				Emails: []string{"z.quux@example.com"},
			},
			Custom: metacapi.Custom{
				Value: 49.95, Currency: "EUR", OrderID: "1001",
				Contents:   []metacapi.Content{{ID: "SKU-1", Quantity: 2, ItemPrice: 24.975}},
				Properties: map[string]any{"store": "Ghent"},
			},
			DataProcessing: &metacapi.DataProcessing{Options: []string{"LDU"}, Country: 0, State: 0},
		}
		err := metacapi.Send(ctx, order)
		var refused *metacapi.EventError
		var graph *metacapi.GraphError
		// Only a DispatchError on its own means every event was sent. Joined with another
		// error, a later request failed.
		listener, sent := err.(*metacapi.DispatchError)
		switch {
		case err == nil:
		case sent:
			slog.WarnContext(ctx, "the events were sent, but a listener failed", "err", listener.Err)
		case errors.As(err, &refused):
			return fmt.Errorf("event %d is invalid: %s", refused.Index, refused.Reason)
		case errors.As(err, &graph) && graph.Throttled():
			return fmt.Errorf("rate limited, try again later (after %s): %w", graph.RetryAfter, err)
		case errors.As(err, &graph) && graph.Retryable():
			return fmt.Errorf("try again later (after %s): %w", graph.RetryAfter, err)
		case errors.Is(err, metacapi.ErrNotReceived):
			return fmt.Errorf("send again with the same IDs: %w", err)
		default:
			return err
		}
		return nil
	}
}

// Listeners for the delivery events. Each may run more than once for the same events.
func Example_listeners() {
	_ = laravel.Options{
		Packages: []laravel.Package{metacapi.New()},
		Listeners: []laravel.Listener{
			laravel.Listen(func(ctx context.Context, e metacapi.Sent) error {
				slog.InfoContext(ctx, "Meta received events", "ids", e.EventIDs, "received", e.Received, "trace", e.TraceID, "queued", e.Queued)
				return nil
			}),
			laravel.Listen(func(ctx context.Context, e metacapi.Failed) error {
				slog.WarnContext(ctx, "events not delivered", "ids", e.EventIDs, "expired", e.Expired,
					"status", e.Status, "code", e.Code, "subcode", e.Subcode, "retryable", e.Retryable, "trace", e.TraceID, "err", e.Error)
				return nil
			}),
		},
	}
	_ = metacapi.ErrDisabled
	_ = metacapi.ErrExpired
	_ = metacapi.SendEvents{}.JobName()
	_ = metacapi.QueuedEvent{}
	_ = metacapi.Recorder(nil)
}

// A checkout page that shares its event ID with the Pixel, so Meta keeps one of the two events.
func Example_deduplication() {
	_ = func(r *web.Request) *web.Response {
		id := metacapi.NewEventID()
		e := metacapi.BrowserOf(r).Event(metacapi.InitiateCheckout)
		e.ID = id
		if err := metacapi.Queue(r, e); err != nil {
			return web.Fail(err)
		}
		return web.View("checkout", map[string]any{"EventID": id})
	}
}

// A consent hook that reads a cookie set by the cookie banner. The cookie stays unencrypted, so the
// hook, which runs before cookies are decrypted, can read it.
func Example_consent() {
	_ = laravel.Options{
		Packages: []laravel.Package{metacapi.New(func(cfg *metacapi.Config) {
			cfg.Consent = func(r *web.Request) bool { return r.CookieValue("consent") == "marketing" }
		})},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Replace(middleware.EncryptCookies{Except: []string{"consent"}})
		},
	}
}

// Behind a load balancer: trust its address, and only the forwarded headers it sets itself.
func Example_proxies() {
	_ = laravel.Options{
		Packages: []laravel.Package{metacapi.New()},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.TrustedProxies = []string{"10.0.0.0/8"}
			m.TrustedHeaders = []string{"X-Forwarded-For", "X-Forwarded-Proto"}
		},
	}
}
