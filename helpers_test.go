package metacapi_test

import (
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// Sentinels: none can occur in hex output or in an English error message.
const (
	testPixel = "1234567890"
	testToken = "EAAtest-SECRET-91zq"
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
