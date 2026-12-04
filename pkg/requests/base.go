// Package requests builds and executes Stripe API requests.
package requests

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/stripe/stripe-cli/pkg/ansi"
	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/fsutil"
	"github.com/stripe/stripe-cli/pkg/parsers"
	"github.com/stripe/stripe-cli/pkg/stripe"

	"github.com/spf13/cobra"
)

// RequestParameters captures the structure of the parameters that can be sent to Stripe
type RequestParameters struct {
	data          []string
	expand        []string
	headers       []string
	startingAfter string
	endingBefore  string
	idempotency   string
	limit         string
	version       string
	stripeAccount string
	stripeContext string
}

// AppendData appends data to the request parameters.
func (r *RequestParameters) AppendData(data []string) {
	r.data = append(r.data, data...)
}

// AppendExpand appends fields to the expand parameter.
func (r *RequestParameters) AppendExpand(fields []string) {
	r.expand = append(r.expand, fields...)
}

// AppendHeaders appends custom headers to the request parameters.
func (r *RequestParameters) AppendHeaders(headers []string) {
	r.headers = append(r.headers, headers...)
}

// SetIdempotency sets the value for the `Idempotency-Key` header.
func (r *RequestParameters) SetIdempotency(value string) {
	r.idempotency = value
}

// SetStripeAccount sets the value for the `Stripe-Account` header.
func (r *RequestParameters) SetStripeAccount(value string) {
	r.stripeAccount = value
}

// SetStripeContext sets the value for the `Stripe-Context` header.
func (r *RequestParameters) SetStripeContext(value string) {
	r.stripeContext = value
}

// SetVersion sets the value for the `Stripe-Version` header.
func (r *RequestParameters) SetVersion(value string) {
	r.version = value
}

// RequestError captures the response of the request that resulted in an error
type RequestError struct {
	msg           string
	StatusCode    int
	ErrorType     string
	ErrorCode     string
	Message       string      // the human-readable "message" field from the error response body
	HasOAKContext bool        // true if the request was authenticated with an OAuth/UAT token rather than a plain API key
	Body          interface{} // the raw response body
}

func (e RequestError) Error() string {
	return fmt.Sprintf("%s, status=%d, body=%s", e.msg, e.StatusCode, e.Body)
}

// HTTPStatusCode returns the response status for status-based error reporting.
func (e RequestError) HTTPStatusCode() int {
	return e.StatusCode
}

// IsAPIKeyExpiredError returns true if the provided error was caused by a
// request returning an `api_key_expired` error code.
//
// See https://stripe.com/docs/error-codes/api-key-expired.
func IsAPIKeyExpiredError(err error) bool {
	var reqErr RequestError
	if errors.As(err, &reqErr) {
		return reqErr.StatusCode == 401 && reqErr.ErrorCode == "api_key_expired"
	}
	return false
}

// MorePermissionsRequiredErrorCode is the Stripe API error code returned
// when the API key's role does not have permission to perform a request.
const MorePermissionsRequiredErrorCode = "more_permissions_required"

// IsMorePermissionsRequiredError returns true if the provided error was
// caused by a request returning a `more_permissions_required` error code.
func IsMorePermissionsRequiredError(err error) bool {
	var reqErr RequestError
	if errors.As(err, &reqErr) {
		return reqErr.StatusCode == http.StatusForbidden && reqErr.ErrorCode == MorePermissionsRequiredErrorCode
	}
	return false
}

// Base encapsulates the required information needed to make requests to the API
type Base struct {
	Cmd *cobra.Command

	Method  string
	Profile *config.Profile

	Parameters RequestParameters

	// SuppressOutput is used by `trigger` to hide output
	SuppressOutput bool

	DarkStyle bool

	APIBaseURL       string
	RequestMediaType string

	Livemode bool

	IsPreviewCommand bool

	DryRun bool

	ShowHeaders bool

	autoConfirm bool
}

// DryRunDetails contains the details of a dry-run request.
type DryRunDetails struct {
	Method  string                 `json:"method"`
	URL     string                 `json:"url"`
	Params  map[string]interface{} `json:"params"`
	Headers map[string]string      `json:"headers"`
}

// DryRunOutput is the top-level output for a dry-run request.
type DryRunOutput struct {
	DryRun DryRunDetails `json:"dry_run"`
}

var confirmationCommands = map[string]bool{http.MethodDelete: true}

// RunRequestsCmd is the interface exposed for the CLI to run network requests through
func (rb *Base) RunRequestsCmd(cmd *cobra.Command, args []string) error {
	if err := stripe.ValidateAPIBaseURL(rb.APIBaseURL); err != nil {
		return err
	}

	rb.Profile.PrintActiveContextBanner()

	if len(args) > 1 {
		return errorcategory.Errorf(errorcategory.UserInput, "this command only supports one argument. Run with the --help flag to see usage and examples")
	}

	if len(args) == 0 {
		return nil
	}

	path, err := createOrNormalizePath(args[0])
	if err != nil {
		return err
	}

	if rb.DryRun {
		creds, _ := rb.ResolveCredentials()
		output, err := rb.BuildDryRunOutput(creds, rb.APIBaseURL, path, &rb.Parameters, make(map[string]interface{}))
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(output, "", "  ")
		fmt.Fprintln(cmd.OutOrStdout(), string(b))
		return nil
	}

	confirmed, err := rb.confirmCommand()
	if err != nil {
		return err
	} else if !confirmed {
		fmt.Println("Exiting without execution. User did not confirm the command.")
		return nil
	}

	creds, err := rb.ResolveCredentials()
	if err != nil {
		return err
	}

	_, err = rb.MakeRequest(cmd.Context(), creds, path, &rb.Parameters, make(map[string]interface{}), false, nil)

	return err
}

