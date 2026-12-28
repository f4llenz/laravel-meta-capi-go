package metacapi_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// sendApp is an application with credentials whose Graph API answers with answer.
func sendApp(t *testing.T, answer httpclienttest.Answer, with ...laraveltest.Option) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()
	return sendAppWith(t, metacapi.New(), answer, with...)
}

func sendAppWith(t *testing.T, pkg *metacapi.Package, answer httpclienttest.Answer, with ...laraveltest.Option) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()
	client, fake := newApp(t, pkg, append([]laraveltest.Option{laraveltest.Env(credentials)}, with...)...)
	return client, fake.Respond(graphURL, answer)
}

// events returns n valid events.
func events(n int) []metacapi.Event {
	out := make([]metacapi.Event, n)
	for i := range out {
		out[i] = validEvent()
	}
	return out
}

func TestSendRequest(t *testing.T) {
	t.Parallel()
	client, fake := sendApp(t, received)
	e := validEvent()
	e.ID = "evt-1"
	if err := metacapi.Send(client.Context(), e); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(1)
	req := fake.Sent()[0]
	if req.Method != http.MethodPost || req.URL != "https://graph.facebook.com/v27.0/1234567890/events" {
		t.Errorf("request %s %s, want POST https://graph.facebook.com/v27.0/1234567890/events", req.Method, req.URL)
	}
	if !req.HasHeader("Content-Type", "application/x-www-form-urlencoded") || !req.HasHeader("Accept", "application/json") {
		t.Errorf("headers %v, want a urlencoded form that accepts JSON", req.Header)
	}
	data := req.Data()
	if data["access_token"] != testToken {
		t.Errorf("access_token = %v, want the token", data["access_token"])
	}
	if _, ok := data["test_event_code"]; ok {
		t.Error("test_event_code sent without a setting")
	}
	if strings.Contains(req.URL, testToken) {
		t.Error("the token is in the URL")
	}
	sent := wireEvents(req)
	if len(sent) != 1 || sent[0]["event_id"] != "evt-1" || sent[0]["event_name"] != metacapi.Lead {
		t.Errorf("data = %v, want the one event", data["data"])
	}
	if strings.Contains(data["data"].(string), testEmail) {
		t.Error("the request carries the raw email")
	}
}

func TestSendSettingsReachTheRequest(t *testing.T) {
	t.Parallel()
	client, fake := sendApp(t, received, laraveltest.Env(map[string]string{
		"META_CAPI_TEST_EVENT_CODE": testCode,
		"META_GRAPH_VERSION":        "v26.0",
	}))
	if err := metacapi.Send(client.Context(), validEvent()); err != nil {
		t.Fatal(err)
	}
	req := fake.Sent()[0]
	if req.Data()["test_event_code"] != testCode {
		t.Errorf("test_event_code = %v, want %s", req.Data()["test_event_code"], testCode)
	}
	if !strings.Contains(req.URL, "/v26.0/1234567890/events") {
		t.Errorf("URL %s, want version v26.0", req.URL)
	}
}

func TestSendKeepsItsContentType(t *testing.T) {
	t.Parallel()
	client, fake := sendApp(t, received, httpDefaults(func(c *httpclient.Client) *httpclient.Client {
		return c.Header("Content-Type", "application/json")
	}))
	if err := metacapi.Send(client.Context(), validEvent()); err != nil {
		t.Fatal(err)
	}
	if req := fake.Sent()[0]; !req.HasHeader("Content-Type", "application/x-www-form-urlencoded") {
		t.Errorf("Content-Type %q, want application/x-www-form-urlencoded", req.Header.Values("Content-Type"))
	}
}

