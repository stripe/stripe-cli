package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/keyring"
	"github.com/stripe/stripe-cli/pkg/requests"
)

func setupFeedbackTestConfig(t *testing.T, apiKey string) func() {
	t.Helper()

	originalProfile := Config.Profile

	viper.Reset()
	Config.Profile = config.Profile{
		ProfileName: "default",
		APIKey:      apiKey,
		DeviceName:  "test-device",
	}

	return func() {
		Config.Profile = originalProfile
		viper.Reset()
	}
}

func newTestFeedbackCmd(serverURL string) *feedbackCmd {
	feedbackCommand := newFeedbackCmd()
	feedbackCommand.apiBaseURL = serverURL
	return feedbackCommand
}

func runFeedback(feedbackCommand *feedbackCmd) error {
	// Downstream code expects a non-nil context.
	feedbackCommand.cmd.SetContext(context.Background())
	return feedbackCommand.runFeedbackCmd(feedbackCommand.cmd, []string{})
}

func TestFeedbackHelpCommunicatesParametersAndFeatureOptions(t *testing.T) {
	feedbackCommand := newFeedbackCmd()
	outputBuffer := new(bytes.Buffer)
	feedbackCommand.cmd.SetOut(outputBuffer)

	require.NoError(t, feedbackCommand.cmd.Help())
	output := outputBuffer.String()

	assert.True(t, strings.HasPrefix(output, "\nShare feedback on"))
	assert.True(t, strings.HasSuffix(output, "\n\n"))
	requiredFlags := []string{"--sentiment", "--message", "--context"}
	optionalFlags := []string{"--feature", "--actor", "--json"}
	previousIndex := -1
	for _, flag := range append(requiredFlags, optionalFlags...) {
		index := strings.Index(output, flag)
		require.Greater(t, index, previousIndex, "%s should appear after the preceding feedback parameter", flag)
		previousIndex = index
	}

	assert.Contains(t, feedbackCommand.cmd.Flags().Lookup("sentiment").Usage, "required")
	assert.Contains(t, feedbackCommand.cmd.Flags().Lookup("feature").Usage, "optional")
	assert.Contains(t, feedbackCommand.cmd.Flags().Lookup("feature").Usage, "see feature options below")
	assert.Contains(t, feedbackCommand.cmd.Flags().Lookup("actor").Usage, "default: agent when run by a recognized coding agent, otherwise human")
	assert.Contains(t, output, "Feature options:")
	assert.Greater(t, strings.Index(output, "Feature options:"), strings.Index(output, "Flags:"))
	assert.Contains(t, output, "apps")
	assert.Contains(t, output, "directory")
	assert.Contains(t, output, "skills")
	assert.Regexp(t, `(?m)^  \S+\s{2,}\S+\s{2,}\S+$`, output)
	assert.True(t, sort.StringsAreSorted(feedbackFeatureAreas))
}

func TestFeedbackConfig(t *testing.T) {
	const response = `{"unknown":{"enabled":true},"large":9007199254740993,"decimal":1.2300,"exponent":1e+30}`
	tests := []struct {
		name      string
		agentArgs []string
		wantQuery string
	}{
		{
			name:      "explicit agent",
			agentArgs: []string{"--ai_agent", "claude_code"},
			wantQuery: "ai_agent=claude_code",
		},
		{
			name: "omitted agent",
		},
		{
			name:      "empty agent",
			agentArgs: []string{"--ai_agent", ""},
		},
		{
			name:      "arbitrary agent is preserved and encoded",
			agentArgs: []string{"--ai_agent", " new agent/+&=? "},
			wantQuery: "ai_agent=+new+agent%2F%2B%26%3D%3F+",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Cleanup(setupFeedbackTestConfig(t, "sk_test_123456789012"))
			t.Setenv("CLAUDECODE", "1") // An omitted agent must not be autodetected.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/v1/_unstable/feedback/config", r.URL.Path)
				assert.Equal(t, testCase.wantQuery, r.URL.RawQuery)
				assert.Equal(t, "Bearer sk_test_123456789012", r.Header.Get("Authorization"))
				assert.Equal(t, requests.StripePreviewVersionHeaderValue, r.Header.Get("Stripe-Version"))
				fmt.Fprint(w, response)
			}))
			defer server.Close()

			command := newFeedbackCmd().cmd
			output := new(bytes.Buffer)
			command.SetOut(output)
			command.SetArgs(append([]string{"config", "--api-base", server.URL}, testCase.agentArgs...))
			require.NoError(t, command.Execute())
			assert.Equal(t, response+"\n", output.String())
		})
	}
}

