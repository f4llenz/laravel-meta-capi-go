# Changelog

All notable changes will be documented here.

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
