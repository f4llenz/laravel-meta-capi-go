package metacapi_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/eventtest"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/queuetest"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// jobNow is the application clock in the job tests.
var jobNow = time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

// jobOf builds the job Queue would build for events, with options.
func jobOf(t *testing.T, ctx context.Context, options queue.Options, events ...metacapi.Event) metacapi.SendEvents {
	t.Helper()
	ps, err := metacapi.Prepare(ctx, events...)
	if err != nil {
		t.Fatal(err)
	}
	job := metacapi.SendEvents{Options: options}
	for _, p := range ps {
		job.Events = append(job.Events, metacapi.QueuedEvent{ID: p.Event.ID, Expires: p.Expires, Data: []byte(p.Data)})
	}
	return job
}

// eventsWithIDs returns valid events with the given IDs.
func eventsWithIDs(ids ...string) []metacapi.Event {
	out := events(len(ids))
	for i, id := range ids {
		out[i].ID = id
	}
	return out
}

var fiveTries = queue.Options{Tries: 5}

func TestAttemptOutcomes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		answer    httpclienttest.Answer
		attempt   int
		outcome   queue.Outcome
		delay     time.Duration
		retryable bool // for a failure: whether the worker would try again
		graph     bool // the failure is a *GraphError
	}{
		{"success", ok(1), 1, queue.Succeeded, 0, false, false},
		{"throttled with attempts left", graphError(400, 4), 1, queue.Released, time.Minute, false, false},
		{"throttled on the last attempt", graphError(400, 4), 5, queue.Failed, 0, true, true},
		{"Retry-After with attempts left", httpclienttest.Status(503).WithHeader("Retry-After", "120"), 1, queue.Released, 2 * time.Minute, false, false},
		{"Retry-After on the last attempt", httpclienttest.Status(503).WithHeader("Retry-After", "120"), 5, queue.Failed, 0, true, true},
		{"code 368 with Retry-After", graphError(400, 368).WithHeader("Retry-After", "120"), 1, queue.Released, 2 * time.Minute, false, false},
		{"code 368 without Retry-After", graphError(400, 368), 1, queue.Failed, 0, true, true},
		{"5xx without Retry-After", httpclienttest.Status(500), 1, queue.Failed, 0, true, true},
		{"408", httpclienttest.Status(408), 1, queue.Failed, 0, true, true},
		{"is_transient", httpclienttest.JSON(map[string]any{"error": map[string]any{"is_transient": true, "code": 3}}).WithStatus(400), 1, queue.Failed, 0, true, true},
		{"connection failure", httpclienttest.FailedConnection(), 1, queue.Failed, 0, true, false},
		{"events not confirmed", ok(0), 1, queue.Failed, 0, true, false},
		{"permanent, code 100", graphError(400, 100), 1, queue.Failed, 0, false, true},
		{"permanent, code 190", graphError(401, 190), 1, queue.Failed, 0, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, fake := workerApp(t, metacapi.New())
			fake.Respond(graphURL, tc.answer)
			job := jobOf(t, client.Context(), fiveTries, validEvent())
			res := client.Attempt(job, queuetest.Number(tc.attempt))
			fake.AssertSentCount(1)
			if res.Outcome != tc.outcome || res.Delay != tc.delay {
				t.Fatalf("outcome %s after %s (%v), want %s after %s", res.Outcome, res.Delay, res.Err, tc.outcome, tc.delay)
			}
			if tc.outcome != queue.Failed {
				return
			}
			if res.Retryable != tc.retryable {
				t.Errorf("Retryable %v, want %v", res.Retryable, tc.retryable)
			}
			if _, ok := errors.AsType[*metacapi.GraphError](res.Err); ok != tc.graph {
				t.Errorf("error %v: a *GraphError %v, want %v", res.Err, ok, tc.graph)
			}
		})
	}

	// On the sync connection a release would drop the job: the error comes back instead.
	t.Run("throttled on the sync connection", func(t *testing.T) {
		t.Parallel()
		client, fake := sendApp(t, graphError(400, 4))
		res := client.Attempt(jobOf(t, client.Context(), fiveTries, validEvent()))
		fake.AssertSentCount(1)
		if _, ok := errors.AsType[*metacapi.GraphError](res.Err); res.Outcome != queue.Failed || !ok {
			t.Fatalf("outcome %s (%v), want failed with the *GraphError", res.Outcome, res.Err)
		}
	})
}

