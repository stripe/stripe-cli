// Package stripe provides the HTTP client for the Stripe API.
package stripe

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/useragent"
)

// unixSocketPath is captured once at package init so that later mutations to
// the process environment (e.g. via godotenv.Load) cannot redirect the HTTP
// transport after startup.
var unixSocketPath = os.Getenv("STRIPE_CLI_UNIX_SOCKET")

// APIVersion is API version used in CLI
const APIVersion = "2019-03-14"

// v1 and v2 API interop constants
const (
	V1ContentType = "application/x-www-form-urlencoded"
	V2ContentType = "application/json"
	V1Request     = "v1"
	V2Request     = "v2"
)

// Credentials holds the auth credentials for a Stripe API request. For plain
// API keys only Token is set. For OAK tokens all three fields are populated.
type Credentials struct {
	Token       string
	OAKContext  string
	OAKLivemode *bool
}

// ApplyAccountContextHeaders sets Stripe-Account and/or Stripe-Context in
// headers from the caller-supplied account and context values. For UAT
// credentials the OAK compartment ID is prepended as "context/value" unless
// the value already equals the compartment ID. When account is set under UAT,
// Stripe-Context is intentionally omitted.
func (c Credentials) ApplyAccountContextHeaders(headers http.Header, account, context string) {
	if c.OAKContext != "" {
		switch {
		case account != "":
			if c.OAKContext != account {
				headers.Set("Stripe-Account", c.OAKContext+"/"+account)
			} else {
				headers.Set("Stripe-Account", account)
			}
			headers.Del("Stripe-Context")
		case context != "":
			if c.OAKContext != context {
				headers.Set("Stripe-Context", c.OAKContext+"/"+context)
			} else {
				headers.Set("Stripe-Context", context)
			}
		default:
			headers.Set("Stripe-Context", c.OAKContext)
		}
	} else {
		switch {
		case account != "":
			headers.Set("Stripe-Account", account)
			if context != "" {
				headers.Set("Stripe-Context", context)
			}
		case context != "":
			headers.Set("Stripe-Context", context)
		}
	}
}

// NewAPIKeyCredentials returns Credentials using a standard Stripe API key.
func NewAPIKeyCredentials(key string) Credentials {
	return Credentials{Token: key}
}

// NewOAKCredentials returns Credentials for an OAK (User Access Token).
func NewOAKCredentials(token, context string, livemode bool) Credentials {
	return Credentials{Token: token, OAKContext: context, OAKLivemode: &livemode}
}

// setRequestHeaders applies all auth-related headers to req. It's unexported
// so that credentials are only attached by a Client, whose base URL was
// validated, or by a CredentialTransport, which checks each request's host.
func (c Credentials) setRequestHeaders(req *http.Request) {
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.OAKContext != "" {
		req.Header.Set("Stripe-Context", c.OAKContext)
	}
	if c.OAKLivemode != nil {
		req.Header.Set("Stripe-Livemode", strconv.FormatBool(*c.OAKLivemode))
	}
}

// Livemode reports the effective livemode for the credentials. For OAK tokens
// this is explicit; for plain API keys it is inferred from the key string.
func (c Credentials) Livemode() bool {
	if c.OAKLivemode != nil {
		return *c.OAKLivemode
	}
	return strings.Contains(c.Token, "live")
}

// Client is the API client used to send requests to Stripe. Create one with
// NewClient or NewDashboardClient: its fields are unexported so that every
// Client has a base URL that passed the matching allowlist, and credentials
// can't be pointed at another host after the fact.
type Client struct {
	// The base URL (protocol + hostname) used for all requests sent by this
	// client.
	baseURL *url.URL

	// credentials holds the auth credentials for the request. If Token is
	// empty, the Authorization header is omitted.
	credentials Credentials

	// When this is enabled, request and response headers will be printed to
	// stdout.
	verbose bool

	// List of request and response headers that should be printed when verbose is true.
	// Defaults to the standard set of relevant for Stripe headers.
	verbosePrintableHeaders []string

	// When true, 3xx responses are returned directly instead of being followed.
	noFollowRedirects bool

	// Cached HTTP client, lazily created the first time the Client is used to
	// send a request.
	httpClient *http.Client
}

// ClientOption configures a Client created by NewClient or NewDashboardClient.
type ClientOption func(*Client)

// WithCredentials sets the credentials sent with every request.
func WithCredentials(creds Credentials) ClientOption {
	return func(c *Client) { c.credentials = creds }
}

// WithVerbose prints request and response headers to stdout when verbose is
// true.
func WithVerbose(verbose bool) ClientOption {
	return func(c *Client) { c.verbose = verbose }
}

// WithoutRedirects returns 3xx responses directly instead of following them.
func WithoutRedirects() ClientOption {
	return func(c *Client) { c.noFollowRedirects = true }
}

// NewClient returns a Client for the Stripe API at baseURL. It returns an
// error unless baseURL passes ValidateAPIBaseURL.
func NewClient(baseURL string, opts ...ClientOption) (*Client, error) {
	if err := ValidateAPIBaseURL(baseURL); err != nil {
		return nil, err
	}
	return newClient(baseURL, opts)
}

// NewDashboardClient returns a Client for the Stripe Dashboard at baseURL. It
// returns an error unless baseURL passes ValidateDashboardBaseURL.
func NewDashboardClient(baseURL string, opts ...ClientOption) (*Client, error) {
	if err := ValidateDashboardBaseURL(baseURL); err != nil {
		return nil, err
	}
	return newClient(baseURL, opts)
}

