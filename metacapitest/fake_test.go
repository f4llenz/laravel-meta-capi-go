package metacapitest_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queuetest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
	"github.com/f4llenz/laravel-meta-capi-go/metacapitest"
)

var credentials = map[string]string{"META_PIXEL_ID": "1234567890", "META_CAPI_ACCESS_TOKEN": "EAAtest-SECRET-91zq"}

// newApp boots an application with the package, a /lead route that queues a website event from
// the captured browser, and fakes for HTTP requests and queued jobs.
func newApp(t *testing.T, env map[string]string) (*laraveltest.Client, *httpclienttest.Fake, *queuetest.Fake) {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{metacapi.New()},
		Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
			route.Get("/lead", func(r *web.Request) *web.Response {
				if err := metacapi.Queue(r, metacapi.BrowserOf(r).Event(metacapi.Lead)); err != nil {
					return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
				}
				return web.Text("queued")
			})
		}},
	}, laraveltest.Env(env))
	return client, httpclienttest.New(client).PreventStrayRequests(), queuetest.New(client)
}

func validEvent(id string) metacapi.Event {
	return metacapi.Event{
		Name:      metacapi.Lead,
		ID:        id,
		SourceURL: "https://shop.example/signup",
		User:      metacapi.User{Email: "zelda.quux@example.org", UserAgent: "Mozilla/5.0 (test)"},
	}
}

func TestRecordsSendAndQueue(t *testing.T) {
	t.Parallel()
	client, requests, jobs := newApp(t, credentials)
	fake := metacapitest.New(t, client)
	if err := metacapi.Send(client.Context(), validEvent("sent-1")); err != nil {
		t.Fatal(err)
	}
	if err := metacapi.Queue(client.Context(), validEvent("queued-1"), validEvent("")); err != nil {
		t.Fatal(err)
	}
	requests.AssertNothingSent()
	jobs.AssertNothingPushed()

	got := fake.Events()
	if len(got) != 3 || got[0].Event.ID != "sent-1" || got[0].Queued || got[1].Event.ID != "queued-1" || !got[1].Queued {
		t.Fatalf("Events = %+v, want sent-1 sent, then queued-1 and one more queued", got)
	}
	if e := got[2].Event; len(e.ID) != 26 || e.Time.IsZero() || e.ActionSource != metacapi.SourceWebsite {
		t.Errorf("recorded %+v, want ID, Time and ActionSource filled in", e)
	}
	if got[0].Event.User.Email != "zelda.quux@example.org" {
		t.Errorf("recorded email %q, want the raw value", got[0].Event.User.Email)
	}
	fake.AssertCount(3).
		AssertSent(func(e metacapi.Event) bool { return e.ID == "sent-1" }).
		AssertQueued(func(e metacapi.Event) bool { return e.ID == "queued-1" }).
		AssertNotSent(func(e metacapi.Event) bool { return e.Name == metacapi.Purchase })
}

func TestRecordsWithoutCredentials(t *testing.T) {
	t.Parallel()
	client, _, _ := newApp(t, nil)
	fake := metacapitest.New(t, client)
	client.WithHeader("User-Agent", "Mozilla/5.0 (test)").Get("/lead").AssertOK()
	fake.AssertQueued(func(e metacapi.Event) bool {
		return e.Name == metacapi.Lead && e.User.UserAgent == "Mozilla/5.0 (test)" && e.SourceURL != ""
	})
	if err := metacapi.Send(client.Context(), validEvent("sent-1")); err != nil {
		t.Fatal(err)
	}
	fake.AssertSent(func(e metacapi.Event) bool { return e.ID == "sent-1" })
}

func TestInvalidEventIsNotRecorded(t *testing.T) {
	t.Parallel()
	client, _, _ := newApp(t, credentials)
	fake := metacapitest.New(t, client)
	bad := validEvent("bad")
	bad.User.UserAgent = ""
	if err := metacapi.Send(client.Context(), bad); err == nil {
		t.Fatal("Send: no error for a website event without a user agent")
	}
	if err := metacapi.Queue(client.Context(), validEvent("ok"), bad); err == nil {
		t.Fatal("Queue: no error")
	}
	fake.AssertNothingSent()
}

func TestRecordsAreCopies(t *testing.T) {
	t.Parallel()
	client, _, _ := newApp(t, credentials)
	fake := metacapitest.New(t, client)
	e := validEvent("evt-1")
	e.User.Emails = []string{"other@example.org"}
	e.Custom.Properties = map[string]any{"nested": map[string]any{"k": "v"}}
	e.DataProcessing = &metacapi.DataProcessing{Options: []string{"LDU"}, Country: 1, State: 1000}
	if err := metacapi.Queue(client.Context(), e); err != nil {
		t.Fatal(err)
	}

	// The caller changes its event after the call.
	e.User.Emails[0] = "changed@example.org"
	e.Custom.Properties["nested"].(map[string]any)["k"] = "changed"
	e.DataProcessing.Options[0] = "changed"
	e.DataProcessing.Country = 99

	// The test changes what it read.
	read := fake.Events()[0].Event
	read.User.Emails[0] = "changed@example.org"
	read.Custom.Properties["nested"].(map[string]any)["k"] = "changed"
	read.DataProcessing.Options[0] = "changed"
	read.DataProcessing.Country = 99

	got := fake.Events()[0].Event
	if got.User.Emails[0] != "other@example.org" || got.Custom.Properties["nested"].(map[string]any)["k"] != "v" ||
		got.DataProcessing.Options[0] != "LDU" || got.DataProcessing.Country != 1 {
		t.Errorf("the record changed: %+v", got)
	}
}

