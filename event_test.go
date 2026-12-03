package metacapi_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// eventNow is the application clock in the event tests.
var eventNow = time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

// eventCtx returns the context of an application whose clock stands at eventNow.
func eventCtx(t *testing.T) context.Context {
	t.Helper()
	client, _ := newApp(t, metacapi.New())
	return client.TravelTo(eventNow).Context()
}

// encodeOne prepares e alone and returns its wire JSON.
func encodeOne(t *testing.T, ctx context.Context, e metacapi.Event) string {
	t.Helper()
	ps, err := metacapi.Prepare(ctx, e)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return ps[0].Data
}

// refusal prepares events and returns the *EventError, failing t when there is none.
func refusal(t *testing.T, ctx context.Context, events ...metacapi.Event) *metacapi.EventError {
	t.Helper()
	_, err := metacapi.Prepare(ctx, events...)
	var refused *metacapi.EventError
	if !errors.As(err, &refused) {
		t.Fatalf("Prepare: %v, want an *EventError", err)
	}
	return refused
}

// fullEvent sets every field.
func fullEvent() metacapi.Event {
	return metacapi.Event{
		Name:         metacapi.Purchase,
		ID:           "evt-1",
		Time:         time.Date(2026, time.December, 1, 11, 0, 0, 0, time.UTC),
		ActionSource: metacapi.SourceWebsite,
		SourceURL:    "https://shop.example/checkout?step=2",
		ReferrerURL:  "https://shop.example/cart",
		OptOut:       true,
		User: metacapi.User{
			Email:          testEmail,
			Emails:         []string{"Zelda.Quux@Example.org", "other@example.org"},
			Phone:          testPhone,
			FirstName:      testFirst,
			LastName:       testLast,
			DateOfBirth:    "1990-01-15",
			Gender:         "female",
			City:           "London",
			Zip:            "SW1A 1AA",
			Country:        "United Kingdom",
			ExternalID:     "user-42",
			ClientIP:       "203.0.113.7",
			UserAgent:      "Mozilla/5.0 (test)",
			FBC:            "fb.1.1700000000000.abc",
			FBP:            "fb.1.1700000000000.123",
			SubscriptionID: "sub-1",
			FBLoginID:      "1234",
			LeadID:         99,
		},
		Custom: metacapi.Custom{
			Value:            12.5,
			Currency:         "GBP",
			ContentName:      "Hat",
			ContentCategory:  "Apparel",
			ContentIDs:       []string{"SKU-1", "SKU-2"},
			Contents:         []metacapi.Content{{ID: "SKU-1"}, {ID: "SKU-2", Quantity: 2, ItemPrice: 3.75, DeliveryCategory: "home_delivery"}},
			ContentType:      "product",
			OrderID:          "order-7",
			PredictedLTV:     100,
			NumItems:         3,
			SearchString:     "hat",
			Status:           "paid",
			DeliveryCategory: "home_delivery",
			Properties:       map[string]any{"zeta": 1, "alpha": "a"},
		},
		DataProcessing: &metacapi.DataProcessing{Options: []string{"LDU"}, Country: 1, State: 1000},
	}
}