// InitFlags initialize shared flags for all requests commands
func (rb *Base) InitFlags() {
	if rb.Cmd.Flags().Lookup("confirm") == nil {
		rb.Cmd.Flags().BoolVarP(&rb.autoConfirm, "confirm", "c", false, "Skip the warning prompt and automatically confirm the command being entered")
	}

	rb.Cmd.Flags().StringArrayVarP(&rb.Parameters.data, "data", "d", []string{}, "Data for the API request")
	rb.Cmd.Flags().StringArrayVarP(&rb.Parameters.expand, "expand", "e", []string{}, "Response attributes to expand inline")
	rb.Cmd.Flags().StringArrayVarP(&rb.Parameters.headers, "request-header", "H", []string{}, "Set a custom request header (format: name: value)")
	rb.Cmd.Flags().StringVarP(&rb.Parameters.idempotency, "idempotency", "i", "", "Set the idempotency key for the request, prevents replaying the same requests within 24 hours")
	rb.Cmd.Flags().StringVarP(&rb.Parameters.version, "stripe-version", "v", "", "Set the Stripe API version to use for your request")
	rb.Cmd.Flags().StringVar(&rb.Parameters.stripeAccount, "stripe-account", "", "Set a header identifying the connected account")
	rb.Cmd.Flags().StringVar(&rb.Parameters.stripeContext, "stripe-context", "", "Set a header identifying the compartment context")
	rb.Cmd.Flags().BoolVarP(&rb.ShowHeaders, "show-headers", "s", false, "Show response headers")
	rb.Cmd.Flags().BoolVar(&rb.Livemode, "live", false, "Make a live request (default: test). Requires that you're logged in to live mode — check with 'stripe whoami', switch with 'stripe switch'")
	rb.Cmd.Flags().BoolVar(&rb.DarkStyle, "dark-style", false, "Use a darker color scheme better suited for lighter command-lines")
	rb.Cmd.Flags().BoolVar(&rb.DryRun, "dry-run", false, "Preview the request without sending it")

	// Conditionally add flags for GET requests. I'm doing it here to keep `limit`, `start_after` and `ending_before` unexported
	if rb.Method == http.MethodGet {
		if rb.Cmd.Flags().Lookup("limit") == nil {
			rb.Cmd.Flags().StringVarP(&rb.Parameters.limit, "limit", "l", "", "How many objects to be returned, between 1 and 100 (default is 10)")
		}

		if rb.Cmd.Flags().Lookup("starting-after") == nil {
			rb.Cmd.Flags().StringVarP(&rb.Parameters.startingAfter, "starting-after", "a", "", "Retrieve the next page in the list. This is a cursor for pagination and should be an object ID")
		}

		if rb.Cmd.Flags().Lookup("ending-before") == nil {
			rb.Cmd.Flags().StringVarP(&rb.Parameters.endingBefore, "ending-before", "b", "", "Retrieve the previous page in the list. This is a cursor for pagination and should be an object ID")
		}
	}

	// Hidden configuration flags, useful for dev/debugging
	rb.Cmd.Flags().StringVar(&rb.APIBaseURL, "api-base", stripe.DefaultAPIBaseURL, "Sets the API base URL")
	rb.Cmd.Flags().MarkHidden("api-base") // #nosec G104
}

// ResolveCredentials returns Credentials for this request using the associated profile.
// If the requested mode doesn't match the OAuth active context, it returns an
// error explaining how to reconcile it using the --live flag these commands expose.
func (rb *Base) ResolveCredentials() (stripe.Credentials, error) {
	creds, err := rb.Profile.ResolveCredentials(rb.Livemode)
	var mismatch *config.ActiveContextLivemodeMismatchError
	if errors.As(err, &mismatch) {
		if mismatch.ActiveLivemode {
			return stripe.Credentials{}, errorcategory.UserInputErrorf("You're in live mode. Add --live to run the command, or run 'stripe switch' to select a sandbox.")
		}
		return stripe.Credentials{}, errorcategory.UserInputErrorf("You're in a sandbox. Remove --live to run the command, or run 'stripe switch' to select a live account.")
	}
	return creds, err
}

// MakeMultiPartRequest will make a multipart/form-data request to the Stripe API with the specific variables given to it.
// Similar to making a multipart request using curl, add the local filepath to params arg with @ prefix.
// e.g. params.AppendData([]string{"photo=@/path/to/local/file.png"})
func (rb *Base) MakeMultiPartRequest(ctx context.Context, creds stripe.Credentials, path string, params *RequestParameters, errOnStatus bool) ([]byte, error) {
	return rb.MakeMultiPartRequestWithAdditionalParams(ctx, creds, path, params, nil, errOnStatus)
}