func TestSendChunks(t *testing.T) {
	t.Parallel()
	blob := func(n int) []metacapi.Event {
		out := events(n)
		for i := range out {
			out[i].Custom.Properties = map[string]any{"blob": strings.Repeat("x", 2048)}
		}
		return out
	}
	tests := []struct {
		name   string
		events []metacapi.Event
		sizes  []int
	}{
		{"none", nil, nil},
		{"one", events(1), []int{1}},
		{"500", events(500), []int{500}},
		{"501", events(501), []int{500, 1}},
		{"1201", events(1201), []int{500, 500, 201}},
		{"500 of 2 KB", blob(500), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, fake := sendApp(t, received)
			if err := metacapi.Send(client.Context(), tc.events...); err != nil {
				t.Fatal(err)
			}
			var sizes []int
			for _, ids := range sentIDs(fake) {
				sizes = append(sizes, len(ids))
			}
			if tc.sizes == nil && len(tc.events) > 0 {
				// Split by bytes: two requests, none over 786,432 bytes of events.
				if len(sizes) != 2 || sizes[0]+sizes[1] != 500 {
					t.Fatalf("requests of %v events, want two that hold 500", sizes)
				}
				for _, req := range fake.Sent() {
					if n := len(req.Data()["data"].(string)); n > 786_432 {
						t.Errorf("a request carries %d bytes of events", n)
					}
				}
				return
			}
			if !slices.Equal(sizes, tc.sizes) {
				t.Errorf("requests of %v events, want %v", sizes, tc.sizes)
			}
		})
	}
}

// sendErr sends one valid event to an application whose Graph API answers with answer.
func sendErr(t *testing.T, answer httpclienttest.Answer, with ...laraveltest.Option) error {
	t.Helper()
	client, _ := sendApp(t, answer, with...)
	return metacapi.Send(client.Context(), validEvent())
}

func TestClassification(t *testing.T) {
	t.Parallel()
	body := func(status int, fields map[string]any) httpclienttest.Response {
		return httpclienttest.JSON(map[string]any{"error": fields}).WithStatus(status)
	}
	code := func(status, code int) httpclienttest.Response { return graphError(status, code) }
	tests := []struct {
		name   string
		answer httpclienttest.Answer
		class  string
	}{
		{"429", httpclienttest.Status(429), "throttle"},
		{"code 4", code(400, 4), "throttle"},
		{"code 17", code(400, 17), "throttle"},
		{"code 32", code(400, 32), "throttle"},
		{"code 341", code(400, 341), "throttle"},
		{"code 613", code(400, 613), "throttle"},
		{"code 80000", code(400, 80000), "throttle"},
		{"code 80004", code(400, 80004), "throttle"},
		{"code 80014", code(500, 80014), "throttle"},
		{"code 80015 on a 500", code(500, 80015), "retry"},

		{"code 190", code(400, 190), "permanent"},
		{"code 102 on a 500", code(500, 102), "permanent"},
		{"code 10 on a 500", code(500, 10), "permanent"},
		{"code 200 on a 500", code(500, 200), "permanent"},
		{"code 250 on a 500", code(500, 250), "permanent"},
		{"code 299 on a 500", code(500, 299), "permanent"},
		{"code 199 on a 500", code(500, 199), "retry"},
		{"code 300 on a 500", code(500, 300), "retry"},
		{"code 100", code(400, 100), "permanent"},

		{"code 1", code(400, 1), "retry"},
		{"code 2", code(400, 2), "retry"},
		{"code 368", code(400, 368), "retry"},
		{"code 368 on a 500", code(500, 368), "retry"},
		{"is_transient", body(400, map[string]any{"code": 3, "is_transient": true}), "retry"},
		{"500", httpclienttest.Status(500), "retry"},
		{"502", httpclienttest.Status(502), "retry"},
		{"503", httpclienttest.Status(503), "retry"},
		{"504", httpclienttest.Status(504), "retry"},
		{"408", httpclienttest.Status(408), "retry"},

		{"400 without a code", httpclienttest.Status(400), "permanent"},
		{"404", httpclienttest.Status(404), "permanent"},
		{"401 code 3", code(401, 3), "permanent"},
		{"307", httpclienttest.Status(307), "permanent"},

		{"429 with code 190", code(429, 190), "throttle"},
		{"429 with code 100", code(429, 100), "throttle"},
		{"500 with code 190", code(500, 190), "permanent"},
		{"500 with code 100", code(500, 100), "permanent"},
		{"400 is_transient", body(400, map[string]any{"is_transient": true}), "retry"},
		{"503 with Retry-After", httpclienttest.Status(503).WithHeader("Retry-After", "30"), "retry"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := sendErr(t, tc.answer)
			graph, ok := errors.AsType[*metacapi.GraphError](err)
			if !ok {
				t.Fatalf("Send: %v, want a *GraphError", err)
			}
			if got := metacapi.Class(err); got != tc.class {
				t.Errorf("class %s, want %s", got, tc.class)
			}
			if graph.Throttled() != (tc.class == "throttle") || graph.Retryable() != (tc.class != "permanent") {
				t.Errorf("Throttled %v, Retryable %v for class %s", graph.Throttled(), graph.Retryable(), tc.class)
			}
		})
	}
}

