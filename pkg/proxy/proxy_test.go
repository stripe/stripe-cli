package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
	"github.com/stripe/stripe-cli/pkg/stripeauth"
	"github.com/stripe/stripe-cli/pkg/websocket"
)

func TestFilterWebhookEvent(t *testing.T) {
	proxyUseDefault, _ := Init(context.Background(), &Config{UseLatestAPIVersion: false})
	proxyUseLatest, _ := Init(context.Background(), &Config{UseLatestAPIVersion: true})

	evtDefault := &websocket.WebhookEvent{
		Endpoint: websocket.WebhookEndpoint{
			APIVersion: nil,
		},
	}

	apiVersion := "2019-05-04"
	evtLatest := &websocket.WebhookEvent{
		Endpoint: websocket.WebhookEndpoint{
			APIVersion: &apiVersion,
		},
	}

	require.False(t, proxyUseDefault.webhookEventProcessor.filterWebhookEvent(evtDefault))
	require.True(t, proxyUseDefault.webhookEventProcessor.filterWebhookEvent(evtLatest))

	require.True(t, proxyUseLatest.webhookEventProcessor.filterWebhookEvent(evtDefault))
	require.False(t, proxyUseLatest.webhookEventProcessor.filterWebhookEvent(evtLatest))
}

func TestTruncate(t *testing.T) {
	require.Equal(t, "Hello, World", truncate("Hello, World", 12, false))
	require.Equal(t, "Hello, Worl", truncate("Hello, World", 11, false))
	require.Equal(t, "Hello, W...", truncate("Hello, World", 11, true))

	require.Equal(t, "Hello, 世界", truncate("Hello, 世界", 13, false))
	require.Equal(t, "Hello, 世", truncate("Hello, 世界", 12, false))
	require.Equal(t, "Hello, ...", truncate("Hello, 世界", 12, true))
}

func TestBuildEndpointRoutes(t *testing.T) {
	localURL := "http://localhost"

	endpointNormal := requests.WebhookEndpoint{
		URL:           "https://planetexpress.com/hooks",
		Application:   "",
		EnabledEvents: []string{"*"},
		Status:        "enabled",
	}

	endpointConnect := requests.WebhookEndpoint{
		URL:           "https://planetexpress.com/connect-hooks",
		Application:   "ca_123",
		EnabledEvents: []string{"*"},
		Status:        "enabled",
	}

	endpointDisabled := requests.WebhookEndpoint{
		URL:         "https://test-app-url/stripe/payment-webhook",
		Application: "ca_123",
		EnabledEvents: []string{"payment_intent.payment_failed",
			"payment_intent.succeeded"},
		Status: "disabled",
	}

	endpointList := requests.WebhookEndpointList{
		Data: []requests.WebhookEndpoint{endpointNormal, endpointConnect, endpointDisabled},
	}

	output, err := buildEndpointRoutes(endpointList, localURL, localURL, []string{"Host: hostname"}, []string{"Host: connecthostname"})
	require.NoError(t, err)
	require.Equal(t, 2, len(output))
	require.Equal(t, "http://localhost/hooks", output[0].URL)
	require.Equal(t, []string{"Host: hostname"}, output[0].ForwardHeaders)
	require.Equal(t, false, output[0].Connect)
	require.Equal(t, []string{"*"}, output[0].EventTypes)
	require.Equal(t, "http://localhost/connect-hooks", output[1].URL)
	require.Equal(t, []string{"Host: connecthostname"}, output[1].ForwardHeaders)
	require.Equal(t, true, output[1].Connect)
	require.Equal(t, []string{"*"}, output[1].EventTypes)
}

func TestInit_UseConfiguredWebhooks_APIError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/webhook_endpoints", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"internal_server_error"}`))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)

	cfg := Config{
		Client:                &stripe.Client{Credentials: stripe.NewAPIKeyCredentials("sk_test_123"), BaseURL: baseURL},
		UseConfiguredWebhooks: true,
		ForwardURL:            "http://localhost:1234",
	}

	_, err := Init(context.Background(), &cfg)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "you have not defined any webhook endpoints")
}