// MakeMultiPartRequestWithAdditionalParams behaves like MakeMultiPartRequest, but also merges
// additionalParams (e.g. non-file flag values) into the multipart request body.
func (rb *Base) MakeMultiPartRequestWithAdditionalParams(ctx context.Context, creds stripe.Credentials, path string, params *RequestParameters, additionalParams map[string]interface{}, errOnStatus bool) ([]byte, error) {
	bodyParams, err := createV1Params(params, additionalParams, nil)
	if err != nil {
		return nil, err
	}
	reqBody, contentType, err := rb.buildMultiPartRequest(bodyParams)
	if err != nil {
		return []byte{}, err
	}

	configure := func(req *http.Request) error {
		req.Header.Set("Content-Type", contentType)
		return nil
	}

	parsedBaseURL, err := url.Parse(rb.APIBaseURL)
	if err != nil {
		return []byte{}, err
	}

	client := &stripe.Client{
		BaseURL:     parsedBaseURL,
		Credentials: creds,
		Verbose:     rb.ShowHeaders,
	}

	return rb.performRequest(ctx, client, path, params, reqBody.String(), errOnStatus, configure)
}

// MakeRequest will make a request to the Stripe API with the specific variables given to it
func (rb *Base) MakeRequest(ctx context.Context, creds stripe.Credentials, path string, params *RequestParameters, additionalParams map[string]interface{}, errOnStatus bool, additionalConfigure func(req *http.Request) error) ([]byte, error) {
	parsedBaseURL, err := url.Parse(rb.APIBaseURL)
	if err != nil {
		return []byte{}, err
	}

	client := &stripe.Client{
		BaseURL:     parsedBaseURL,
		Credentials: creds,
		Verbose:     rb.ShowHeaders,
	}

	return rb.MakeRequestWithClient(ctx, client, path, params, additionalParams, errOnStatus, additionalConfigure)
}

// MakeRequestWithClient will make a request to the Stripe API with the specific
// variables given to it using the provided client.
func (rb *Base) MakeRequestWithClient(ctx context.Context, client stripe.RequestPerformer, path string, params *RequestParameters, additionalParams map[string]interface{}, errOnStatus bool, additionalConfigure func(req *http.Request) error) ([]byte, error) {
	parsedBaseURL, err := url.Parse(rb.APIBaseURL)
	if err != nil {
		return []byte{}, err
	}

	apiGeneration := stripe.V1Request
	if stripe.IsV2Path(path) {
		apiGeneration = stripe.V2Request
	}

	var data string
	if apiGeneration == stripe.V2Request {
		data, err = BuildDataForV2Request(rb.Method, path, params.data, additionalParams)
	} else {
		data, err = buildDataForV1Request(rb.Method, parsedBaseURL.Path, path, params, additionalParams, make(map[string]gjson.Result))
	}
	if err != nil {
		return []byte{}, err
	}

	return rb.performRequest(ctx, client, path, params, data, errOnStatus, additionalConfigure)
}

// credentialsFromPerformer extracts Credentials from a *stripe.Client performer.
// Returns zero Credentials (non-OAK, no token) for any other RequestPerformer.
func credentialsFromPerformer(client stripe.RequestPerformer) stripe.Credentials {
	if c, ok := client.(*stripe.Client); ok {
		return c.Credentials
	}
	return stripe.Credentials{}
}

// validateClientBaseURL returns an error if client targets a host that Base
// requests may not be sent to. Every Base request funnels through
// performRequest, so the destination is checked once there rather than relying
// on each caller to validate --api-base before credentials are attached.
// Fixtures may also target other Stripe API hosts (e.g.
// meter-events.stripe.com), and signed-out plugin lookups go to the Dashboard
// host, so accept those too.
func validateClientBaseURL(client stripe.RequestPerformer) error {
	stripeClient, ok := client.(*stripe.Client)
	if !ok || stripeClient.BaseURL == nil {
		return nil
	}

	baseURL := stripeClient.BaseURL.String()
	err := stripe.ValidateAPIBaseURL(baseURL)
	if err == nil || stripe.ValidateFixtureAPIBaseURL(baseURL) == nil || stripe.ValidateDashboardBaseURL(baseURL) == nil {
		return nil
	}
	return err
}

