# Canary Tests

End-to-end tests that invoke the compiled Stripe CLI binary to verify real-world behavior.

## Purpose

Unlike unit tests that use Cobra's `ExecuteC()` for in-process testing, canary tests physically invoke the compiled binary. This catches issues that would only appear in the actual built artifact:

- Build/packaging problems
- Binary startup issues
- Signal handling
- Environment variable handling
- Exit code behavior

## Running Tests

### Prerequisites

1. Build the CLI binary:
   ```bash
   make build
   ```

2. Set the binary path:
   ```bash
   export STRIPE_CLI_BINARY=$(pwd)/stripe
   ```

### Offline Tests (No API Key Required)

Run tests that don't require API access:

```bash
make canary-offline
```

Or directly:

```bash
STRIPE_CLI_BINARY=$(pwd)/stripe go test -v ./canary/... -run "TestOffline"
```

### Network Tests (No API Key Required)

Run tests that reach Stripe's servers while signed out:

```bash
STRIPE_CLI_BINARY=$(pwd)/stripe go test -v -timeout 10m ./canary/... -run "TestNetwork"
```

### All Tests (Requires API Key)

Run all tests including API tests:

```bash
export STRIPE_API_KEY=sk_test_...
make canary
```

Or directly:

```bash
STRIPE_CLI_BINARY=$(pwd)/stripe STRIPE_API_KEY=sk_test_... go test -v -timeout 15m ./canary/...
```

## Test Categories

### Offline Tests (`TestOffline*`)

Tests that verify basic CLI functionality without network access:

| Test | Command | Validates |
|------|---------|-----------|
| `TestOfflineVersion` | `stripe version` | Binary runs, outputs version |
| `TestOfflineHelp` | `stripe --help` | Core commands listed |
| `TestOfflineCompletionBash` | `stripe completion --shell bash` | Bash completion generated |
| `TestOfflineCompletionZsh` | `stripe completion --shell zsh` | Zsh completion generated |
| `TestOfflineConfig` | `stripe config --list` | Config system works |
| `TestOfflineUnknownCommand` | `stripe nonexistent` | Error handling |
| `TestOfflineStatus` | `stripe status` | Status command runs |
| `TestOfflineListenHelp` | `stripe listen --help` | Listen command available |
| `TestOfflineLogsTailHelp` | `stripe logs tail --help` | Logs tail command available |
| `TestOfflineLoginHelp` | `stripe login --help` | Login command available |

### Network Tests (`TestNetwork*`)

Tests that reach Stripe's servers but don't need an API key. They exercise signed-out flows, which unit tests can't fully cover because those point commands at loopback servers:

| Test | Command | Validates |
|------|---------|-----------|
| `TestNetworkPluginInstallSignedOut` | `stripe plugin install apps` (signed out) | Signed-out plugin metadata lookup on dashboard.stripe.com and download |

### API Tests (`TestAPI*`)

Tests that require a valid Stripe test API key:

| Test | Command | Validates |
|------|---------|-----------|
| `TestAPIGetBalance` | `stripe get /v1/balance` | API auth works |
| `TestAPICreateDeleteCustomer` | `stripe post/delete /v1/customers` | Write operations |
| `TestAPITrigger` | `stripe trigger customer.created` | Fixtures work |
| `TestAPICustomersList` | `stripe customers list` | Generated commands |
| `TestAPIProductsCreate` | `stripe products create` | Resource commands |
| `TestAPIListenPrintSecret` | `stripe listen --print-secret` | Webhook listener connects |
| `TestAPIListenWithEvents` | `stripe listen --events ... --print-secret` | Event filtering works |
| `TestAPIListenForwardTo` | `stripe listen --forward-to` + trigger | Webhook forwarding end-to-end |
| `TestAPIListenOutputFormat` | `stripe listen --format JSON` + trigger | Listen shows events correctly |
| `TestAPILogsTailStartup` | `stripe logs tail` | Log streaming connects |
| `TestAPILogsTailWithFilters` | `stripe logs tail --filter-http-method POST` | Log filtering works |
| `TestAPILogsTailCapture` | `stripe logs tail --format JSON` + API call | Logs tail captures requests |
| `TestAPIConfigSetAndUseAPIKey` | `stripe config --set` + API call | Config-based auth |
| `TestAPIConfigMultipleProfiles` | `--project-name` flag | Multi-profile support |
| `TestAPIV2CoreEventsList` | `stripe v2 core events list` | V2 resource commands work |
| `TestAPIV2CoreEventDestinationsList` | `stripe v2 core event_destinations list` | V2 namespace routing |
| `TestAPIV2BillingMeterEventSessionCreate` | `stripe v2 billing meter_event_sessions create` | V2 POST with JSON body |
| `TestAPIV2RawGet` | `stripe get /v2/core/events` | Raw GET to v2 path |
| `TestAPIV2RawPost` | `stripe post /v2/billing/meter_event_session` | Raw POST to v2 path (JSON content-type) |
| `TestAPIV2TriggerMeterNoMeterFound` | `stripe trigger v1.billing.meter.no_meter_found` | V2 trigger fixtures execute |

