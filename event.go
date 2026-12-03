package metacapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"go.laravel.com/date"
)

// Standard event names. Any other string is a custom event.
const (
	AddPaymentInfo       = "AddPaymentInfo"
	AddToCart            = "AddToCart"
	AddToWishlist        = "AddToWishlist"
	CompleteRegistration = "CompleteRegistration"
	Contact              = "Contact"
	CustomizeProduct     = "CustomizeProduct"
	Donate               = "Donate"
	FindLocation         = "FindLocation"
	InitiateCheckout     = "InitiateCheckout"
	Lead                 = "Lead"
	PageView             = "PageView"
	Purchase             = "Purchase"
	Schedule             = "Schedule"
	Search               = "Search"
	StartTrial           = "StartTrial"
	SubmitApplication    = "SubmitApplication"
	Subscribe            = "Subscribe"
	ViewContent          = "ViewContent"
)

// ActionSource is where the conversion took place: action_source.
type ActionSource string

// The supported action sources. The zero value sends SourceWebsite.
const (
	SourceWebsite         ActionSource = "website"
	SourceEmail           ActionSource = "email"
	SourcePhoneCall       ActionSource = "phone_call"
	SourceChat            ActionSource = "chat"
	SourcePhysicalStore   ActionSource = "physical_store"
	SourceSystemGenerated ActionSource = "system_generated"
	SourceOther           ActionSource = "other"
)

// Event is one server event.
type Event struct {
	// Name is event_name: a standard event name or a custom one. Required.
	Name string
	// ID is event_id, which Meta uses to drop duplicates, such as the same purchase sent by the
	// Pixel and by the server. Empty: an ID is generated for the call that sends the event.
	ID string
	// Time is event_time. Zero: the application clock's now.
	Time time.Time
	// ActionSource is action_source. Empty: SourceWebsite.
	ActionSource ActionSource
	// SourceURL is event_source_url, the page the event happened on. Required for website events.
	SourceURL string
	// ReferrerURL is referrer_url.
	ReferrerURL string
	// OptOut is opt_out: the event is not used for ads delivery optimisation.
	OptOut bool
	// User is user_data.
	User User
	// Custom is custom_data. Left out when empty.
	Custom Custom
	// DataProcessing is data_processing_options. Nil: not sent.
	DataProcessing *DataProcessing
}

// User is user_data. The first eleven fields and the three lists are normalised and hashed;
// a value that has no usable form is left out.
type User struct {
	Email, Phone                string
	FirstName, LastName         string
	DateOfBirth, Gender         string
	City, State, Zip, Country   string
	ExternalID                  string
	Emails, Phones, ExternalIDs []string // more values; merged with the single fields, duplicates dropped

	ClientIP, UserAgent string // client_ip_address (left out unless it parses), client_user_agent
	FBC, FBP            string
	SubscriptionID      string
	FBLoginID           string
	LeadID              int64
}

// Custom is custom_data.
type Custom struct {
	Value            float64 // sent when Currency is set or Value is not zero
	Currency         string  // ISO 4217, three letters; required for Purchase
	ContentName      string
	ContentCategory  string
	ContentIDs       []string
	Contents         []Content
	ContentType      string
	OrderID          string
	PredictedLTV     float64
	NumItems         int
	SearchString     string
	Status           string
	DeliveryCategory string
	// Properties are custom properties, merged into custom_data. A value is nil, a bool, a string,
	// a Go integer or float, []any or map[string]any, nested at most 32 levels. A key must not be
	// the wire name of a field above.
	Properties map[string]any
}

// Content is one entry of custom_data.contents.
type Content struct {
	ID               string  `json:"id"`
	Quantity         int     `json:"quantity,omitzero"`
	ItemPrice        float64 `json:"item_price,omitzero"`
	DeliveryCategory string  `json:"delivery_category,omitzero"`
}