func (rb *Base) performRequest(ctx context.Context, client stripe.RequestPerformer, path string, params *RequestParameters, data string, errOnStatus bool, additionalConfigure func(req *http.Request) error) ([]byte, error) {
	if err := validateClientBaseURL(client); err != nil {
		return []byte{}, err
	}

	customHeaders, err := parseCustomHeaders(params.headers)
	if err != nil {
		return []byte{}, err
	}
	if stripeClient, ok := client.(*stripe.Client); ok && len(customHeaders) > 0 {
		if stripeClient.VerbosePrintableHeaders == nil {
			stripeClient.VerbosePrintableHeaders = stripe.DefaultPrintableHeaders()
		}
		stripeClient.VerbosePrintableHeaders = appendUniqueHeaderNames(stripeClient.VerbosePrintableHeaders, customHeaders)
	}

	creds := credentialsFromPerformer(client)
	configure := func(req *http.Request) error {
		rb.setIdempotencyHeader(req, params)
		creds.ApplyAccountContextHeaders(req.Header, params.stripeAccount, params.stripeContext)
		rb.setVersionHeader(req, params, path)
		setCustomHeaders(req.Header, customHeaders)
		if additionalConfigure != nil {
			if err := additionalConfigure(req); err != nil {
				return err
			}
		}

		return nil
	}

	resp, err := client.PerformRequest(ctx, rb.Method, path, data, configure)

	if err != nil {
		return []byte{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)

	// Print upgrade notices to stderr so users never miss them, regardless of --show-headers.
	if !rb.SuppressOutput {
		if notice := resp.Header.Get("Stripe-Notice"); notice != "" {
			fmt.Fprintln(os.Stderr, ansi.Color(os.Stderr).Yellow(notice))
		}
	}

	if resp.StatusCode == 401 || (errOnStatus && resp.StatusCode >= 300) {
		requestError := compileRequestError(body, resp.StatusCode)
		requestError.HasOAKContext = creds.OAKContext != ""

		// For OAK tokens, "unauthorized" means the token was manually revoked
		// or otherwise invalidated server-side. Attempt a transparent refresh
		// and retry the request once with the new token.
		if resp.StatusCode == 401 && requestError.ErrorCode == "unauthorized" &&
			rb.Profile != nil && config.OAuthTokenRefresher != nil {
			uat, _ := rb.Profile.GetUAT()
			if strings.HasPrefix(uat, "oak_") {
				if refreshErr := config.OAuthTokenRefresher(rb.Profile); refreshErr != nil {
					return []byte{}, refreshErr
				}
				newCreds, credErr := rb.Profile.ResolveCredentials(rb.Livemode)
				if credErr != nil {
					return []byte{}, credErr
				}
				if sc, ok := client.(*stripe.Client); ok {
					sc.Credentials = newCreds
				}
				return rb.performRequest(ctx, client, path, params, data, errOnStatus, additionalConfigure)
			}
		}

		return []byte{}, requestError
	}

	if !rb.SuppressOutput {
		if err != nil {
			return []byte{}, err
		}

		// Check if the response is a PDF file
		contentType := resp.Header.Get("Content-Type")
		if strings.Contains(contentType, "application/pdf") {
			// Extract a filename from the path (e.g., /v1/quotes/qt_123/pdf -> qt_123.pdf)
			filename := extractFilenameFromPath(path, "pdf")
			if err := fsutil.RefuseWriteThroughSymlinkOS(filename, filepath.Dir(filename), filename); err != nil {
				return []byte{}, err
			}
			err := os.WriteFile(filename, body, 0644)
			if err != nil {
				return []byte{}, fmt.Errorf("failed to save PDF file: %w", err)
			}
			fmt.Printf("PDF saved to: %s\n", filename)
		} else {
			result := ansi.ColorizeJSON(string(body), rb.DarkStyle, os.Stdout)
			fmt.Println(result)
		}
	}

	return body, nil
}

// BuildDryRunOutput constructs the dry-run output for a request without executing it.
func (rb *Base) BuildDryRunOutput(creds stripe.Credentials, baseURL, path string, params *RequestParameters, additionalParams map[string]interface{}) (*DryRunOutput, error) {
	isMultipart := rb.RequestMediaType == "multipart/form-data"
	isV2 := stripe.IsV2Path(path) && !isMultipart
	if isMultipart {
		if _, err := createV1Params(params, additionalParams, nil); err != nil {
			return nil, err
		}
	}

	// Build params map
	paramsMap := make(map[string]interface{})

	if isV2 {
		dataFlagParams, err := parseJSONDataFlag(params.data)
		if err != nil {
			return nil, err
		}
		for k, v := range dataFlagParams {
			paramsMap[k] = v
		}
	} else {
		data, err := rb.dryRunV1Data(path, params, additionalParams, isMultipart)
		if err != nil {
			return nil, err
		}
		v1Params, err := parseV1DataForDryRun(data)
		if err != nil {
			return nil, err
		}
		for k, v := range v1Params {
			paramsMap[k] = v
		}
	}

	for k, v := range additionalParams {
		paramsMap[k] = v
	}

	// expand is sent in all v1 requests (body for POST/DELETE, query for GET)
	if !isV2 && len(params.expand) > 0 {
		appendDryRunExpand(paramsMap, params.expand)
	}

	// Pagination fields are GET-only
	if rb.Method == http.MethodGet {
		if params.limit != "" {
			paramsMap["limit"] = params.limit
		}
		if params.startingAfter != "" {
			paramsMap["starting_after"] = params.startingAfter
		}
		if params.endingBefore != "" {
			paramsMap["ending_before"] = params.endingBefore
		}
	}

	// Build URL using the same base+path resolution as client.go:PerformRequest,
	// stripping any query string since params are shown separately.
	parsedBase, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	parsedPath, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	parsedPath.RawQuery = ""
	fullURL := parsedBase.ResolveReference(parsedPath).String()

	// Build headers
	headers := make(map[string]string)

	if v := rb.computeVersionHeader(params, path); v != "" {
		headers["Stripe-Version"] = v
	}

	if rb.Method != http.MethodGet {
		headers["Content-Type"] = rb.dryRunContentType(path)
	}

	if params.idempotency != "" {
		headers["Idempotency-Key"] = params.idempotency
	}
	accountContextHeaders := make(http.Header)
	creds.ApplyAccountContextHeaders(accountContextHeaders, params.stripeAccount, params.stripeContext)
	for key, vals := range accountContextHeaders {
		if len(vals) > 0 {
			headers[key] = vals[0]
		}
	}
	if creds.OAKLivemode != nil {
		headers["Stripe-Livemode"] = strconv.FormatBool(*creds.OAKLivemode)
	}

	if creds.Token != "" && len(creds.Token) >= 12 {
		headers["Authorization"] = "Bearer " + config.RedactAPIKey(creds.Token)
	} else if creds.Token != "" {
		headers["Authorization"] = "Bearer " + creds.Token
	}

	customHeaders, err := parseCustomHeaders(params.headers)
	if err != nil {
		return nil, err
	}
	for name, values := range customHeaders {
		headers[name] = values[len(values)-1]
	}

	return &DryRunOutput{
		DryRun: DryRunDetails{
			Method:  rb.Method,
			URL:     fullURL,
			Params:  paramsMap,
			Headers: headers,
		},
	}, nil
}

// appendDryRunExpand adds expand fields to paramsMap, after any expand[]
// values already present (for example from the endpoint's query string).
func appendDryRunExpand(paramsMap map[string]interface{}, expand []string) {
	expandList, _ := paramsMap["expand"].([]interface{})
	if expandList == nil {
		expandList = []interface{}{}
	}
	for _, field := range expand {
		expandList = append(expandList, field)
	}
	paramsMap["expand"] = expandList
}

// dryRunV1Data returns the v1 data entries to show in dry-run output. For GET
// requests with an embedded query string it mirrors the real request: the
// query parameters are defaults that explicit parameters override.
func (rb *Base) dryRunV1Data(path string, params *RequestParameters, additionalParams map[string]interface{}, isMultipart bool) ([]string, error) {
	if rb.Method != http.MethodGet || isMultipart || !strings.Contains(path, "?") {
		return params.data, nil
	}

	explicit, err := createV1Params(params, additionalParams, nil)
	if err != nil {
		return nil, err
	}
	endpointData, err := endpointQueryData(path, explicit)
	if err != nil {
		return nil, err
	}

	data := make([]string, 0, len(endpointData)+len(params.data))
	data = append(data, endpointData...)
	return append(data, params.data...), nil
}

func (rb *Base) dryRunContentType(path string) string {
	switch {
	case rb.RequestMediaType == "multipart/form-data":
		return "multipart/form-data"
	case stripe.IsV2Path(path):
		return "application/json"
	default:
		return "application/x-www-form-urlencoded"
	}
}

// parseV1DataForDryRun parses v1 key=value data entries into a nested map.
// Supports bracket notation: metadata[foo]=bar → {"metadata": {"foo": "bar"}}
//
// Go's url.ParseQuery handles URL-encoded query strings but returns a flat
// map[string][]string — it does not reconstruct bracket-notation nesting.
// No standard Go library covers this pattern, which originates from Rails/PHP
// conventions adopted by the Stripe v1 API. setNestedValue handles it manually.
func parseV1DataForDryRun(data []string) (map[string]interface{}, error) {
	result := make(map[string]interface{})
	for _, datum := range data {
		split := strings.SplitN(datum, "=", 2)
		if len(split) < 2 {
			return nil, errorcategory.Errorf(errorcategory.UserInput, "invalid data argument: %s", datum)
		}
		setNestedValue(result, split[0], split[1])
	}
	return result, nil
}

// setNestedValue sets a value in a nested map using bracket notation keys.
// e.g. "metadata[foo]" → sets result["metadata"]["foo"] = value
func setNestedValue(m map[string]interface{}, key string, value string) {
	bracketIdx := strings.Index(key, "[")
	if bracketIdx == -1 {
		m[key] = value
		return
	}

	topKey := key[:bracketIdx]
	rest := key[bracketIdx+1:]
	closeIdx := strings.Index(rest, "]")
	if closeIdx == -1 {
		// malformed, treat as simple key
		m[key] = value
		return
	}

	innerKey := rest[:closeIdx]
	remaining := rest[closeIdx+1:]

	if innerKey == "" {
		// array notation: key[]=value
		existing, ok := m[topKey]
		if !ok {
			m[topKey] = []interface{}{value}
			return
		}
		if arr, ok := existing.([]interface{}); ok {
			m[topKey] = append(arr, value)
		}
		return
	}

	// nested object: key[innerKey]...=value
	existing, ok := m[topKey]
	if !ok {
		existing = make(map[string]interface{})
		m[topKey] = existing
	}
	if nested, ok := existing.(map[string]interface{}); ok {
		setNestedValue(nested, innerKey+remaining, value)
	}
}

func compileRequestError(body []byte, statusCode int) RequestError {
	type requestErrorContent struct {
		Code    string `json:"code"`
		Type    string `json:"type"`
		Message string `json:"message"`
	}

	type requestErrorBody struct {
		Content requestErrorContent `json:"error"`
	}

	var errorBody requestErrorBody
	json.Unmarshal(body, &errorBody)

	msg := "Request failed"
	return RequestError{
		msg:        msg,
		StatusCode: statusCode,
		ErrorType:  errorBody.Content.Type,
		ErrorCode:  errorBody.Content.Code,
		Message:    errorBody.Content.Message,
		Body:       string(body),
	}
}

// extractFilenameFromPath extracts a meaningful filename from an API path
// For example: /v1/quotes/qt_123/pdf -> qt_123.pdf
func extractFilenameFromPath(path string, extension string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")

	// Look for an ID-like part (starts with common Stripe prefixes)
	for _, part := range parts {
		if strings.HasPrefix(part, "qt_") ||
			strings.HasPrefix(part, "in_") ||
			strings.HasPrefix(part, "pi_") ||
			strings.HasPrefix(part, "ch_") ||
			strings.HasPrefix(part, "file_") {
			return part + "." + extension
		}
	}

	// Fallback: use the last meaningful part before the extension
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != extension && parts[i] != "" {
			return parts[i] + "." + extension
		}
	}

	// Final fallback
	return "download." + extension
}

