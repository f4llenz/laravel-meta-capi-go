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
