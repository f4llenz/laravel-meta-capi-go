package metacapi_test

import (
	"strings"
	"testing"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

func TestTestCommand(t *testing.T) {
	t.Parallel()
	withCode := map[string]string{"META_PIXEL_ID": testPixel, "META_CAPI_ACCESS_TOKEN": testToken, "META_CAPI_TEST_EVENT_CODE": testCode, "APP_URL": "https://shop.example"}

	t.Run("listed", func(t *testing.T) {
		t.Parallel()
		client, _ := newApp(t, metacapi.New())
		client.Command("list").AssertSuccessful().AssertOutputContains("metacapi:test")
	})

	t.Run("without a test event code", func(t *testing.T) {
		t.Parallel()
		client, fake := newApp(t, metacapi.New(), laraveltest.Env(credentials))
		client.Command("metacapi:test").AssertExitCode(1).AssertErrorOutputContains("META_CAPI_TEST_EVENT_CODE is empty")
		fake.AssertNothingSent()
	})

	t.Run("disabled", func(t *testing.T) {
		t.Parallel()
		client, fake := newApp(t, metacapi.New(), laraveltest.Env(map[string]string{"META_CAPI_TEST_EVENT_CODE": testCode}))
		client.Command("metacapi:test").AssertExitCode(1).AssertErrorOutputContains("sending is disabled")
		fake.AssertNothingSent()
	})

	t.Run("success", func(t *testing.T) {
		t.Parallel()
		client, fake := newApp(t, metacapi.New(), laraveltest.Env(withCode))
		fake.Respond(graphURL, httpclienttest.JSON(map[string]any{"events_received": 1, "fbtrace_id": "AbC123"}))
		client.Command("metacapi:test").AssertSuccessful().
			AssertErrorOutputContains("Meta received 1 event (trace ID AbC123).").
			AssertErrorOutputContains("Test events count as real events")
		fake.AssertSentCount(1)
		req := fake.Sent()[0]
		if req.Data()["test_event_code"] != testCode {
			t.Errorf("test_event_code = %v, want %s", req.Data()["test_event_code"], testCode)
		}
		sent := wireEvents(req)
		if len(sent) != 1 || sent[0]["event_name"] != metacapi.PageView || sent[0]["event_source_url"] != "https://shop.example" {
			t.Errorf("data = %v, want one PageView from the application URL", req.Data()["data"])
		}
	})

	t.Run("Graph error", func(t *testing.T) {
		t.Parallel()
		client, fake := newApp(t, metacapi.New(), laraveltest.Env(withCode))
		fake.Respond(graphURL, httpclienttest.JSON(map[string]any{"error": map[string]any{
			"message": "Invalid OAuth access token " + testToken, "type": "OAuthException", "code": 190,
		}}).WithStatus(401))
		res := client.Command("metacapi:test").AssertExitCode(1).AssertErrorOutputContains("metacapi: Meta answered 401 (code 190, subcode 0)")
		if out := res.Stdout + res.Stderr; strings.Contains(out, testToken) || strings.Contains(out, "OAuth") {
			t.Errorf("output %q holds Meta's text", out)
		}
	})
}
