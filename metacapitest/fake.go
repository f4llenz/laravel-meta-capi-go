// Package metacapitest replaces sending to Meta with a recorder in application tests.
package metacapitest

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/laraveltest"

	metacapi "github.com/f4llenz/laravel-meta-capi-go"
)

// Fake records the events an application hands to metacapi.Send and metacapi.Queue. Events are
// checked as the real path checks them, so an invalid event is still an error and is not recorded.
type Fake struct {
	t        testing.TB
	mu       sync.Mutex
	recorded []Recorded
}

// Recorded is one event a Fake received.
type Recorded struct {
	Event  metacapi.Event // as given, with ID, Time and ActionSource filled in; raw, not hashed
	Queued bool           // by Queue, not Send
}

// New installs a fake on the client's application and returns it. A second New on the same
// application fails t.
func New(t testing.TB, client *laraveltest.Client) *Fake {
	t.Helper()
	f := &Fake{t: t}
	if !metacapi.From(client.Context()).Fake(f) {
		t.Fatalf("metacapitest: the application already has a fake: call New once per application")
	}
	return f
}

// Record implements metacapi.Recorder. It keeps copies, so the caller's later changes do not
// reach the record.
func (f *Fake) Record(events []metacapi.Event, queued bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range events {
		f.recorded = append(f.recorded, Recorded{Event: e.Clone(), Queued: queued})
	}
}

// Events returns copies of the recorded events, in the order they arrived.
func (f *Fake) Events() []Recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Recorded, len(f.recorded))
	for i, r := range f.recorded {
		out[i] = Recorded{Event: r.Event.Clone(), Queued: r.Queued}
	}
	return out
}

// AssertSent fails the test unless an event given to Send or Queue matches.
func (f *Fake) AssertSent(match func(metacapi.Event) bool) *Fake {
	f.t.Helper()
	if f.count(match, false) == 0 {
		f.t.Errorf("metacapitest: no sent or queued event matches; recorded: %s", f.list())
	}
	return f
}

// AssertQueued fails the test unless an event given to Queue matches.
func (f *Fake) AssertQueued(match func(metacapi.Event) bool) *Fake {
	f.t.Helper()
	if f.count(match, true) == 0 {
		f.t.Errorf("metacapitest: no queued event matches; recorded: %s", f.list())
	}
	return f
}

// AssertNotSent fails the test if an event given to Send or Queue matches.
func (f *Fake) AssertNotSent(match func(metacapi.Event) bool) *Fake {
	f.t.Helper()
	if n := f.count(match, false); n > 0 {
		f.t.Errorf("metacapitest: %d sent or queued events match, want none; recorded: %s", n, f.list())
	}
	return f
}

// AssertCount fails the test unless n events were given to Send and Queue.
func (f *Fake) AssertCount(n int) *Fake {
	f.t.Helper()
	if got := len(f.Events()); got != n {
		f.t.Errorf("metacapitest: %d events recorded, want %d; recorded: %s", got, n, f.list())
	}
	return f
}

// AssertNothingSent fails the test if any event was given to Send or Queue.
func (f *Fake) AssertNothingSent() *Fake {
	f.t.Helper()
	if got := len(f.Events()); got != 0 {
		f.t.Errorf("metacapitest: %d events recorded, want none: %s", got, f.list())
	}
	return f
}

// count returns how many recorded events match, among the queued ones only when queued is set.
func (f *Fake) count(match func(metacapi.Event) bool, queued bool) int {
	n := 0
	for _, r := range f.Events() {
		if (!queued || r.Queued) && match(r.Event) {
			n++
		}
	}
	return n
}

// list names the recorded events and their IDs, for a failure message.
func (f *Fake) list() string {
	events := f.Events()
	if len(events) == 0 {
		return "none"
	}
	names := make([]string, len(events))
	for i, r := range events {
		how := "sent"
		if r.Queued {
			how = "queued"
		}
		names[i] = fmt.Sprintf("%s %s (%s)", r.Event.Name, r.Event.ID, how)
	}
	return strings.Join(names, ", ")
}

var _ metacapi.Recorder = (*Fake)(nil)