// fullGolden is fullEvent's wire object, written from the documentation's field names. The
// digests are SHA-256 of the normalised values: zelda.quux@example.org, other@example.org,
// 447700900123, zelda, fitzgeraldquux, 19900115, f, london, sw1a 1aa, gb and user-42.
const fullGolden = `{"event_name":"Purchase","event_time":1796122800,"event_id":"evt-1","action_source":"website",` +
	`"event_source_url":"https://shop.example/checkout?step=2","referrer_url":"https://shop.example/cart","opt_out":true,` +
	`"user_data":{` +
	`"em":["03bd89a67306c48a0a004cfd7cf4c92d41a7e65de0acfdc293cd347ebf0e7957","72da01e4392bff1c989b762d062711095d3cb9b6ad654f8e62f406e316a2c584"],` +
	`"ph":["033134b911b137918338415ee3d20a064b24773d36a3b02e8b99fdd3fcd6b4cd"],` +
	`"fn":["8d01416611a03b7c979d6fdee3b16006da68e29b5bd5cbc8785bc0e10205b7e8"],` +
	`"ln":["53bcbae802780d0ef94780bcd2e7c6a3a462f060c00bb8043bc19b1b589ade09"],` +
	`"db":["4747c382bedef489a190a6797e6f4451907b86511bdd49cfa8f9d4c1a78d8bac"],` +
	`"ge":["252f10c83610ebca1a059c0bae8255eba2f95be4d1d7bcfa89d7248a82d9f111"],` +
	`"ct":["6089854c94ca5454b76be6752c562901a985f64c9a946f62976aeab593b83161"],` +
	`"zp":["c69ac90786ee96f8721452ba68d2ebbeaf7938cc797d59bc3303b41af54e02be"],` +
	`"country":["0b407281768f0e833afef47ed464b6571d01ca4d53c12ce5c51d1462f4ad6677"],` +
	`"external_id":["6d894aa3ee802549d7f340e7c1cf0d1c1cb14cd84f768d92ffaa6785337c4997"],` +
	`"client_ip_address":"203.0.113.7","client_user_agent":"Mozilla/5.0 (test)",` +
	`"fbc":"fb.1.1700000000000.abc","fbp":"fb.1.1700000000000.123","subscription_id":"sub-1","fb_login_id":"1234","lead_id":99},` +
	`"custom_data":{"value":12.5,"currency":"GBP","content_name":"Hat","content_category":"Apparel",` +
	`"content_ids":["SKU-1","SKU-2"],"contents":[{"id":"SKU-1"},{"id":"SKU-2","quantity":2,"item_price":3.75,"delivery_category":"home_delivery"}],` +
	`"content_type":"product","order_id":"order-7","predicted_ltv":100,"num_items":3,"search_string":"hat","status":"paid",` +
	`"delivery_category":"home_delivery","alpha":"a","zeta":1},` +
	`"data_processing_options":["LDU"],"data_processing_options_country":1,"data_processing_options_state":1000}`

func TestWireGolden(t *testing.T) {
	t.Parallel()
	ctx := eventCtx(t)
	for i := range 50 {
		if got := encodeOne(t, ctx, fullEvent()); got != fullGolden {
			t.Fatalf("encoding %d:\n got %s\nwant %s", i, got, fullGolden)
		}
	}
}

