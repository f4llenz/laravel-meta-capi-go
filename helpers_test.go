package metacapi_test

import (
	"context"
	"encoding/json/v2"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/httpclient"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// Sentinels: none can occur in hex output or in an English error message.
const (
	testPixel = "1234567890"
	testToken = "EAAtest-SECRET-91zq"
	testCode  = "TESTCODE-7Qx"
	testEmail = "zelda.quux@example.org"
	testPhone = "+44 7700 900123"
	testFirst = "Zelda"
	testLast  = "Fitzgerald-Quux"
)

// credentials is the environment of an application that sends.
var credentials = map[string]string{"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken}

// newApp boots an application with pkg installed and an HTTP fake that fails every request no
// test answers.
func newApp(t testing.TB, pkg *metacapi.Package, with ...laraveltest.Option) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()

	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{pkg}}, with...)
	return client, httpclienttest.New(client).PreventStrayRequests()
}

// validEvent is a website event that passes validation; tests change one field of it.
func validEvent() metacapi.Event {
	return metacapi.Event{
		Name:      metacapi.Lead,
		SourceURL: "https://shop.example/signup",
		User: metacapi.User{
			Email:     testEmail,
			FirstName: testFirst,
			LastName:  testLast,
			Phone:     testPhone,
			ClientIP:  "203.0.113.7",
			UserAgent: "Mozilla/5.0 (test)",
		},
	}
}

// graphURL matches every request to the Graph API.
const graphURL = "graph.facebook.com/*"

// ok answers a request as Meta does when it accepts n events.
func ok(n int) httpclienttest.Response {
	return httpclienttest.JSON(map[string]any{"events_received": n, "messages": []string{}, "fbtrace_id": "trace-ok"})
}

// received answers every request as accepted, with the number of events it carried.
var received = httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
	return ok(len(wireEvents(req)))
})

// graphError answers with Meta's error object for code.
func graphError(status, code int) httpclienttest.Response {
	return httpclienttest.JSON(map[string]any{"error": map[string]any{
		"message": "Invalid parameter", "type": "OAuthException", "code": code, "fbtrace_id": "trace-err",
	}}).WithStatus(status)
}

// wireEvents returns the events of a request's data field.
func wireEvents(req *httpclienttest.Request) []map[string]any {
	data, _ := req.Data()["data"].(string)
	var events []map[string]any
	_ = json.Unmarshal([]byte(data), &events)
	return events
}

// sentIDs returns the event IDs of each request f recorded, one list per request.
func sentIDs(f *httpclienttest.Fake) [][]string {
	var out [][]string
	for _, req := range f.Sent() {
		var ids []string
		for _, e := range wireEvents(req) {
			id, _ := e["event_id"].(string)
			ids = append(ids, id)
		}
		out = append(out, ids)
	}
	return out
}

// listen adds listeners to the application.
func listen(listeners ...laravel.Listener) laraveltest.Option {
	return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Listeners = append(options.Listeners, listeners...)
	})
}

// httpDefaults sets the application's own HTTP client options.
func httpDefaults(change func(c *httpclient.Client) *httpclient.Client) laraveltest.Option {
	return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) { options.HTTP = change })
}

// queueTables creates the database queue's tables.
var queueTables = db.Migration{Name: "2026_12_03_000000_create_queue_tables", Run: func(ctx context.Context) error { return queue.CreateTables(ctx) }}

// workerApp boots an application with credentials on a fresh SQLite database whose default
// queue connection is the database (one that delays jobs), with the HTTP fake.
func workerApp(t testing.TB, pkg *metacapi.Package, with ...laraveltest.Option) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()
	return databaseApp(t, pkg, append([]laraveltest.Option{laraveltest.Queue("database")}, with...)...)
}

// databaseApp is workerApp without the choice of queue connection: the default stays sync.
func databaseApp(t testing.TB, pkg *metacapi.Package, with ...laraveltest.Option) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()
	cfg := laraveltest.Config()
	cfg.Database.URL = "sqlite::memory:"
	client := laraveltest.New(t, laravel.Options{
		Config:     cfg,
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: []db.Migration{queueTables},
		Packages:   []laravel.Package{pkg},
	}, append([]laraveltest.Option{laraveltest.RefreshDatabase, laraveltest.Env(credentials)}, with...)...)
	return client, httpclienttest.New(client).PreventStrayRequests()
}
