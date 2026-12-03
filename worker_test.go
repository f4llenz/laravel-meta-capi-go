package metacapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/eventtest"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// noBackoff retries a failed job at once, so one worker run makes every attempt.
var noBackoff = metacapi.New(func(cfg *metacapi.Config) { cfg.Backoff = nil })

// work runs the worker until its queue is empty, runs times, moving the clock past any release
// between runs.
func work(client *laraveltest.Client, runs int) {
	for range runs {
		client.Command("queue:work --stop-when-empty")
		client.Travel(2 * time.Hour)
	}
}

// failedJobs returns the failed_jobs rows.
func failedJobs(t *testing.T, client *laraveltest.Client) []queue.FailedJob {
	t.Helper()
	rows, err := queue.From(client.Context()).Failed().All(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// finalFailed returns the Failed events that are not expiry reports.
func finalFailed(recorded *eventtest.Fake) []metacapi.Failed {
	var out []metacapi.Failed
	for _, f := range recorded.Dispatched[metacapi.Failed]() {
		if !f.Expired {
			out = append(out, f)
		}
	}
	return out
}

// queueOne queues one valid event with ID a.
func queueOne(t *testing.T, client *laraveltest.Client) {
	t.Helper()
	if err := metacapi.Queue(client.Context(), eventsWithIDs("a")...); err != nil {
		t.Fatal(err)
	}
	client.AssertDatabaseCount("jobs", 1)
}

func TestWorkerPermanentFailure(t *testing.T) {
	t.Parallel()
	client, fake := workerApp(t, noBackoff)
	fake.Respond(graphURL, graphError(400, 100))
	recorded := eventtest.New(client, eventtest.Only(metacapi.Sent{}, metacapi.Failed{}))
	queueOne(t, client)
	fake.AssertNothingSent()

	work(client, 1)
	fake.AssertSentCount(1)
	client.AssertDatabaseCount("jobs", 0)
	if rows := failedJobs(t, client); len(rows) != 1 || rows[0].Error != "metacapi: Meta answered 400 (code 100, subcode 0)" {
		t.Fatalf("failed jobs %+v, want one with Meta's error", rows)
	}
	f := finalFailed(recorded)
	if len(f) != 1 || !slices.Equal(f[0].EventIDs, []string{"a"}) || f[0].Status != 400 || f[0].Code != 100 || f[0].TraceID != "trace-err" || f[0].Retryable {
		t.Errorf("Failed events %+v, want one for a with 400, code 100, trace-err, not retryable", f)
	}
}

func TestWorkerRetryThenSuccess(t *testing.T) {
	t.Parallel()
	client, fake := workerApp(t, noBackoff)
	fake.Respond(graphURL, httpclienttest.NewSequence(httpclienttest.Status(503), httpclienttest.FailedConnection(), ok(1)))
	recorded := eventtest.New(client, eventtest.Only(metacapi.Sent{}, metacapi.Failed{}))
	queueOne(t, client)

	work(client, 1)
	fake.AssertSentCount(3)
	client.AssertDatabaseCount("jobs", 0)
	if rows := failedJobs(t, client); len(rows) != 0 {
		t.Errorf("failed jobs %+v, want none", rows)
	}
	recorded.AssertDispatched(func(e metacapi.Sent) bool { return slices.Equal(e.EventIDs, []string{"a"}) && e.Queued })
	recorded.AssertNotDispatched[metacapi.Failed]()
}

func TestWorkerTriesExhausted(t *testing.T) {
	t.Parallel()
	client, fake := workerApp(t, noBackoff)
	fake.Respond(graphURL, httpclienttest.Status(503))
	recorded := eventtest.New(client, eventtest.Only(metacapi.Failed{}))
	queueOne(t, client)

	work(client, 1)
	fake.AssertSentCount(5)
	if rows := failedJobs(t, client); len(rows) != 1 {
		t.Fatalf("failed jobs %+v, want one", rows)
	}
	if f := finalFailed(recorded); len(f) != 1 || !f[0].Retryable || f[0].Status != 503 {
		t.Errorf("Failed events %+v, want one, retryable, 503", f)
	}
}

func TestWorkerAlwaysThrottled(t *testing.T) {
	t.Parallel()
	client, fake := workerApp(t, metacapi.New())
	fake.Respond(graphURL, graphError(400, 4))
	recorded := eventtest.New(client, eventtest.Only(metacapi.Failed{}))
	queueOne(t, client)

	work(client, 1)
	fake.AssertSentCount(1) // released for a minute, not failed
	client.AssertDatabaseCount("jobs", 1)
	work(client, 5)
	fake.AssertSentCount(5) // releases count toward the five tries
	client.AssertDatabaseCount("jobs", 0)
	if rows := failedJobs(t, client); len(rows) != 1 || rows[0].Error != "metacapi: Meta answered 400 (code 4, subcode 0)" {
		t.Fatalf("failed jobs %+v, want one that carries Meta's error", rows)
	}
	if f := finalFailed(recorded); len(f) != 1 || f[0].Code != 4 || !f[0].Retryable {
		t.Errorf("Failed events %+v, want one with code 4, retryable", f)
	}
}

func TestWorkerDisabledAfterQueueing(t *testing.T) {
	t.Parallel()
	client, fake := workerApp(t, metacapi.New(), laraveltest.Env(map[string]string{"META_PIXEL_ID": "", "META_CAPI_ACCESS_TOKEN": ""}))
	recorded := eventtest.New(client, eventtest.Only(metacapi.Failed{}))
	job := jobOf(t, client.Context(), fiveTries, eventsWithIDs("a")...)
	if res := client.Attempt(job).AssertFailedWith(metacapi.ErrDisabled); res.Retryable {
		t.Error("the disabled job would be retried; it fails at once")
	}
	if _, err := queue.Dispatch(client.Context(), job); err != nil {
		t.Fatal(err)
	}

	work(client, 1)
	fake.AssertNothingSent()
	if rows := failedJobs(t, client); len(rows) != 1 || rows[0].Error != metacapi.ErrDisabled.Error() {
		t.Fatalf("failed jobs %+v, want one with ErrDisabled", rows)
	}
	if f := finalFailed(recorded); len(f) != 1 || !slices.Equal(f[0].EventIDs, []string{"a"}) {
		t.Errorf("Failed events %+v, want one for a, from the worker's run", f)
	}
}

func TestWorkerFailedRowLeaksNothing(t *testing.T) {
	t.Parallel()
	client, fake := workerApp(t, noBackoff)
	fake.Respond(graphURL, httpclienttest.JSON(map[string]any{"error": map[string]any{
		"message": "token " + testToken + " for " + testEmail, "type": testToken, "code": 100,
		"error_user_msg": testEmail, "fbtrace_id": testToken,
	}}).WithStatus(400))
	e := validEvent()
	e.ID = "a"
	if err := metacapi.Queue(client.Context(), e); err != nil {
		t.Fatal(err)
	}

	work(client, 1)
	rows := failedJobs(t, client)
	if len(rows) != 1 {
		t.Fatalf("failed jobs %+v, want one", rows)
	}
	for _, secret := range []string{testToken, testEmail, testPhone, testFirst, testLast} {
		if strings.Contains(rows[0].Error, secret) || strings.Contains(string(rows[0].Payload), secret) {
			t.Errorf("the failed job's row holds %q", secret)
		}
	}
}

// mixedExpiry queues a, b and c, where b is about to pass Meta's age limit.
func mixedExpiry(t *testing.T, client *laraveltest.Client) {
	t.Helper()
	client.TravelTo(jobNow)
	batch := eventsWithIDs("a", "b", "c")
	batch[1].Time = jobNow.Add(-7*24*time.Hour + 30*time.Second)
	if err := metacapi.Queue(client.Context(), batch...); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerMixedExpiry(t *testing.T) {
	t.Parallel()

	t.Run("retried, then accepted", func(t *testing.T) {
		t.Parallel()
		client, fake := workerApp(t, noBackoff)
		fake.Respond(graphURL, httpclienttest.NewSequence(httpclienttest.Status(503), httpclienttest.Status(503), ok(2)))
		recorded := eventtest.New(client, eventtest.Only(metacapi.Sent{}, metacapi.Failed{}))
		mixedExpiry(t, client)

		client.Command("queue:work --stop-when-empty")
		if got := sentIDs(fake); !slices.EqualFunc(got, [][]string{{"a", "c"}, {"a", "c"}, {"a", "c"}}, slices.Equal) {
			t.Errorf("requests %v, want three of a and c", got)
		}
		expired := recorded.Dispatched[metacapi.Failed]()
		if len(expired) != 3 || slices.ContainsFunc(expired, func(f metacapi.Failed) bool { return !f.Expired || !slices.Equal(f.EventIDs, []string{"b"}) }) {
			t.Errorf("Failed events %+v, want three expiry reports for b", expired)
		}
		if sent := recorded.Dispatched[metacapi.Sent](); len(sent) != 1 || !slices.Equal(sent[0].EventIDs, []string{"a", "c"}) {
			t.Errorf("Sent events %+v, want one for a and c", sent)
		}
		if rows := failedJobs(t, client); len(rows) != 0 {
			t.Errorf("failed jobs %+v, want none", rows)
		}
	})

	t.Run("retried, then refused", func(t *testing.T) {
		t.Parallel()
		client, fake := workerApp(t, noBackoff)
		fake.Respond(graphURL, httpclienttest.NewSequence(httpclienttest.Status(503), graphError(400, 100)))
		recorded := eventtest.New(client, eventtest.Only(metacapi.Failed{}))
		mixedExpiry(t, client)

		client.Command("queue:work --stop-when-empty")
		fake.AssertSentCount(2)
		var expired, final []metacapi.Failed
		for _, f := range recorded.Dispatched[metacapi.Failed]() {
			if f.Expired {
				expired = append(expired, f)
			} else {
				final = append(final, f)
			}
		}
		if len(expired) != 2 || !slices.Equal(expired[0].EventIDs, []string{"b"}) {
			t.Errorf("expiry reports %+v, want two for b", expired)
		}
		if len(final) != 1 || !slices.Equal(final[0].EventIDs, []string{"a", "c"}) || final[0].Code != 100 {
			t.Errorf("final Failed %+v, want one for a and c with code 100", final)
		}
		if rows := failedJobs(t, client); len(rows) != 1 {
			t.Errorf("failed jobs %+v, want one", rows)
		}
	})
}

func TestSyncConnection(t *testing.T) {
	t.Parallel()

	t.Run("a throttled answer comes back from Queue", func(t *testing.T) {
		t.Parallel()
		client, fake := sendApp(t, graphError(400, 4))
		err := metacapi.Queue(client.Context(), validEvent())
		if graph, ok := errors.AsType[*metacapi.GraphError](err); !ok || !graph.Throttled() {
			t.Fatalf("Queue: %v, want the throttled *GraphError", err)
		}
		fake.AssertSentCount(1)
	})

	t.Run("a success dispatches Sent", func(t *testing.T) {
		t.Parallel()
		client, fake := sendApp(t, received)
		recorded := eventtest.New(client, eventtest.Only(metacapi.Sent{}))
		if err := metacapi.Queue(client.Context(), eventsWithIDs("a")...); err != nil {
			t.Fatal(err)
		}
		fake.AssertSentCount(1)
		recorded.AssertDispatched(func(e metacapi.Sent) bool { return slices.Equal(e.EventIDs, []string{"a"}) && e.Queued })
	})
}

func TestWorkerDisabledReportsExpiredEvents(t *testing.T) {
	t.Parallel()
	client, fake := workerApp(t, metacapi.New(), laraveltest.Env(map[string]string{"META_CAPI_ENABLED": "false"}))
	client.TravelTo(jobNow)
	job := jobOf(t, client.Context(), fiveTries, eventsWithIDs("fresh", "aged")...)
	job.Events[1].Expires = jobNow.Unix()
	recorded := eventtest.New(client, eventtest.Only(metacapi.Failed{}))
	if _, err := queue.Dispatch(client.Context(), job); err != nil {
		t.Fatal(err)
	}

	work(client, 1)
	fake.AssertNothingSent()
	got := recorded.Dispatched[metacapi.Failed]()
	expired := slices.ContainsFunc(got, func(f metacapi.Failed) bool { return f.Expired && slices.Equal(f.EventIDs, []string{"aged"}) })
	disabled := slices.ContainsFunc(got, func(f metacapi.Failed) bool {
		return !f.Expired && slices.Equal(f.EventIDs, []string{"fresh"}) && f.Error == metacapi.ErrDisabled.Error()
	})
	if len(got) != 2 || !expired || !disabled {
		t.Errorf("Failed events %+v, want aged reported expired and fresh reported disabled", got)
	}
}

// TestWorkerDisabledAllExpired is not parallel: it replaces the default logger, which the package
// logs to.
func TestWorkerDisabledAllExpired(t *testing.T) {
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

	client, fake := workerApp(t, metacapi.New(), laraveltest.Env(map[string]string{"META_CAPI_ENABLED": "false"}))
	client.TravelTo(jobNow)
	job := jobOf(t, client.Context(), fiveTries, eventsWithIDs("aged")...)
	job.Events[0].Expires = jobNow.Unix()
	recorded := eventtest.New(client, eventtest.Only(metacapi.Failed{}))
	if _, err := queue.Dispatch(client.Context(), job); err != nil {
		t.Fatal(err)
	}

	work(client, 1)
	fake.AssertNothingSent()
	if got := recorded.Dispatched[metacapi.Failed](); len(got) != 1 || !got[0].Expired || !slices.Equal(got[0].EventIDs, []string{"aged"}) {
		t.Errorf("Failed events %+v, want only the expiry report for aged", got)
	}
	if log := logs.String(); !strings.Contains(log, "dropped events past Meta's age limit") || !strings.Contains(log, "event_ids=[aged]") {
		t.Errorf("log %q, want the expiry warning", logs.String())
	}
}

func TestWorkerMalformedRedirect(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_ = r.ParseForm()
		w.Header().Set("Location", "/retry%zz?access_token="+r.PostForm.Get("access_token"))
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)
	client, fake := workerApp(t, noBackoff)
	fake.AllowStrayRequests(server.URL + "/*")
	metacapi.SetEndpoint(metacapi.From(client.Context()), server.URL)
	queueOne(t, client)

	work(client, 1)
	rows := failedJobs(t, client)
	if len(rows) != 1 || strings.Contains(rows[0].Error, testToken) {
		t.Fatalf("failed jobs %+v, want one without the token", rows)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("%d requests, want 1: the redirect fails for good", n)
	}
}

// TestNamedConnection runs outside the framework's test mode, which sends every push to the
// default connection: the default is sync, and the package's connection is the database.
func TestNamedConnection(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"code":4}}`))
	}))
	t.Cleanup(server.Close)
	cfg := laraveltest.Config()
	cfg.App.Env = config.Local
	cfg.Database.URL = "sqlite::memory:"
	pkg := metacapi.New(func(c *metacapi.Config) {
		c.PixelID, c.AccessToken = testPixel, testToken
		c.Connection = "database"
	})
	app, err := laravel.New(laravel.Options{Config: cfg, Env: config.NewEnv(nil), Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{pkg}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	ctx := app.Context(context.Background())
	metacapi.SetEndpoint(metacapi.From(ctx), server.URL)
	if err := queue.CreateTables(ctx); err != nil {
		t.Fatal(err)
	}
	if def := queue.From(ctx).Delays(""); def {
		t.Fatal("the default connection delays jobs; the case proves nothing")
	}

	if err := metacapi.Queue(ctx, validEvent()); err != nil {
		t.Fatal(err)
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("Queue posted %d requests at once: the job ran on the default connection", n)
	}
	worker, err := queue.From(ctx).Worker("database")
	if err != nil {
		t.Fatal(err)
	}
	item, err := worker.Reserve(ctx, []string{"default"})
	if err != nil || item == nil {
		t.Fatalf("no job on the database connection: %v", err)
	}
	if res, err := worker.Process(ctx, item); err != nil || res.Outcome != queue.Released {
		t.Fatalf("outcome %+v, %v; want the throttled job released on the database connection", res, err)
	}
}