// Confirm calls the confirmCommand() function, triggering the confirmation process
func (rb *Base) Confirm() (bool, error) {
	return rb.confirmCommand()
}

// BuildDataForV1Request transforms the v2 post data into v1 post request param shape
func BuildDataForV1Request(method, apiBaseURL string, requestParams *RequestParameters, additionalParams map[string]interface{}, queryRespMap map[string]gjson.Result) (string, error) {
	return buildDataForV1Request(method, apiBaseURL, "", requestParams, additionalParams, queryRespMap)
}

// buildDataForV1Request builds the encoded v1 request parameters. For GET
// requests, parameters embedded in the endpoint's query string are included as
// defaults that explicit parameters override.
func buildDataForV1Request(method, apiBaseURL, endpoint string, requestParams *RequestParameters, additionalParams map[string]interface{}, queryRespMap map[string]gjson.Result) (string, error) {
	req := Base{
		Method:         strings.ToUpper(method),
		SuppressOutput: true,
		APIBaseURL:     apiBaseURL,
	}

	v1Params, err := createV1Params(requestParams, additionalParams, queryRespMap)
	if err != nil {
		return "", err
	}

	if req.Method == http.MethodGet {
		endpointData, err := endpointQueryData(endpoint, v1Params)
		if err != nil {
			return "", err
		}
		// v1Params is a fresh value built above, so the caller's parameters are untouched.
		v1Params.data = append(endpointData, v1Params.data...)
	}

	dataStr, err := req.BuildDataForRequest(v1Params)
	if err != nil {
		return "", err
	}

	return dataStr, nil
}