func TestFeedbackConfigFailures(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{
			name:    "non-200 response",
			status:  http.StatusBadRequest,
			body:    `{"error":"config unavailable"}`,
			wantErr: `status 400): {"error":"config unavailable"}`,
		},
		{
			name:    "malformed JSON",
			status:  http.StatusOK,
			body:    `{"config":`,
			wantErr: "invalid JSON",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Cleanup(setupFeedbackTestConfig(t, "sk_test_123456789012"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(testCase.status)
				fmt.Fprint(w, testCase.body)
			}))
			defer server.Close()

			command := newFeedbackCmd().cmd
			output := new(bytes.Buffer)
			command.SetOut(output)
			command.SetErr(io.Discard)
			command.SilenceUsage = true
			command.SetArgs([]string{"config", "--api-base", server.URL})
			err := command.Execute()
			require.ErrorContains(t, err, testCase.wantErr)
			category, ok := errorcategory.Get(err)
			assert.True(t, ok)
			assert.Equal(t, errorcategory.API, category)
			assert.Empty(t, output.String())
		})
	}
}

func TestFeedbackConfigHelpAndArguments(t *testing.T) {
	command := newFeedbackCmd().cmd
	output := new(bytes.Buffer)
	command.SetOut(output)
	command.SetArgs([]string{"config", "--help"})
	require.NoError(t, command.Execute())
	assert.Contains(t, output.String(), "--ai_agent")
	assert.NotContains(t, output.String(), "Feature options:")
	assert.NotContains(t, output.String(), "--sentiment")
	assert.NotContains(t, output.String(), "--api-base")

	command = newFeedbackCmd().cmd
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	command.SetArgs([]string{"config", "unexpected"})
	require.Error(t, command.Execute())
}