func TestReleaseDelay(t *testing.T) {
	t.Parallel()
	throttle := func() httpclienttest.Response { return graphError(400, 4) }
	status := func(s int) func() httpclienttest.Response {
		return func() httpclienttest.Response { return httpclienttest.Status(s) }
	}
	var (
		none     []time.Duration
		one      = []time.Duration{10 * time.Second}
		long     = []time.Duration{5 * time.Minute}
		two      = []time.Duration{10 * time.Second, 10 * time.Minute}
		released = queue.Released
		failed   = queue.Failed
	)
	tests := []struct {
		name       string
		answer     func() httpclienttest.Response
		retryAfter string
		attempt    int
		backoff    []time.Duration
		outcome    queue.Outcome
		want       time.Duration
	}{
		{"throttle: a minute at least", throttle, "", 1, none, released, time.Minute},
		{"throttle: Retry-After", throttle, "120", 1, none, released, 2 * time.Minute},
		{"throttle: capped at an hour", throttle, "7200", 1, none, released, time.Hour},
		{"throttle: short backoff", throttle, "", 1, one, released, time.Minute},
		{"throttle: backoff longer than Retry-After", throttle, "120", 1, long, released, 5 * time.Minute},
		{"throttle: first backoff entry", throttle, "", 1, two, released, time.Minute},
		{"throttle: second backoff entry", throttle, "", 2, two, released, 10 * time.Minute},
		{"throttle: last entry repeats", throttle, "", 3, two, released, 10 * time.Minute},
		{"429: Retry-After over backoff", status(429), "120", 2, one, released, 2 * time.Minute},
		{"429: cap with backoff", status(429), "7200", 3, two, released, time.Hour},
		{"503: Retry-After", status(503), "120", 1, none, released, 2 * time.Minute},
		{"503: first backoff entry", status(503), "5", 1, two, released, 10 * time.Second},
		{"503: no minimum", status(503), "30", 1, none, released, 30 * time.Second},
		{"503: backoff longer", status(503), "120", 1, long, released, 5 * time.Minute},
		{"503: last entry repeats", status(503), "120", 3, two, released, 10 * time.Minute},
		{"503: capped", status(503), "7200", 2, none, released, time.Hour},
		{"500: Retry-After", status(500), "120", 2, one, released, 2 * time.Minute},
		{"500: without Retry-After", status(500), "", 2, one, failed, 0},
		{"503: zero Retry-After", status(503), "0", 1, two, failed, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			answer := tc.answer()
			if tc.retryAfter != "" {
				answer = answer.WithHeader("Retry-After", tc.retryAfter)
			}
			client, fake := workerApp(t, metacapi.New())
			fake.Respond(graphURL, answer)
			job := jobOf(t, client.Context(), queue.Options{Tries: 5, Backoff: tc.backoff}, validEvent())
			res := client.Attempt(job, queuetest.Number(tc.attempt))
			if res.Outcome != tc.outcome || res.Delay != tc.want {
				t.Fatalf("outcome %s after %s (%v), want %s after %s", res.Outcome, res.Delay, res.Err, tc.outcome, tc.want)
			}
		})
	}
}

func TestJobListenerErrorKeepsTheDelivery(t *testing.T) {
	t.Parallel()
	l := &failingListener{err: errors.New("listener failed")}
	client, fake := sendApp(t, received, listen(l.listener()))
	client.Attempt(jobOf(t, client.Context(), fiveTries, validEvent())).AssertSucceeded()
	fake.AssertSentCount(1)
	if got := l.received(); len(got) != 1 || !got[0].Queued {
		t.Errorf("Sent events %+v, want one, queued", got)
	}
}