func TestWireFields(t *testing.T) {
	t.Parallel()
	ctx := eventCtx(t)
	minimal := metacapi.Event{Name: "Lead", ID: "x", Time: eventNow, ActionSource: metacapi.SourceEmail, User: metacapi.User{ExternalID: "user-42"}}
	const user = `"user_data":{"external_id":["6d894aa3ee802549d7f340e7c1cf0d1c1cb14cd84f768d92ffaa6785337c4997"]}`
	const head = `{"event_name":"Lead","event_time":1796126400,"event_id":"x","action_source":"email",` + user
	tests := []struct {
		name   string
		change func(e *metacapi.Event)
		want   string
	}{
		{"zero-valued fields left out", func(*metacapi.Event) {}, head + `}`},
		{"value with a currency, zero", func(e *metacapi.Event) { e.Custom.Currency = "EUR" }, head + `,"custom_data":{"value":0,"currency":"EUR"}}`},
		{"value without a currency, not zero", func(e *metacapi.Event) { e.Custom.Value = 5 }, head + `,"custom_data":{"value":5}}`},
		{"zero value without a currency", func(e *metacapi.Event) { e.Custom.ContentName = "Hat" }, head + `,"custom_data":{"content_name":"Hat"}}`},
		{"content with only an ID", func(e *metacapi.Event) { e.Custom.Contents = []metacapi.Content{{ID: "SKU-1"}} }, head + `,"custom_data":{"contents":[{"id":"SKU-1"}]}}`},
		{"empty lists left out", func(e *metacapi.Event) {
			e.Custom.ContentIDs, e.Custom.Contents, e.Custom.Properties = []string{}, []metacapi.Content{}, map[string]any{}
		}, head + `}`},
		{"data processing nil", func(e *metacapi.Event) { e.DataProcessing = nil }, head + `}`},
		{"data processing without options", func(e *metacapi.Event) { e.DataProcessing = &metacapi.DataProcessing{} }, head + `,"data_processing_options":[]}`},
		{"data processing with empty options", func(e *metacapi.Event) { e.DataProcessing = &metacapi.DataProcessing{Options: []string{}} }, head + `,"data_processing_options":[]}`},
		{"location without options left out", func(e *metacapi.Event) { e.DataProcessing = &metacapi.DataProcessing{Country: 1, State: 1000} },
			head + `,"data_processing_options":[]}`},
		{"LDU with zeros", func(e *metacapi.Event) { e.DataProcessing = &metacapi.DataProcessing{Options: []string{"LDU"}} },
			head + `,"data_processing_options":["LDU"],"data_processing_options_country":0,"data_processing_options_state":0}`},
		{"LDU with USA and California", func(e *metacapi.Event) {
			e.DataProcessing = &metacapi.DataProcessing{Options: []string{"LDU"}, Country: 1, State: 1000}
		}, head + `,"data_processing_options":["LDU"],"data_processing_options_country":1,"data_processing_options_state":1000}`},
		{"malformed IP left out", func(e *metacapi.Event) { e.User.ClientIP = "not-an-ip" }, head + `}`},
		{"IPv6 sent", func(e *metacapi.Event) { e.User.ClientIP = "2001:db8::1" },
			`{"event_name":"Lead","event_time":1796126400,"event_id":"x","action_source":"email","user_data":{"external_id":["6d894aa3ee802549d7f340e7c1cf0d1c1cb14cd84f768d92ffaa6785337c4997"],"client_ip_address":"2001:db8::1"}}`},
		{"singles and lists merge without duplicates", func(e *metacapi.Event) {
			e.User.ExternalIDs = []string{" USER-42 ", "user-43", "user-43", ""}
		}, `{"event_name":"Lead","event_time":1796126400,"event_id":"x","action_source":"email","user_data":{"external_id":["6d894aa3ee802549d7f340e7c1cf0d1c1cb14cd84f768d92ffaa6785337c4997","` + digest("user-43") + `"]}}`},
		{"a dropped value is left out without an error", func(e *metacapi.Event) { e.User.Email, e.User.State = "not an email", "Nederland" }, head + `}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := minimal
			tc.change(&e)
			if got := encodeOne(t, ctx, e); got != tc.want {
				t.Errorf("\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestPrepareFillsDefaults(t *testing.T) {
	t.Parallel()
	ctx := eventCtx(t)
	ps, err := metacapi.Prepare(ctx, validEvent(), validEvent())
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range ps {
		if len(p.Event.ID) != 26 || !p.Event.Time.Equal(eventNow) || p.Event.ActionSource != metacapi.SourceWebsite {
			t.Errorf("event %d: ID %q, Time %v, ActionSource %q; want a generated ID, the clock's time and website", i, p.Event.ID, p.Event.Time, p.Event.ActionSource)
		}
		if want := eventNow.Add(7 * 24 * time.Hour).Unix(); p.Expires != want {
			t.Errorf("event %d: Expires %d, want %d", i, p.Expires, want)
		}
	}
	if ps[0].Event.ID == ps[1].Event.ID {
		t.Error("two events got the same generated ID")
	}
	store := validEvent()
	store.ActionSource, store.Time = metacapi.SourcePhysicalStore, eventNow.Add(-time.Hour)
	ps, err = metacapi.Prepare(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if want := eventNow.Add(-time.Hour + 62*24*time.Hour).Unix(); ps[0].Expires != want {
		t.Errorf("physical store Expires %d, want %d", ps[0].Expires, want)
	}
}

func TestValidation(t *testing.T) {
	t.Parallel()
	ctx := eventCtx(t)
	week := 7 * 24 * time.Hour
	tests := []struct {
		name   string
		change func(e *metacapi.Event)
		reason string // "" for the passing twin
	}{
		{"no name", func(e *metacapi.Event) { e.Name = "" }, "it has no Name"},
		{"custom name", func(e *metacapi.Event) { e.Name = "SignedWaiver" }, ""},

		{"app", func(e *metacapi.Event) { e.ActionSource = "app" }, `the action source "app" is not supported`},
		{"business_messaging", func(e *metacapi.Event) { e.ActionSource = "business_messaging" }, `the action source "business_messaging" is not supported`},
		{"unknown action source", func(e *metacapi.Event) { e.ActionSource = "fax" }, `"fax" isn't an action source`},
		{"each action source", func(e *metacapi.Event) { e.ActionSource = metacapi.SourceSystemGenerated }, ""},

		{"older than 7 days", func(e *metacapi.Event) { e.Time = eventNow.Add(-week - time.Second) }, "its Time is more than 7 days ago"},
		{"exactly 7 days", func(e *metacapi.Event) { e.Time = eventNow.Add(-week) }, ""},
		{"store event older than 62 days", func(e *metacapi.Event) {
			e.ActionSource, e.Time = metacapi.SourcePhysicalStore, eventNow.Add(-62*24*time.Hour-time.Second)
		}, "more than 62 days ago"},
		{"store event of 62 days", func(e *metacapi.Event) {
			e.ActionSource, e.Time = metacapi.SourcePhysicalStore, eventNow.Add(-62*24*time.Hour)
		}, ""},

		{"website without source URL", func(e *metacapi.Event) { e.SourceURL = "" }, "a website event needs a SourceURL"},
		{"email without source URL", func(e *metacapi.Event) { e.SourceURL, e.ActionSource = "", metacapi.SourceEmail }, ""},
		{"website without user agent", func(e *metacapi.Event) { e.User.UserAgent = "" }, "a website event needs a User.UserAgent"},
		{"chat without user agent", func(e *metacapi.Event) { e.User.UserAgent, e.ActionSource = "", metacapi.SourceChat }, ""},

		{"no user data", func(e *metacapi.Event) { e.ActionSource, e.User = metacapi.SourceEmail, metacapi.User{} }, "no user data is left"},
		{"only dropped user data", func(e *metacapi.Event) {
			e.ActionSource, e.User = metacapi.SourceEmail, metacapi.User{Email: "nope", ClientIP: "nope", State: "Nederland"}
		}, "no user data is left"},
		{"one usable value", func(e *metacapi.Event) {
			e.ActionSource, e.User = metacapi.SourceEmail, metacapi.User{Email: "nope", Phone: testPhone}
		}, ""},

		{"weak: location and user agent", func(e *metacapi.Event) {
			e.User = metacapi.User{City: "London", Country: "gb", State: "ca", Zip: "SW1A 1AA", Gender: "f", UserAgent: "Mozilla/5.0"}
		}, "does not identify a person"},
		{"weak: user agent alone", func(e *metacapi.Event) { e.User = metacapi.User{UserAgent: "Mozilla/5.0"} }, "does not identify a person"},
		{"weak: date of birth and user agent", func(e *metacapi.Event) {
			e.User = metacapi.User{DateOfBirth: "1990-01-15", UserAgent: "Mozilla/5.0"}
		}, "does not identify a person"},
		{"weak: first name and gender", func(e *metacapi.Event) {
			e.ActionSource, e.User = metacapi.SourceEmail, metacapi.User{FirstName: testFirst, Gender: "f"}
		}, "(fn, ge) does not identify a person"},
		{"weak: last name and gender", func(e *metacapi.Event) {
			e.ActionSource, e.User = metacapi.SourceEmail, metacapi.User{LastName: testLast, Gender: "f"}
		}, "does not identify a person"},
		{"weak: last name alone", func(e *metacapi.Event) {
			e.ActionSource, e.User = metacapi.SourceEmail, metacapi.User{LastName: testLast}
		}, "does not identify a person"},
		{"name and date of birth", func(e *metacapi.Event) {
			e.ActionSource, e.User = metacapi.SourceEmail, metacapi.User{FirstName: testFirst, DateOfBirth: "1990-01-15"}
		}, ""},
		{"location with an IP", func(e *metacapi.Event) {
			e.User = metacapi.User{City: "London", Country: "gb", UserAgent: "Mozilla/5.0", ClientIP: "203.0.113.7"}
		}, ""},
		{"date of birth, user agent and fbp", func(e *metacapi.Event) {
			e.User = metacapi.User{DateOfBirth: "1990-01-15", UserAgent: "Mozilla/5.0", FBP: "fb.1.1.1"}
		}, ""},

		{"currency of two letters", func(e *metacapi.Event) { e.Custom.Currency = "US" }, `the currency "US" isn't three letters`},
		{"currency with a digit", func(e *metacapi.Event) { e.Custom.Currency = "US1" }, `the currency "US1" isn't three letters`},
		{"currency of three letters", func(e *metacapi.Event) { e.Custom.Currency = "usd" }, ""},
		{"purchase without currency", func(e *metacapi.Event) { e.Name = metacapi.Purchase }, "a Purchase needs a Currency"},
		{"purchase with currency", func(e *metacapi.Event) { e.Name, e.Custom.Currency = metacapi.Purchase, "EUR" }, ""},

		{"property named as a field", func(e *metacapi.Event) { e.Custom.Properties = map[string]any{"order_id": "x"} }, `the property "order_id" is the name of a Custom field`},
		{"property with its own name", func(e *metacapi.Event) { e.Custom.Properties = map[string]any{"order_ref": "x"} }, ""},
		{"not finite", func(e *metacapi.Event) { e.Custom.Value = math.Inf(1) }, "can't be encoded as JSON"},
		{"property not finite", func(e *metacapi.Event) { e.Custom.Properties = map[string]any{"x": math.NaN()} }, "can't be encoded as JSON"},
		{"invalid UTF-8", func(e *metacapi.Event) { e.SourceURL = "https://shop.example/\xff" }, "can't be encoded as JSON"},
		{"finite and valid", func(e *metacapi.Event) { e.Custom.Value, e.SourceURL = math.MaxFloat64, "https://shop.example/é" }, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := validEvent()
			e.Time = eventNow
			tc.change(&e)
			_, err := metacapi.Prepare(ctx, e)
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("Prepare: %v, want no error", err)
				}
				return
			}
			var refused *metacapi.EventError
			if !errors.As(err, &refused) || !strings.Contains(refused.Reason, tc.reason) {
				t.Fatalf("Prepare: %v, want an *EventError whose reason contains %q", err, tc.reason)
			}
		})
	}
}