// endpointQueryData returns the query parameters embedded in endpoint as
// decoded key=value entries, in their original order. An entry is dropped when
// the same key is also supplied explicitly (explicit holds the effective -d,
// property-flag and pagination values), except for append-style keys ending
// in "[]", whose values are always kept. The URL
// values are decoded once here and encoded once by BuildDataForRequest.
//
// url.ParseQuery is deliberately not used: it returns an unordered map, and v1
// parameter order matters (see BuildDataForRequest).
func endpointQueryData(endpoint string, explicit *RequestParameters) ([]string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, errorcategory.Errorf(errorcategory.UserInput, "invalid request path: %s", err)
	}
	if parsed.RawQuery == "" {
		return nil, nil
	}

	explicitKeys := make(map[string]bool)
	for _, datum := range explicit.data {
		explicitKeys[strings.SplitN(datum, "=", 2)[0]] = true
	}
	for key, value := range map[string]string{
		"limit":          explicit.limit,
		"starting_after": explicit.startingAfter,
		"ending_before":  explicit.endingBefore,
	} {
		if value != "" {
			explicitKeys[key] = true
		}
	}

	data := []string{}
	for _, pair := range strings.Split(parsed.RawQuery, "&") {
		if pair == "" {
			continue
		}
		rawKey, rawValue, _ := strings.Cut(pair, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			return nil, errorcategory.Errorf(errorcategory.UserInput, "invalid query parameter in path: %s", pair)
		}
		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			return nil, errorcategory.Errorf(errorcategory.UserInput, "invalid query parameter in path: %s", pair)
		}
		if explicitKeys[key] && !strings.HasSuffix(key, "[]") {
			continue
		}
		data = append(data, key+"="+value)
	}

	return data, nil
}

// createV1Params combine the data flag and property flag parameters into request parameters
func createV1Params(requestParams *RequestParameters, additionalParams map[string]interface{}, queryRespMap map[string]gjson.Result) (*RequestParameters, error) {
	// clean up data param arrays
	dataFlagParams := make([]string, 0)
	for _, datum := range requestParams.data {
		split := strings.SplitN(datum, "=", 2)
		if len(split) < 2 {
			return nil, errorcategory.Errorf(errorcategory.UserInput, "invalid data argument: %s", datum)
		}

		if _, ok := additionalParams[split[0]]; ok {
			return nil, errorcategory.Errorf(errorcategory.UserInput, "flag %q already set", split[0])
		}

		dataFlagParams = append(dataFlagParams, datum)
	}

	// merge params
	result := RequestParameters{}
	result.AppendData(dataFlagParams)
	result.AppendExpand(requestParams.expand)
	result.startingAfter = requestParams.startingAfter
	result.endingBefore = requestParams.endingBefore
	result.SetIdempotency(requestParams.idempotency)
	result.limit = requestParams.limit
	result.SetStripeAccount("")
	result.SetVersion("")

	parsed, err := parsers.ParseToFormData(additionalParams, queryRespMap)
	if err != nil {
		return &result, err
	}
	result.AppendData(parsed)

	return &result, nil
}

