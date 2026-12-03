package metacapi

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/event"
	"go.laravel.com/httpclient"
	"go.laravel.com/queue"
)

// Send posts the events to Meta now, in requests of at most BatchSize events and 768 KiB. It
// returns the first request error; the requests before it stay sent. An invalid event is an
// *EventError and nothing is sent. While sending is disabled, Send checks the events and sends
// nothing.
//
// An event without an ID gets one for this call only: a caller that may repeat a call after an
// error sets Event.ID itself, so that Meta drops the events it already received.
//
// Inside a database transaction use Queue: the framework holds Sent listeners until the commit,
// so their errors cannot reach Send's caller.
func Send(ctx context.Context, events ...Event) error {
	c := From(ctx)
	cfg := c.Config()
	ps, err := prepare(ctx, events)
	if err != nil || c.recorded(ps, false) || !cfg.Enabled {
		return err
	}
	var listeners error
	for _, chunk := range chunks(ps, cfg.BatchSize) {
		ids := make([]string, len(chunk))
		data := make([]jsontext.Value, len(chunk))
		for i, p := range chunk {
			ids[i], data[i] = p.event.ID, p.data
		}
		got, err := c.post(ctx, cfg, data)
		if err != nil {
			if listeners != nil {
				return errors.Join(err, &DispatchError{Err: listeners})
			}
			return err
		}
		sent := Sent{EventIDs: ids, Received: got.received, Messages: got.messages, TraceID: got.traceID}
		if err := event.Dispatch(ctx, sent); err != nil {
			listeners = errors.Join(listeners, err)
		}
	}
	if listeners != nil {
		return &DispatchError{Err: listeners}
	}
	return nil
}

// Queue checks the events and pushes them onto the queue, one SendEvents job for each run of at
// most BatchSize events and 768 KiB. The job holds the hashed wire objects; the access token and
// the test event code are read when it runs. An invalid event is an *EventError and nothing is
// queued. While sending is disabled, Queue checks the events and queues nothing.
//
// An event without an ID gets one for this call only: a caller that may repeat a call after an
// error sets Event.ID itself, so that Meta drops the events it already received.
//
// Inside a database transaction the framework pushes the jobs after the commit.
func Queue(ctx context.Context, events ...Event) error {
	c := From(ctx)
	cfg := c.Config()
	ps, err := prepare(ctx, events)
	if err != nil || c.recorded(ps, true) || !cfg.Enabled || len(ps) == 0 {
		return err
	}
	if cfg.Connection != "" {
		if err := queue.From(ctx).CheckConnection(cfg.Connection); err != nil {
			return fmt.Errorf("metacapi: the queue connection (META_CAPI_QUEUE_CONNECTION) %q can't be used: %w", cfg.Connection, err)
		}
	}
	options := queue.Options{Tries: cfg.Tries, Backoff: cfg.Backoff}
	var jobs []any
	for _, chunk := range chunks(ps, cfg.BatchSize) {
		job := SendEvents{Events: make([]QueuedEvent, len(chunk)), Options: options}
		for i, p := range chunk {
			job.Events[i] = QueuedEvent{ID: p.event.ID, Expires: p.expires, Data: p.data}
		}
		jobs = append(jobs, job)
	}
	_, err = queue.OnConnection(cfg.Connection).OnQueue(cfg.Queue).Bulk(ctx, jobs...)
	return err
}

// recorded hands the events to the installed recorder, if any, and reports whether it did.
func (c *Client) recorded(ps []prepared, queued bool) bool {
	rec := c.recorder()
	if rec == nil {
		return false
	}
	events := make([]Event, len(ps))
	for i, p := range ps {
		events[i] = p.event
	}
	rec.Record(events, queued)
	return true
}

// chunks splits ps into runs of at most size events and maxMessageSize bytes.
func chunks(ps []prepared, size int) [][]prepared {
	var out [][]prepared
	start, total := 0, 0
	for i, p := range ps {
		if i > start && (i-start == size || total+p.size > maxMessageSize) {
			out = append(out, ps[start:i])
			start, total = i, 0
		}
		total += p.size
	}
	if start < len(ps) {
		out = append(out, ps[start:])
	}
	return out
}