// DataProcessing is data_processing_options.
type DataProcessing struct {
	Options []string // nil or empty: no restriction; []string{"LDU"}: Limited Data Use
	Country int      // 0 = let Meta geolocate, 1 = USA
	State   int      // 0 = let Meta geolocate, 1000 = California
}

// NewEventID returns a random event ID of 26 characters (130 bits), to share between the Pixel
// and the server event.
func NewEventID() string {
	return rand.Text()
}

// EventError says why one event of a Send or Queue call was refused. Nothing was sent.
type EventError struct {
	Index  int // position in the call's arguments
	ID     string
	Name   string
	Reason string
}

func (e *EventError) Error() string {
	return fmt.Sprintf("metacapi: event %d (%q, ID %q) is refused: %s", e.Index, e.Name, e.ID, e.Reason)
}

// Clone returns a copy that shares no slice, map or pointer with e. Properties are copied to the
// depth they are checked to; a value of any other type is copied as it is.
func (e Event) Clone() Event {
	e.User.Emails = slices.Clone(e.User.Emails)
	e.User.Phones = slices.Clone(e.User.Phones)
	e.User.ExternalIDs = slices.Clone(e.User.ExternalIDs)
	e.Custom.ContentIDs = slices.Clone(e.Custom.ContentIDs)
	e.Custom.Contents = slices.Clone(e.Custom.Contents)
	if e.Custom.Properties != nil {
		e.Custom.Properties = cloneValue(e.Custom.Properties, 0).(map[string]any)
	}
	if e.DataProcessing != nil {
		dp := *e.DataProcessing
		dp.Options = slices.Clone(dp.Options)
		e.DataProcessing = &dp
	}
	return e
}

// maxDepth is the most lists and maps a property value may hold inside each other.
const maxDepth = 32

// cloneValue copies the lists and maps of v; depth is how many v is inside.
func cloneValue(v any, depth int) any {
	if depth > maxDepth {
		return v
	}
	switch v := v.(type) {
	case []any:
		if v == nil {
			return v
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item, depth+1)
		}
		return out
	case map[string]any:
		if v == nil {
			return v
		}
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = cloneValue(item, depth+1)
		}
		return out
	}
	return v
}

// checkShape returns why v is not a JSON-shaped property value, or "".
func checkShape(v any, depth int) string {
	switch v := v.(type) {
	case nil, bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr, float32, float64:
		return ""
	case []any:
		if depth > maxDepth {
			return fmt.Sprintf("is nested more than %d levels", maxDepth)
		}
		for _, item := range v {
			if reason := checkShape(item, depth+1); reason != "" {
				return reason
			}
		}
		return ""
	case map[string]any:
		if depth > maxDepth {
			return fmt.Sprintf("is nested more than %d levels", maxDepth)
		}
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if reason := checkShape(v[k], depth+1); reason != "" {
				return reason
			}
		}
		return ""
	}
	return fmt.Sprintf("holds a %T: use nil, a bool, a string, a number, []any or map[string]any", v)
}

// customFields are the wire names of Custom's typed fields; a property may not take one.
var customFields = []string{
	"value", "currency", "content_name", "content_category", "content_ids", "contents", "content_type",
	"order_id", "predicted_ltv", "num_items", "search_string", "status", "delivery_category",
}

// prepared is one event of a Send or Queue call, checked and encoded.
type prepared struct {
	event   Event          // the caller's event, copied, with ID, Time and ActionSource filled in
	data    jsontext.Value // the wire object
	expires int64          // Unix seconds after which Meta refuses the event
	size    int            // its size in a queue message
}

// maxMessageSize is the most bytes the events of one job or request take in a queue message.
const maxMessageSize = 786_432