// BuildDataForRequest builds request payload
// Note: We converted to using two arrays to track keys and values, with our own
// implementation of Go's url.Values Encode function due to our query parameters being
// order sensitive for API requests involving arrays like `items` for `/v1/orders`.
// Go's url.Values uses Go's map, which jumbles the key ordering, and their Encode
// implementation sorts keys by alphabetical order, but this doesn't work for us since
// some API endpoints have required parameter ordering. Yes, this is hacky, but it works.
func (rb *Base) BuildDataForRequest(params *RequestParameters) (string, error) {
	keys := []string{}
	values := []string{}

	if len(params.data) > 0 || len(params.expand) > 0 {
		for _, datum := range params.data {
			splitDatum := strings.SplitN(datum, "=", 2)

			if len(splitDatum) < 2 {
				return "", errorcategory.Errorf(errorcategory.UserInput, "invalid data argument: %s", datum)
			}

			keys = append(keys, splitDatum[0])
			values = append(values, splitDatum[1])
		}

		for _, datum := range params.expand {
			keys = append(keys, "expand[]")
			values = append(values, datum)
		}
	}

	if rb.Method == http.MethodGet {
		if params.limit != "" {
			keys = append(keys, "limit")
			values = append(values, params.limit)
		}

		if params.startingAfter != "" {
			keys = append(keys, "starting_after")
			values = append(values, params.startingAfter)
		}

		if params.endingBefore != "" {
			keys = append(keys, "ending_before")
			values = append(values, params.endingBefore)
		}
	}

	return encode(keys, values), nil
}

// BuildDataForV2Request encodes the parameters for the API request.
//
// For GET requests, it merges these params and URL-encodes them:
//
//  1. the URL query params
//  2. params from the --data flag
//  3. any additional params from the caller
//
// For non-GET requests, it merges these params and marshalls them to JSON:
//
//  1. params from the --data flag
//  2. any additional params from the caller
func BuildDataForV2Request(method string, path string, data []string, additionalParams map[string]interface{}) (string, error) {
	dataFlagParams, err := parseJSONDataFlag(data)
	if err != nil {
		return "", err
	}

	// GET params are URL encoded
	if method == http.MethodGet {
		pathFragment, err := url.Parse(path)
		if err != nil {
			return "", err
		}
		urlQueryParams := pathFragment.Query()
		if err := setQueryParams(&urlQueryParams, dataFlagParams); err != nil {
			return "", err
		}
		if err := setQueryParams(&urlQueryParams, additionalParams); err != nil {
			return "", err
		}
		return urlQueryParams.Encode(), nil
	}

	// non-GET params are marshaled to JSON
	for k, v := range additionalParams {
		dataFlagParams[k] = v
	}
	marshaled, err := json.Marshal(dataFlagParams)
	if err != nil {
		return "", err
	}

	params := string(marshaled)

	if params == "{}" {
		params = ""
	}
	return params, nil
}

var errJSONDataFlagInvalid = errorcategory.New(errorcategory.UserInput, "v2 API takes a single 'data' param containing a full JSON string")

func parseJSONDataFlag(data []string) (map[string]interface{}, error) {
	dataFlagParams := make(map[string]interface{})
	if len(data) == 0 {
		return dataFlagParams, nil
	}

	jsonData := strings.TrimSpace(data[0])
	isKeyValueData, _ := regexp.MatchString(`^\w+=.*$`, jsonData)
	if len(data) > 1 || len(jsonData) == 0 || isKeyValueData {
		return nil, errJSONDataFlagInvalid
	}

	if err := json.Unmarshal([]byte(jsonData), &dataFlagParams); err != nil {
		return nil, errorcategory.Errorf(errorcategory.UserInput, "data is invalid json: %s", data)
	}

	return dataFlagParams, nil
}

func setQueryParams(queryParams *url.Values, paramsMap map[string]interface{}) error {
	for k, v := range paramsMap {
		switch val := reflect.ValueOf(v); val.Kind() {
		case reflect.Slice:
			for _, vv := range v.([]interface{}) {
				str, err := toString(vv)
				if err != nil {
					return err
				}
				queryParams.Add(k, str)
			}
		default:
			str, err := toString(v)
			if err != nil {
				return err
			}
			queryParams.Set(k, str)
		}
	}
	return nil
}

func (rb *Base) buildMultiPartRequest(params *RequestParameters) (*bytes.Buffer, string, error) {
	var body bytes.Buffer
	mp := multipart.NewWriter(&body)

	for _, datum := range params.data {
		splitDatum := strings.SplitN(datum, "=", 2)

		if len(splitDatum) < 2 {
			return nil, "", errorcategory.Errorf(errorcategory.UserInput, "invalid data argument: %s", datum)
		}

		key := splitDatum[0]
		val := splitDatum[1]

		// Param values that are prefixed with @ will be parsed as a form file
		if strings.HasPrefix(val, "@") {
			val = val[1:]
			file, err := os.Open(val)
			if err != nil {
				return nil, "", errorcategory.Errorf(errorcategory.UserInput, "unable to open upload file %q: %w", val, err)
			}
			part, err := mp.CreateFormFile(key, filepath.Base(val))
			if err != nil {
				file.Close()
				return nil, "", err
			}
			_, copyErr := io.Copy(part, file)
			closeErr := file.Close()
			if copyErr != nil {
				return nil, "", errorcategory.Errorf(errorcategory.UserInput, "unable to read upload file %q: %w", val, copyErr)
			}
			if closeErr != nil {
				return nil, "", closeErr
			}
		} else {
			if err := mp.WriteField(key, val); err != nil {
				return nil, "", err
			}
		}
	}
	for _, field := range params.expand {
		if err := mp.WriteField("expand[]", field); err != nil {
			return nil, "", err
		}
	}
	if err := mp.Close(); err != nil {
		return nil, "", err
	}

	return &body, mp.FormDataContentType(), nil
}