### Scheduled Data & Analytics Tests (build tag: `data_analytics_canary`)

Tests for the CLI data/analytics commands (`stripe data metrics run`, `stripe reporting query-runs`) live in `data_reporting_test.go` and are gated behind the `data_analytics_canary` Go build tag. They **do not** run in the normal push/PR/release suite. Instead they run once a day via `.github/workflows/data-analytics-canary.yml`, which builds with `-tags data_analytics_canary` and alerts on failure via PagerDuty (`scripts/notify.sh`) rather than blocking merges or releases.

These commands wrap preview APIs (`metric_query` is Private Preview; `query_runs` is Public Preview). The live tests require the test account/runner to be enabled for those previews — without access they fail with a preview error rather than skip.

| Test | Command | Validates |
|------|---------|-----------|
| `TestOfflineDataMetricsRunHelp` | `stripe data metrics run --help` | Private Preview command help renders |
| `TestOfflineReportingHelp` | `stripe reporting --help` | Reporting command lists `query-runs` |
| `TestOfflineReportingQueryRunsHelp` | `stripe reporting query-runs --help` | `create`/`retrieve` subcommands listed |
| `TestOfflineReportingQueryRunsRetrieveHelp` | `stripe reporting query-runs retrieve --help` | Retrieve command help renders |
| `TestAPIDataMetricsRunDryRun` | `stripe data metrics run --dry-run` | Metric query request built correctly (no network call) |
| `TestAPIReportingQueryRunsCreateDryRun` | `stripe reporting query-runs create --dry-run` | Query run request built correctly (no network call) |
| `TestAPIDataMetricsRunLive` | `stripe data metrics run` | Metric query endpoint (Private Preview) |
| `TestAPIReportingQueryRunsCreateLive` | `stripe reporting query-runs create` | Query run creation (Public Preview) |
| `TestAPIReportingQueryRunsRetrieveLive` | `stripe reporting query-runs retrieve` | Query run create → retrieve round trip |

Run them locally with:

```bash
export STRIPE_CLI_BINARY=$(pwd)/stripe
export STRIPE_API_KEY=sk_test_...
go test -tags data_analytics_canary -v ./canary/... \
  -run "TestOfflineDataMetricsRunHelp|TestOfflineReporting|TestAPIDataMetricsRun|TestAPIReportingQueryRuns"
```

## Environment Variables

| Variable | Required | Description |
|----------|----------|-------------|
| `STRIPE_CLI_BINARY` | Yes | Path to the compiled stripe binary |
| `STRIPE_API_KEY` | For API tests | Stripe test API key (`sk_test_...`) |
| `STRIPE_CLI_TELEMETRY_OPTOUT` | No | Set to `1` to disable telemetry (auto-set by runner) |

## CI Integration

Canary tests run automatically in GitHub Actions:

- **Push to master**: Runs directly via `canary-test.yml`
- **Release (tag `v*`)**: Runs as a gate before release builds — all three OS builds (`build-mac`, `build-linux`, `build-windows`) depend on canary tests passing
- **Manual dispatch**: Available via the GitHub Actions UI for ad-hoc use

The workflow builds the binary for each target OS, runs offline and network tests (always, including on PRs), and runs API tests when secrets are available.

See `.github/workflows/canary-test.yml` for details.

### Manual Trigger for Reviewers

Reviewers can manually trigger canary tests via the GitHub Actions UI:

1. Go to **Actions** > **Canary Tests**
2. Click **Run workflow**
3. Select the branch to test
4. Check "Run API tests" to include API tests

This is useful when reviewing PRs from external contributors where you want to verify the code works correctly with real API calls.

## Security Model

These tests are designed to run safely in CI, including on PRs from external contributors.

### Output Sanitization

All test output is sanitized to prevent accidental exposure of secrets:

- API keys (`sk_test_*`, `sk_live_*`, `rk_*`)
- Webhook signing secrets (`whsec_*`)
- Access tokens and bearer tokens

The `testutil.SanitizeOutput()` function redacts these patterns before logging. All test helper functions (`fatalf`, `errorf`, `logSanitizedf`) use sanitization automatically.

### CI Secret Handling

- **Offline and network tests**: Always run, including on PRs (no secrets needed)
- **API tests**: Only run when secrets are available:
  - Push to master
  - Release builds (called via `workflow_call`)
  - Manual workflow_dispatch trigger

API tests do not run on PRs. Unit tests provide coverage for PR validation.

## Adding New Tests

1. Add test functions to the appropriate file:
   - `basic_test.go` - Version, help, completion tests
   - `api_test.go` - API resource tests
   - `listen_test.go` - Webhook listener tests
   - `logs_test.go` - Log streaming tests
   - `config_test.go` - Configuration tests
   - `login_test.go` - Authentication tests
   - `plugin_test.go` - Plugin install tests
   - `v2_api_test.go` - V2 resource/raw API tests
   - `data_reporting_test.go` - Data & reporting (analytics) commands; gated behind the `data_analytics_canary` build tag and run on a schedule (see above)
2. Use `TestOffline` prefix for tests without network access
   - Use `TestNetwork` prefix for tests that need network access but no API key. Clear `STRIPE_API_KEY` and set an unused `STRIPE_PROJECT_NAME` so the run stays signed out even on a machine with a stored login
3. Use `TestAPI` prefix and call `requireAPIKey(t)` for API tests
4. Use isolated config directories via `testutil.CreateTempConfigDir()`
5. **Always use sanitized logging**: Use `fatalf()`, `errorf()`, and `logSanitizedf()` instead of `t.Fatalf()`, `t.Errorf()`, and `t.Logf()`

Example:

```go
func TestOfflineNewFeature(t *testing.T) {
    runner := getRunner(t)

    result, err := runner.Run("new-command", "--flag")
    if err != nil {
        fatalf(t, "Failed to run command: %v", err)
    }

    if result.ExitCode != 0 {
        errorf(t, "Expected exit code 0, got %d", result.ExitCode)
    }
}

func TestAPINewFeature(t *testing.T) {
    runner := getRunner(t)
    requireAPIKey(t)

    runner = runner.WithEnv(map[string]string{
        "STRIPE_API_KEY": testutil.GetAPIKey(),
    })

    result, err := runner.Run("api-command")
    // Use sanitized logging for output that may contain secrets
    logSanitizedf(t, "Result: %s", result.Stdout)
}
```

## Troubleshooting

### "STRIPE_CLI_BINARY environment variable not set"

Build the binary and set the path:

```bash
make build
export STRIPE_CLI_BINARY=$(pwd)/stripe
```

### API tests skipped

Set your test API key:

```bash
export STRIPE_API_KEY=sk_test_your_key_here
```

### Tests timing out

Increase the timeout:

```bash
go test -v -timeout 30m ./canary/...
```

Or for specific tests, the runner supports custom timeouts:

```go
runner = runner.WithTimeout(2 * time.Minute)
```