// stubTB records failures instead of failing the test.
type stubTB struct {
	testing.TB
	mu     sync.Mutex
	failed []string
}

func (s *stubTB) Helper() {}

func (s *stubTB) Errorf(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = append(s.failed, fmt.Sprintf(format, args...))
}

func (s *stubTB) Fatalf(format string, args ...any) { s.Errorf(format, args...) }

func (s *stubTB) failures() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.failed)
}

func TestAssertions(t *testing.T) {
	t.Parallel()
	isA := func(e metacapi.Event) bool { return e.ID == "a" }
	isB := func(e metacapi.Event) bool { return e.ID == "b" }
	tests := []struct {
		name   string
		assert func(f *metacapitest.Fake)
		fails  bool
	}{
		{"AssertSent passes", func(f *metacapitest.Fake) { f.AssertSent(isA) }, false},
		{"AssertSent fails", func(f *metacapitest.Fake) { f.AssertSent(func(e metacapi.Event) bool { return e.ID == "z" }) }, true},
		{"AssertSent counts queued events", func(f *metacapitest.Fake) { f.AssertSent(isB) }, false},
		{"AssertQueued passes", func(f *metacapitest.Fake) { f.AssertQueued(isB) }, false},
		{"AssertQueued fails for a sent event", func(f *metacapitest.Fake) { f.AssertQueued(isA) }, true},
		{"AssertNotSent passes", func(f *metacapitest.Fake) { f.AssertNotSent(func(e metacapi.Event) bool { return e.ID == "z" }) }, false},
		{"AssertNotSent fails", func(f *metacapitest.Fake) { f.AssertNotSent(isA) }, true},
		{"AssertCount passes", func(f *metacapitest.Fake) { f.AssertCount(2) }, false},
		{"AssertCount fails", func(f *metacapitest.Fake) { f.AssertCount(3) }, true},
		{"AssertNothingSent fails", func(f *metacapitest.Fake) { f.AssertNothingSent() }, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _, _ := newApp(t, credentials)
			stub := &stubTB{TB: t}
			fake := metacapitest.New(stub, client)
			if err := metacapi.Send(client.Context(), validEvent("a")); err != nil {
				t.Fatal(err)
			}
			if err := metacapi.Queue(client.Context(), validEvent("b")); err != nil {
				t.Fatal(err)
			}
			tc.assert(fake)
			failures := stub.failures()
			if tc.fails != (len(failures) > 0) {
				t.Fatalf("failures %q, want a failure: %v", failures, tc.fails)
			}
			if tc.fails && !strings.Contains(failures[0], "Lead a (sent), Lead b (queued)") {
				t.Errorf("failure %q, want the recorded names and IDs", failures[0])
			}
		})
	}

	t.Run("AssertNothingSent passes", func(t *testing.T) {
		t.Parallel()
		client, _, _ := newApp(t, credentials)
		stub := &stubTB{TB: t}
		metacapitest.New(stub, client).AssertNothingSent()
		if f := stub.failures(); len(f) != 0 {
			t.Errorf("failures %q", f)
		}
	})
}

func TestSecondNewFails(t *testing.T) {
	t.Parallel()
	client, _, _ := newApp(t, credentials)
	metacapitest.New(t, client)
	stub := &stubTB{TB: t}
	metacapitest.New(stub, client)
	if f := stub.failures(); len(f) != 1 || !strings.Contains(f[0], "already has a fake") {
		t.Errorf("failures %q, want one about the existing fake", f)
	}
}

func TestApplicationsStaySeparate(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"first", "second"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			client, _, _ := newApp(t, credentials)
			fake := metacapitest.New(t, client)
			for range 20 {
				if err := metacapi.Queue(client.Context(), validEvent(id)); err != nil {
					t.Fatal(err)
				}
			}
			fake.AssertCount(20).AssertNotSent(func(e metacapi.Event) bool { return e.ID != id })
		})
	}
}

func TestRecordCopiesWhatItIsGiven(t *testing.T) {
	t.Parallel()
	client, _, _ := newApp(t, credentials)
	fake := metacapitest.New(t, client)
	given := []metacapi.Event{validEvent("a")}
	given[0].User.Emails = []string{"other@example.org"}
	fake.Record(given, false)
	given[0].User.Emails[0] = "changed@example.org"
	if got := fake.Events()[0].Event.User.Emails[0]; got != "other@example.org" {
		t.Errorf("the record holds %q after the caller's change", got)
	}
}
