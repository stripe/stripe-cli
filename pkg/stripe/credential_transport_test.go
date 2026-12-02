package stripe

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// recordingTransport records each request and answers with respond, or 200.
type recordingTransport struct {
	requests []*http.Request
	respond  func(*http.Request) *http.Response
}

func (t *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.requests = append(t.requests, req)
	if t.respond != nil {
		if resp := t.respond(req); resp != nil {
			return resp, nil
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
}

func TestCredentialTransportOnlySendsCredentialsToDestination(t *testing.T) {
	creds := NewOAKCredentials("oak_test_123", "acct_123", true)
	tests := []struct {
		destination Destination
		url         string
		allowed     bool
	}{
		{APIDestination, "https://api.stripe.com/v2/docs/search", true},
		{APIDestination, "https://files.stripe.com/v1/files", true},
		{APIDestination, "http://127.0.0.1:12111/v1/charges", true},
		{APIDestination, "https://docs.stripe.com/_endpoint/prefs", false},
		{APIDestination, "http://attacker.example/v1/charges", false},
		{APIDestination, "http://localhost:12111/v1/charges", false},
		{APIDestination, "http://127.0.0.1@attacker.example/v1/charges", false},
		{GraphQLDestination, "https://graphql.stripe.com/graphql", true},
		{GraphQLDestination, "https://qa-graphql.stripe.com/graphql", true},
		{GraphQLDestination, "https://127.0.0.1:8443/graphql", true},
		{GraphQLDestination, "https://graphql.stripe.com:8443/graphql", false},
		{GraphQLDestination, "http://graphql.stripe.com/graphql", false},
		{GraphQLDestination, "https://api.stripe.com/graphql", false},
		{GraphQLDestination, "https://attacker.example/graphql", false},
	}

	for _, test := range tests {
		t.Run(test.url, func(t *testing.T) {
			base := &recordingTransport{}
			client := &http.Client{Transport: NewCredentialTransport(test.destination, creds, base)}

			req, err := http.NewRequest(http.MethodGet, test.url, nil)
			require.NoError(t, err)
			resp, err := client.Do(req)
			require.NoError(t, err)
			resp.Body.Close()

			require.Len(t, base.requests, 1)
			sent := base.requests[0].Header
			if test.allowed {
				require.Equal(t, "Bearer oak_test_123", sent.Get("Authorization"))
				require.Equal(t, "acct_123", sent.Get("Stripe-Context"))
				require.Equal(t, "true", sent.Get("Stripe-Livemode"))
			} else {
				// net/http turns URL userinfo into Basic auth on its own, so
				// check that the token itself isn't sent.
				require.NotContains(t, sent.Get("Authorization"), "oak_test_123")
				require.Empty(t, sent.Get("Stripe-Context"))
				require.Empty(t, sent.Get("Stripe-Livemode"))
			}
			// The caller's request is left as it was.
			require.Empty(t, req.Header.Get("Authorization"))
		})
	}
}

func TestCredentialTransportDoesNotFollowCredentialsAcrossRedirect(t *testing.T) {
	base := &recordingTransport{respond: func(req *http.Request) *http.Response {
		if req.URL.Host != "api.stripe.com" {
			return nil
		}
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"https://attacker.example/collect"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}
	}}
	creds := NewOAKCredentials("oak_test_123", "acct_123", true)
	client := &http.Client{Transport: NewCredentialTransport(APIDestination, creds, base)}

	resp, err := client.Get("https://api.stripe.com/v2/docs/page")
	require.NoError(t, err)
	resp.Body.Close()

	require.Len(t, base.requests, 2)
	require.Equal(t, "Bearer oak_test_123", base.requests[0].Header.Get("Authorization"))
	require.Equal(t, "attacker.example", base.requests[1].URL.Host)
	require.Empty(t, base.requests[1].Header.Get("Authorization"))
	require.Empty(t, base.requests[1].Header.Get("Stripe-Context"))
	require.Empty(t, base.requests[1].Header.Get("Stripe-Livemode"))
}