func TestEventErrorNamesTheEvent(t *testing.T) {
	t.Parallel()
	ctx := eventCtx(t)
	bad := validEvent()
	bad.ID, bad.Name, bad.Custom.Currency = "evt-9", metacapi.Purchase, ""
	refused := refusal(t, ctx, validEvent(), bad)
	if refused.Index != 1 || refused.ID != "evt-9" || refused.Name != metacapi.Purchase {
		t.Errorf("EventError = %+v, want index 1, ID evt-9, Purchase", refused)
	}
	if got, want := refused.Error(), `metacapi: event 1 ("Purchase", ID "evt-9") is refused: a Purchase needs a Currency`; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if strings.Contains(refused.Error(), testEmail) {
		t.Errorf("Error() holds the email: %q", refused.Error())
	}

	// An event without an ID is named by the caller's empty ID, not by the one generated for it.
	noID := validEvent()
	noID.User.UserAgent = ""
	if refused := refusal(t, ctx, noID); refused.ID != "" || !strings.Contains(refused.Error(), `ID "")`) {
		t.Errorf("EventError = %+v, want the caller's empty ID", refused)
	}

	// The Properties shape of every event is checked before anything else.
	noName := validEvent()
	noName.Name = ""
	shape := validEvent()
	shape.Custom.Properties = map[string]any{"p": &struct{}{}}
	if refused := refusal(t, ctx, noName, shape); refused.Index != 1 {
		t.Errorf("Index = %d (%s), want 1: the shape check runs first", refused.Index, refused.Reason)
	}
}