func TestOtherErrorClasses(t *testing.T) {
	t.Parallel()
	err := sendErr(t, httpclienttest.FailedConnection())
	if _, ok := errors.AsType[*httpclient.ConnectionError](err); !ok || metacapi.Class(err) != "retry" {
		t.Errorf("connection failure: %v, class %s; want a *httpclient.ConnectionError, retry", err, metacapi.Class(err))
	}
	if err := sendErr(t, ok(0)); metacapi.Class(err) != "retry" {
		t.Errorf("unconfirmed events: class %s, want retry", metacapi.Class(err))
	}
	if got := metacapi.Class(errors.New("some other failure")); got != "permanent" {
		t.Errorf("another error: class %s, want permanent", got)
	}
	if got := metacapi.Class(httpclient.ErrNotFaked); got != "permanent" {
		t.Errorf("a request the client refuses: class %s, want permanent", got)
	}
}

func TestGraphErrorDecoding(t *testing.T) {
	t.Parallel()
	full := httpclienttest.JSON(map[string]any{"error": map[string]any{
		"message": "Invalid parameter", "type": "OAuthException", "code": 100, "error_subcode": 2804019,
		"error_user_title": "Bad time", "error_user_msg": "The event time is too old", "fbtrace_id": "AbC123",
		"is_transient": false,
	}}).WithStatus(400)
	tests := []struct {
		name   string
		answer httpclienttest.Answer
		want   metacapi.GraphError
	}{
		{"full body", full, metacapi.GraphError{
			Status: 400, Code: 100, Subcode: 2804019, Type: "OAuthException", Message: "Invalid parameter",
			UserTitle: "Bad time", UserMessage: "The event time is too old", TraceID: "AbC123",
		}},
		{"HTML body", httpclienttest.Text("<html><body>Bad Gateway</body></html>").WithStatus(502), metacapi.GraphError{Status: 502}},
		{"empty body", httpclienttest.Status(500), metacapi.GraphError{Status: 500}},
		{"error of the wrong shape", httpclienttest.JSON(map[string]any{"error": "nope"}).WithStatus(400), metacapi.GraphError{Status: 400}},
		{"code beside a mistyped type", httpclienttest.Text(`{"error":{"code":190,"type":43,"message":"Invalid token"}}`).WithStatus(500),
			metacapi.GraphError{Status: 500, Code: 190, Message: "Invalid token"}},
		{"code beside a mistyped trace ID", httpclienttest.Text(`{"error":{"code":4,"error_subcode":7,"is_transient":true,"fbtrace_id":999}}`).WithStatus(400),
			metacapi.GraphError{Status: 400, Code: 4, Subcode: 7, IsTransient: true}},
		{"code beside a mistyped subcode", httpclienttest.Text(`{"error":{"code":190,"error_subcode":"bad","fbtrace_id":"good"}}`).WithStatus(500),
			metacapi.GraphError{Status: 500, Code: 190, TraceID: "good"}},
		{"code beside a mistyped transient flag", httpclienttest.Text(`{"error":{"code":4,"is_transient":"bad","error_subcode":7}}`).WithStatus(400),
			metacapi.GraphError{Status: 400, Code: 4, Subcode: 7}},
		{"trace ID beside a mistyped type", httpclienttest.Text(`{"error":{"code":190,"type":42,"fbtrace_id":"good"}}`).WithStatus(500),
			metacapi.GraphError{Status: 500, Code: 190, TraceID: "good"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graph, ok := errors.AsType[*metacapi.GraphError](sendErr(t, tc.answer))
			if !ok || *graph != tc.want {
				t.Fatalf("GraphError = %+v, want %+v", graph, tc.want)
			}
		})
	}
	err := sendErr(t, full)
	if got, want := err.Error(), "metacapi: Meta answered 400 (code 100, subcode 2804019)"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	httpDate := func(d time.Duration) string { return now.Add(d).Format(http.TimeFormat) }
	tests := []struct {
		name   string
		answer httpclienttest.Response
		header string
		want   time.Duration
	}{
		{"429 seconds", httpclienttest.Status(429), "120", 120 * time.Second},
		{"503 seconds", httpclienttest.Status(503), "120", 120 * time.Second},
		{"500 seconds", httpclienttest.Status(500), "120", 120 * time.Second},
		{"400 code 4", graphError(400, 4), "300", 300 * time.Second},
		{"400 code 368", graphError(400, 368), "300", 300 * time.Second},
		{"429 HTTP date", httpclienttest.Status(429), httpDate(90 * time.Second), 90 * time.Second},
		{"400 code 4 HTTP date", graphError(400, 4), httpDate(time.Hour), time.Hour},
		{"zero", httpclienttest.Status(429), "0", 0},
		{"negative", httpclienttest.Status(429), "-5", 0},
		{"fraction", httpclienttest.Status(429), "1.5", 0},
		{"words", httpclienttest.Status(503), "soon", 0},
		{"date in the past", httpclienttest.Status(503), httpDate(-time.Minute), 0},
		{"absent", httpclienttest.Status(503), "", 0},
		{"too large for a duration", httpclienttest.Status(429), "18446744073709551615", time.Duration(math.MaxInt64/int64(time.Second)) * time.Second},
		{"too large for a number", httpclienttest.Status(429), "99999999999999999999", 0},
		{"permanent answer", graphError(400, 100), "120", 0},
		{"permanent 404", httpclienttest.Status(404), "120", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			answer := tc.answer
			if tc.header != "" {
				answer = answer.WithHeader("Retry-After", tc.header)
			}
			client, _ := sendApp(t, answer)
			client.TravelTo(now)
			graph, ok := errors.AsType[*metacapi.GraphError](metacapi.Send(client.Context(), validEvent()))
			if !ok || graph.RetryAfter != tc.want {
				t.Fatalf("GraphError = %+v, want RetryAfter %s", graph, tc.want)
			}
		})
	}
}

