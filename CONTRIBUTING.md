## Installation

The [Stripe CLI](https://docs.stripe.com/cli) is built using Go. Installation instructions vary slightly based on which version of `go` you have installed locally (checked using `go version`).

For `1.18.x` or greater, run the following:

1. `git clone` this repo
2. `cd stripe-cli`
3. `go get ./...`

If you're using `v1.16` (the minimum supported) or `v1.17`, run:

```sh
$ go get -v -u github.com/stripe/stripe-cli/...
$ cd go/src/github.com/stripe/stripe-cli
```

---

No matter how you installed, you can now setup the dependencies:

```sh
$ make setup
```

Once setup, run the test suite to make sure everything works as expected:

```sh
$ make test
```

You can invoke the local version of the CLI by running:

```sh
$ go run cmd/stripe/main.go
```

Optionally, you can add this to your shell profile to make running the local version a little easier. Note that this command will only work when from the `stripe-cli` directory. An absolute path to the CLI folder won't work either.
```sh
alias stripe-dev='go run cmd/stripe/main.go'
```

### Linting

To run the linter, run `make lint`.

Make sure `golangci-lint` is installed: `brew install golangci/tap/golangci-lint`

### Error categories

Assign a semantic category whenever production code creates an error. Use
`errorcategory.New` for fixed messages and `errorcategory.Errorf` for formatted
messages:

```go
return errorcategory.New(errorcategory.UserInput, "an argument is required")
return errorcategory.Errorf(errorcategory.Auth, "profile %q has no API key", profile)
```

When adding context to an existing error, continue to use `%w`. The category and
concrete error type remain available through the unwrap chain:

```go
return fmt.Errorf("loading configuration: %w", err)
```

Tests and generated files are excluded from this check. In the rare case where
no semantic category can be assigned, use `//nolint:errorcategory` with a reason.

### Tests

You can run tests with:

```sh
$ make test
```

### Offline trigger coverage report

From the repository root, compare the checked-in GA API catalog with the actual
trigger registry, including fixture aliases and automatic `v1.` aliases:

```sh
go test ./pkg/fixtures -run '^TestTriggerCoverageReport$' -count=1 -v -args -trigger-coverage-spec=../../api/openapi-spec/spec3.cli.json
```

The path is relative to `pkg/fixtures`, where Go runs the test. The report prints
the catalog version, counts and sorted missing names separately for snapshot
and thin events. It excludes preview and `*`, and compares exact names. No API
credentials or network calls are needed after Go dependencies are installed.
Missing coverage is informational and succeeds; unreadable or invalid catalogs
fail. Normal tests skip this opt-in report. Registered support does not guarantee
that executing a fixture will deliver the event.

For missing events, the report also separates reviewed candidate workflows from
unknown supportability and prints workflow IDs, API/schema evidence, existing
fixture setup patterns, and prerequisites. Candidates are offline feasibility
hypotheses, not implemented fixtures or verified delivery. Thin event conditions
are documented in the catalog; paired snapshot hypotheses have lower confidence
and need independent emission checks. No automatic prefix or resource-name
matching is used. Account entitlements, asynchronous transitions and delivery
still need validation; unknown does not mean impossible.

Maintain the small explicit assessments in
`pkg/fixtures/trigger_supportability_test.go`, with exact event names, an
event-specific schema condition, relevant POST paths and honest prerequisites.
This data stays out of the production binary. Missing or changed cited evidence
falls back to unknown; the normal tests check that the reviewed references remain
valid without imposing any event-coverage threshold.

### Releasing

To release a new version, checkout `master` and then run `make release`. It'll prompt you for a version and will then push a new tag.
