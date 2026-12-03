# Contributing

Run the checks CI runs before you open a pull request: `out=$(gofmt -l .) && test -z "$out"`, `go mod tidy -diff`,
`go vet ./...`, `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...` and `go test -race -count=1 ./...`.
CI also checks that the package links no test package and that the test vectors are unchanged. The
tests use in-memory SQLite and local HTTP fakes. They need no services and no Meta account, and they
never call Meta.

- Each Go block in the README that runs on its own is also an `Example` in `example_test.go` or
  `metacapitest/example_test.go`. Change both.
- Do not edit `testdata/normalization-vectors.json`. It is shared with other implementations, and CI
  checks its digest. A normalisation change starts with a new version of that file.
- Behaviour that differs from Meta's capi-param-builder goes under "How hashing differs from Meta's
  SDK" in the README, with a test.
- Add a line to `CHANGELOG.md` under `## Unreleased`. Create that heading above the latest release if
  it is missing.
