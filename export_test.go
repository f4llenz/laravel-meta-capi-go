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

// SetRandom sets the random source of one application's client.
func SetRandom(c *Client, random func() int64) { c.random = random }

// CaptureIn is the input of the cookie rule; CaptureOut is its decision.
type CaptureIn struct {
	Host, Query, Referer, FBC, FBP string
	NowMS, Random                  int64
	CookieDomain                   string
}

type CaptureOut struct {
	FBC, FBP, Domain string
	Index            int
	DomainOK         bool
	Set              [][2]string // name, value
}

// CaptureRule runs the cookie rule.
func CaptureRule(in CaptureIn) CaptureOut {
	out := captureRule(captureIn{host: in.Host, query: in.Query, referer: in.Referer, fbc: in.FBC, fbp: in.FBP, nowMS: in.NowMS, random: in.Random, cookieDomain: in.CookieDomain})
	res := CaptureOut{FBC: out.fbc, FBP: out.fbp, Domain: out.domain, Index: out.index, DomainOK: out.domainOK}
	for _, s := range out.set {
		res.Set = append(res.Set, [2]string{s.name, s.value})
	}
	return res
}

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
