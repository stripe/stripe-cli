package canary

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stripe/stripe-cli/canary/testutil"
)

// =============================================================================
// Plugin Tests
// =============================================================================

// TestNetworkPluginInstallSignedOut installs a public plugin with no API key
// and no base URL overrides, the way a new user would. Signed out, the CLI
// fetches plugin metadata from dashboard.stripe.com rather than
// api.stripe.com. A regression in #2231 rejected that host with "invalid API
// base URL" while every unit test (which point at loopback servers) passed.
func TestNetworkPluginInstallSignedOut(t *testing.T) {
	configDir, err := testutil.CreateTempConfigDir("plugin-install")
	if err != nil {
		fatalf(t, "Failed to create temp config dir: %v", err)
	}
	defer os.RemoveAll(configDir)

	runner := getRunner(t,
		testutil.WithConfigDir(configDir),
		testutil.WithTimeout(3*time.Minute),
		testutil.WithEnv(map[string]string{
			// The API canary job exports STRIPE_API_KEY; an empty value
			// keeps this run signed out.
			"STRIPE_API_KEY": "",
			// OAuth tokens live in the OS keychain, which the isolated config
			// dir doesn't cover. A profile with no keychain entries keeps a
			// developer's own login from signing this run in.
			"STRIPE_PROJECT_NAME": "canary-signed-out",
		}),
	)

	result, err := runner.Run("plugin", "install", "apps")
	if err != nil {
		fatalf(t, "Failed to run 'stripe plugin install apps': %v", err)
	}

	output := result.Stdout + result.Stderr
	if strings.Contains(output, "invalid API base URL") || strings.Contains(output, "invalid dashboard base URL") {
		fatalf(t, "Signed-out plugin install rejected a default base URL:\n%s", output)
	}
	if result.ExitCode != 0 {
		fatalf(t, "Expected exit code 0, got %d.\nStdout: %s\nStderr: %s", result.ExitCode, result.Stdout, result.Stderr)
	}
	if !strings.Contains(result.Stdout, "installation of v") && !strings.Contains(result.Stdout, "already installed") {
		errorf(t, "Expected install confirmation, got:\nStdout: %s\nStderr: %s", result.Stdout, result.Stderr)
	}

	// The install should have recorded the plugin in the isolated config.
	config, err := os.ReadFile(filepath.Join(configDir, "stripe", "config.toml"))
	if err != nil {
		fatalf(t, "Failed to read config after install: %v", err)
	}
	if !strings.Contains(string(config), "apps") {
		errorf(t, "Expected config to list the installed apps plugin, got:\n%s", config)
	}
}