func TestNotReceived(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		answer httpclienttest.Answer
		want   string
	}{
		{"absent", httpclienttest.JSON(map[string]any{"fbtrace_id": "t"}), "(0 of 2)"},
		{"malformed", httpclienttest.JSON(map[string]any{"events_received": "2"}), "(0 of 2)"},
		{"malformed beside valid members", httpclienttest.Text(`{"events_received":"2","messages":[],"fbtrace_id":"t"}`), "(0 of 2)"},
		{"fractional", httpclienttest.Text(`{"events_received":2.5}`), "(0 of 2)"},
		{"not JSON", httpclienttest.Text("OK"), "(0 of 2)"},
		{"zero", ok(0), "(0 of 2)"},
		{"lower", ok(1), "(1 of 2)"},
		{"higher", ok(3), "(3 of 2)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, _ := sendApp(t, tc.answer)
			err := metacapi.Send(client.Context(), events(2)...)
			if !errors.Is(err, metacapi.ErrNotReceived) || err.Error() != "metacapi: Meta did not confirm every event "+tc.want {
				t.Fatalf("Send: %v, want ErrNotReceived %s", err, tc.want)
			}
		})
	}
	for _, answer := range []string{
		`{"events_received":2,"messages":[],"fbtrace_id":"t"}`,
		`{"events_received":2,"messages":{"warning":"example"},"fbtrace_id":"t"}`,
		`{"events_received":2,"messages":[{"a":1}],"fbtrace_id":"t"}`,
		`{"events_received":2,"fbtrace_id":12345}`,
	} {
		client, _ := sendApp(t, httpclienttest.Text(answer))
		if err := metacapi.Send(client.Context(), events(2)...); err != nil {
			t.Errorf("Send with the count confirmed in %s: %v", answer, err)
		}
	}
}