func TestFeedbackConfigOutputError(t *testing.T) {
	t.Cleanup(setupFeedbackTestConfig(t, "sk_test_123456789012"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()

	output, err := os.CreateTemp(t.TempDir(), "output")
	require.NoError(t, err)
	require.NoError(t, output.Close())
	command := newFeedbackCmd().cmd
	command.SetOut(output)
	command.SetErr(io.Discard)
	command.SilenceUsage = true
	command.SetArgs([]string{"config", "--api-base", server.URL})
	require.ErrorIs(t, command.Execute(), os.ErrClosed)
}

func TestFeedbackConfigRejectsDisallowedAPIBase(t *testing.T) {
	t.Cleanup(setupFeedbackTestConfig(t, ""))
	command := newFeedbackCmd().cmd
	output := new(bytes.Buffer)
	command.SetOut(output)
	command.SetErr(io.Discard)
	command.SilenceUsage = true
	command.SetArgs([]string{"config", "--api-base", "https://example.com"})
	require.ErrorContains(t, command.Execute(), "invalid API base URL")
	assert.Empty(t, output.String())
}

func TestFeedbackConfigOAuthLiveContext(t *testing.T) {
	t.Cleanup(setupFeedbackTestConfig(t, ""))
	originalKeyRing := config.KeyRing
	config.KeyRing = keyring.NewMemoryStore(map[string][]byte{
		config.UATKeychainItemKey:            []byte("oak_live_1234567890"),
		config.OAuthActiveContextKeychainKey: []byte(`{"account_id":"acct_live123","livemode":true}`),
	})
	t.Cleanup(func() { config.KeyRing = originalKeyRing })
	profilesFile := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(profilesFile, []byte{}, 0o600))
	(&config.Config{LogLevel: "info", ProfilesFile: profilesFile}).InitConfig()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer oak_live_1234567890", r.Header.Get("Authorization"))
		assert.Equal(t, "acct_live123", r.Header.Get("Stripe-Context"))
		assert.Equal(t, "true", r.Header.Get("Stripe-Livemode"))
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()

	command := newFeedbackCmd().cmd
	output := new(bytes.Buffer)
	command.SetOut(output)
	command.SetArgs([]string{"config", "--api-base", server.URL})
	require.NoError(t, command.Execute())
	assert.Equal(t, "{}\n", output.String())
}

func TestFormatFeedbackFeatureAreas(t *testing.T) {
	assert.Equal(t, "  aa  cc  ee\n  bb  dd  ff", formatFeedbackFeatureAreas([]string{"aa", "bb", "cc", "dd", "ee", "ff"}))
}

func TestDefaultFeedbackActor(t *testing.T) {
	t.Run("recognized coding agent", func(t *testing.T) {
		getEnv := func(key string) string {
			if key == "CURSOR_AGENT" {
				return "1"
			}
			return ""
		}

		assert.Equal(t, "agent", defaultFeedbackActor(getEnv))
	})

	t.Run("human environment", func(t *testing.T) {
		assert.Equal(t, "human", defaultFeedbackActor(func(string) string { return "" }))
	})
}

type feedbackCase struct {
	apiKey     string
	sentiment  string
	message    string
	context    string
	feature    string
	actor      string
	jsonOutput bool
}

func validFeedbackCase() feedbackCase {
	return feedbackCase{
		apiKey:    "sk_test_123456789012",
		sentiment: "positive",
		message:   "this is a test feedback message",
		context:   "this is a test context message",
		actor:     "human",
	}
}

func (feedbackInput feedbackCase) applyTo(feedbackCommand *feedbackCmd) {
	feedbackCommand.sentiment = feedbackInput.sentiment
	feedbackCommand.message = feedbackInput.message
	feedbackCommand.context = feedbackInput.context
	feedbackCommand.feature = feedbackInput.feature
	feedbackCommand.actor = feedbackInput.actor
	feedbackCommand.jsonOutput = feedbackInput.jsonOutput
}

func TestFeedbackNonInteractiveValidation(t *testing.T) {
	tests := []struct {
		name              string
		setup             func() feedbackCase
		wantErrSubstrings []string
	}{
		{
			name: "missing required flags",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.sentiment, feedbackInput.message, feedbackInput.context, feedbackInput.actor = "", "", "", ""
				return feedbackInput
			},
			wantErrSubstrings: []string{"--sentiment", "--message", "--context"},
		},
		{
			name: "missing api key",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.apiKey = ""
				return feedbackInput
			},
		},
		{
			name: "message too short",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.message = "too short"
				return feedbackInput
			},
			wantErrSubstrings: []string{"at least 10 characters"},
		},
		{
			name: "message too long",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.message = strings.Repeat("a", feedbackMaxLen+1)
				return feedbackInput
			},
			wantErrSubstrings: []string{"at most 2000 characters"},
		},
		{
			name: "context too short",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.context = "short"
				return feedbackInput
			},
			wantErrSubstrings: []string{"context must be at least 10 characters"},
		},
		{
			name: "invalid sentiment",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.sentiment = "ecstatic"
				return feedbackInput
			},
			wantErrSubstrings: []string{"--sentiment", "not one of the allowed values"},
		},
		{
			name: "invalid feature",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.feature = "not-a-real-area"
				return feedbackInput
			},
			wantErrSubstrings: []string{"--feature", "not one of the allowed values"},
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			feedbackInput := testCase.setup()

			cleanup := setupFeedbackTestConfig(t, feedbackInput.apiKey)
			defer cleanup()

			// Nothing listens on port 1, so a bug that skipped validation and
			// actually dialed out would fail on a connection error here
			// rather than silently passing.
			feedbackCommand := newTestFeedbackCmd("http://127.0.0.1:1")
			feedbackInput.applyTo(feedbackCommand)

			err := runFeedback(feedbackCommand)
			require.Error(t, err)
			for _, wantSubstring := range testCase.wantErrSubstrings {
				assert.Contains(t, err.Error(), wantSubstring)
			}
		})
	}
}