func TestJobDropsExpiredEvents(t *testing.T) {
	t.Parallel()
	at := func(d time.Duration) int64 { return jobNow.Add(d).Unix() }
	tests := []struct {
		name    string
		expires []int64 // of the events a, b and c
		posted  []string
		expired []string
	}{
		{"all fresh", []int64{at(time.Hour), at(time.Hour), at(time.Hour)}, []string{"a", "b", "c"}, nil},
		{"one of three expired", []int64{at(time.Hour), at(30 * time.Second), at(time.Hour)}, []string{"a", "c"}, []string{"b"}},
		{"all expired", []int64{at(-time.Hour), at(0), at(59 * time.Second)}, nil, []string{"a", "b", "c"}},
		{"the 60-second edge", []int64{at(60 * time.Second), at(59 * time.Second), at(61 * time.Second)}, []string{"a", "c"}, []string{"b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, fake := sendApp(t, received)
			client.TravelTo(jobNow)
			recorded := eventtest.New(client, eventtest.Only(metacapi.Sent{}, metacapi.Failed{}))
			job := jobOf(t, client.Context(), fiveTries, eventsWithIDs("a", "b", "c")...)
			for i := range job.Events {
				job.Events[i].Expires = tc.expires[i]
			}
			client.Attempt(job).AssertSucceeded()

			if tc.posted == nil {
				fake.AssertNothingSent()
				recorded.AssertNotDispatched[metacapi.Sent]()
			} else if got := sentIDs(fake); len(got) != 1 || !slices.Equal(got[0], tc.posted) {
				t.Errorf("posted %v, want one request with %v", got, tc.posted)
			}
			failed := recorded.Dispatched[metacapi.Failed]()
			if tc.expired == nil {
				if len(failed) != 0 {
					t.Errorf("Failed events %+v, want none", failed)
				}
				return
			}
			if len(failed) != 1 || !failed[0].Expired || !slices.Equal(failed[0].EventIDs, tc.expired) || failed[0].Error != metacapi.ErrExpired.Error() {
				t.Errorf("Failed events %+v, want one Expired for %v", failed, tc.expired)
			}
		})
	}
}

func TestFailedMethod(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, answer httpclienttest.Answer) (*laraveltest.Client, metacapi.SendEvents, *eventtest.Fake) {
		client, _ := sendApp(t, answer)
		client.TravelTo(jobNow)
		job := jobOf(t, client.Context(), fiveTries, eventsWithIDs("a", "b", "c")...)
		job.Events[1].Expires = jobNow.Add(10 * time.Second).Unix()
		return client, job, eventtest.New(client, eventtest.Only(metacapi.Failed{}))
	}
	final := func(t *testing.T, recorded *eventtest.Fake) metacapi.Failed {
		t.Helper()
		for _, f := range recorded.Dispatched[metacapi.Failed]() {
			if !f.Expired {
				return f
			}
		}
		t.Fatal("no final Failed event")
		return metacapi.Failed{}
	}

	t.Run("after a request", func(t *testing.T) {
		t.Parallel()
		client, job, recorded := setup(t, graphError(400, 100))
		res := client.Attempt(job).AssertFailed()
		if err := job.Failed(client.Context(), res.Err); err != nil {
			t.Fatal(err)
		}
		f := final(t, recorded)
		want := metacapi.Failed{EventIDs: []string{"a", "c"}, Error: "metacapi: Meta answered 400 (code 100, subcode 0)", Status: 400, Code: 100, TraceID: "trace-err"}
		if !reflect.DeepEqual(f, want) {
			t.Errorf("Failed = %+v, want %+v", f, want)
		}
	})

	t.Run("after unconfirmed events", func(t *testing.T) {
		t.Parallel()
		client, job, recorded := setup(t, httpclienttest.JSON(map[string]any{"events_received": 1, "fbtrace_id": "trace-1"}))
		res := client.Attempt(job).AssertFailed()
		_ = job.Failed(client.Context(), res.Err)
		f := final(t, recorded)
		if !slices.Equal(f.EventIDs, []string{"a", "c"}) || f.TraceID != "trace-1" || !f.Retryable || f.Status != 0 {
			t.Errorf("Failed = %+v, want a and c, trace-1, retryable, no status", f)
		}
	})

	t.Run("after a timeout", func(t *testing.T) {
		t.Parallel()
		client, job, recorded := setup(t, received)
		_ = job.Failed(client.Context(), &queue.TimeoutError{Timeout: time.Minute})
		if f := final(t, recorded); !slices.Equal(f.EventIDs, []string{"a", "c"}) || f.Status != 0 {
			t.Errorf("Failed = %+v, want the events not expired now, a and c", f)
		}
	})

	t.Run("while disabled", func(t *testing.T) {
		t.Parallel()
		client, job, recorded := setup(t, received)
		_ = job.Failed(client.Context(), metacapi.ErrDisabled)
		if f := final(t, recorded); !slices.Equal(f.EventIDs, []string{"a", "c"}) || f.Error != metacapi.ErrDisabled.Error() || f.Retryable {
			t.Errorf("Failed = %+v, want a and c, ErrDisabled, not retryable", f)
		}
	})
}

