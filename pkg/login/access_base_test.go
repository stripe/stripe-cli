package login

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateAccessBaseURL_AllowsExactProdAndQAOrigins(t *testing.T) {
	assert.NoError(t, ValidateAccessBaseURL(DefaultAccessBaseURL))
	assert.NoError(t, ValidateAccessBaseURL(QAAccessBaseURL))
}

func TestValidateAccessBaseURL_RejectsArbitraryBases(t *testing.T) {
	cases := map[string]string{
		"http scheme":             "http://access.stripe.com",
		"userinfo":                "https://attacker@access.stripe.com",
		"unexpected port":         "https://access.stripe.com:8443",
		"path suffix":             "https://access.stripe.com/../attacker.com",
		"query string":            "https://access.stripe.com?redirect=evil.com",
		"fragment":                "https://access.stripe.com#evil.com",
		"lookalike host suffix":   "https://access.stripe.com.evil.com",
		"lookalike host prefix":   "https://evil-access.stripe.com",
		"arbitrary attacker host": "https://evil.example.com",
		"trailing slash":          "https://access.stripe.com/",
		"empty string":            "",
		"local dev override":      "http://localhost:8080",
		"qa lookalike":            "https://qa-access.stripe.com.evil.com",
	}

	for name, base := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, ValidateAccessBaseURL(base))
		})
	}
}

func TestValidateBrowserURL_AllowsMatchingAccessSrvOrDashboardHost(t *testing.T) {
	// Device-code verification URIs are hosted on access-srv itself.
	assert.NoError(t, validateBrowserURL("https://access.stripe.com/stripecli/oauth2/device", DefaultAccessBaseURL))
	assert.NoError(t, validateBrowserURL("https://qa-access.stripe.com/stripecli/oauth2/device", QAAccessBaseURL))
	// Reauthentication URIs are hosted on the dashboard.
	assert.NoError(t, validateBrowserURL("https://dashboard.stripe.com/verify", DefaultAccessBaseURL))
	assert.NoError(t, validateBrowserURL("https://qa-dashboard.stripe.com/verify", QAAccessBaseURL))
}

func TestValidateBrowserURL_RejectsMismatchedOrUntrustedURLs(t *testing.T) {
	cases := map[string]struct {
		url           string
		accessBaseURL string
	}{
		"wrong scheme":               {"http://dashboard.stripe.com/verify", DefaultAccessBaseURL},
		"arbitrary host":             {"https://evil.example.com/verify", DefaultAccessBaseURL},
		"qa access used for prod":    {"https://qa-access.stripe.com/verify", DefaultAccessBaseURL},
		"qa dashboard used for prod": {"https://qa-dashboard.stripe.com/verify", DefaultAccessBaseURL},
		"prod access used for qa":    {"https://access.stripe.com/verify", QAAccessBaseURL},
		"prod dashboard used for qa": {"https://dashboard.stripe.com/verify", QAAccessBaseURL},
		"unparseable URL":            {"https://[::1", DefaultAccessBaseURL},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, validateBrowserURL(tc.url, tc.accessBaseURL))
		})
	}
}

// recordingRoundTripper counts the requests that reach it.
type recordingRoundTripper struct {
	count int
}

func (r *recordingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r.count++
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
}

// trackedBody records whether it was closed.
type trackedBody struct {
	io.Reader
	closed bool
}

func (b *trackedBody) Close() error {
	b.closed = true
	return nil
}

func TestAccessSrvOnlyTransport(t *testing.T) {
	// TestMain allows loopback for the rest of this package; check the
	// production allowlist here.
	orig := validateAccessSrvOrigin
	validateAccessSrvOrigin = ValidateAccessBaseURL
	t.Cleanup(func() { validateAccessSrvOrigin = orig })

	for _, rawURL := range []string{
		DefaultAccessBaseURL + "/stripecli/oauth2/token",
		QAAccessBaseURL + "/stripecli/oauth2/token",
	} {
		base := &recordingRoundTripper{}
		req, err := http.NewRequest(http.MethodPost, rawURL, strings.NewReader("refresh_token=secret"))
		require.NoError(t, err)
		resp, err := accessSrvOnlyTransport{base: base}.RoundTrip(req)
		require.NoError(t, err, rawURL)
		resp.Body.Close()
		require.Equal(t, 1, base.count, rawURL)
	}

	for _, rawURL := range []string{
		"https://attacker.example/stripecli/oauth2/token",
		"http://access.stripe.com/stripecli/oauth2/token",
		"https://access.stripe.com:8443/stripecli/oauth2/token",
		"https://user@access.stripe.com/stripecli/oauth2/token",
		"http://127.0.0.1:12111/stripecli/oauth2/token",
	} {
		base := &recordingRoundTripper{}
		body := &trackedBody{Reader: strings.NewReader("refresh_token=secret")}
		req, err := http.NewRequest(http.MethodPost, rawURL, body)
		require.NoError(t, err)
		resp, err := accessSrvOnlyTransport{base: base}.RoundTrip(req)
		if resp != nil {
			resp.Body.Close()
		}
		require.ErrorIs(t, err, errInvalidAccessBaseURL, rawURL)
		require.Zero(t, base.count, rawURL)
		require.True(t, body.closed, rawURL)
	}
}