func TestFeedbackSubmit(t *testing.T) {
	tests := []struct {
		name              string
		setup             func() feedbackCase
		handler           http.HandlerFunc
		wantErrSubstrings []string
		wantCheck         func(t *testing.T, output string)
	}{
		{
			name: "sends expected request",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.feature = "directory"
				feedbackInput.context = "testing the feedback command"
				return feedbackInput
			},
			handler: func(responseWriter http.ResponseWriter, request *http.Request) {
				assert.NoError(t, request.ParseForm())
				assert.Equal(t, "positive", request.FormValue("sentiment"))
				assert.Equal(t, "this is a test feedback message", request.FormValue("message"))
				assert.Equal(t, "cli", request.FormValue("channel"))
				assert.Equal(t, "human", request.FormValue("actor"))
				assert.Equal(t, "directory", request.FormValue("feature_area"))
				assert.Equal(t, "testing the feedback command", request.FormValue("context"))
				assert.Equal(t, "test-device", request.FormValue("device_name"))
				assert.NotEmpty(t, request.FormValue("os"))

				responseWriter.Header().Set("Content-Type", "application/json")
				responseWriter.WriteHeader(http.StatusOK)
				fmt.Fprint(responseWriter, `{"id":"pfbk_test123","success":true}`)
			},
			wantCheck: func(t *testing.T, output string) {
				assert.Equal(t, "\nThanks — feedback recorded (id: pfbk_test123)\n\n", output)
			},
		},
		{
			name: "json output",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.sentiment = "neutral"
				feedbackInput.message = "testing json output format here"
				feedbackInput.jsonOutput = true
				return feedbackInput
			},
			handler: func(responseWriter http.ResponseWriter, request *http.Request) {
				responseWriter.Header().Set("Content-Type", "application/json")
				responseWriter.WriteHeader(http.StatusOK)
				fmt.Fprint(responseWriter, `{"id":"pfbk_test456","success":true}`)
			},
			wantCheck: func(t *testing.T, output string) {
				assert.Contains(t, output, `"id":"pfbk_test456"`)
				assert.Contains(t, output, `"success":true`)
			},
		},
		{
			name: "agent actor accepted",
			setup: func() feedbackCase {
				feedbackInput := validFeedbackCase()
				feedbackInput.message = "agent submitted feedback test message"
				feedbackInput.actor = "agent"
				return feedbackInput
			},
			handler: func(responseWriter http.ResponseWriter, request *http.Request) {
				assert.NoError(t, request.ParseForm())
				assert.Equal(t, "agent", request.FormValue("actor"))

				responseWriter.Header().Set("Content-Type", "application/json")
				responseWriter.WriteHeader(http.StatusOK)
				fmt.Fprint(responseWriter, `{"id":"pfbk_test789","success":true}`)
			},
		},
		{
			name:  "server error surfaces status and body",
			setup: validFeedbackCase,
			handler: func(responseWriter http.ResponseWriter, request *http.Request) {
				responseWriter.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(responseWriter, `{"error":"invalid sentiment"}`)
			},
			wantErrSubstrings: []string{"400"},
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			// A real localhost listener, not a mock swapped in for
			// stripe.Client, so this catches request/response bugs a mock
			// would miss. Handlers use assert, not require: they run on
			// httptest's own goroutine, where require's FailNow is unsafe.
			server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, request *http.Request) {
				assert.Equal(t, "/v1/_unstable/feedback", request.URL.Path)
				assert.Equal(t, "Bearer sk_test_123456789012", request.Header.Get("Authorization"))
				assert.Equal(t, requests.StripePreviewVersionHeaderValue, request.Header.Get("Stripe-Version"))
				testCase.handler(responseWriter, request)
			}))
			defer server.Close()

			cleanup := setupFeedbackTestConfig(t, "sk_test_123456789012")
			defer cleanup()

			feedbackCommand := newTestFeedbackCmd(server.URL)
			testCase.setup().applyTo(feedbackCommand)

			outputBuffer := new(bytes.Buffer)
			feedbackCommand.cmd.SetOut(outputBuffer)

			err := runFeedback(feedbackCommand)

			if len(testCase.wantErrSubstrings) > 0 {
				require.Error(t, err)
				for _, wantSubstring := range testCase.wantErrSubstrings {
					assert.Contains(t, err.Error(), wantSubstring)
				}
				return
			}

			require.NoError(t, err)
			if testCase.wantCheck != nil {
				testCase.wantCheck(t, outputBuffer.String())
			}
		})
	}
}