func TestInit_UseConfiguredWebhooks_NoEndpoints(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/webhook_endpoints", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"data":[]}`))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)

	cfg := Config{
		Client:                &stripe.Client{Credentials: stripe.NewAPIKeyCredentials("sk_test_123"), BaseURL: baseURL},
		UseConfiguredWebhooks: true,
		ForwardURL:            "http://localhost:1234",
	}

	_, err := Init(context.Background(), &cfg)
	require.Error(t, err)
	require.Contains(t, err.Error(), "you have not defined any webhook endpoints")
}

func TestBuildForwardURL(t *testing.T) {
	f, err := url.Parse("http://example.com/foo/bar.php")
	require.NoError(t, err)

	// pairs of [expected, input]
	expectedInputPairs := [][]string{
		{"http://localhost/foo/bar.php", "http://localhost"},
		{"https://localhost/foo/bar.php", "https://localhost/"},
		{"http://localhost:8000/foo/bar.php", "http://localhost:8000"},
		{"http://localhost:8000/foo/bar.php", "http://localhost:8000/"},
		{"http://localhost:8000/forward/sub/path/foo/bar.php", "http://localhost:8000/forward/sub/path/"},
		{"http://localhost:8000/forward/sub/path/foo/bar.php", "http://localhost:8000/forward/sub/path"},
	}
	for _, pair := range expectedInputPairs {
		expected := pair[0]
		input := pair[1]
		forwardURL, err := buildForwardURL(input, f)
		require.NoError(t, err)
		require.Equal(t, expected, forwardURL)
	}

	f, err = url.Parse("http://example.com/bar/")
	require.NoError(t, err)

	// pairs of [expected, input]
	expectedInputPairs = [][]string{
		{"http://localhost/bar/", "http://localhost/"},
		{"http://localhost/bar/", "http://localhost"},
		{"https://localhost/bar/", "https://localhost/"},
		{"https://localhost/bar/", "https://localhost"},
		{"http://localhost:8000/bar/", "http://localhost:8000"},
		{"http://localhost:8000/bar/", "http://localhost:8000/"},
	}
	for _, pair := range expectedInputPairs {
		expected := pair[0]
		input := pair[1]
		forwardURL, err := buildForwardURL(input, f)
		require.NoError(t, err)
		require.Equal(t, expected, forwardURL)
	}
}

func TestParseUrl(t *testing.T) {
	require.Equal(t, "http://example.com/foo", parseURL("http://example.com/foo"))
	require.Equal(t, "https://example.com/foo", parseURL("https://example.com/foo"))

	require.Equal(t, "http://example.com/foo", parseURL("example.com/foo"))

	require.Equal(t, "http://localhost/foo", parseURL("/foo"))

	require.Equal(t, "http://localhost:3000", parseURL("3000"))
}

func TestForwardToOnly(t *testing.T) {
	cfg := Config{
		ForwardURL:        "http://localhost:4242",
		ForwardConnectURL: "",
	}
	p, err := Init(context.Background(), &cfg)
	require.NoError(t, err)
	require.Equal(t, 2, len(p.webhookEventProcessor.endpointClients))
	require.EqualValues(t, "http://localhost:4242", p.webhookEventProcessor.endpointClients[0].URL)
	require.EqualValues(t, false, p.webhookEventProcessor.endpointClients[0].connect)
	require.EqualValues(t, "http://localhost:4242", p.webhookEventProcessor.endpointClients[1].URL)
	require.EqualValues(t, true, p.webhookEventProcessor.endpointClients[1].connect)
}

func TestForwardConnectToOnly(t *testing.T) {
	cfg := Config{
		ForwardURL:        "",
		ForwardConnectURL: "http://localhost:4242/connect",
	}
	p, err := Init(context.Background(), &cfg)
	require.NoError(t, err)
	require.Equal(t, 1, len(p.webhookEventProcessor.endpointClients))
	require.EqualValues(t, "http://localhost:4242/connect", p.webhookEventProcessor.endpointClients[0].URL)
	require.EqualValues(t, true, p.webhookEventProcessor.endpointClients[0].connect)
}