func TestErrorTextLeaksNothing(t *testing.T) {
	t.Parallel()
	errorBody := func(field, value string) httpclienttest.Response {
		fields := map[string]any{"message": "Invalid parameter", "type": "OAuthException", "code": 100}
		fields[field] = value
		return httpclienttest.JSON(map[string]any{"error": fields}).WithStatus(400)
	}
	var tests []struct {
		name   string
		answer httpclienttest.Answer
	}
	for _, sentinel := range []string{testToken, testEmail} {
		for _, field := range []string{"type", "fbtrace_id", "message", "error_user_msg", "error_user_title"} {
			tests = append(tests, struct {
				name   string
				answer httpclienttest.Answer
			}{field + " " + sentinel, errorBody(field, sentinel)})
		}
		tests = append(tests, struct {
			name   string
			answer httpclienttest.Answer
		}{"2xx trace " + sentinel, httpclienttest.JSON(map[string]any{"events_received": 5, "fbtrace_id": sentinel})})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := sendErr(t, tc.answer)
			if err == nil {
				t.Fatal("Send: no error")
			}
			if text := err.Error(); strings.Contains(text, testToken) || strings.Contains(text, testEmail) {
				t.Errorf("Error() = %q holds a sentinel", text)
			}
		})
	}
	// The fixture is live: the field does hold the sentinel.
	graph, _ := errors.AsType[*metacapi.GraphError](sendErr(t, errorBody("message", testToken)))
	if graph == nil || graph.Message != testToken {
		t.Errorf("GraphError = %+v, want the token in Message", graph)
	}
}

// loopbackApp is an application without the HTTP fake, whose client posts to endpoint.
func loopbackApp(t *testing.T, endpoint string, with ...laraveltest.Option) context.Context {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{metacapi.New()}},
		append([]laraveltest.Option{laraveltest.Env(credentials)}, with...)...)
	metacapi.SetEndpoint(metacapi.From(client.Context()), endpoint)
	return client.Context()
}

func TestRedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	var second atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		second.Add(1)
		w.Write([]byte(`{"events_received":1}`))
	}))
	t.Cleanup(other.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/collect", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(first.Close)

	err := metacapi.Send(loopbackApp(t, first.URL), validEvent())
	graph, ok := errors.AsType[*metacapi.GraphError](err)
	if !ok || graph.Status != http.StatusTemporaryRedirect || metacapi.Class(err) != "permanent" {
		t.Fatalf("Send: %v, want a permanent *GraphError with status 307", err)
	}
	if n := second.Load(); n != 0 {
		t.Errorf("the redirect target received %d requests, want 0", n)
	}
}

func TestMalformedRedirect(t *testing.T) {
	t.Parallel()
	for name, echo := range map[string]bool{"echoing the token": true, "plain": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				location := "/retry%zz"
				if echo {
					_ = r.ParseForm()
					location += "?access_token=" + r.PostForm.Get("access_token")
				}
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusTemporaryRedirect)
			}))
			t.Cleanup(server.Close)

			err := metacapi.Send(loopbackApp(t, server.URL), validEvent())
			if err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "retry%zz") {
				t.Errorf("Send: %v, want an error without the Location", err)
			}
			if got := metacapi.Class(err); got != "permanent" {
				t.Errorf("class %s, want permanent", got)
			}
			if n := requests.Load(); n != 1 {
				t.Errorf("%d requests, want 1", n)
			}
		})
	}
}

func TestApplicationHookErrorPassesUnchanged(t *testing.T) {
	t.Parallel()
	want := errors.New("the hook failed to parse Location header of its own")
	ctx := loopbackApp(t, "http://127.0.0.1:1", httpDefaults(func(c *httpclient.Client) *httpclient.Client {
		return c.BeforeSending(func(*http.Request) error { return want })
	}))
	if err := metacapi.Send(ctx, validEvent()); !errors.Is(err, want) {
		t.Errorf("Send: %v, want the hook's error", err)
	}
}