// answer is what Meta returned for an accepted request.
type answer struct {
	received int
	messages []string
	traceID  string
}

// post sends one request with the events' wire objects. Its error is a *GraphError, an error that
// wraps ErrNotReceived, the framework's *httpclient.ConnectionError, or another request error.
func (c *Client) post(ctx context.Context, cfg Config, events []jsontext.Value) (answer, error) {
	data, err := json.Marshal(events)
	if err != nil {
		return answer{}, err
	}
	form := url.Values{"data": {string(data)}, "access_token": {cfg.AccessToken}}
	if cfg.TestEventCode != "" {
		form.Set("test_event_code", cfg.TestEventCode)
	}
	res, err := httpclient.BaseURL(c.endpoint).
		URLParameters("version", cfg.APIVersion, "pixel", cfg.PixelID).
		Form(form).
		Header("Content-Type", "application/x-www-form-urlencoded").
		AcceptJSON().
		Timeout(cfg.Timeout).
		CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }).
		Retry(1).
		Post(ctx, "/{version}/{pixel}/events")
	if status, ok := errors.AsType[*httpclient.StatusError](err); ok {
		res, err = status.Response, nil
	}
	if err != nil {
		if strings.Contains(err.Error(), "failed to parse Location header") {
			// Go reads a redirect's Location before the rule above runs, and its error quotes the
			// Location, which can echo the form and its access token. The same request fails again.
			return answer{}, errors.New("metacapi: Meta answered a redirect whose Location can't be read")
		}
		return answer{}, err
	}
	if !res.Successful() {
		return answer{}, graphError(ctx, res)
	}

	// The count and the optional fields are decoded apart, so a mistyped optional field does not
	// erase the count.
	var counted struct {
		Received jsontext.Value `json:"events_received"`
	}
	var optional struct {
		Messages []string `json:"messages"`
		TraceID  string   `json:"fbtrace_id"`
	}
	got := answer{}
	if json.Unmarshal(res.Body, &counted) == nil && json.Unmarshal(counted.Received, &got.received) != nil {
		got.received = 0
	}
	if json.Unmarshal(res.Body, &optional) == nil {
		got.messages, got.traceID = optional.Messages, optional.TraceID
	}
	if got.received != len(events) {
		return got, &notReceivedError{got: got.received, want: len(events)}
	}
	return got, nil
}

// GraphError is an answer from Meta that is not a success.
type GraphError struct {
	Status      int           // HTTP status
	Code        int           // error.code
	Subcode     int           // error.error_subcode
	Type        string        // error.type
	Message     string        // error.message
	UserTitle   string        // error.error_user_title
	UserMessage string        // error.error_user_msg
	TraceID     string        // error.fbtrace_id
	IsTransient bool          // error.is_transient
	RetryAfter  time.Duration // from the Retry-After header of a throttle or retry answer, else 0
}

// Error gives the status, code and subcode only: the text fields hold Meta's words, which may
// repeat what the request carried.
func (e *GraphError) Error() string {
	return fmt.Sprintf("metacapi: Meta answered %d (code %d, subcode %d)", e.Status, e.Code, e.Subcode)
}

// Throttled reports whether Meta asked to slow down.
func (e *GraphError) Throttled() bool { return e.class() == classThrottle }

// Retryable reports whether the same request may succeed later: it was throttled or failed for a
// passing reason.
func (e *GraphError) Retryable() bool { return e.class() != classPermanent }

// class says what to do after an error.
type class int

const (
	classPermanent class = iota
	classRetry
	classThrottle
)

// class sorts the answer by the first matching rule: throttle, permanent, retry, else permanent.
func (e *GraphError) class() class {
	switch code := e.Code; {
	case e.Status == http.StatusTooManyRequests, code == 4, code == 17, code == 32, code == 341, code == 613, code >= 80000 && code <= 80014:
		return classThrottle
	case code == 190, code == 102, code == 10, code >= 200 && code <= 299, code == 100, code == 368:
		return classPermanent
	case e.IsTransient, code == 1, code == 2, e.Status >= 500 && e.Status <= 599, e.Status == http.StatusRequestTimeout:
		return classRetry
	}
	return classPermanent
}

