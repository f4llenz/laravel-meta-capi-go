package metacapi

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/event"
	"go.laravel.com/queue"
)

// ErrExpired is the error of the events a queued job drops because Meta would refuse them.
var ErrExpired = errors.New("metacapi: the event is older than Meta accepts")

// SendEvents is the queued job. Its fields are the payload on the queue: the finished wire
// objects (hashed, without the access token or the test event code) and the job's options.
type SendEvents struct {
	Events  []QueuedEvent
	Options queue.Options // Tries and Backoff from the settings at Queue time
}

// QueuedEvent is one event of a queued job.
type QueuedEvent struct {
	ID      string         // event_id
	Expires int64          // Unix seconds: event time plus Meta's age limit (7 days; 62 for physical_store)
	Data    jsontext.Value // the finished wire object: hashed, ready to post
}

// JobName implements the framework's job naming. The name is stable across releases.
func (SendEvents) JobName() string { return "metacapi.send" }

// JobOptions returns the options the job was queued with.
func (j SendEvents) JobOptions() queue.Options { return j.Options }

// expiryMargin is how long before Expires an event is no longer posted: the request's own
// duration and the difference between Meta's clock and this one.
const expiryMargin = 60 * time.Second

// maxRelease caps the delay of a released job.
const maxRelease = time.Hour

// Handle posts the job's events that Meta still accepts.
func (j SendEvents) Handle(ctx context.Context) error {
	c := From(ctx)
	cfg := c.Config()
	if !cfg.Enabled {
		return queue.Fail(ErrDisabled)
	}
	fresh, expired := j.split(date.Now(ctx))
	if len(expired) > 0 {
		ids := idsOf(expired)
		slog.WarnContext(ctx, "metacapi: dropped events past Meta's age limit", "event_ids", ids)
		dispatch(ctx, Failed{EventIDs: ids, Error: ErrExpired.Error(), Expired: true})
	}
	if len(fresh) == 0 {
		return nil
	}

	data := make([]jsontext.Value, len(fresh))
	for i, e := range fresh {
		data[i] = e.Data
	}
	ids := idsOf(fresh)
	got, err := c.post(ctx, cfg, data)
	if err == nil {
		dispatch(ctx, Sent{EventIDs: ids, Received: got.received, Messages: got.messages, TraceID: got.traceID, Queued: true})
		return nil
	}
	traceID, retryAfter := got.traceID, time.Duration(0)
	if graph, ok := errors.AsType[*GraphError](err); ok {
		traceID, retryAfter = graph.TraceID, graph.RetryAfter
	}
	err = &sendError{IDs: ids, TraceID: traceID, Err: err}

	switch class := classOf(err); {
	case class == classPermanent:
		return queue.Fail(err)
	case class == classThrottle || retryAfter > 0:
		// A release on a connection that does not delay jobs (sync) would drop the job, and a
		// release on the last attempt would replace Meta's error in the failure record.
		attempt := queue.AttemptOf(ctx)
		if attempt.Number() < j.Options.Tries && queue.From(ctx).Delays(attempt.Connection()) {
			return queue.Release(j.delay(class, retryAfter, attempt.Number()))
		}
	}
	return err
}

// delay is how long a throttled or retryable attempt waits before the next one.
func (j SendEvents) delay(c class, retryAfter time.Duration, attempt int) time.Duration {
	var backoff time.Duration
	if n := len(j.Options.Backoff); n > 0 {
		backoff = j.Options.Backoff[min(max(attempt-1, 0), n-1)]
	}
	d := max(retryAfter, backoff)
	if c == classThrottle {
		d = max(d, time.Minute)
	}
	return min(d, maxRelease)
}

// split returns the events Meta still accepts at now and those it does not.
func (j SendEvents) split(now time.Time) (fresh, expired []QueuedEvent) {
	for _, e := range j.Events {
		if time.Unix(e.Expires, 0).Sub(now) < expiryMargin {
			expired = append(expired, e)
		} else {
			fresh = append(fresh, e)
		}
	}
	return fresh, expired
}

// Failed dispatches the Failed event of a job that failed for good. It lists the events the last
// attempt posted, or, when the job failed before posting, the events Meta still accepts; never an
// event the job dropped as expired. A job that failed because sending is disabled also reports its
// expired events, as Handle would have.
func (j SendEvents) Failed(ctx context.Context, err error) error {
	f := Failed{Error: err.Error(), Retryable: classOf(err) != classPermanent}
	if posted, ok := errors.AsType[*sendError](err); ok {
		f.EventIDs, f.TraceID = posted.IDs, posted.TraceID
	} else {
		fresh, expired := j.split(date.Now(ctx))
		f.EventIDs = idsOf(fresh)
		if errors.Is(err, ErrDisabled) && len(expired) > 0 {
			// Handle failed before it reported the events past Meta's age limit.
			ids := idsOf(expired)
			slog.WarnContext(ctx, "metacapi: dropped events past Meta's age limit", "event_ids", ids)
			dispatch(ctx, Failed{EventIDs: ids, Error: ErrExpired.Error(), Expired: true})
		}
	}
	if graph, ok := errors.AsType[*GraphError](err); ok {
		f.Status, f.Code, f.Subcode = graph.Status, graph.Code, graph.Subcode
	}
	if len(f.EventIDs) > 0 { // every event had expired and was reported as such
		dispatch(ctx, f)
	}
	return nil
}

// sendError is a failed request of a job, with the IDs of the events it posted.
type sendError struct {
	IDs     []string
	TraceID string
	Err     error
}

func (e *sendError) Error() string { return e.Err.Error() }
func (e *sendError) Unwrap() error { return e.Err }

func idsOf(events []QueuedEvent) []string {
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	return ids
}

// dispatch dispatches a delivery event from the job. A listener's error is reported and does not
// change the delivery's outcome.
func dispatch(ctx context.Context, e any) {
	if err := event.Dispatch(ctx, e); err != nil {
		laravel.Report(ctx, err)
	}
}
