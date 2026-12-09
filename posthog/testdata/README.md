# testdata

## posthog-js-1.458.0.min.js

The PostHog browser bundle (`dist/array.js`) from the published
`posthog-js@1.458.0` npm package. Licensed under MIT by PostHog, Inc.

Why it is vendored: the e2e suite (`e2e_test.go`) runs the REAL SDK in a
real Chrome against the plugin's relay, with a fake ingestion upstream —
no network, no vendor account. Pinning the exact bundle keeps that hermetic:
the suite's assertions (flags wire shape, beacon compression, bot
detection) are tied to this version's behavior, so a floating SDK would
turn an SDK upgrade into a CI mystery instead of a deliberate refresh.

How to refresh it:

1. Download the intended release with `npm pack posthog-js@<version>` and
   extract `package/dist/array.js` into `posthog/testdata/posthog-js-<version>.min.js`.
2. Update the version in the filename and in `e2e_test.go`'s loader.
3. Delete the old file, re-run `go test -count=1 ./posthog/` and read the
   empirically-discovered request shapes from the test log if anything
   fails — a new SDK version may speak `/i/v0/e/` or a new flags shape.