func TestQueuePushes(t *testing.T) {
	t.Parallel()
	batchOfTwo := metacapi.New(func(cfg *metacapi.Config) { cfg.BatchSize = 2 })
	client, _ := newApp(t, batchOfTwo, laraveltest.Env(map[string]string{
		"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken, "META_CAPI_TEST_EVENT_CODE": testCode,
		"META_CAPI_QUEUE_CONNECTION": "discard", "META_CAPI_QUEUE": "meta",
	}))
	pushed := queuetest.New(client)
	if err := metacapi.Queue(client.Context(), events(3)...); err != nil {
		t.Fatal(err)
	}
	jobs := pushed.Pushed[metacapi.SendEvents]()
	if len(jobs) != 2 || len(jobs[0].Job.Events) != 2 || len(jobs[1].Job.Events) != 1 {
		t.Fatalf("pushed %d jobs, want two of 2 and 1 events", len(jobs))
	}
	for _, j := range jobs {
		// Under test the framework routes every push to the default connection, so only the
		// queue name shows here; the connection setting is checked by its error row.
		if j.Queue != "meta" {
			t.Errorf("job on queue %s, want meta", j.Queue)
		}
		want := queue.Options{Tries: 5, Backoff: []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute}}
		if !reflect.DeepEqual(j.Job.Options, want) || !reflect.DeepEqual(j.Job.JobOptions(), want) {
			t.Errorf("Options %+v, want %+v", j.Job.Options, want)
		}
		if j.Job.JobName() != "metacapi.send" {
			t.Errorf("JobName %q", j.Job.JobName())
		}

		data, err := json.Marshal(j.Job)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{testEmail, testPhone, testFirst, testLast, testToken, testCode} {
			if strings.Contains(string(data), secret) {
				t.Errorf("the job's JSON holds %q", secret)
			}
		}
		var back metacapi.SendEvents
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(back, j.Job) {
			t.Errorf("round trip:\n got %+v\nwant %+v", back, j.Job)
		}
	}
}

func TestQueueSplitsByMessageSize(t *testing.T) {
	t.Parallel()
	withProperty := func(s string) []metacapi.Event {
		out := events(4)
		for i := range out {
			out[i].Custom.Properties = map[string]any{"blob": s}
		}
		return out
	}
	tests := []struct {
		name   string
		events []metacapi.Event
		sizes  []int
	}{
		// Both blobs take 200,000 bytes in the wire JSON; the quotes double in a queue message.
		{"plain", withProperty(strings.Repeat("x", 200_000)), []int{3, 1}},
		{"quotes", withProperty(strings.Repeat(`"`, 100_000)), []int{1, 1, 1, 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _ := newApp(t, metacapi.New(), laraveltest.Env(credentials))
			pushed := queuetest.New(client)
			if err := metacapi.Queue(client.Context(), tc.events...); err != nil {
				t.Fatal(err)
			}
			var sizes []int
			for _, j := range pushed.Pushed[metacapi.SendEvents]() {
				sizes = append(sizes, len(j.Job.Events))
			}
			if !slices.Equal(sizes, tc.sizes) {
				t.Errorf("jobs of %v events, want %v", sizes, tc.sizes)
			}
		})
	}
}

func TestQueueNothingPushed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		env   map[string]string
		event metacapi.Event
		want  string // a substring of the error; "" for none
	}{
		{"mistyped connection", map[string]string{"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken, "META_CAPI_QUEUE_CONNECTION": "nope"}, validEvent(), `the queue connection (META_CAPI_QUEUE_CONNECTION) "nope"`},
		{"disabled", nil, validEvent(), ""},
		{"invalid event", credentials, metacapi.Event{Name: metacapi.Lead}, "is refused"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _ := newApp(t, metacapi.New(), laraveltest.Env(tc.env))
			pushed := queuetest.New(client)
			err := metacapi.Queue(client.Context(), tc.event)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("Queue: %v, want %q", err, tc.want)
			}
			pushed.AssertNothingPushed()
		})
	}
}
