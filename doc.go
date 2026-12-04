// Package metacapi sends server events to the Meta (Facebook) Conversions API (CAPI) from a
// Laravel Go application.
//
// It hashes customer data the way Meta's own server SDKs do, captures the browser Pixel's _fbp and
// _fbc cookies (including fbclid) in a middleware, shares event IDs with the Pixel for
// deduplication, and sends events at once with [Send] or in queued batches with retries with
// [Queue]. The metacapitest package records events in tests instead of sending them.
//
// Install the package with [New] in laravel.Options.Packages and set META_PIXEL_ID and
// META_CAPI_ACCESS_TOKEN. Without both, the package checks events and sends nothing.
package metacapi