func TestTimeoutReachesTheRequest(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm() // with the body read, the server sees the client go away
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		w.Write([]byte(`{"events_received":1}`))
	}))
	t.Cleanup(server.Close)
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{metacapi.New(func(cfg *metacapi.Config) { cfg.Timeout = time.Second })}},
		laraveltest.Env(credentials))
	metacapi.SetEndpoint(metacapi.From(client.Context()), server.URL)

	err := metacapi.Send(client.Context(), validEvent())
	if conn, ok := errors.AsType[*httpclient.ConnectionError](err); !ok || !conn.Timeout() {
		t.Fatalf("Send: %v, want a *httpclient.ConnectionError that timed out", err)
	}
}

func TestApplicationRetriesDoNotApply(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"Invalid parameter","code":100,"error_subcode":33}}`))
	}))
	t.Cleanup(server.Close)

	ctx := loopbackApp(t, server.URL, httpDefaults(func(c *httpclient.Client) *httpclient.Client {
		return c.Retry(3, time.Millisecond)
	}))
	graph, ok := errors.AsType[*metacapi.GraphError](metacapi.Send(ctx, validEvent()))
	if !ok || graph.Status != 400 || graph.Code != 100 || graph.Subcode != 33 {
		t.Fatalf("GraphError = %+v, want 400 code 100 subcode 33", graph)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

// failingListener counts the Sent events it receives and fails on each.
type failingListener struct {
	mu   sync.Mutex
	sent []metacapi.Sent
	err  error
}

func (l *failingListener) listener() laravel.Listener {
	return laravel.Listen(func(_ context.Context, e metacapi.Sent) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.sent = append(l.sent, e)
		return l.err
	})
}

func (l *failingListener) received() []metacapi.Sent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.sent)
}

// batchOfOne sends each event in its own request.
var batchOfOne = metacapi.New(func(cfg *metacapi.Config) { cfg.BatchSize = 1 })

func TestSentEvent(t *testing.T) {
	t.Parallel()
	l := &failingListener{}
	client, _ := sendAppWith(t, batchOfOne, received, listen(l.listener()))
	first, second := validEvent(), validEvent()
	first.ID, second.ID = "evt-1", "evt-2"
	if err := metacapi.Send(client.Context(), first, second); err != nil {
		t.Fatal(err)
	}
	got := l.received()
	if len(got) != 2 {
		t.Fatalf("%d Sent events, want 2", len(got))
	}
	for i, id := range []string{"evt-1", "evt-2"} {
		if e := got[i]; !slices.Equal(e.EventIDs, []string{id}) || e.Received != 1 || e.TraceID != "trace-ok" || e.Queued {
			t.Errorf("Sent %d = %+v, want %s, 1 received, trace-ok, not queued", i, e, id)
		}
	}

	// Each member of the answer is read on its own: a mistyped one leaves its siblings.
	for _, tc := range []struct {
		answer   string
		messages []string
		trace    string
	}{
		{`{"events_received":1,"messages":["a note"]}`, []string{"a note"}, ""},
		{`{"events_received":1,"messages":{},"fbtrace_id":"good"}`, nil, "good"},
		{`{"events_received":1,"messages":[{"a":1}],"fbtrace_id":"good"}`, nil, "good"},
		{`{"events_received":1,"messages":["a note"],"fbtrace_id":99}`, []string{"a note"}, ""},
	} {
		l := &failingListener{}
		client, _ := sendApp(t, httpclienttest.Text(tc.answer), listen(l.listener()))
		if err := metacapi.Send(client.Context(), validEvent()); err != nil {
			t.Fatalf("%s: %v", tc.answer, err)
		}
		if got := l.received(); len(got) != 1 || !slices.Equal(got[0].Messages, tc.messages) || got[0].TraceID != tc.trace {
			t.Errorf("%s: Sent events %+v, want messages %v and trace %q", tc.answer, got, tc.messages, tc.trace)
		}
	}
}

func TestFailingListener(t *testing.T) {
	t.Parallel()
	errListener := errors.New("listener failed")

	t.Run("every request is still made", func(t *testing.T) {
		t.Parallel()
		l := &failingListener{err: errListener}
		client, fake := sendAppWith(t, batchOfOne, received, listen(l.listener()))
		err := metacapi.Send(client.Context(), events(2)...)
		fake.AssertSentCount(2)
		dispatch, ok := errors.AsType[*metacapi.DispatchError](err)
		if !ok || !errors.Is(err, errListener) || !strings.Contains(dispatch.Error(), "Meta accepted the events") {
			t.Fatalf("Send: %v, want a *DispatchError that wraps the listener's error", err)
		}
	})

	t.Run("then a request fails", func(t *testing.T) {
		t.Parallel()
		l := &failingListener{err: errListener}
		client, fake := sendAppWith(t, batchOfOne, httpclienttest.NewSequence(ok(1), httpclienttest.Status(500)), listen(l.listener()))
		err := metacapi.Send(client.Context(), events(3)...)
		fake.AssertSentCount(2)
		_, isDispatch := errors.AsType[*metacapi.DispatchError](err)
		_, isGraph := errors.AsType[*metacapi.GraphError](err)
		if !isDispatch || !isGraph {
			t.Fatalf("Send: %v, want both a *GraphError and a *DispatchError", err)
		}
	})
}

// TestSendInsideTransaction pins the documented limit: Sent listeners wait for the commit, so a
// listener's error cannot reach Send's caller (the framework reports it after the commit).
func TestSendInsideTransaction(t *testing.T) {
	t.Parallel()
	l := &failingListener{err: errors.New("listener failed")}
	client, fake := databaseApp(t, metacapi.New(), listen(l.listener()))
	fake.Respond(graphURL, received)

	var inside error
	_ = db.Transaction(client.Context(), func(ctx context.Context) error {
		inside = metacapi.Send(ctx, validEvent())
		if n := len(l.received()); n != 0 {
			t.Errorf("the listener ran %d times before the commit", n)
		}
		return nil
	})
	if inside != nil {
		t.Errorf("Send inside the transaction: %v, want nil (listeners wait for the commit)", inside)
	}
	if n := len(l.received()); n != 1 {
		t.Errorf("the listener ran %d times after the commit, want 1", n)
	}
}

func TestRepeatedCall(t *testing.T) {
	t.Parallel()
	for _, own := range []bool{true, false} {
		t.Run(map[bool]string{true: "caller's IDs", false: "generated IDs"}[own], func(t *testing.T) {
			t.Parallel()
			client, fake := sendAppWith(t, batchOfOne, httpclienttest.NewSequence(ok(1), httpclienttest.Status(500), ok(1), ok(1)))
			batch := events(2)
			if own {
				batch[0].ID, batch[1].ID = "order-1", "order-2"
			}
			if err := metacapi.Send(client.Context(), batch...); err == nil {
				t.Fatal("first call: no error, want the 500")
			}
			if err := metacapi.Send(client.Context(), batch...); err != nil {
				t.Fatalf("second call: %v", err)
			}
			ids := sentIDs(fake)
			if len(ids) != 4 {
				t.Fatalf("%d requests, want 4", len(ids))
			}
			repeated := ids[0][0] == ids[2][0] && ids[1][0] == ids[3][0]
			if own && (!repeated || ids[0][0] != "order-1") {
				t.Errorf("IDs %v, want order-1 and order-2 again", ids)
			}
			if !own && (repeated || ids[0][0] == ids[2][0]) {
				t.Errorf("IDs %v, want new IDs on the second call", ids)
			}
		})
	}
}

func TestNothingSent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		env   map[string]string
		event metacapi.Event
		err   bool
	}{
		{"no credentials", nil, validEvent(), false},
		{"kill switch", map[string]string{"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken, "META_CAPI_ENABLED": "false"}, validEvent(), false},
		{"invalid event", credentials, metacapi.Event{Name: metacapi.Lead}, true},
		{"invalid event while disabled", nil, metacapi.Event{Name: metacapi.Lead}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, fake := newApp(t, metacapi.New(), laraveltest.Env(tc.env))
			err := metacapi.Send(client.Context(), tc.event)
			if _, refused := errors.AsType[*metacapi.EventError](err); refused != tc.err || !tc.err && err != nil {
				t.Errorf("Send: %v, want an *EventError: %v", err, tc.err)
			}
			fake.AssertNothingSent()
		})
	}
}