func TestForwardToAndForwardConnectTo(t *testing.T) {
	cfg := Config{
		ForwardURL:        "http://localhost:4242",
		ForwardConnectURL: "http://localhost:4242/connect",
	}
	p, err := Init(context.Background(), &cfg)
	require.NoError(t, err)
	require.Equal(t, 2, len(p.webhookEventProcessor.endpointClients))
	require.EqualValues(t, "http://localhost:4242", p.webhookEventProcessor.endpointClients[0].URL)
	require.EqualValues(t, false, p.webhookEventProcessor.endpointClients[0].connect)
	require.EqualValues(t, "http://localhost:4242/connect", p.webhookEventProcessor.endpointClients[1].URL)
	require.EqualValues(t, true, p.webhookEventProcessor.endpointClients[1].connect)
}

func TestExtractRequestData(t *testing.T) {
	t.Run("null", func(t *testing.T) {
		evt := StripeEvent{}
		req, err := ExtractRequestData(evt.RequestData)
		require.NoError(t, err)
		require.Equal(t, StripeRequest{}, req)
	})
	t.Run("string", func(t *testing.T) {
		evt := StripeEvent{RequestData: "req_123"}
		req, err := ExtractRequestData(evt.RequestData)
		require.NoError(t, err)
		require.Equal(t, StripeRequest{ID: "req_123"}, req)
	})
	t.Run("map", func(t *testing.T) {
		evt := StripeEvent{
			RequestData: map[string]interface{}{
				"id":              "req_123",
				"idempotency_key": "idk_123",
			},
		}
		req, err := ExtractRequestData(evt.RequestData)
		require.NoError(t, err)
		require.Equal(t, StripeRequest{ID: "req_123", IdempotencyKey: "idk_123"}, req)
	})
	t.Run("other", func(t *testing.T) {
		evt := StripeEvent{RequestData: 123}
		_, err := ExtractRequestData(evt.RequestData)
		require.Error(t, err)
	})
}

func TestRun_RetryOnAuthorizationServerError(t *testing.T) {
	nAttempts := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nAttempts++
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/stripecli/sessions", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"internal_server_error"}`))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)

	cfg := Config{
		Client: &stripe.Client{Credentials: stripe.NewAPIKeyCredentials("sk_test_123"), BaseURL: baseURL},
		OutCh:  make(chan websocket.IElement, 2),
	}
	p, err := Init(context.Background(), &cfg)
	require.NoError(t, err)

	err = p.Run(context.Background())
	require.Error(t, err)
	require.Equal(t, 6, nAttempts)
}

func TestRun_NoRetryOnAuthorizationClientError(t *testing.T) {
	nAttempts := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nAttempts++
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/stripecli/sessions", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"bad_request"}`))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)

	cfg := Config{
		Client: &stripe.Client{Credentials: stripe.NewAPIKeyCredentials("sk_test_123"), BaseURL: baseURL},
		OutCh:  make(chan websocket.IElement, 2),
	}
	p, err := Init(context.Background(), &cfg)
	require.NoError(t, err)

	err = p.Run(context.Background())
	require.Error(t, err)
	require.Equal(t, 1, nAttempts)
}

func TestRun_NoRetryOnAuthorizationClientError_TooManyRequests(t *testing.T) {
	nAttempts := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nAttempts++
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/stripecli/sessions", r.URL.Path)
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":"too_many_requests"}`))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)

	cfg := Config{
		Client: &stripe.Client{Credentials: stripe.NewAPIKeyCredentials("sk_test_123"), BaseURL: baseURL},
		OutCh:  make(chan websocket.IElement, 2),
	}
	p, err := Init(context.Background(), &cfg)
	require.NoError(t, err)

	err = p.Run(context.Background())
	require.ErrorContains(t, err, "you have too many `stripe listen` sessions open, please close some and try again")
	require.Equal(t, 1, nAttempts)

	// RateLimit keeps this expected, self-serviceable failure out of Sentry.
	category, ok := errorcategory.Get(err)
	require.True(t, ok)
	require.Equal(t, errorcategory.RateLimit, category)
}

