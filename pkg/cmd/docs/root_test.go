package docs_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"charm.land/glamour/v2/ansi"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cliconfig "github.com/stripe/stripe-cli/pkg/config"

	cmd "github.com/stripe/stripe-cli/pkg/cmd/docs"
	"github.com/stripe/stripe-cli/pkg/docs"
	"github.com/stripe/stripe-cli/pkg/docs/llama"
	"github.com/stripe/stripe-cli/pkg/docs/markdown"
	"github.com/stripe/stripe-cli/pkg/keyring"
	"github.com/stripe/stripe-cli/pkg/requests"
)

func TestNew(t *testing.T) {
	root := cmd.New().Root()

	assert.Equal(t, "docs <path>", root.Use)
	assert.NotEmpty(t, root.Short)
}

func TestRootParsesDocsURL(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantPath  string
		wantQuery string
	}{
		{
			name:     "full docs.stripe.com URL",
			args:     []string{"https://docs.stripe.com/connect/accounts"},
			wantPath: "/connect/accounts",
		},
		{
			name:      "full docs.stripe.com URL with query",
			args:      []string{"https://docs.stripe.com/api/customers?api_version=2024-06-30"},
			wantPath:  "/api/customers",
			wantQuery: "api_version=2024-06-30",
		},
		{
			name:     "plain path unchanged",
			args:     []string{"/payments"},
			wantPath: "/payments",
		},
		{
			name:      "plain path with query params",
			args:      []string{"payments?test=foo"},
			wantPath:  "/payments",
			wantQuery: "test=foo",
		},
		{
			name:      "absolute path with query params",
			args:      []string{"/payments?test=foo"},
			wantPath:  "/payments",
			wantQuery: "test=foo",
		},
		{
			name:     "multi-segment args joined",
			args:     []string{"connect", "accounts"},
			wantPath: "/connect/accounts",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotQuery string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotQuery = r.URL.RawQuery
				fmt.Fprint(w, "# Test\n\nContent.")
			}))
			defer server.Close()

			client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
			renderer, err := markdown.NewRenderer()
			require.NoError(t, err)

			var out bytes.Buffer
			root := cmd.New().WithOptions(
				cmd.WithClient(client),
				cmd.WithRenderer(renderer),
			).Root()
			root.SetOut(&out)
			root.SetArgs(tc.args)

			err = root.ExecuteContext(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tc.wantPath, gotPath)
			assert.Equal(t, tc.wantQuery, gotQuery)
		})
	}
}

func TestRootPrefixesPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/connect/accounts", r.URL.Path)
		fmt.Fprint(w, "# Accounts\n\nManage connected accounts.")
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	renderer, err := markdown.NewRenderer()
	require.NoError(t, err)

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithRenderer(renderer),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"connect", "accounts"})

	err = root.ExecuteContext(context.Background())
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Accounts")
}

func TestFetchPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "# Payments\n\nAccept payments with Stripe.")
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	renderer, err := markdown.NewRenderer()
	require.NoError(t, err)

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithRenderer(renderer),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"/payments"})

	err = root.ExecuteContext(context.Background())
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Payments")
}

// TestAgentDetectionDisablesTUI verifies that when an agent env var is set,
// running with no arguments prints help rather than launching the interactive
// TUI. In a real terminal (where term.IsTerminal is true) this would otherwise
// open BubbleTea; the test environment uses a bytes.Buffer so it also confirms
// no panic or hang occurs through the non-TUI code path.
func TestAgentDetectionDisablesTUI(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")

	var out bytes.Buffer
	root := cmd.New().Root()
	root.SetOut(&out)
	root.SetArgs([]string{})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Usage:", "expected help output, not TUI")
}

func TestAgentDetectionForcesNottyStyle(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "# Payments\n\nAccept **payments** with Stripe.")
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"/payments"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)

	result := out.String()
	assert.Contains(t, result, "Payments")
	assert.NotContains(t, result, "\x1b[", "should not contain ANSI escape codes when agent is detected")
}

func TestColorOffForcesNottyStyle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "# Payments\n\nAccept **payments** with Stripe.")
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	cfg := &cliconfig.Config{Color: "off"}

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithConfig(cfg),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"/payments"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)

	result := out.String()
	assert.Contains(t, result, "Payments")
	assert.NotContains(t, result, "\x1b[", "should not contain ANSI escape codes when --color=off")
}