func TestSanitizeText(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"trims surrounding whitespace", "  hello world  ", "hello world"},
		{"preserves internal newlines", "line one\nline two", "line one\nline two"},
		{"strips control characters", "hello\x00\x07world", "helloworld"},
		{"trims trailing newline after trimspace", "hello\n\n", "hello"},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, sanitizeText(testCase.input))
		})
	}
}

func TestValidateFeedbackMessage(t *testing.T) {
	require.Error(t, validateFeedbackMessage(""))
	require.Error(t, validateFeedbackMessage("too short"))
	require.Error(t, validateFeedbackMessage(strings.Repeat("a", feedbackMaxLen+1)))
	require.NoError(t, validateFeedbackMessage("this message is long enough"))
}

func TestValidateFeedbackContext(t *testing.T) {
	require.Error(t, validateFeedbackContext(""))
	require.Error(t, validateFeedbackContext("   "))
	require.Error(t, validateFeedbackContext("short"))
	require.Error(t, validateFeedbackContext(strings.Repeat("a", feedbackMaxLen+1)))
	require.NoError(t, validateFeedbackContext("this context is long enough"))
}

func TestFeedbackValidateSuppliedFields(t *testing.T) {
	feedbackCommand := &feedbackCmd{}

	// Nothing supplied yet: nothing to validate, so no error. Presence is
	// checked separately by missingRequiredFields.
	assert.NoError(t, feedbackCommand.validateSuppliedFields())

	for _, feature := range []string{"apps", "directory", "skills"} {
		feedbackCommand.feature = feature
		assert.NoError(t, feedbackCommand.validateSuppliedFields())
	}

	feedbackCommand.feature = "not-a-real-area"
	err := feedbackCommand.validateSuppliedFields()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--feature")
	feedbackCommand.feature = ""

	feedbackCommand.sentiment = "ecstatic"
	err = feedbackCommand.validateSuppliedFields()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--sentiment")
	feedbackCommand.sentiment = ""

	feedbackCommand.message = "too short"
	err = feedbackCommand.validateSuppliedFields()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least 10 characters")
}

func TestFeedbackMissingRequiredFields(t *testing.T) {
	feedbackCommand := &feedbackCmd{}
	validFeedbackCase().applyTo(feedbackCommand)
	assert.Empty(t, feedbackCommand.missingRequiredFields())

	feedbackCommand.actor = ""
	assert.Empty(t, feedbackCommand.missingRequiredFields())

	feedbackCommand.context = ""
	assert.Equal(t, []string{"--context"}, feedbackCommand.missingRequiredFields())

	feedbackCommand.sentiment = ""
	assert.Equal(t, []string{"--sentiment", "--context"}, feedbackCommand.missingRequiredFields())
}

func TestFeedbackRejectsDisallowedAPIBase(t *testing.T) {
	feedbackInput := validFeedbackCase()
	cleanup := setupFeedbackTestConfig(t, feedbackInput.apiKey)
	defer cleanup()

	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
	}))
	defer server.Close()

	// The allowlist accepts loopback IPs but not the name "localhost", so this
	// reaches the test server only if validation is skipped.
	feedbackCommand := newTestFeedbackCmd(strings.Replace(server.URL, "127.0.0.1", "localhost", 1))
	feedbackInput.applyTo(feedbackCommand)

	err := runFeedback(feedbackCommand)
	require.ErrorContains(t, err, "invalid API base URL")
	assert.Zero(t, requestCount)
}