// Exercise the HTTP authorization parser and terminal error channel, rather than
// constructing an error directly: OAuth guidance must depend on request context,
// not a guess based on the server's message or a 401 alone.
func TestRun_OAuthAuthorizationDiagnostics(t *testing.T) {
	const expiredBody = `{"error":{"message":"Expired OAuth token","type":"invalid_request_error"}}`
	for _, tc := range []struct {
		name         string
		credentials  stripe.Credentials
		status       int
		body         string
		wantGuidance bool
	}{
		{"expired OAuth", stripe.NewOAKCredentials("oak_synthetic", "context_synthetic", false), http.StatusUnauthorized, expiredBody, true},
		{"other OAuth rejection", stripe.NewOAKCredentials("oak_synthetic", "context_synthetic", false), http.StatusUnauthorized, `{"error":{"message":"Token revoked"}}`, true},
		{"unstructured OAuth rejection", stripe.NewOAKCredentials("oak_synthetic", "context_synthetic", false), http.StatusUnauthorized, `unauthorized`, true},
		{"API key rejection", stripe.NewAPIKeyCredentials("sk_test_synthetic"), http.StatusUnauthorized, expiredBody, false},
		{"OAuth permission error", stripe.NewOAKCredentials("oak_synthetic", "context_synthetic", false), http.StatusForbidden, `{"error":{"code":"more_permissions_required"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/v1/stripecli/sessions", r.URL.Path)
				require.Equal(t, "Bearer "+tc.credentials.Token, r.Header.Get("Authorization"))
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer ts.Close()
			baseURL, err := url.Parse(ts.URL)
			require.NoError(t, err)
			out := make(chan websocket.IElement, 2)
			p, err := Init(context.Background(), &Config{
				Client: &stripe.Client{Credentials: tc.credentials, BaseURL: baseURL}, OutCh: out,
			})
			require.NoError(t, err)
			returnedErr := p.Run(context.Background())
			require.Error(t, returnedErr)
			require.Equal(t, 1, attempts, "client errors remain terminal without retry")
			var original *stripeauth.AuthorizeHTTPError
			require.ErrorAs(t, returnedErr, &original)
			require.Equal(t, tc.status, original.StatusCode)
			require.Equal(t, tc.body, original.Body)
			require.Equal(t, tc.credentials.OAKContext != "", original.HasOAKContext)
			require.NotContains(t, returnedErr.Error(), "Webhook forwarding", "Run's return value remains unchanged")
			<-out // Loading
			displayed, ok := (<-out).(websocket.ErrorElement)
			require.True(t, ok)
			require.ErrorIs(t, displayed.Error, returnedErr, "preserve the original typed error")
			category, ok := errorcategory.Get(displayed.Error)
			require.True(t, ok)
			require.Equal(t, errorcategory.Auth, category)
			if tc.wantGuidance {
				require.Contains(t, displayed.Error.Error(), "Webhook forwarding has stopped.")
				require.Contains(t, displayed.Error.Error(), "OAuth credentials loaded at startup")
				require.Contains(t, displayed.Error.Error(), "`stripe login` checks your saved login separately")
				require.Contains(t, displayed.Error.Error(), "If that login has been refreshed, restart `stripe listen`")
				require.Contains(t, displayed.Error.Error(), "If authentication still fails, run `stripe login` and restart `stripe listen`.")
			} else {
				require.Equal(t, "Error while authenticating with Stripe: "+returnedErr.Error(), displayed.Error.Error())
			}
			_, open := <-out
			require.False(t, open, "listener closes its output after the terminal error")
		})
	}
}
