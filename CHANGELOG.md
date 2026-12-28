# Changelog

All notable changes will be documented here.

## v0.3.1 - 2026-12-27

- Queued jobs now retry Meta error 368 ("temporarily blocked for policies violations") like Meta's
  other temporary errors, with the usual `Retry-After` rules, because Meta's error table says to wait
  and retry. Before, it failed the job at once. `GraphError.Retryable()` and `Failed.Retryable` are
  now true for it.
- Documentation only: the README examples for settings, consent, proxies and delivery events show the
  `laravel.Options` field they belong in. The listener example did nothing when copied alone.

## v0.3.0 - 2026-12-27

- Requires Laravel Go `go.laravel.com v0.7.0` (was `v0.4.0`). No API change in this package. Laravel Go
  v0.6.0 renamed `Middleware.Proxies` to `Middleware.TrustedProxies`: rename it in `bootstrap/app.go`
  if you list your load balancer there.
- Requires `golang.org/x/net v0.65.0` (was `v0.64.0`) and `golang.org/x/text v0.45.0` (was `v0.44.0`).
- Documentation only: the README explains how `m.TrustedHeaders`, new in Laravel Go v0.6.0, changes the
  captured IP address, page URL and cookie domain, and says which version to use on `v0.4.0`.

## v0.2.0 - 2026-12-18

- Requires Laravel Go `go.laravel.com v0.4.0` (was `v0.2.0`). No API change in this package.
- Requires `golang.org/x/net v0.64.0` (was `v0.63.0`), which fixes GO-2026-7051 and GO-2026-7052.
- Documentation only: the README says which version to use on Laravel Go `v0.1.2` and `v0.2.0`.

## v0.1.5 - 2026-12-04

- Documentation only: the README links the Rust package.

## v0.1.4 - 2026-12-04

- Requires Laravel Go `go.laravel.com v0.2.0` (was `v0.1.2`). No API change in this package.

## v0.1.3 - 2026-12-03

- `Browser.Referrer`, sent as `referrer_url`, is now set only when the `Referer` is valid UTF-8 and
  an `http` or `https` URL with a host. User info is cut; the query and fragment are kept.
- The `_fbc` capture and `Browser.Referrer` accept a `Referer` with a `%` that starts no escape
  (`/50%off`), which browsers send as it is; `url.Parse` refused it before.

## v0.1.2 - 2026-12-03

- The `_fbc` capture reads a click ID from the `Referer` only when it is an `http` or `https` URL
  with a host, as the shared vectors now require. A relative, schemeless, `ftp:` or `mailto:`
  `Referer` was read before; browsers do not send those.
- Tests: the shared vectors gain 13 `fbclid` cookie cases (percent-encoding, a single decoding pass,
  the `Referer` forms that are read).

## v0.1.1 - 2026-12-03

- Documentation only: a package overview in `doc.go`, and the README names the Meta (Facebook)
  Conversions API (CAPI).

## v0.1.0 - 2026-12-03

- First release, for Laravel Go `v0.1.2` and Graph API `v27.0`. `Send` posts events to the Meta
  Conversions API now and `Queue` sends them from the `metacapi.send` job, in batches, with retries
  sorted by Meta's error codes. Customer data is normalised and hashed as Meta's capi-param-builder
  does at `08cf920`. A global middleware reads and writes the `_fbp` and `_fbc` cookies, with a
  consent hook. Adds the `Sent` and `Failed` events, the `metacapitest` fake and the
  `metacapi:test` command.