// encode creates a url encoded string with the request parameters
func encode(keys []string, values []string) string {
	var buf strings.Builder

	for i := range keys {
		key := keys[i]
		value := values[i]

		keyEscaped := url.QueryEscape(key)

		// Don't use strict form encoding by changing the square bracket
		// control characters back to their literals. This is fine by the
		// server, and makes these parameter strings easier to read.
		keyEscaped = strings.ReplaceAll(keyEscaped, "%5B", "[")
		keyEscaped = strings.ReplaceAll(keyEscaped, "%5D", "]")

		if buf.Len() > 0 {
			buf.WriteByte('&')
		}

		buf.WriteString(keyEscaped)
		buf.WriteByte('=')
		buf.WriteString(url.QueryEscape(value))
	}

	return buf.String()
}

func (rb *Base) setIdempotencyHeader(request *http.Request, params *RequestParameters) {
	if params.idempotency != "" {
		request.Header.Set("Idempotency-Key", params.idempotency)

		if rb.Method == http.MethodGet || rb.Method == http.MethodDelete {
			warning := fmt.Sprintf(
				"Warning: sending an idempotency key with a %s request has no effect and should be avoided, as %s requests are idempotent by definition.",
				rb.Method,
				rb.Method,
			)
			fmt.Println(warning)
		}
	}
}

func (rb *Base) computeVersionHeader(params *RequestParameters, path string) string {
	switch {
	case params.version != "":
		return params.version
	case rb.IsPreviewCommand:
		return StripePreviewVersionHeaderValue
	case stripe.IsV2Path(path):
		return StripeVersionHeaderValue
	}
	return ""
}

func parseCustomHeaders(headers []string) (http.Header, error) {
	parsed := make(http.Header)
	for _, header := range headers {
		name, value, ok := strings.Cut(header, ":")
		if !ok {
			return nil, errorcategory.New(errorcategory.UserInput, "invalid header: expected name: value")
		}
		if !isValidHeaderName(name) {
			return nil, errorcategory.New(errorcategory.UserInput, "invalid header name")
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, errorcategory.New(errorcategory.UserInput, "invalid header value")
		}
		value = strings.Trim(value, " \t")
		parsed.Set(name, value)
	}
	return parsed, nil
}

func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, char := range name {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", char) {
			continue
		}
		return false
	}
	return true
}

func setCustomHeaders(destination, custom http.Header) {
	for name, values := range custom {
		for _, value := range values {
			destination.Set(name, value)
		}
	}
}

func appendUniqueHeaderNames(names []string, headers http.Header) []string {
	seen := make(map[string]struct{}, len(names)+len(headers))
	for _, name := range names {
		seen[strings.ToLower(name)] = struct{}{}
	}
	for name := range headers {
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		names = append(names, name)
		seen[key] = struct{}{}
	}
	return names
}

func (rb *Base) setVersionHeader(request *http.Request, params *RequestParameters, path string) {
	if v := rb.computeVersionHeader(params, path); v != "" {
		request.Header.Set("Stripe-Version", v)
	}
}

func (rb *Base) confirmCommand() (bool, error) {
	reader := bufio.NewReader(os.Stdin)
	return rb.getUserConfirmation(reader)
}

func (rb *Base) getUserConfirmation(reader *bufio.Reader) (bool, error) {
	if _, needsConfirmation := confirmationCommands[rb.Method]; needsConfirmation && !rb.autoConfirm {
		confirmationPrompt := fmt.Sprintf("Are you sure you want to perform the command: %s?\nEnter 'yes' to confirm: ", rb.Method)
		fmt.Print(confirmationPrompt)

		input, err := reader.ReadString('\n')
		if err != nil {
			return false, err
		}

		// remove whitespace from either side of the input, as ReadString returns with \n at the end
		input = strings.ToLower(strings.Trim(input, " \r\n"))

		return strings.Compare(input, "yes") == 0, nil
	}

	// Always confirm the command if it does not require explicit user confirmation
	return true, nil
}

func createOrNormalizePath(arg string) (string, error) {
	if idRegex.Match([]byte(arg)) {
		matches := idRegex.FindStringSubmatch(arg)

		if path, ok := idURLMap[matches[1]]; ok {
			return path + arg, nil
		}

		return "", errorcategory.Errorf(errorcategory.UserInput, "unrecognized object id: %s", arg)
	}

	return normalizePath(arg), nil
}

func normalizePath(path string) string {
	if strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v2/") {
		return path
	}

	if strings.HasPrefix(path, "v1/") || strings.HasPrefix(path, "v2/") {
		return "/" + path
	}

	if strings.HasPrefix(path, "/") {
		return "/v1" + path
	}

	return "/v1/" + path
}

func toString(value interface{}) (string, error) {
	switch val := reflect.ValueOf(value); val.Kind() {
	case reflect.String:
		return val.String(), nil
	case reflect.Float64:
		return fmt.Sprintf("%v", val.Float()), nil
	case reflect.Int:
		return strconv.FormatInt(val.Int(), 10), nil
	case reflect.Bool:
		return strconv.FormatBool(val.Bool()), nil
	default:
		return "", errorcategory.Errorf(errorcategory.UserInput, "unsupported query param type: %s", val.Kind().String())
	}
}
