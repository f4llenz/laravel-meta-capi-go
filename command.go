package metacapi

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"go.laravel.com/config"
	"go.laravel.com/console"
)

// testCommand is metacapi:test: it sends one test event with the test event code and prints
// Meta's answer.
type testCommand struct{}

func (testCommand) Name() string { return "metacapi:test" }

func (testCommand) Description() string {
	return "Send one PageView test event to Meta and print its answer"
}

func (testCommand) Run(ctx context.Context, c *console.Console) error {
	client := From(ctx)
	cfg := client.Config()
	switch {
	case !cfg.Enabled:
		return errors.New("metacapi: sending is disabled: set META_PIXEL_ID and META_CAPI_ACCESS_TOKEN, and leave META_CAPI_ENABLED unset or true")
	case cfg.TestEventCode == "":
		return errors.New("metacapi: META_CAPI_TEST_EVENT_CODE is empty: set it to the code on the Test events tab in Events Manager, so the event is not taken for a real visit")
	}
	ps, err := prepare(ctx, []Event{{
		Name:         PageView,
		ActionSource: SourceWebsite,
		SourceURL:    config.From(ctx).App.URL,
		User:         User{UserAgent: "metacapi:test", ExternalID: NewEventID()},
	}})
	if err != nil {
		return err
	}
	got, err := client.post(ctx, cfg, []jsontext.Value{ps[0].data})
	if err != nil {
		return err
	}
	c.Successf("Meta received %d event (trace ID %s).", got.received, got.traceID)
	c.Warn("Test events count as real events in the dataset. Look for this one on the Test events tab in Events Manager.")
	return nil
}