func TestColorOnForcesColorEvenWithAgent(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "# Payments\n\nAccept **payments** with Stripe.")
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	cfg := &cliconfig.Config{Color: "on"}

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithConfig(cfg),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"/payments"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)

	result := out.String()
	assert.Contains(t, result, "Payments")
	assert.Contains(t, result, "\x1b[", "should contain ANSI escape codes when --color=on even with agent")
}

func TestColorOnUsesPaletteForBackground(t *testing.T) {
	const page = "# Payments\n\nAccept **payments** with `Stripe`."

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	render := func(isDark bool) string {
		client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
		var out bytes.Buffer
		root := cmd.New().WithOptions(
			cmd.WithClient(client),
			cmd.WithConfig(&cliconfig.Config{Color: "on"}),
			cmd.WithDarkBackground(isDark),
		).Root()
		root.SetOut(&out)
		root.SetArgs([]string{"/payments", "--no-pager"})
		require.NoError(t, root.ExecuteContext(context.Background()))
		return out.String()
	}

	expected := func(cfg ansi.StyleConfig) string {
		r, err := markdown.NewRenderer(markdown.WithStyleConfig(cfg))
		require.NoError(t, err)
		doc, err := markdown.Parse([]byte(page))
		require.NoError(t, err)
		out, err := r.Render(doc)
		require.NoError(t, err)
		return out
	}

	assert.Contains(t, render(false), expected(markdown.LightStyleConfig))
	assert.Contains(t, render(true), expected(markdown.DarkStyleConfig))
}

func TestPreRun_LoggerRespectsConfiguredLevel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "# Test\n\nContent.")
	}))
	defer server.Close()

	var logBuf bytes.Buffer
	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	renderer, err := markdown.NewRenderer()
	require.NoError(t, err)

	testLogger := log.New()
	testLogger.SetOutput(&logBuf)
	testLogger.SetLevel(log.DebugLevel)

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithRenderer(renderer),
		cmd.WithLogger(log.NewEntry(testLogger)),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"/test"})

	err = root.ExecuteContext(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, logBuf.String(), "injected debug-level logger should capture log output")
}

func TestPrefsForwardedToPageFetch(t *testing.T) {
	cfg, cleanup := setupPrefsTestConfig(t)
	defer cleanup()
	require.NoError(t, cfg.Profile.WriteConfigField("docs_prefs.lang", "ruby"))

	var gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, "# File Upload")
	}))
	defer server.Close()

	renderer, err := markdown.NewRenderer()
	require.NoError(t, err)

	root := cmd.New().WithOptions(
		cmd.WithConfig(&cliconfig.Config{Color: "off", Profile: cfg.Profile}),
		cmd.WithClient(docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))),
		cmd.WithRenderer(renderer),
	).Root()
	root.SetOut(new(bytes.Buffer))
	root.SetArgs([]string{"--non-interactive", "/file-upload"})

	require.NoError(t, root.ExecuteContext(context.Background()))
	assert.Contains(t, gotQuery, "lang=ruby")
}

func TestPrefsNotOverriddenByExistingQueryParam(t *testing.T) {
	cfg, cleanup := setupPrefsTestConfig(t)
	defer cleanup()
	require.NoError(t, cfg.Profile.WriteConfigField("docs_prefs.lang", "ruby"))

	var gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, "# Page")
	}))
	defer server.Close()

	renderer, err := markdown.NewRenderer()
	require.NoError(t, err)

	root := cmd.New().WithOptions(
		cmd.WithConfig(&cliconfig.Config{Color: "off", Profile: cfg.Profile}),
		cmd.WithClient(docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))),
		cmd.WithRenderer(renderer),
	).Root()
	root.SetOut(new(bytes.Buffer))
	root.SetArgs([]string{"--non-interactive", "/page?lang=go"})

	require.NoError(t, root.ExecuteContext(context.Background()))
	assert.Contains(t, gotQuery, "lang=go")
	assert.NotContains(t, gotQuery, "lang=ruby")
}