func newClient(baseURL string, opts []ClientOption) (*Client, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	c := &Client{baseURL: parsed}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// Credentials returns the credentials sent with every request.
func (c *Client) Credentials() Credentials {
	return c.credentials
}

// SetCredentials replaces the credentials sent with later requests, e.g.
// after an OAuth token refresh. The base URL can't be changed.
func (c *Client) SetCredentials(creds Credentials) {
	c.credentials = creds
}

// AddVerbosePrintableHeaders adds names to the headers printed when verbose
// output is enabled.
func (c *Client) AddVerbosePrintableHeaders(names ...string) {
	if c.verbosePrintableHeaders == nil {
		c.verbosePrintableHeaders = DefaultPrintableHeaders()
	}
	for _, name := range names {
		if !containsHeaderName(c.verbosePrintableHeaders, name) {
			c.verbosePrintableHeaders = append(c.verbosePrintableHeaders, name)
		}
	}
	c.httpClient = nil
}

func containsHeaderName(names []string, name string) bool {
	for _, existing := range names {
		if strings.EqualFold(existing, name) {
			return true
		}
	}
	return false
}

// RequestPerformer is an interface for executing requests against the Stripe
// API, usually satisfied by providing a stripe.Client.
type RequestPerformer interface {
	PerformRequest(ctx context.Context, method, path string, params string, configure func(*http.Request) error) (*http.Response, error)
}

// PerformRequest sends a request to Stripe and returns the response.
func (c *Client) PerformRequest(ctx context.Context, method, path string, params string, configure func(*http.Request) error) (*http.Response, error) {
	if c.baseURL == nil {
		return nil, errorcategory.New(errorcategory.Internal, "stripe: Client must be created with NewClient or NewDashboardClient")
	}

	url, err := url.Parse(path)
	if err != nil {
		return nil, err
	}

	url = c.baseURL.ResolveReference(url)

	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader(params)
	} else {
		url.RawQuery = params
	}

	req, err := http.NewRequest(method, url.String(), body)
	if err != nil {
		return nil, err
	}

	if IsV2Path(path) {
		req.Header.Set("Content-Type", V2ContentType)
	} else {
		req.Header.Set("Content-Type", V1ContentType)
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", useragent.GetEncodedUserAgent())
	req.Header.Set("X-Stripe-Client-User-Agent", useragent.GetEncodedStripeUserAgent())

	c.credentials.setRequestHeaders(req)

	if configure != nil {
		if err := configure(req); err != nil {
			return nil, err
		}
	}

	if c.httpClient == nil {
		c.httpClient = newHTTPClient(c.verbose, c.verbosePrintableHeaders, unixSocketPath)
		if c.noFollowRedirects {
			c.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}
	}

	if ctx != nil {
		req = req.WithContext(ctx)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}

	// Keep response metadata local to this event, not the shared invocation.
	requestCtx := req.Context()
	if metadata := GetEventMetadata(requestCtx); metadata != nil {
		requestMetadata := *metadata
		requestMetadata.HTTPOutcome = HTTPOutcomeForStatusCode(resp.StatusCode)
		requestCtx = WithEventMetadata(requestCtx, &requestMetadata)
	}

	// RequestID of the API Request
	requestID := resp.Header.Get("Request-Id")
	go sendTelemetryEvent(requestCtx, requestID, c.credentials.Livemode())
	return resp, nil
}

func sendTelemetryEvent(ctx context.Context, requestID string, livemode bool) {
	telemetryClient := GetTelemetryClient(ctx)
	if telemetryClient != nil {
		resp, err := telemetryClient.SendAPIRequestEvent(ctx, requestID, livemode)
		// Don't throw exception if we fail to send the event
		if err != nil {
			log.Debugf("Error while sending telemetry data: %v\n", err)
		}
		if resp != nil {
			resp.Body.Close()
		}
	}
}

func expandUnixSocket(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return home + path[1:]
		}
	}
	return path
}

func newHTTPClient(verbose bool, printableHeaders []string, unixSocket string) *http.Client {
	var httpTransport http.RoundTripper

	if unixSocket != "" {
		unixSocket = expandUnixSocket(unixSocket)
		dialContext := func(_ context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", unixSocket)
		}
		httpTransport = &http.Transport{
			DialContext:           dialContext,
			DialTLSContext:        dialContext,
			ResponseHeaderTimeout: 30 * time.Second,
			ExpectContinueTimeout: 10 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
		}
	} else {
		httpTransport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
		}
	}

	if verbose {
		if printableHeaders == nil {
			printableHeaders = inspectHeaders
		}

		httpTransport = &verboseTransport{
			Transport:        httpTransport,
			Out:              os.Stderr,
			PrintableHeaders: printableHeaders,
		}
	}

	return &http.Client{
		Transport: httpTransport,
	}
}

// IsV2Path reports whether path targets the V2 API.
// The trailing slash is required to avoid false positives on paths like /v2x/...
func IsV2Path(path string) bool {
	return strings.HasPrefix(path, "/"+V2Request+"/")
}

// IsValidAPIPath reports whether the resolved URL path is under a recognized
// Stripe API prefix. This prevents path-traversal attacks (e.g.
// /v2x/../v1.41/containers/create) from reaching non-Stripe endpoints.
func IsValidAPIPath(path string) bool {
	return strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1?") ||
		strings.HasPrefix(path, "/v2/") || strings.HasPrefix(path, "/v2?") ||
		path == "/v1" || path == "/v2"
}
