package metacapi

import "context"

// Test access to unexported names.
var (
	States    = states
	Countries = countries
	Genders   = genders

	// NormalizeIn and HashIn are Normalize and Hash with the current year given.
	NormalizeIn = normalize
	HashIn      = hash

	MessageSize = messageSize
)

// SetEndpoint points one application's client at another origin, such as a loopback server.
func SetEndpoint(c *Client, endpoint string) { c.endpoint = endpoint }

// Class names the class of an error: throttle, retry or permanent.
func Class(err error) string {
	return [...]string{classPermanent: "permanent", classRetry: "retry", classThrottle: "throttle"}[classOf(err)]
}

// Prepared is one event as Send and Queue hand it on.
type Prepared struct {
	Event   Event
	Data    string
	Expires int64
	Size    int
}

// Prepare checks, copies and encodes events as Send and Queue do.
func Prepare(ctx context.Context, events ...Event) ([]Prepared, error) {
	ps, err := prepare(ctx, events)
	if err != nil {
		return nil, err
	}
	out := make([]Prepared, len(ps))
	for i, p := range ps {
		out[i] = Prepared{Event: p.event, Data: string(p.data), Expires: p.expires, Size: p.size}
	}
	return out, nil
}