// prepare checks, copies and encodes the events of one Send or Queue call. The first failure is
// an *EventError.
func prepare(ctx context.Context, events []Event) ([]prepared, error) {
	for i, e := range events {
		for _, k := range slices.Sorted(maps.Keys(e.Custom.Properties)) {
			if reason := checkShape(e.Custom.Properties[k], 1); reason != "" {
				return nil, &EventError{Index: i, ID: e.ID, Name: e.Name, Reason: fmt.Sprintf("Properties[%q] %s", k, reason)}
			}
		}
	}
	now := date.Now(ctx)
	out := make([]prepared, len(events))
	for i, e := range events {
		e = e.Clone()
		if e.ID == "" {
			e.ID = NewEventID()
		}
		if e.Time.IsZero() {
			e.Time = now
		}
		if e.ActionSource == "" {
			e.ActionSource = SourceWebsite
		}
		p, reason := encode(e, now)
		if reason != "" {
			return nil, &EventError{Index: i, ID: events[i].ID, Name: e.Name, Reason: reason} // the caller's ID, not a generated one
		}
		out[i] = p
	}
	return out, nil
}

// maxAge is how old an event from source may be when Meta receives it.
func maxAge(source ActionSource) time.Duration {
	if source == SourcePhysicalStore {
		return 62 * 24 * time.Hour
	}
	return 7 * 24 * time.Hour
}

// weakSets are the user_data keys that do not identify a person on their own.
var weakSets = [][]string{
	{"ct", "country", "st", "zp", "ge", "client_user_agent"},
	{"db", "client_user_agent"},
	{"fn", "ge"},
	{"ln", "ge"},
}

// encode validates e, whose ID, Time and ActionSource are set, and encodes it. reason is why
// it is refused, or "".
func encode(e Event, now time.Time) (p prepared, reason string) {
	switch {
	case e.Name == "":
		return p, "it has no Name"
	case e.ActionSource == "app" || e.ActionSource == "business_messaging":
		return p, fmt.Sprintf("the action source %q is not supported", e.ActionSource)
	case !slices.Contains([]ActionSource{SourceWebsite, SourceEmail, SourcePhoneCall, SourceChat, SourcePhysicalStore, SourceSystemGenerated, SourceOther}, e.ActionSource):
		return p, fmt.Sprintf("%q isn't an action source", e.ActionSource)
	case now.Sub(e.Time) > maxAge(e.ActionSource):
		return p, fmt.Sprintf("its Time is more than %d days ago, the oldest Meta accepts for %s events", maxAge(e.ActionSource)/(24*time.Hour), e.ActionSource)
	case e.ActionSource == SourceWebsite && e.SourceURL == "":
		return p, "a website event needs a SourceURL"
	case e.ActionSource == SourceWebsite && e.User.UserAgent == "":
		return p, "a website event needs a User.UserAgent"
	}

	user, keys := wireUserOf(e.User, now.UTC().Year())
	if len(keys) == 0 {
		return p, "no user data is left after normalisation"
	}
	for _, set := range weakSets {
		if !slices.ContainsFunc(keys, func(k string) bool { return !slices.Contains(set, k) }) {
			return p, fmt.Sprintf("its user data (%s) does not identify a person: add an email, a phone, an external ID, a name with a date of birth, or the browser's fbp, fbc or IP address", strings.Join(keys, ", "))
		}
	}

	c := e.Custom
	switch {
	case c.Currency != "" && !isCurrency(c.Currency):
		return p, fmt.Sprintf("the currency %q isn't three letters", c.Currency)
	case c.Currency == "" && e.Name == Purchase:
		return p, "a Purchase needs a Currency"
	}
	for _, k := range slices.Sorted(maps.Keys(c.Properties)) {
		if slices.Contains(customFields, k) {
			return p, fmt.Sprintf("the property %q is the name of a Custom field: set the field", k)
		}
	}

	w := wireEvent{
		EventName:      e.Name,
		EventTime:      e.Time.Unix(),
		EventID:        e.ID,
		ActionSource:   string(e.ActionSource),
		EventSourceURL: e.SourceURL,
		ReferrerURL:    e.ReferrerURL,
		OptOut:         e.OptOut,
		UserData:       user,
		CustomData:     wireCustomOf(c),
	}
	if dp := e.DataProcessing; dp != nil {
		w.Options = dp.Options
		if w.Options == nil {
			w.Options = []string{} // sent as [], which means no restriction
		}
		switch {
		case slices.Contains(dp.Options, "LDU"):
			w.Country, w.State = &dp.Country, &dp.State
		case len(dp.Options) > 0: // no options: the empty list alone
			w.Country, w.State = nonZero(dp.Country), nonZero(dp.State)
		}
	}
	data, err := json.Marshal(w, json.Deterministic(true))
	if err != nil {
		return p, fmt.Sprintf("it can't be encoded as JSON: %v", err)
	}
	expires := e.Time.Add(maxAge(e.ActionSource)).Unix()
	element, err := json.Marshal(QueuedEvent{ID: e.ID, Expires: expires, Data: data}, json.Deterministic(true))
	if err != nil {
		return p, fmt.Sprintf("it can't be encoded as JSON: %v", err)
	}
	size := messageSize(element)
	if size > maxMessageSize {
		return p, fmt.Sprintf("it takes %d bytes in a queue message, more than the %d one request may carry", size, maxMessageSize)
	}
	return prepared{event: e, data: data, expires: expires, size: size}, ""
}