func TestFetchPage_Authenticated(t *testing.T) {
	var gotPath, gotAuth, gotVersion string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v2/docs/page", r.URL.Path)
		gotPath = r.URL.Query().Get("path")
		gotAuth = r.Header.Get("Authorization")
		gotVersion = r.Header.Get("Stripe-Version")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"content":"# Payments\n\nAccept payments with Stripe."}`)
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(
		docs.WithAPIBaseURL(server.URL),
		docs.WithAPIKey("sk_test_123"),
	)
	renderer, err := markdown.NewRenderer()
	require.NoError(t, err)

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithRenderer(renderer),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"--non-interactive", "/payments"})

	err = root.ExecuteContext(context.Background())
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Payments")
	assert.Equal(t, "/payments", gotPath)
	assert.Equal(t, "Bearer sk_test_123", gotAuth)
	assert.Equal(t, requests.StripeVersionHeaderValue, gotVersion)
}

func TestFetchPageContinuesWhenConfigCannotBeSecured(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	oldKeyRing := cliconfig.KeyRing
	cliconfig.KeyRing = keyring.NewMemoryStore(nil)
	t.Cleanup(func() { cliconfig.KeyRing = oldKeyRing })

	var logs bytes.Buffer
	logger := log.StandardLogger()
	oldOutput, oldLevel, oldFormatter := logger.Out, logger.GetLevel(), logger.Formatter
	log.SetOutput(&logs)
	t.Cleanup(func() {
		log.SetOutput(oldOutput)
		log.SetLevel(oldLevel)
		log.SetFormatter(oldFormatter)
	})

	dir := t.TempDir()
	target := filepath.Join(dir, "target.toml")
	original := []byte("[default]\ncolor = 'off'\n")
	require.NoError(t, os.WriteFile(target, original, 0600))
	require.NoError(t, os.Chmod(target, 0644))
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.Symlink(target, path))
	cfg := &cliconfig.Config{
		LogLevel: "info", Color: "off", ProfilesFile: path,
		Profile: cliconfig.Profile{ProfileName: "default"},
	}
	// A symlink deterministically refuses repair without relying on the UID
	// running the test. Initialization and incidental startup writes still
	// must not prevent reading documentation.
	cfg.InitConfig()
	cfg.InitConfig()
	require.NotEmpty(t, cfg.GetMachineUUID())

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "# Test documentation")
	}))
	defer server.Close()
	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithConfig(cfg),
		cmd.WithClient(docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"--non-interactive", "/test"})
	require.NoError(t, root.ExecuteContext(context.Background()))
	assert.Contains(t, out.String(), "Test documentation")
	contents, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, original, contents)
	if runtime.GOOS != "windows" {
		require.Equal(t, 1, strings.Count(logs.String(), "Could not secure config file"))
		require.Contains(t, logs.String(), path)
		require.Contains(t, logs.String(), "chmod 600")
	}
}

func TestRootCommand_NoTUI_RendersOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "# Payments\n\nAccept payments with Stripe.")
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	renderer, err := markdown.NewRenderer()
	require.NoError(t, err)

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithRenderer(renderer),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"--non-interactive", "/payments"})

	err = root.ExecuteContext(context.Background())
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Payments")
}

func TestRootCommand_NotFoundShowsLlama(t *testing.T) {
	clearAgentEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()
	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	root := cmd.New().WithOptions(cmd.WithClient(client)).Root()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"--non-interactive", "lorem-ipsum"})

	err := root.ExecuteContext(context.Background())

	require.Error(t, err)
	var notFound *cmd.PageNotFoundError
	assert.ErrorAs(t, err, &notFound)
	var statusErr interface{ HTTPStatusCode() int }
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusNotFound, statusErr.HTTPStatusCode())
	assert.True(t, root.SilenceErrors, "the llama replaces the raw error")
	// The llama speaks from beside a bubble, so each art row starts a line.
	lines := strings.Split(stderr.String(), "\n")
	for i, row := range strings.Split(llama.Art(), "\n") {
		assert.True(t, strings.HasPrefix(lines[i], row), "line %d starts with the llama", i)
	}
	assert.Contains(t, stderr.String(), "I couldn't find page '/lorem-ipsum',")
	assert.Contains(t, stderr.String(), "maybe try `stripe docs search`?")
	assert.NotContains(t, stderr.String(), "\x1b[", "no color when stderr isn't a terminal")
	assert.NotContains(t, stderr.String(), "returned 404")
	assert.Empty(t, stdout.String())
}

func TestRootCommand_NotFoundForAgentIsPlain(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv("CLAUDECODE", "1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()
	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	root := cmd.New().WithOptions(cmd.WithClient(client)).Root()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"lorem-ipsum"})

	err := root.ExecuteContext(context.Background())

	var notFound *cmd.PageNotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, "Page not found, try `stripe docs search`.\n", stderr.String())
	assert.Empty(t, stdout.String())
}

func TestRootCommand_ServerErrorKeepsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
	root := cmd.New().WithOptions(cmd.WithClient(client)).Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--non-interactive", "lorem-ipsum"})

	err := root.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.NotContains(t, out.String(), "I couldn't find page")
	assert.Contains(t, out.String(), "returned 500")
}