// classOf sorts any error of a request: connection errors and unconfirmed events are retried,
// and any error the request would repeat is permanent.
func classOf(err error) class {
	if graph, ok := errors.AsType[*GraphError](err); ok {
		return graph.class()
	}
	if _, ok := errors.AsType[*httpclient.ConnectionError](err); ok || errors.Is(err, ErrNotReceived) {
		return classRetry
	}
	return classPermanent
}

// graphError decodes a failed answer.
func graphError(ctx context.Context, res *httpclient.Response) *GraphError {
	e := &GraphError{Status: res.Status}
	// The fields that classify the answer are decoded apart from the text fields, so a mistyped
	// text field does not erase the code.
	var classed struct {
		Error *struct {
			Code        int  `json:"code"`
			Subcode     int  `json:"error_subcode"`
			IsTransient bool `json:"is_transient"`
		} `json:"error"`
	}
	var text struct {
		Error *struct {
			Message     string `json:"message"`
			Type        string `json:"type"`
			UserTitle   string `json:"error_user_title"`
			UserMessage string `json:"error_user_msg"`
			TraceID     string `json:"fbtrace_id"`
		} `json:"error"`
	}
	if json.Unmarshal(res.Body, &classed) == nil && classed.Error != nil {
		e.Code, e.Subcode, e.IsTransient = classed.Error.Code, classed.Error.Subcode, classed.Error.IsTransient
	}
	if json.Unmarshal(res.Body, &text) == nil && text.Error != nil {
		b := text.Error
		e.Message, e.Type, e.UserTitle, e.UserMessage, e.TraceID = b.Message, b.Type, b.UserTitle, b.UserMessage, b.TraceID
	}
	if e.class() != classPermanent {
		e.RetryAfter = retryAfter(ctx, res.Header.Get("Retry-After"))
	}
	return e
}

// retryAfter reads a Retry-After value: whole seconds or an HTTP date. Anything else, or a date
// in the past, is 0.
func retryAfter(ctx context.Context, value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		return time.Duration(min(seconds, math.MaxInt64/uint64(time.Second))) * time.Second
	}
	at, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	return max(at.Sub(date.Now(ctx)), 0)
}

// ErrNotReceived is wrapped for a 2xx answer whose events_received is absent, malformed or not the
// number sent. The wrapping error prints the two numbers and nothing from the answer.
var ErrNotReceived = errors.New("metacapi: Meta did not confirm every event")

type notReceivedError struct{ got, want int }

func (e *notReceivedError) Error() string {
	return fmt.Sprintf("%v (%d of %d)", ErrNotReceived, e.got, e.want)
}

func (e *notReceivedError) Unwrap() error { return ErrNotReceived }

// DispatchError reports that Meta accepted the events and a Sent listener then failed.
type DispatchError struct{ Err error }

func (e *DispatchError) Error() string {
	return "metacapi: Meta accepted the events, but a Sent listener failed: " + e.Err.Error()
}

func (e *DispatchError) Unwrap() error { return e.Err }

// Sent is dispatched after each request Meta accepted, from Send and from the queued job.
// A listener may run more than once for the same events, so it must be idempotent.
type Sent struct {
	EventIDs []string
	Received int      // events_received
	Messages []string // messages
	TraceID  string   // fbtrace_id
	Queued   bool
}

// Failed is dispatched when a queued job fails for good, and for the events the job drops because
// they are past Meta's age limit. A listener may run more than once for the same events, so it
// must be idempotent.
type Failed struct {
	EventIDs  []string
	Error     string
	Status    int // zero unless the cause is a *GraphError
	Code      int
	Subcode   int
	TraceID   string
	Retryable bool // the tries ran out on a retryable error
	Expired   bool // dropped by the job because past Meta's age limit; nothing was sent for these
}
