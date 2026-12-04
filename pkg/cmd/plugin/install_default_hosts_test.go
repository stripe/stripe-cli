package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

const defaultHostsChildEnv = "STRIPE_CLI_TEST_DEFAULT_HOSTS_CHILD"

// TestRunInstallCmdSignedOutUsesDefaultHosts installs a plugin while signed
// out, without any base URL overrides, so the metadata lookup targets the real
// https://dashboard.stripe.com URL.
//
// Other install tests point --api-base at an httptest server. Every base URL
// validator accepts loopback URLs, so those tests can't notice when a real
// default host is rejected, which is how #2231 broke signed-out installs
// with "invalid API base URL" without failing any test.
//
// To keep the production URL and still answer locally, this test serves the
// fake Stripe backend on a unix socket and runs itself in a subprocess with
// STRIPE_CLI_UNIX_SOCKET set. pkg/stripe reads that variable once at package
// init, so it can't be set from within this process. Over the socket, https
// URLs are sent as plain HTTP, and the server sees the real Host header.
//
// The plugin binary download doesn't use the Stripe client, so it is served
// from an ordinary loopback server.
func TestRunInstallCmdSignedOutUsesDefaultHosts(t *testing.T) {
	if os.Getenv(defaultHostsChildEnv) == "1" {
		runSignedOutInstallWithDefaultHosts(t)
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("uses a unix socket; the base URL validation under test is platform-independent")
	}

	binaryContent := []byte("not a real plugin binary")
	sum := sha256.Sum256(binaryContent)
	manifest := fmt.Sprintf(`[[Plugin]]
  Shortname = "appA"
  Shortdesc = "App A"
  Binary = "stripe-cli-app-a"
  MagicCookieValue = "APP-A-COOKIE"

  [[Plugin.Release]]
    Arch = "%s"
    OS = "%s"
    Version = "2.0.1"
    Sum = "%s"
`, runtime.GOARCH, runtime.GOOS, hex.EncodeToString(sum[:]))

	artifactServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(binaryContent)
	}))
	defer artifactServer.Close()
	binaryURL := artifactServer.URL + "/appA/2.0.1/stripe-cli-app-a"

	var mu sync.Mutex
	var received []string
	stripeServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		received = append(received, r.Host+r.URL.Path)
		mu.Unlock()

		if r.Host != "dashboard.stripe.com" || r.URL.Path != "/ajax/stripecli/plugins_metadata" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, err := json.Marshal(requests.PluginMetadata{
			BinaryURL:      binaryURL,
			PluginManifest: manifest,
		})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	// macOS limits unix socket paths to 104 bytes, which t.TempDir() can exceed.
	socketDir, err := os.MkdirTemp("", "stripe-cli-sock")
	require.NoError(t, err)
	defer os.RemoveAll(socketDir)
	listener, err := net.Listen("unix", socketDir+"/s")
	require.NoError(t, err)
	stripeServer.Listener.Close()
	stripeServer.Listener = listener
	stripeServer.Start()
	defer stripeServer.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestRunInstallCmdSignedOutUsesDefaultHosts$", "-test.v")
	cmd.Env = append(childEnv(),
		defaultHostsChildEnv+"=1",
		"STRIPE_CLI_UNIX_SOCKET="+listener.Addr().String(),
		"STRIPE_CLI_TELEMETRY_OPTOUT=1",
	)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "signed-out install failed:\n%s", output)

	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, received, "dashboard.stripe.com/ajax/stripecli/plugins_metadata",
		"subprocess output:\n%s", output)
}

// childEnv returns the current environment without variables that would
// sign the subprocess in or redirect its requests.
func childEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "STRIPE_API_KEY", "STRIPE_DEVICE_NAME", "STRIPE_CLI_UNIX_SOCKET",
			"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy":
			continue
		}
		env = append(env, kv)
	}
	return env
}

func runSignedOutInstallWithDefaultHosts(t *testing.T) {
	cfg, fs, cleanup := setupPluginCommandTest(t)
	defer cleanup()
	cfg.Profile.APIKey = ""
	cfg.Profile.AccountID = ""

	ic := NewInstallCmd(cfg)
	ic.fs = fs
	// Deliberately leave the base URL flags at their defaults.
	require.Equal(t, stripe.DefaultAPIBaseURL, ic.apiBaseURL)
	require.Empty(t, ic.dashboardBaseURL)
	ic.stdinIsTerminal = func() bool { return false }
	ic.lookupEnvFn = func(string) string { return "" }
	ic.loginFn = func(context.Context) error { t.Fatal("unexpected login"); return nil }
	ic.Cmd.SetIn(failOnRead{t})
	ic.Cmd.SetContext(context.Background())

	require.NoError(t, ic.runInstallCmd(ic.Cmd, []string{"appA"}))
	require.Equal(t, []string{"appA"}, cfg.GetInstalledPlugins())
}
