package docs_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cliconfig "github.com/stripe/stripe-cli/pkg/config"

	cmd "github.com/stripe/stripe-cli/pkg/cmd/docs"
	"github.com/stripe/stripe-cli/pkg/docs"
)

func stripANSI(s string) string {
	re := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	return re.ReplaceAllString(s, "")
}

func TestSearchCommand(t *testing.T) {
	// Exercise human-readable output regardless of the invoking environment.
	clearAgentEnv(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/_endpoint/search", r.URL.Path)
		assert.Equal(t, "payment methods", r.URL.Query().Get("query"))

		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"hits":[{"title":"Accept a payment","url":"https://docs.stripe.com/payments/accept-a-payment"},{"title":"Payment Element","url":"https://docs.stripe.com/payments/elements"}]}`)
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"search", "payment methods"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)

	plainOutput := stripANSI(out.String())
	assert.Contains(t, plainOutput, "Accept a payment")
	assert.Contains(t, plainOutput, "stripe docs /payments/accept-a-payment")
	assert.Contains(t, plainOutput, "Payment Element")
	assert.Contains(t, plainOutput, "stripe docs /payments/elements")

	// Results should be formatted as a bullet list.
	assert.Contains(t, plainOutput, "•")

	// Each title should appear before its corresponding route.
	paymentIdx := strings.Index(plainOutput, "Accept a payment")
	routeIdx := strings.Index(plainOutput, "stripe docs /payments/accept-a-payment")
	assert.Less(t, paymentIdx, routeIdx)
}

func TestSearchCommand_AgentOutputIsPlain(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"hits":[{"title":"Accept a payment","url":"https://docs.stripe.com/payments/accept-a-payment"},{"title":"Payment Element","url":"https://docs.stripe.com/payments/elements"}]}`)
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithConfig(&cliconfig.Config{Color: "on"}),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"search", "payment methods"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)

	output := out.String()
	assert.Equal(t, "Accept a payment\nstripe docs /payments/accept-a-payment\nPayment Element\nstripe docs /payments/elements\n", output)
	assert.NotContains(t, output, "\x1b[")
	assert.NotContains(t, output, "•")
}

func TestSearchCommand_ColorOff(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"hits":[{"title":"API Keys","url":"https://docs.stripe.com/keys"}]}`)
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
		cmd.WithConfig(&cliconfig.Config{Color: "off"}),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"search", "api keys"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)

	output := out.String()
	assert.NotContains(t, output, "\x1b[", "expected no ANSI escape codes with --color off")
	assert.Contains(t, output, "API Keys")
	assert.Contains(t, output, "stripe docs /keys")
}

func TestSearchCommand_Authenticated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v2/docs/search", r.URL.Path)
		assert.Equal(t, "payment methods", r.URL.Query().Get("query"))
		assert.Equal(t, "Bearer sk_test_123", r.Header.Get("Authorization"))

		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"hits":[{"title":"Accept a payment","url":"https://docs.stripe.com/payments/accept-a-payment"}]}`)
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(
		docs.WithAPIBaseURL(server.URL),
		docs.WithAPIKey("sk_test_123"),
	)

	var out bytes.Buffer
	root := cmd.New().WithOptions(
		cmd.WithClient(client),
	).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"search", "payment methods"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)

	plainOutput := stripANSI(out.String())
	assert.Contains(t, plainOutput, "Accept a payment")
}

func TestSearchCommand_MissingQuery(t *testing.T) {
	root := cmd.New().Root()
	root.SetOut(new(bytes.Buffer))
	root.SetArgs([]string{"search"})

	err := root.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "search: missing search query argument")
}

func TestSearchCommand_MultiWordArgs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "payment methods", r.URL.Query().Get("query"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"hits":[]}`)
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))

	var out bytes.Buffer
	root := cmd.New().WithOptions(cmd.WithClient(client)).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"search", "payment", "methods"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)
}

func TestSearchCommand_NoTUI_FallsBackToHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/_endpoint/search", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"hits":[{"title":"Payments","url":"https://docs.stripe.com/payments"}]}`)
	}))
	defer server.Close()

	client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))

	var out bytes.Buffer
	root := cmd.New().WithOptions(cmd.WithClient(client)).Root()
	root.SetOut(&out)
	root.SetArgs([]string{"--non-interactive", "search", "payments"})

	err := root.ExecuteContext(context.Background())
	require.NoError(t, err)
	assert.Contains(t, stripANSI(out.String()), "Payments")
}

func TestDocsCommandsRejectDisallowedAPIBase(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
	}))
	defer server.Close()

	// The allowlist accepts loopback IPs but not the name "localhost", so this
	// reaches the test server only if validation is skipped.
	apiBase := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)

	for _, args := range [][]string{
		{"search", "webhooks"},
		{"/webhooks"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			client := docs.NewClient("test").WithOptions(docs.WithBaseURL(server.URL))
			root := cmd.New().WithOptions(cmd.WithClient(client)).Root()
			root.SetOut(&bytes.Buffer{})
			root.SetErr(&bytes.Buffer{})
			root.SetArgs(append(args, "--no-pager", "--non-interactive", "--api-base", apiBase))

			err := root.ExecuteContext(context.Background())
			require.ErrorContains(t, err, "invalid API base URL")
		})
	}
	assert.Zero(t, requestCount)
}

// clearAgentEnv unsets every variable that marks the CLI as run by an AI
// agent, so tests see human-facing output regardless of where they run.
func clearAgentEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"AI_AGENT",
		"AGENT",
		"ANTIGRAVITY_CLI_ALIAS",
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CLINE_ACTIVE",
		"CODEX_CI",
		"CODEX_INTERNAL_ORIGINATOR_OVERRIDE",
		"CODEX_SANDBOX",
		"CODEX_SANDBOX_NETWORK_DISABLED",
		"CODEX_THREAD_ID",
		"CURSOR_AGENT",
		"GEMINI_CLI",
		"GROK_AGENT",
		"GROK_SESSION_ID",
		"HERMES_AGENT",
		"OPENCLAW_SHELL",
		"OPENCODE",
		"TERM_PROGRAM",
		"KIRO_SESSION_ID",
	} {
		t.Setenv(key, "")
	}
}