func TestEventSize(t *testing.T) {
	t.Parallel()
	ctx := eventCtx(t)

	t.Run("hand-counted", func(t *testing.T) {
		tests := []struct {
			element string
			want    int
		}{
			{`abc`, 4},
			{`"`, 3},
			{`\`, 3},
			{`{"a":"\\"}`, 10 + 4 + 2 + 1},
		}
		for _, tc := range tests {
			if got := metacapi.MessageSize([]byte(tc.element)); got != tc.want {
				t.Errorf("MessageSize(%s) = %d, want %d", tc.element, got, tc.want)
			}
		}
	})

	t.Run("size of an event", func(t *testing.T) {
		e := validEvent()
		e.ID, e.Time = "evt-1", eventNow
		ps, err := metacapi.Prepare(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		element := `{"ID":"evt-1","Expires":` + strconv.FormatInt(ps[0].Expires, 10) + `,"Data":` + ps[0].Data + `}`
		quotes := strings.Count(element, `"`) + strings.Count(element, `\`)
		if want := len(element) + quotes + 1; ps[0].Size != want {
			t.Errorf("Size = %d, want %d", ps[0].Size, want)
		}
	})

	big := func(s string) metacapi.Event {
		e := validEvent()
		e.Custom.Properties = map[string]any{"blob": s}
		return e
	}
	t.Run("over the limit", func(t *testing.T) {
		refused := refusal(t, ctx, big(strings.Repeat("x", 786_432)))
		if !strings.Contains(refused.Reason, "more than the 786432") {
			t.Errorf("reason %q", refused.Reason)
		}
	})
	t.Run("quotes under the limit raw, over it in a queue message", func(t *testing.T) {
		e := big(strings.Repeat(`"`, 300_000))
		_, wire := jsonLen(t, ctx, big(strings.Repeat("x", 300_000)))
		if wire+300_000 >= 786_432 {
			t.Fatalf("the fixture's raw JSON is %d bytes, not under the limit", wire+300_000)
		}
		refusal(t, ctx, e)
	})
	t.Run("plain text of the same length passes", func(t *testing.T) {
		if _, err := metacapi.Prepare(ctx, big(strings.Repeat("x", 300_000))); err != nil {
			t.Fatal(err)
		}
	})
}

// jsonLen prepares e and returns its size in a queue message and the length of its wire JSON.
func jsonLen(t *testing.T, ctx context.Context, e metacapi.Event) (size, wire int) {
	t.Helper()
	ps, err := metacapi.Prepare(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	return ps[0].Size, len(ps[0].Data)
}

// nest returns a value of depth lists inside each other.
func nest(depth int) any {
	var v any = "leaf"
	for range depth {
		v = []any{v}
	}
	return v
}

func TestPropertiesShape(t *testing.T) {
	t.Parallel()
	ctx := eventCtx(t)
	type named int
	loop := map[string]any{}
	loop["self"] = loop
	tests := []struct {
		name  string
		value any
		ok    bool
	}{
		{"nil", nil, true},
		{"bool", true, true},
		{"string", "s", true},
		{"int", int(1), true},
		{"int8", int8(1), true},
		{"int16", int16(1), true},
		{"int32", int32(1), true},
		{"int64", int64(1), true},
		{"uint", uint(1), true},
		{"uint8", uint8(1), true},
		{"uint16", uint16(1), true},
		{"uint32", uint32(1), true},
		{"uint64", uint64(1), true},
		{"float32", float32(1.5), true},
		{"float64", 1.5, true},
		{"list", []any{1, "a", nil}, true},
		{"object", map[string]any{"a": []any{map[string]any{"b": 1}}}, true},
		{"nested 32", nest(32), true},
		{"nested 33", nest(33), false},
		{"map[string]string", map[string]string{"a": "b"}, false},
		{"pointer", new(int), false},
		{"struct", struct{ A int }{1}, false},
		{"jsontext.Value", jsontext.Value(`{}`), false},
		{"typed slice", []string{"a"}, false},
		{"named number", named(1), false},
		{"map that holds itself", loop, false},
		{"bad value inside a list", []any{1, []any{new(int)}}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := validEvent()
			e.Custom.Properties = map[string]any{"p": tc.value}
			_, err := metacapi.Prepare(ctx, e)
			var refused *metacapi.EventError
			switch {
			case tc.ok && err != nil:
				t.Fatalf("Prepare: %v, want no error", err)
			case !tc.ok && (!errors.As(err, &refused) || !strings.Contains(refused.Reason, `Properties["p"]`)):
				t.Fatalf("Prepare: %v, want an *EventError about Properties[\"p\"]", err)
			}
		})
	}
}

func TestClone(t *testing.T) {
	t.Parallel()
	build := func() metacapi.Event {
		e := fullEvent()
		e.User.Phones = []string{"+1 555 0100"}
		e.User.ExternalIDs = []string{"a"}
		e.Custom.Properties = map[string]any{"list": []any{"x", map[string]any{"deep": "y"}}, "obj": map[string]any{"k": "v"}}
		return e
	}
	mutate := func(e *metacapi.Event) {
		e.User.Emails[1] = "changed@example.org"
		e.User.Phones[0] = "changed"
		e.User.ExternalIDs[0] = "changed"
		e.Custom.ContentIDs[0] = "changed"
		e.Custom.Contents[0].ID = "changed"
		e.Custom.Properties["new"] = 1
		e.Custom.Properties["list"].([]any)[0] = "changed"
		e.Custom.Properties["list"].([]any)[1].(map[string]any)["deep"] = "changed"
		e.Custom.Properties["obj"].(map[string]any)["k"] = "changed"
		e.DataProcessing.Options[0] = "changed"
		e.DataProcessing.Country = 99
	}
	ctx := eventCtx(t)
	want := encodeOne(t, ctx, build())

	original := build()
	clone := original.Clone()
	mutate(&original)
	if got := encodeOne(t, ctx, clone); got != want {
		t.Errorf("the clone changed with its source:\n got %s\nwant %s", got, want)
	}

	original = build()
	clone = original.Clone()
	mutate(&clone)
	if got := encodeOne(t, ctx, original); got != want {
		t.Errorf("the source changed with its clone:\n got %s\nwant %s", got, want)
	}

	var zero metacapi.Event
	if c := zero.Clone(); c.DataProcessing != nil || c.Custom.Properties != nil || c.User.Emails != nil {
		t.Errorf("Clone of the zero Event = %+v, want nil fields kept nil", c)
	}
	loop := map[string]any{}
	loop["self"] = loop
	looped := metacapi.Event{Custom: metacapi.Custom{Properties: loop}}
	_ = looped.Clone() // stops at the depth limit

	// A map at the deepest level a property may reach is copied too.
	innermost := map[string]any{"leaf": "v"}
	var deep any = innermost
	for range 31 {
		deep = map[string]any{"k": deep}
	}
	nested := metacapi.Event{Custom: metacapi.Custom{Properties: map[string]any{"p": deep}}}
	copied := nested.Clone()
	innermost["leaf"] = "changed"
	var got any = copied.Custom.Properties["p"]
	for range 31 {
		got = got.(map[string]any)["k"]
	}
	if leaf := got.(map[string]any)["leaf"]; leaf != "v" {
		t.Errorf("the 32nd level of the clone holds %v, want it copied", leaf)
	}
}

func TestDateOfBirthUsesTheApplicationClock(t *testing.T) {
	t.Parallel()
	client, _ := newApp(t, metacapi.New())
	ctx := client.TravelTo(time.Date(2040, time.January, 1, 0, 0, 0, 0, time.UTC)).Context()
	e := validEvent()
	e.User.DateOfBirth = "2035-01-01"
	if data := encodeOne(t, ctx, e); !strings.Contains(data, `"db":`) {
		t.Errorf("wire %s, want db: 2035 is before the application clock's year", data)
	}
}

func TestNewEventID(t *testing.T) {
	t.Parallel()
	seen := make(map[string]bool, 10_000)
	for range 10_000 {
		id := metacapi.NewEventID()
		if len(id) != 26 {
			t.Fatalf("NewEventID() = %q, want 26 characters", id)
		}
		if seen[id] {
			t.Fatalf("NewEventID() repeated %q", id)
		}
		seen[id] = true
	}
}
