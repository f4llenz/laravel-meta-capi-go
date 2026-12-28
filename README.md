# Meta Conversions API for Laravel Go

[![Latest version](https://img.shields.io/github/v/release/f4llenz/laravel-meta-capi-go?style=flat-square)](https://github.com/f4llenz/laravel-meta-capi-go/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/f4llenz/laravel-meta-capi-go/ci.yml?branch=main&label=tests&style=flat-square)](https://github.com/f4llenz/laravel-meta-capi-go/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/f4llenz/laravel-meta-capi-go.svg)](https://pkg.go.dev/github.com/f4llenz/laravel-meta-capi-go)

Send server events to the [Meta (Facebook) Conversions API](https://developers.facebook.com/docs/marketing-api/conversions-api)
(CAPI) from a [Laravel Go](https://laravel.com/go) application. The package hashes customer data the way
Meta's own server SDKs do, reads and writes the Pixel's `_fbp` and `_fbc` cookies, sends events in
queued batches with retries, and has a fake for your tests.

This is a v0 package, and so is Laravel Go: the API can change before v1.0. For Laravel Rust, see
[laravel-meta-capi-rust](https://github.com/f4llenz/laravel-meta-capi-rust). Both packages pass the
same normalisation test vectors.

A purchase, queued from a handler:

```go
e := metacapi.BrowserOf(r).Event(metacapi.Purchase)
e.ID = order.EventID // the ID the Pixel sent for the same purchase
e.User.Email = order.Email
e.Custom.Value, e.Custom.Currency = order.Total, "EUR"
if err := metacapi.Queue(r, e); err != nil {
	return web.Fail(err)
}
```

[Installation](#installation) · [Settings](#settings) · [Sending events](#sending-events) ·
[Customer data](#customer-data) · [Browser cookies](#browser-cookies) ·
[Deduplication with the Pixel](#deduplication-with-the-pixel) · [Queued jobs](#queued-jobs) ·
[Errors and retries](#errors-and-retries) · [Testing](#testing) ·
[How hashing differs from Meta's SDK](#how-hashing-differs-from-metas-sdk) · [Not included](#not-included)

## Installation

Requires Go 1.27 or newer. Built and tested with Laravel Go `go.laravel.com v0.7.0`.

```sh
go get github.com/f4llenz/laravel-meta-capi-go
```

On Laravel Go `v0.1.2`, use v0.1.3: `go get github.com/f4llenz/laravel-meta-capi-go@v0.1.3`. On
`v0.2.0`, use v0.1.5: `go get github.com/f4llenz/laravel-meta-capi-go@v0.1.5`. On `v0.4.0`, use
v0.2.0: `go get github.com/f4llenz/laravel-meta-capi-go@v0.2.0`. Later versions require
`go.laravel.com v0.7.0`.

The package name is `metacapi`. Install it in `bootstrap/app.go`:

```go
import (
	metacapi "github.com/f4llenz/laravel-meta-capi-go"
	laravel "go.laravel.com"
)

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{metacapi.New()},
	}
}
```

Then set your dataset ID and access token:

```sh
META_PIXEL_ID=1234567890
META_CAPI_ACCESS_TOKEN=EAA...
```

Without both, the package is off: it checks every event and sends nothing. Local runs and CI need
no account. Check the credentials with [`metacapi:test`](#the-metacapitest-command).

## Settings

| Environment | `Config` field | Default | |
| --- | --- | --- | --- |
| `META_PIXEL_ID` | `PixelID` | | The dataset (pixel) ID. Digits only. |
| `META_CAPI_ACCESS_TOKEN` | `AccessToken` | | Set both credentials, or neither. One without the other stops the application at startup. |
| `META_GRAPH_VERSION` | `APIVersion` | `v27.0` | The Graph API version, such as `v27.0`. |
| `META_CAPI_TEST_EVENT_CODE` | `TestEventCode` | | Sent with every request when set. Meta shows such events on the Test events tab. |
| `META_CAPI_ENABLED` | `Enabled` | `true` | The kill switch. See [Queued jobs](#queued-jobs) for what it keeps. |
| `META_CAPI_QUEUE_CONNECTION` | `Connection` | the default connection | The queue connection of queued events. |
| `META_CAPI_QUEUE` | `Queue` | the connection's queue | The queue of queued events. |
| `META_CAPI_BATCH_SIZE` | `BatchSize` | `500` | The most events in one request or job, 1 to 1000. |
| | `Tries` | `5` | How many times a queued job runs before it fails. |
| | `Backoff` | `10s, 1m, 5m, 30m` | The wait before each retry. The last entry repeats. |
| | `Timeout` | `10s` | The limit of one request to Meta, 1s to 30s. |
| `META_CAPI_CAPTURE` | `Capture` | `true` | Install the cookie middleware. |
| `META_CAPI_COOKIE_DOMAIN` | `CookieDomain` | the registrable domain | The `Domain` of the cookies the middleware writes. |
| | `Consent` | | A function that says whether a request may be captured. |

Change settings in code with a function given to `New`. It runs after the environment is read. This
example and the later ones that start with `laravel.Options` show only the fields they set: merge
them into the options that `bootstrap/app.go` returns, and keep one `metacapi.New`.

```go
laravel.Options{
	Packages: []laravel.Package{metacapi.New(func(cfg *metacapi.Config) {
		cfg.Queue = "meta"
		cfg.Tries = 3
		cfg.Backoff = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute}
	})},
}
```

A wrong value stops the application at startup with a message that names the setting.
`metacapi.From(ctx).Config()` returns a copy of the settings in use.

## Sending events

`Queue` pushes events onto the queue. A worker sends them in batches, with retries. Use it from
handlers:

```go
func Register(r *web.Request) *web.Response {
	e := metacapi.BrowserOf(r).Event(metacapi.CompleteRegistration)
	e.User.Email = r.FormValue("email")
	e.User.ExternalID = "user-42"
	if err := metacapi.Queue(r, e); err != nil {
		return web.Fail(err)
	}
	return web.Text("Welcome")
}
```

`Send` posts the events now and returns Meta's answer as an error. Use it from jobs and commands:

```go
err := metacapi.Send(ctx, metacapi.Event{
	Name:         metacapi.Purchase,
	ID:           "order-1001",
	Time:         paidAt,
	ActionSource: metacapi.SourcePhysicalStore,
	User:         metacapi.User{Email: "zelda@example.org", Phone: "+447700900123"},
	Custom:       metacapi.Custom{Value: 49.95, Currency: "EUR", OrderID: "1001"},
})
```

Both check every event before anything leaves the call. An invalid event is a
`*metacapi.EventError`, and nothing is sent or queued. These are the checks:

- `Name` is set. Use a constant such as `metacapi.Purchase`, or your own name.
- `ActionSource` is empty (it means website) or one of the `metacapi.Source…` constants. `app` and
  `business_messaging` are not supported.
- `Time` is at most 7 days old, or 62 days for `SourcePhysicalStore`. A zero `Time` means now.
- A website event has `SourceURL` and `User.UserAgent`.
- Some customer data is left after normalisation, and it is not only one of Meta's weak sets:
  location, gender and user agent; date of birth and user agent; a first or last name and gender.
- `Currency`, when set, is three letters. A `Purchase` has one. `value` is sent whenever a currency
  is set, so a free order sends `0`.
- `Custom.Properties` holds only JSON values: `nil`, `bool`, `string`, numbers, `[]any` and
  `map[string]any`, at most 32 levels deep. No key repeats a `Custom` field's name.
- The event fits in a queue message (768 KiB).

A value that cannot be normalised, such as an email without `@`, is left out without an error.

`Send` and `Queue` split the events into requests or jobs of at most `BatchSize` events and 768 KiB.
`Send` returns the first request's error; the requests before it stay sent.

**Event IDs.** Every event has an `event_id`. When you leave `ID` empty, the call makes one, and it
exists only inside that call. If you may repeat a call after an error, set `ID` yourself. Then Meta
drops the events it already received. With generated IDs the repeat sends them twice.
`metacapi.NewEventID()` makes a random ID.

**Database transactions.** Inside `db.Transaction`, use `Queue`: the framework pushes the jobs after
the commit. `Send` works there too, but the framework holds `Sent` listeners until the commit, so a
listener's error never reaches the caller.

**HTTP client.** Requests go through the application's HTTP client, so its hooks, extra headers and
query values apply. Three of its settings do not: the package always sends a form body with its own
`Content-Type`, makes one attempt per request (retries belong to the queue), and follows no
redirect. The access token is sent in the body, never in the URL.

## Customer data

These `User` fields are normalised and hashed with SHA-256 before anything leaves `Send` or
`Queue`. `Emails`, `Phones` and `ExternalIDs` add more values; duplicates are dropped.

| Field | Key | Normalised as |
| --- | --- | --- |
| `Email` | `em` | lowercase, trimmed, must look like an address |
| `Phone` | `ph` | digits only, leading zeros removed |
| `FirstName`, `LastName` | `fn`, `ln` | lowercase, no spaces or punctuation |
| `DateOfBirth` | `db` | `YYYYMMDD`, read from a date such as `01/15/1990` |
| `Gender` | `ge` | `m` or `f` |
| `City` | `ct` | lowercase letters `a`–`z` and digits, starting with a letter |
| `State`, `Country` | `st`, `country` | a two-letter code, or a name Meta's SDK knows |
| `Zip` | `zp` | lowercase, up to the first `-`, at least two characters |
| `ExternalID` | `external_id` | lowercase, no spaces |

A value that already is a SHA-256 or MD5 hex digest is sent lowercased and not hashed again. A
digest that Meta's SDK has marked with its own suffix is sent as it is. A 32-character hex external
ID, such as a UUID without dashes, counts as a digest.

`ClientIP`, `UserAgent`, `FBC`, `FBP`, `SubscriptionID`, `FBLoginID` and `LeadID` are sent as given.
An IP address that does not parse is left out.

`metacapi.Hash` gives the value that is sent, for an application that stores hashes instead of raw
data. `metacapi.Normalize` gives the text that is hashed, to debug a low match rate.

```go
wire, ok := metacapi.Hash(metacapi.FieldEmail, "  Zelda@Example.org ")
```

**Phone numbers.** No country code is added: the event does not say which country to assume. Pass
numbers in E.164, such as `+447700900123`, to both the Pixel and the server. The Pixel may add a
country code from the browser's locale, and then the hashes differ. A trunk zero inside a number
(`+44 (0)20 …`) and extension digits are kept. [laravel-phone-go](https://github.com/f4llenz/laravel-phone-go)
normalises numbers to E.164.

## Browser cookies

The Pixel keeps its browser ID in `_fbp` and the last ad click in `_fbc`. A global middleware reads
both cookies and the request's IP, user agent, URL and referrer. The referrer is kept only when the
`Referer` is an `http` or `https` URL with a host; user info is cut, and the query and fragment are
kept. Handlers read them with
`metacapi.BrowserOf(r)`, not with `r.Cookie`. The `web` group decrypts cookies and drops the
Pixel's plain ones before a handler sees them.

`BrowserOf(r).Event(name)` gives a website event with those values filled in. `Browser` is plain
data, so you can store it with an order and send the event later.

The middleware also writes the cookies, as Meta's SDK does. It creates `_fbp` when it is missing,
and creates or replaces `_fbc` when a URL carries a new `fbclid`. It writes cookies only:

- while sending is enabled,
- on `GET` requests whose `Accept` header contains `text/html`, so assets, API calls and XHR get none,
- when `CookieDomain`, if set, covers the request's host.

The cookies last 90 days, with `Path=/` and `SameSite=Lax`. They are not `HttpOnly`, because the
Pixel reads them, and they are not encrypted. `Secure` follows your session settings. `Domain` is
the host's registrable domain, such as `example.com` for `shop.example.com`, or the host itself
when it has none (`localhost`, an IP address). An IPv6 host gets no `Domain`.

**Consent.** You decide whether a visitor may be tracked. Give `Consent` a function. When it returns
false, the request is not captured: no cookie is read or written, and `BrowserOf` returns a zero
`Browser`. The hook only governs capture. `Send` and `Queue` send whatever you give them, so check
consent before you call them too.

```go
laravel.Options{
	Packages: []laravel.Package{metacapi.New(func(cfg *metacapi.Config) {
		cfg.Consent = func(r *web.Request) bool { return r.CookieValue("consent") == "marketing" }
	})},
}
```

The function runs before sessions and before cookies are decrypted. It can read headers and plain
cookies: one your cookie banner sets in JavaScript, or one listed in `EncryptCookies.Except`:

```go
laravel.Options{
	Middleware: func(m *laravel.Middleware, _ *config.Config) {
		m.Web.Replace(middleware.EncryptCookies{Except: []string{"consent"}})
	},
}
```

A consent cookie that a `web` route sets is encrypted, and the function cannot read it.

**Proxies.** `Browser.IP` comes from `r.IP()`. Behind a load balancer, list it in
`m.TrustedProxies` (`m.Proxies` before Laravel Go v0.6.0), or every event carries the proxy's
address. `"*"` trusts only the proxy that calls the application: behind more than one proxy, list
each one by address or network. On Laravel Cloud, `"*"` is the default.

Laravel accepts every `X-Forwarded-*` header from a trusted proxy unless you set
`m.TrustedHeaders`. If you set it, include `X-Forwarded-For`, or every event carries the proxy's
address again. Include `X-Forwarded-Proto` if the proxy calls the application over plain HTTP, or
`Browser.URL` starts with `http://`. `X-Forwarded-Host` replaces the request's host, which
`Browser.URL` and the cookies' default `Domain` come from. Leave it out if your proxy passes it on
as the visitor sent it:

```go
laravel.Options{
	Middleware: func(m *laravel.Middleware, _ *config.Config) {
		m.TrustedProxies = []string{"10.0.0.0/8"}
		m.TrustedHeaders = []string{"X-Forwarded-For", "X-Forwarded-Proto"}
	},
}
```

**Cached pages.** A page response that creates `_fbp` carries a `Set-Cookie` header. If a shared
cache stores HTML pages, exclude such responses from the cache. `META_CAPI_CAPTURE=false` removes
the middleware, so `BrowserOf` is then empty: use it only when your handlers fill `SourceURL`,
`User.UserAgent` and the other browser fields of website events themselves.

**Website events without a user agent.** A website event needs `User.UserAgent`. With consent
refused, `BrowserOf` is empty and such an event fails the checks. Do not send it.

## Deduplication with the Pixel

When the Pixel and the server report the same event, give both the same event ID. Meta keeps one.

```go
func Checkout(r *web.Request) *web.Response {
	id := metacapi.NewEventID()
	e := metacapi.BrowserOf(r).Event(metacapi.InitiateCheckout)
	e.ID = id
	if err := metacapi.Queue(r, e); err != nil {
		return web.Fail(err)
	}
	return web.View("checkout", map[string]any{"EventID": id})
}
```

```html
<script>
  fbq('track', 'InitiateCheckout', {}, {eventID: '{{.EventID}}'});
</script>
```

## Queued jobs

`Queue` pushes one `metacapi.send` job per batch. The job holds the finished events: hashed
customer data, and what Meta wants unhashed (IP address, user agent, `fbp`, `fbc`, the page and
referrer URLs, and custom data). It holds no raw email, phone or name, no access token and no test
event code. The token and the code are read when the job runs, so a new token applies to queued
jobs.

`SourceURL` is sent and stored as captured, query string included. Overwrite it if the query string
can hold personal data.

Failed jobs stay in the `failed_jobs` table with their events. Prune them: `queue:flush --hours=720`
deletes those older than 30 days, and `queue:forget <id>` deletes one.

**Events that age out.** An event can pass the 7-day check when queued and be too old when a retry
runs. Meta would then refuse the whole request. The job drops such events, logs a warning,
dispatches `Failed` with `Expired` set for them, and sends the rest.

**The sync connection.** On `sync`, each job runs once, inside the `Queue` call. There are no
retries and no `failed_jobs` row: Meta's error is returned by `Queue`. Inside `db.Transaction` the
job runs at the commit, `Queue` returns nil, and the framework reports a failure.

**The kill switch.** With `META_CAPI_ENABLED=false`, `Send` and `Queue` still check events and send
nothing, and queued jobs fail with `metacapi.ErrDisabled`. With failed-job storage they stay in
`failed_jobs`, and `queue:retry` sends them once you turn sending back on. Without that storage, or
on `sync`, they are kept nowhere. Request handling does not change: `BrowserOf` still works.

**SQS.** SQS refuses a message over 1 MiB. Each job's events take at most 768 KiB of it, counted as
SQS sees them, quotes and backslashes escaped. The rest leaves room for the job's own fields and
your log context. `SQS_OVERFLOW_ENABLED` moves larger messages into the cache; one event over 768
KiB is still an error.

## Errors and retries

An error answer from Meta is a `*metacapi.GraphError` with Meta's status, code, subcode, type,
messages and trace ID. Its `Error()` text holds the three numbers only, such as
`metacapi: Meta answered 400 (code 100, subcode 2804019)`. Meta's messages can repeat what the
request carried, so they stay in the fields and out of logs and `failed_jobs`.

A 2xx answer must confirm every event in `events_received`. Otherwise the error wraps
`metacapi.ErrNotReceived` and is retried. Connection errors and timeouts are a
`*httpclient.ConnectionError` and are retried too.

A redirect is not followed. One with a readable `Location` is a `*GraphError` with its 3xx status.
One whose `Location` cannot be read is a plain error, which fails at once. The error does not
quote the `Location`, because it can echo the request and its access token. With debug logging on,
the framework's own log line for the request still shows it; the package cannot change that line.

Each answer is sorted by the first row that matches:

| Order | Answer | Class | The queued job |
| --- | --- | --- | --- |
| 1 | HTTP 429, or code 4, 17, 32, 341, 613 or 80000–80014 | throttle | released for the longest of `Retry-After`, the backoff and one minute |
| 2 | code 190, 102, 10, 200–299 or 100 | permanent | fails at once |
| 3 | `is_transient`, code 1, 2 or 368, HTTP 5xx or 408 | retry | with `Retry-After`, released for the longer of it and the backoff; else retried with the backoff |
| 4 | anything else | permanent | fails at once |

`Throttled()` and `Retryable()` report the class. `RetryAfter` is the wait Meta asked for in its
`Retry-After` header, given in seconds or as a date. Code 368 ("temporarily blocked for policies
violations") is retried because Meta's
[error table](https://developers.facebook.com/docs/graph-api/guides/error-handling) says to wait and
retry. A block can outlast the job's tries; the job then fails with Meta's error. Codes 80000–80014
count as one family of rate limits, which is this package's choice.

A release waits at most one hour, even when Meta asks for more. The job then runs again and is
released again if Meta still refuses. Releases count toward `Tries`. On the last try the job
fails with Meta's error.

**Delivery events.** The package dispatches `metacapi.Sent` after each request Meta accepts, and
`metacapi.Failed` when a job fails for good or drops expired events. Both carry the event IDs and,
when Meta gave one, its trace ID. Add a listener in `bootstrap/app.go` to record delivery per order:

```go
laravel.Options{
	Listeners: []laravel.Listener{
		laravel.Listen(func(ctx context.Context, e metacapi.Sent) error {
			return orders.MarkTracked(ctx, e.EventIDs)
		}),
	},
}
```

A listener can run more than once for the same events, so make it idempotent. Its error never
changes a delivery: the job reports it and succeeds, and `Send` returns a `*metacapi.DispatchError`
that says the events were sent. When a later request of the same `Send` call fails, `Send` returns
that error joined with the `*metacapi.DispatchError`: check for a `*metacapi.DispatchError` on its own
(`err.(*metacapi.DispatchError)`), not with `errors.As`, before you treat the call as sent.

## Testing

`metacapitest.New` replaces sending with a recorder. Events are still checked, so an invalid event
still fails. Nothing reaches Meta and no job is pushed:

```go
func TestCheckoutTracksThePurchase(t *testing.T) {
	client := laraveltest.New(t, bootstrap.Options())
	meta := metacapitest.New(t, client)

	client.WithHeader("User-Agent", "Mozilla/5.0").Post("/checkout", form).AssertRedirect("/thanks")

	meta.AssertQueued(func(e metacapi.Event) bool {
		return e.Name == metacapi.Purchase && e.User.Email == "zelda@example.org"
	}).AssertCount(1)
}
```

`laraveltest` sends no `User-Agent`, and a website event needs one. Set it with
`client.WithHeader("User-Agent", …)`. The fake works without credentials. Records hold raw values;
call `metacapi.Hash` to compare a hash. `Events()` returns copies of everything recorded, and
`AssertSent`, `AssertNotSent` and `AssertNothingSent` check sent and queued events together.

### The `metacapi:test` command

```sh
go run . metacapi:test
```

It sends one `PageView` event from `APP_URL` with `META_CAPI_TEST_EVENT_CODE` and prints how many
events Meta received and the trace ID. It refuses to run without a test event code. Test events
count as real events in the dataset.

## How hashing differs from Meta's SDK

The rules follow Meta's parameter builder
([facebook/capi-param-builder](https://github.com/facebook/capi-param-builder) at `08cf920`), through
which Meta's PHP business SDK 27.0.0 hashes customer data. Its Node and PHP packages differ in a few
places; where they do, this package picks one per rule. The test vectors in `testdata/` record each
case with both results.

- **State and country.** A two-letter code or an exact name from the builder's tables. Anything
  else is left out. The builder guesses instead, and its guesses are wrong hashes: `Nederland`
  becomes `ne` (Niger), `UAE` becomes `ua` (Ukraine).
- **Whitespace and email.** JavaScript's whitespace set and email pattern, as in the Node package.
  The PHP package trims ASCII only and checks emails differently.
- **Lengths.** Counted in code points, as in the PHP package. This decides the two-character zip
  minimum and the suffix of an already hashed value.
- **Date of birth.** The year bound (1800 to next year) uses the UTC year, not the server's.
- **Output.** The plain 64-character digest. The builder adds a suffix that names its own version.
- **Cookies.** No suffix is written. A click ID must match `^[A-Za-z0-9_-]{1,1000}$`, and click IDs
  are compared as text (`1` is not `001`). Cookies are written on page requests only.

Meta's documentation page and the builder disagree in places. The builder wins, because Meta's
server SDKs send its values: a zip keeps inner spaces (`m1 1ae`), a city drops letters outside
A–Z (`São Paulo` becomes `sopaulo`), and `California`, `Ontario` and `United States` become `ca`,
`on` and `us`.

Lowercasing is Unicode's, as JavaScript's `toLowerCase()`. There is no Unicode normalisation. A
value that is not valid UTF-8 is left out.

## Not included

- The Marketing API, and other platforms' conversion APIs.
- `app` and `business_messaging` events, `app_data` and messaging identifiers.
- More than one pixel per application.
- The Pixel script and view helpers. Use the snippet above.
- `partner_agent`, `namespace_id` and the offline upload fields.
- Finding the bad event in a refused batch. Invalid events are refused before sending, and `Failed`
  lists the batch's IDs.

## Contributing

See [CONTRIBUTING](CONTRIBUTING.md). To report a vulnerability, see [SECURITY](SECURITY.md).

## Changelog

See [CHANGELOG](CHANGELOG.md).

## Credits

- Meta's [capi-param-builder](https://github.com/facebook/capi-param-builder) defines the
  normalisation and cookie rules this package follows. Its state, country and gender tables are
  used here under the Meta Platform License.
- [esign/laravel-conversions-api](https://github.com/esign/laravel-conversions-api) showed how to
  take the browser's values from the request and share one event ID with the Pixel.

## License

MIT. See [License File](LICENSE.md).

`tables.go` and `testdata/normalization-vectors.json` contain data derived from Meta's
capi-param-builder and are covered by the Meta Platform License. See
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES.md).