// messageSize is the size of an element of a queued job in a queue message: its JSON, one more
// byte for each quote and backslash, which are escaped again when the payload travels as a JSON
// string, and one for the separator.
func messageSize(element []byte) int {
	return len(element) + bytes.Count(element, []byte{'"'}) + bytes.Count(element, []byte{'\\'}) + 1
}

func isCurrency(s string) bool {
	return len(s) == 3 && !strings.ContainsFunc(s, func(r rune) bool { return !isLower(r) && (r < 'A' || r > 'Z') })
}

func nonZero(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

// wireEvent is one element of the request's data array.
type wireEvent struct {
	EventName      string      `json:"event_name"`
	EventTime      int64       `json:"event_time"`
	EventID        string      `json:"event_id"`
	ActionSource   string      `json:"action_source"`
	EventSourceURL string      `json:"event_source_url,omitzero"`
	ReferrerURL    string      `json:"referrer_url,omitzero"`
	OptOut         bool        `json:"opt_out,omitzero"`
	UserData       wireUser    `json:"user_data"`
	CustomData     *wireCustom `json:"custom_data,omitzero"`
	Options        []string    `json:"data_processing_options,omitzero"`
	Country        *int        `json:"data_processing_options_country,omitzero"`
	State          *int        `json:"data_processing_options_state,omitzero"`
}

type wireUser struct {
	Email          []string `json:"em,omitzero"`
	Phone          []string `json:"ph,omitzero"`
	FirstName      []string `json:"fn,omitzero"`
	LastName       []string `json:"ln,omitzero"`
	DateOfBirth    []string `json:"db,omitzero"`
	Gender         []string `json:"ge,omitzero"`
	City           []string `json:"ct,omitzero"`
	State          []string `json:"st,omitzero"`
	Zip            []string `json:"zp,omitzero"`
	Country        []string `json:"country,omitzero"`
	ExternalID     []string `json:"external_id,omitzero"`
	ClientIP       string   `json:"client_ip_address,omitzero"`
	UserAgent      string   `json:"client_user_agent,omitzero"`
	FBC            string   `json:"fbc,omitzero"`
	FBP            string   `json:"fbp,omitzero"`
	SubscriptionID string   `json:"subscription_id,omitzero"`
	FBLoginID      string   `json:"fb_login_id,omitzero"`
	LeadID         int64    `json:"lead_id,omitzero"`
}

// wireUserOf hashes u and returns it with the keys it sends, in wire order. year is the current
// year of the application's clock, which bounds a date of birth.
func wireUserOf(u User, year int) (wireUser, []string) {
	var keys []string
	hashed := func(f Field, values ...string) []string {
		var out []string
		for _, v := range values {
			if h, ok := hash(f, v, year); ok && !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
		if out != nil {
			keys = append(keys, string(f))
		}
		return out
	}
	plain := func(key, v string) string {
		if v != "" {
			keys = append(keys, key)
		}
		return v
	}
	w := wireUser{
		Email:       hashed(FieldEmail, slices.Concat([]string{u.Email}, u.Emails)...),
		Phone:       hashed(FieldPhone, slices.Concat([]string{u.Phone}, u.Phones)...),
		FirstName:   hashed(FieldFirstName, u.FirstName),
		LastName:    hashed(FieldLastName, u.LastName),
		DateOfBirth: hashed(FieldDateOfBirth, u.DateOfBirth),
		Gender:      hashed(FieldGender, u.Gender),
		City:        hashed(FieldCity, u.City),
		State:       hashed(FieldState, u.State),
		Zip:         hashed(FieldZip, u.Zip),
		Country:     hashed(FieldCountry, u.Country),
		ExternalID:  hashed(FieldExternalID, slices.Concat([]string{u.ExternalID}, u.ExternalIDs)...),
	}
	if _, err := netip.ParseAddr(u.ClientIP); err == nil {
		w.ClientIP = plain("client_ip_address", u.ClientIP)
	}
	w.UserAgent = plain("client_user_agent", u.UserAgent)
	w.FBC = plain("fbc", u.FBC)
	w.FBP = plain("fbp", u.FBP)
	w.SubscriptionID = plain("subscription_id", u.SubscriptionID)
	w.FBLoginID = plain("fb_login_id", u.FBLoginID)
	if u.LeadID != 0 {
		w.LeadID = u.LeadID
		keys = append(keys, "lead_id")
	}
	return w, keys
}

type wireCustom struct {
	Value            *float64       `json:"value,omitzero"`
	Currency         string         `json:"currency,omitzero"`
	ContentName      string         `json:"content_name,omitzero"`
	ContentCategory  string         `json:"content_category,omitzero"`
	ContentIDs       []string       `json:"content_ids,omitempty"`
	Contents         []Content      `json:"contents,omitempty"`
	ContentType      string         `json:"content_type,omitzero"`
	OrderID          string         `json:"order_id,omitzero"`
	PredictedLTV     float64        `json:"predicted_ltv,omitzero"`
	NumItems         int            `json:"num_items,omitzero"`
	SearchString     string         `json:"search_string,omitzero"`
	Status           string         `json:"status,omitzero"`
	DeliveryCategory string         `json:"delivery_category,omitzero"`
	Properties       map[string]any `json:",embed"`
}

// wireCustomOf returns custom_data, or nil when c sends nothing.
func wireCustomOf(c Custom) *wireCustom {
	w := wireCustom{
		Currency:         c.Currency,
		ContentName:      c.ContentName,
		ContentCategory:  c.ContentCategory,
		ContentIDs:       c.ContentIDs,
		Contents:         c.Contents,
		ContentType:      c.ContentType,
		OrderID:          c.OrderID,
		PredictedLTV:     c.PredictedLTV,
		NumItems:         c.NumItems,
		SearchString:     c.SearchString,
		Status:           c.Status,
		DeliveryCategory: c.DeliveryCategory,
	}
	if c.Currency != "" || c.Value != 0 {
		w.Value = &c.Value
	}
	if len(c.Properties) > 0 {
		w.Properties = c.Properties
	}
	if w.isZero() {
		return nil
	}
	return &w
}

func (w *wireCustom) isZero() bool {
	return w.Value == nil && w.Currency == "" && w.ContentName == "" && w.ContentCategory == "" &&
		len(w.ContentIDs) == 0 && len(w.Contents) == 0 && w.ContentType == "" && w.OrderID == "" &&
		w.PredictedLTV == 0 && w.NumItems == 0 && w.SearchString == "" && w.Status == "" &&
		w.DeliveryCategory == "" && len(w.Properties) == 0
}
