package metacapitest_test

import (
	"net/url"
	"testing"

	"go.laravel.com/laraveltest"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
	"github.com/f4llenz/laravel-meta-capi-go/metacapitest"
)

// A test of a checkout route that queues a Purchase. laraveltest sends no User-Agent, and a
// website event needs one.
func ExampleNew() {
	_ = func(t *testing.T, client *laraveltest.Client) {
		meta := metacapitest.New(t, client)

		form := url.Values{"email": {"zelda@example.org"}}
		client.WithHeader("User-Agent", "Mozilla/5.0").Post("/checkout", form).AssertRedirect("/thanks")

		meta.AssertQueued(func(e metacapi.Event) bool {
			return e.Name == metacapi.Purchase && e.User.Email == "zelda@example.org"
		}).AssertCount(1)
		meta.AssertNotSent(func(e metacapi.Event) bool { return e.Name == metacapi.Lead })
		for _, r := range meta.Events() {
			t.Log(r.Event.Name, r.Event.ID, r.Queued)
		}
	}
	_ = (*metacapitest.Fake).AssertSent
	_ = (*metacapitest.Fake).AssertNothingSent
}
