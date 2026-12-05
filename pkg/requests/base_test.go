package requests

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

func TestRequestErrorHTTPStatusCode(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
	}{
		{err: RequestError{StatusCode: http.StatusInternalServerError}, status: http.StatusInternalServerError},
		{err: &RequestError{StatusCode: http.StatusNotFound}, status: http.StatusNotFound},
	} {
		var statusErr interface{ HTTPStatusCode() int }
		require.True(t, errors.As(fmt.Errorf("wrapped: %w", test.err), &statusErr))
		require.Equal(t, test.status, statusErr.HTTPStatusCode())
	}
}

func TestBuildDataForRequest(t *testing.T) {
	rb := Base{}
	params := &RequestParameters{data: []string{"bender=robot", "fry=human"}}
	expected := "bender=robot&fry=human"

	output, _ := rb.BuildDataForRequest(params)
	require.Equal(t, expected, output)
}

func TestBuildDataForRequestParamOrdering(t *testing.T) {
	rb := Base{}
	params := &RequestParameters{data: []string{"fry=human", "bender=robot"}}
	expected := "fry=human&bender=robot"

	output, _ := rb.BuildDataForRequest(params)
	require.Equal(t, expected, output)
}

func TestBuildDataForRequestExpand(t *testing.T) {
	rb := Base{}
	params := &RequestParameters{expand: []string{"futurama.employees", "futurama.ships"}}
	expected := "expand[]=futurama.employees&expand[]=futurama.ships"

	output, _ := rb.BuildDataForRequest(params)
	require.Equal(t, expected, output)
}

func TestBuildDataForRequestPagination(t *testing.T) {
	rb := Base{}
	rb.Method = http.MethodGet

	params := &RequestParameters{
		limit:         "10",
		startingAfter: "bender",
		endingBefore:  "leela",
	}

	expected := "limit=10&starting_after=bender&ending_before=leela"

	output, _ := rb.BuildDataForRequest(params)
	require.Equal(t, expected, output)
}

func TestBuildDataForRequestGetOnly(t *testing.T) {
	rb := Base{}
	rb.Method = http.MethodPost

	params := &RequestParameters{
		limit:         "10",
		startingAfter: "bender",
		endingBefore:  "leela",
	}

	expected := ""

	output, _ := rb.BuildDataForRequest(params)
	require.Equal(t, expected, output)
}

func TestBuildDataForRequestInvalidArgument(t *testing.T) {
	rb := Base{}
	params := &RequestParameters{data: []string{"bender=robot", "fry"}}
	expected := "invalid data argument: fry"

	data, err := rb.BuildDataForRequest(params)
	require.Equal(t, "", data)
	require.Equal(t, expected, err.Error())
}

func TestMakeRequest(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK!"))

		reqBody, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/foo/bar", r.URL.Path)
		require.Equal(t, "Bearer sk_test_1234", r.Header.Get("Authorization"))
		require.Equal(t, "value:with:colons", r.Header.Get("X-Test-Header"))
		require.NotEmpty(t, r.UserAgent())
		require.NotEmpty(t, r.Header.Get("X-Stripe-Client-User-Agent"))
		require.Equal(t, "bender=robot&fry=human&expand[]=futurama.employees&expand[]=futurama.ships", r.URL.RawQuery)
		require.Equal(t, "", string(reqBody))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL}
	rb.Method = http.MethodGet

	params := &RequestParameters{
		data:    []string{"bender=robot", "fry=human"},
		expand:  []string{"futurama.employees", "futurama.ships"},
		headers: []string{"X-Test-Header: value:with:colons"},
	}

	_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/foo/bar", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestParseCustomHeaders(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		headers, err := parseCustomHeaders([]string{"x-test-header: value:with:colons", "X-Other: other"})
		require.NoError(t, err)
		require.Equal(t, "value:with:colons", headers.Get("X-Test-Header"))
		require.Equal(t, "other", headers.Get("X-Other"))
	})

	for _, testCase := range []struct {
		name   string
		header string
	}{
		{name: "missing separator", header: "X-Test-Header"},
		{name: "empty name", header: ": value"},
		{name: "invalid name", header: "Test Header: value"},
		{name: "invalid value", header: "X-Test-Header: line1\nline2"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := parseCustomHeaders([]string{testCase.header})
			require.Error(t, err)
		})
	}
}

func TestAppendUniqueHeaderNames(t *testing.T) {
	names := appendUniqueHeaderNames(
		[]string{"Stripe-Version", "X-Existing"},
		http.Header{"stripe-version": []string{"2020-08-27"}, "X-New": []string{"value"}},
	)

	require.Equal(t, []string{"Stripe-Version", "X-Existing", "X-New"}, names)
}

func TestMakeRequest_RefusesWriteThroughPDFSymlink(t *testing.T) {
	tempDir := t.TempDir()
	oldWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tempDir))
	t.Cleanup(func() {
		require.NoError(t, os.Chdir(oldWD))
	})

	victimFile := filepath.Join(tempDir, "victim")
	require.NoError(t, os.WriteFile(victimFile, []byte("original"), 0o644))
	require.NoError(t, os.Symlink(victimFile, filepath.Join(tempDir, "qt_123.pdf")))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("%PDF-1.4"))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL}
	rb.Method = http.MethodGet

	params := &RequestParameters{}
	_, err = rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v1/quotes/qt_123/pdf", params, make(map[string]interface{}), false, nil)
	require.ErrorContains(t, err, "symlink")

	victimContents, err := os.ReadFile(victimFile)
	require.NoError(t, err)
	require.Equal(t, "original", string(victimContents))
}

func TestMakeRequest_GetV2(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK!"))

		reqBody, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/v2/core/events", r.URL.Path)
		require.Equal(t, "Bearer sk_test_1234", r.Header.Get("Authorization"))
		require.NotEmpty(t, r.UserAgent())
		require.NotEmpty(t, r.Header.Get("X-Stripe-Client-User-Agent"))
		require.Equal(t, "created%5Bgte%5D=2026-01-01T00%3A00%3A00Z&limit=10&types=v2.core.event_destination.ping&types=v1.billing.meter.no_meter_found", r.URL.RawQuery)
		require.Equal(t, "", string(reqBody))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL}
	rb.Method = http.MethodGet

	params := &RequestParameters{
		data: []string{`{
			"created": {"gte": "2026-01-01T00:00:00Z"},
			"limit": 10,
			"types": [
				"v2.core.event_destination.ping",
				"v1.billing.meter.no_meter_found"
			]
		}`},
	}

	_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v2/core/events", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestMakeRequest_PostV2(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK!"))

		reqBody, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v2/core/event_destinations", r.URL.Path)
		require.Equal(t, "Bearer sk_test_1234", r.Header.Get("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.NotEmpty(t, r.UserAgent())
		require.NotEmpty(t, r.Header.Get("X-Stripe-Client-User-Agent"))
		require.Equal(t, "", r.URL.RawQuery)
		require.Equal(t, `{"name":"foo"}`, string(reqBody))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL}
	rb.Method = http.MethodPost

	params := &RequestParameters{
		data: []string{`{"name": "foo"}`},
	}

	_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v2/core/event_destinations", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestMakeRequest_ErrOnStatus(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(":("))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL}
	rb.Method = http.MethodGet

	params := &RequestParameters{}

	_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/foo/bar", params, make(map[string]interface{}), true, nil)
	require.Error(t, err)
	require.Equal(t, "Request failed, status=500, body=:(", err.Error())
}

func TestMakeRequest_ErrOnAPIKeyExpired(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`
{
  "error": {
    "code": "api_key_expired",
    "doc_url": "https://stripe.com/docs/error-codes/api-key-expired",
    "message": "Expired API Key provided: rk_test_***123",
    "type": "invalid_request_error"
  }
}
		`))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL}
	rb.Method = http.MethodGet

	params := &RequestParameters{}

	_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/foo/bar", params, make(map[string]interface{}), false, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Request failed, status=401, body=")
}

func TestMakeMultiPartRequest(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "fixture.pdf")
	contents := []byte("upload bytes\x00\xff\n")
	require.NoError(t, os.WriteFile(filePath, contents, 0600))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/foo/bar", r.URL.Path)
		require.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		require.Equal(t, "test-idempotency", r.Header.Get("Idempotency-Key"))
		require.Equal(t, "test-account", r.Header.Get("Stripe-Account"))
		require.Equal(t, "test-context", r.Header.Get("Stripe-Context"))
		require.Equal(t, "2025-01-01", r.Header.Get("Stripe-Version"))
		require.Equal(t, "test-value", r.Header.Get("X-Test-Header"))
		require.NotEmpty(t, r.UserAgent())
		require.Contains(t, r.Header.Get("Content-Type"), "multipart/form-data; boundary=")
		require.NoError(t, r.ParseMultipartForm(1<<20))
		defer r.MultipartForm.RemoveAll()
		require.Equal(t, []string{"app_upload"}, r.MultipartForm.Value["purpose"])
		require.Equal(t, []string{"ordinary text"}, r.MultipartForm.Value["description"])
		require.Equal(t, []string{"first", "second"}, r.MultipartForm.Value["expand[]"])
		upload, header, err := r.FormFile("file")
		require.NoError(t, err)
		defer upload.Close()
		require.Equal(t, "fixture.pdf", header.Filename)
		require.Equal(t, `form-data; name="file"; filename="fixture.pdf"`, header.Header.Get("Content-Disposition"))
		actual, err := io.ReadAll(upload)
		require.NoError(t, err)
		require.Equal(t, contents, actual)
		w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost, SuppressOutput: true}
	params := &RequestParameters{
		data:          []string{"purpose=app_upload", "file=@" + filePath},
		expand:        []string{"first", "second"},
		idempotency:   "test-idempotency",
		stripeAccount: "test-account",
		stripeContext: "test-context",
		version:       "2025-01-01",
		headers:       []string{"X-Test-Header: test-value"},
	}
	_, err := rb.MakeMultiPartRequestWithAdditionalParams(context.Background(), stripe.NewAPIKeyCredentials("test-token"), "/foo/bar", params, map[string]interface{}{"description": "ordinary text"}, true)
	require.NoError(t, err)
}

func TestMakeMultiPartRequestBackwardCompatibleSignature(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "fixture.pdf")
	require.NoError(t, os.WriteFile(filePath, []byte("data"), 0600))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseMultipartForm(1<<20))
		defer r.MultipartForm.RemoveAll()
		require.Equal(t, []string{"app_upload"}, r.MultipartForm.Value["purpose"])
		w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost, SuppressOutput: true}
	params := &RequestParameters{data: []string{"purpose=app_upload", "file=@" + filePath}}
	_, err := rb.MakeMultiPartRequest(context.Background(), stripe.NewAPIKeyCredentials("test-token"), "/foo/bar", params, true)
	require.NoError(t, err)
}

func TestMakeMultiPartRequestInvalidInput(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	for _, tc := range []struct {
		name       string
		data       []string
		additional map[string]interface{}
		message    string
	}{
		{"duplicate", []string{"purpose=raw"}, map[string]interface{}{"purpose": "generated"}, `flag "purpose" already set`},
		{"invalid data", []string{"invalid"}, nil, "invalid data argument"},
		{"missing file", []string{"file=@" + filepath.Join(t.TempDir(), "missing.pdf")}, nil, "unable to open upload file"},
		{"unreadable file", []string{"file=@" + t.TempDir()}, nil, "upload file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rb.MakeMultiPartRequestWithAdditionalParams(context.Background(), stripe.Credentials{}, "/upload", &RequestParameters{data: tc.data}, tc.additional, false)
			require.ErrorContains(t, err, tc.message)
			category, ok := errorcategory.Get(err)
			require.True(t, ok)
			require.Equal(t, errorcategory.UserInput, category)
		})
	}
}

func TestBuildDryRunOutputMultipart(t *testing.T) {
	rb := Base{Method: http.MethodPost, RequestMediaType: "multipart/form-data"}
	missingPath := "@" + filepath.Join(t.TempDir(), "missing.pdf")
	params := &RequestParameters{data: []string{"file=" + missingPath}, expand: []string{"first", "second"}}
	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://example.com", "/v1/example", params, map[string]interface{}{"purpose": "dispute_evidence"})
	require.NoError(t, err)
	require.Equal(t, "multipart/form-data", output.DryRun.Headers["Content-Type"])
	require.Equal(t, missingPath, output.DryRun.Params["file"])
	require.Equal(t, "dispute_evidence", output.DryRun.Params["purpose"])
	require.Equal(t, []interface{}{"first", "second"}, output.DryRun.Params["expand"])
	_, err = rb.BuildDryRunOutput(stripe.Credentials{}, "https://example.com", "/v1/example", params, map[string]interface{}{"file": "duplicate"})
	require.ErrorContains(t, err, `flag "file" already set`)
}

func TestMakeRequestEncoding(t *testing.T) {
	for _, tc := range []struct {
		path        string
		contentType string
		body        string
	}{
		{"/v1/example", "application/x-www-form-urlencoded", "description=ordinary+text"},
		{"/v2/example", "application/json", `{"description":"ordinary text"}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, tc.contentType, r.Header.Get("Content-Type"))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, tc.body, string(body))
				w.Write([]byte(`{}`))
			}))
			defer ts.Close()
			rb := Base{Method: http.MethodPost, APIBaseURL: ts.URL, SuppressOutput: true}
			_, err := rb.MakeRequest(context.Background(), stripe.Credentials{}, tc.path, &RequestParameters{}, map[string]interface{}{"description": "ordinary text"}, false, nil)
			require.NoError(t, err)
		})
	}
}

func TestGetUserConfirmationRequired(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader("yes\n"))

	rb := Base{}
	rb.Method = http.MethodDelete
	rb.autoConfirm = false

	confirmed, err := rb.getUserConfirmation(reader)
	require.True(t, confirmed)
	require.NoError(t, err)
}

func TestGetUserConfirmationNotRequired(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader(""))

	rb := Base{}
	rb.Method = http.MethodGet
	rb.autoConfirm = false

	confirmed, err := rb.getUserConfirmation(reader)
	require.True(t, confirmed)
	require.NoError(t, err)
}

func TestGetUserConfirmationAutoConfirm(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader(""))

	rb := Base{}
	rb.Method = http.MethodDelete
	rb.autoConfirm = true

	confirmed, err := rb.getUserConfirmation(reader)
	require.True(t, confirmed)
	require.NoError(t, err)
}

func TestGetUserConfirmationNoConfirm(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader("blah\n"))

	rb := Base{}
	rb.Method = http.MethodDelete
	rb.autoConfirm = false

	confirmed, err := rb.getUserConfirmation(reader)
	require.False(t, confirmed)
	require.NoError(t, err)
}

func TestNormalizePath(t *testing.T) {
	require.Equal(t, "/v1/charges", normalizePath("/v1/charges"))
	require.Equal(t, "/v1/charges", normalizePath("v1/charges"))
	require.Equal(t, "/v1/charges", normalizePath("/charges"))
	require.Equal(t, "/v1/charges", normalizePath("charges"))

	require.Equal(t, "/v2/core/events", normalizePath("/v2/core/events"))
	require.Equal(t, "/v2/core/events", normalizePath("v2/core/events"))
}

func TestCreateOrNormalizePath(t *testing.T) {
	result, _ := createOrNormalizePath("ch_12345")
	require.Equal(t, "/v1/charges/ch_12345", result)

	result, _ = createOrNormalizePath("cs_test_12345")
	require.Equal(t, "/v1/checkout/sessions/cs_test_12345", result)

	result, _ = createOrNormalizePath("cs_live_12345")
	require.Equal(t, "/v1/checkout/sessions/cs_live_12345", result)

	result, _ = createOrNormalizePath("sub_sched_12345")
	require.Equal(t, "/v1/subscription_schedules/sub_sched_12345", result)

	result, _ = createOrNormalizePath("/v1/charges")
	require.Equal(t, "/v1/charges", result)

	result, _ = createOrNormalizePath("v1/charges")
	require.Equal(t, "/v1/charges", result)

	result, _ = createOrNormalizePath("/charges")
	require.Equal(t, "/v1/charges", result)

	result, _ = createOrNormalizePath("charges")
	require.Equal(t, "/v1/charges", result)
}

func TestIsAPIKeyExpiredError(t *testing.T) {
	for _, tt := range []struct {
		statusCode int
		errorCode  string
		want       bool
	}{
		{200, "", false},
		{401, "authentication_required", false},
		{500, "api_key_expired", false},
		{401, "api_key_expired", true},
	} {
		t.Run(fmt.Sprintf("status=%v,code=%q", tt.statusCode, tt.errorCode), func(t *testing.T) {
			err := RequestError{
				StatusCode: tt.statusCode,
				ErrorCode:  tt.errorCode,
			}
			require.Equal(t, tt.want, IsAPIKeyExpiredError(err))
		})
	}

	t.Run("non-RequestError", func(t *testing.T) {
		require.False(t, IsAPIKeyExpiredError(fmt.Errorf("other")))
	})
}

func TestIsMorePermissionsRequiredError(t *testing.T) {
	for _, tt := range []struct {
		statusCode int
		errorCode  string
		want       bool
	}{
		{200, "", false},
		{403, "resource_missing", false},
		{500, "more_permissions_required", false},
		{403, "more_permissions_required", true},
	} {
		t.Run(fmt.Sprintf("status=%v,code=%q", tt.statusCode, tt.errorCode), func(t *testing.T) {
			err := RequestError{
				StatusCode: tt.statusCode,
				ErrorCode:  tt.errorCode,
			}
			require.Equal(t, tt.want, IsMorePermissionsRequiredError(err))
		})
	}

	t.Run("non-RequestError", func(t *testing.T) {
		require.False(t, IsMorePermissionsRequiredError(fmt.Errorf("other")))
	})

	t.Run("wrapped", func(t *testing.T) {
		err := fmt.Errorf("could not fetch resource: %w", RequestError{StatusCode: 403, ErrorCode: "more_permissions_required"})
		require.True(t, IsMorePermissionsRequiredError(err))
	})
}

func TestMakeRequest_MorePermissionsRequired(t *testing.T) {
	body := `{"error":{"code":"more_permissions_required","message":"The provided key does not have the required permissions for this endpoint.","type":"invalid_request_error"}}`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(body))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL}
	rb.Method = http.MethodGet
	params := &RequestParameters{}

	t.Run("api key", func(t *testing.T) {
		_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/foo/bar", params, make(map[string]interface{}), true, nil)
		require.Error(t, err)
		require.True(t, IsMorePermissionsRequiredError(err))

		var reqErr RequestError
		require.True(t, errors.As(err, &reqErr))
		require.False(t, reqErr.HasOAKContext)
		require.Equal(t, "The provided key does not have the required permissions for this endpoint.", reqErr.Message)
	})

	t.Run("oak credentials", func(t *testing.T) {
		creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)
		_, err := rb.MakeRequest(context.Background(), creds, "/foo/bar", params, make(map[string]interface{}), true, nil)
		require.Error(t, err)
		require.True(t, IsMorePermissionsRequiredError(err))

		var reqErr RequestError
		require.True(t, errors.As(err, &reqErr))
		require.True(t, reqErr.HasOAKContext)
	})
}

func TestComputeVersionHeader(t *testing.T) {
	t.Run("explicit version", func(t *testing.T) {
		rb := Base{}
		params := &RequestParameters{version: "2025-01-01"}
		require.Equal(t, "2025-01-01", rb.computeVersionHeader(params, "/v1/customers"))
	})
	t.Run("preview command", func(t *testing.T) {
		rb := Base{IsPreviewCommand: true}
		params := &RequestParameters{}
		require.Equal(t, StripePreviewVersionHeaderValue, rb.computeVersionHeader(params, "/v1/customers"))
	})
	t.Run("v2 path", func(t *testing.T) {
		rb := Base{}
		params := &RequestParameters{}
		require.Equal(t, StripeVersionHeaderValue, rb.computeVersionHeader(params, "/v2/billing/meters"))
	})
	t.Run("v1 path no version", func(t *testing.T) {
		rb := Base{}
		params := &RequestParameters{}
		require.Equal(t, "", rb.computeVersionHeader(params, "/v1/customers"))
	})
	t.Run("explicit version takes precedence over preview", func(t *testing.T) {
		rb := Base{IsPreviewCommand: true}
		params := &RequestParameters{version: "2025-01-01"}
		require.Equal(t, "2025-01-01", rb.computeVersionHeader(params, "/v1/customers"))
	})
}

func TestParseV1DataForDryRun(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		result, err := parseV1DataForDryRun([]string{})
		require.NoError(t, err)
		require.Empty(t, result)
	})
	t.Run("simple key-value", func(t *testing.T) {
		result, err := parseV1DataForDryRun([]string{"email=test@example.com"})
		require.NoError(t, err)
		require.Equal(t, map[string]interface{}{"email": "test@example.com"}, result)
	})
	t.Run("value with equals sign", func(t *testing.T) {
		result, err := parseV1DataForDryRun([]string{"redirect=https://example.com?a=1&b=2"})
		require.NoError(t, err)
		require.Equal(t, "https://example.com?a=1&b=2", result["redirect"])
	})
	t.Run("nested bracket notation", func(t *testing.T) {
		result, err := parseV1DataForDryRun([]string{"metadata[env]=staging", "metadata[version]=2"})
		require.NoError(t, err)
		meta, ok := result["metadata"].(map[string]interface{})
		require.True(t, ok)
		require.Equal(t, "staging", meta["env"])
		require.Equal(t, "2", meta["version"])
	})
	t.Run("deep nesting", func(t *testing.T) {
		result, err := parseV1DataForDryRun([]string{"shipping[address][line1]=123 Main St"})
		require.NoError(t, err)
		shipping, ok := result["shipping"].(map[string]interface{})
		require.True(t, ok)
		address, ok := shipping["address"].(map[string]interface{})
		require.True(t, ok)
		require.Equal(t, "123 Main St", address["line1"])
	})
	t.Run("array notation", func(t *testing.T) {
		result, err := parseV1DataForDryRun([]string{"items[]=a", "items[]=b"})
		require.NoError(t, err)
		items, ok := result["items"].([]interface{})
		require.True(t, ok)
		require.Equal(t, []interface{}{"a", "b"}, items)
	})
	t.Run("invalid argument no equals", func(t *testing.T) {
		_, err := parseV1DataForDryRun([]string{"no-equals-sign"})
		require.Error(t, err)
	})
}

func TestBuildDryRunOutput_V1Post(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	additional := map[string]interface{}{
		"email":       "test@example.com",
		"description": "Test Customer",
	}

	// "sk_test_1234567890abcdef" (24 chars) redacts to "sk_test_************cdef"
	output, err := rb.BuildDryRunOutput(stripe.NewAPIKeyCredentials("sk_test_1234567890abcdef"), "https://api.stripe.com", "/v1/customers", &RequestParameters{}, additional)
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method: "POST",
		URL:    "https://api.stripe.com/v1/customers",
		Params: map[string]interface{}{
			"email":       "test@example.com",
			"description": "Test Customer",
		},
		Headers: map[string]string{
			"Authorization": "Bearer sk_test_************cdef",
			"Content-Type":  "application/x-www-form-urlencoded",
		},
	}}, *output)
}

func TestBuildDryRunOutput_V1PostDataParams(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{
		data: []string{"metadata[env]=staging", "metadata[version]=2"},
	}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{"email": "test@example.com"})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method: "POST",
		URL:    "https://api.stripe.com/v1/customers",
		Params: map[string]interface{}{
			"email": "test@example.com",
			"metadata": map[string]interface{}{
				"env":     "staging",
				"version": "2",
			},
		},
		Headers: map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		},
	}}, *output)
}

func TestBuildDryRunOutput_V1Get(t *testing.T) {
	rb := Base{Method: http.MethodGet}
	params := &RequestParameters{
		limit:         "5",
		startingAfter: "cus_abc",
		endingBefore:  "cus_xyz",
		expand:        []string{"default_source"},
	}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method: "GET",
		URL:    "https://api.stripe.com/v1/customers",
		Params: map[string]interface{}{
			"limit":          "5",
			"starting_after": "cus_abc",
			"ending_before":  "cus_xyz",
			"expand":         []interface{}{"default_source"},
		},
		Headers: map[string]string{},
	}}, *output)
}

func TestBuildDryRunOutput_V1PostExpand(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{
		expand: []string{"default_source", "invoice_settings"},
	}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{"email": "test@example.com"})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method: "POST",
		URL:    "https://api.stripe.com/v1/customers",
		Params: map[string]interface{}{
			"email":  "test@example.com",
			"expand": []interface{}{"default_source", "invoice_settings"},
		},
		Headers: map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		},
	}}, *output)
}

func TestBuildDryRunOutput_V2Post(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{
		data: []string{`{"event_name": "foo", "value": 100}`},
	}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v2/billing/meter_events", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method: "POST",
		URL:    "https://api.stripe.com/v2/billing/meter_events",
		Params: map[string]interface{}{
			"event_name": "foo",
			"value":      float64(100),
		},
		Headers: map[string]string{
			"Content-Type":   "application/json",
			"Stripe-Version": StripeVersionHeaderValue,
		},
	}}, *output)
}

func TestBuildDryRunOutput_NoAPIKey(t *testing.T) {
	rb := Base{Method: http.MethodPost}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers", &RequestParameters{}, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method:  "POST",
		URL:     "https://api.stripe.com/v1/customers",
		Params:  map[string]interface{}{},
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
	}}, *output)
}

func TestBuildDryRunOutput_ExplicitStripeVersion(t *testing.T) {
	rb := Base{Method: http.MethodPost}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers", &RequestParameters{version: "2025-01-01"}, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method:  "POST",
		URL:     "https://api.stripe.com/v1/customers",
		Params:  map[string]interface{}{},
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Stripe-Version": "2025-01-01"},
	}}, *output)
}

func TestBuildDryRunOutput_OptionalHeaders(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{
		idempotency:   "idem-key-123",
		stripeAccount: "acct_123",
		stripeContext: "ctx_456",
	}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method: "POST",
		URL:    "https://api.stripe.com/v1/customers",
		Params: map[string]interface{}{},
		Headers: map[string]string{
			"Content-Type":    "application/x-www-form-urlencoded",
			"Idempotency-Key": "idem-key-123",
			"Stripe-Account":  "acct_123",
			"Stripe-Context":  "ctx_456",
		},
	}}, *output)
}

func TestBuildDryRunOutput_CustomHeaders(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{}
	params.AppendHeaders([]string{"X-Test-Header: first", "X-Other-Header: value", "X-Test-Header: last"})

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, "last", output.DryRun.Headers["X-Test-Header"])
	require.Equal(t, "value", output.DryRun.Headers["X-Other-Header"])
}

func TestBuildDryRunOutput_OAKStripeAccount(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{stripeAccount: "acct_b"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)

	output, err := rb.BuildDryRunOutput(creds, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"Content-Type":    "application/x-www-form-urlencoded",
		"Stripe-Account":  "acct_a/acct_b",
		"Authorization":   "Bearer oak_test_123",
		"Stripe-Livemode": "false",
	}, output.DryRun.Headers)
}

func TestBuildDryRunOutput_OAKStripeContext(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{stripeContext: "acct_b"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)

	output, err := rb.BuildDryRunOutput(creds, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"Content-Type":    "application/x-www-form-urlencoded",
		"Stripe-Context":  "acct_a/acct_b",
		"Authorization":   "Bearer oak_test_123",
		"Stripe-Livemode": "false",
	}, output.DryRun.Headers)
}

func TestBuildDryRunOutput_OAKNoFlagsUsesContext(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)

	output, err := rb.BuildDryRunOutput(creds, "https://api.stripe.com", "/v1/customers", &RequestParameters{}, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"Content-Type":    "application/x-www-form-urlencoded",
		"Stripe-Context":  "acct_a",
		"Authorization":   "Bearer oak_test_123",
		"Stripe-Livemode": "false",
	}, output.DryRun.Headers)
}

func TestBuildDryRunOutput_OAKStripeAccountOmitsContext(t *testing.T) {
	// --stripe-account with OAK: Stripe-Account gets acct_a/acct_b and Stripe-Context is absent
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{stripeAccount: "acct_b", stripeContext: "ctx_c"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)

	output, err := rb.BuildDryRunOutput(creds, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.NotContains(t, output.DryRun.Headers, "Stripe-Context")
	require.Equal(t, "acct_a/acct_b", output.DryRun.Headers["Stripe-Account"])
}

func TestBuildDryRunOutput_OAKStripeAccountSameValue(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{stripeAccount: "acct_a"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)

	output, err := rb.BuildDryRunOutput(creds, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, "acct_a", output.DryRun.Headers["Stripe-Account"])
	require.NotContains(t, output.DryRun.Headers, "Stripe-Context")
}

func TestBuildDryRunOutput_OAKStripeContextSameValue(t *testing.T) {
	rb := Base{Method: http.MethodPost}
	params := &RequestParameters{stripeContext: "acct_a"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)

	output, err := rb.BuildDryRunOutput(creds, "https://api.stripe.com", "/v1/customers", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, "acct_a", output.DryRun.Headers["Stripe-Context"])
	require.NotContains(t, output.DryRun.Headers, "Stripe-Account")
}

func TestBuildDryRunOutput_PathParamSubstitutedURL(t *testing.T) {
	rb := Base{Method: http.MethodGet}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/customers/cus_abc123", &RequestParameters{}, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, DryRunOutput{DryRun: DryRunDetails{
		Method:  "GET",
		URL:     "https://api.stripe.com/v1/customers/cus_abc123",
		Params:  map[string]interface{}{},
		Headers: map[string]string{},
	}}, *output)
}

func TestMakeRequest_OAKStripeAccount(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "acct_a/acct_b", r.Header.Get("Stripe-Account"))
		require.Empty(t, r.Header.Get("Stripe-Context"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost}
	params := &RequestParameters{stripeAccount: "acct_b"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)
	_, err := rb.MakeRequest(context.Background(), creds, "/v1/customers", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestMakeRequest_OAKStripeContext(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "acct_a/acct_b", r.Header.Get("Stripe-Context"))
		require.Empty(t, r.Header.Get("Stripe-Account"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost}
	params := &RequestParameters{stripeContext: "acct_b"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)
	_, err := rb.MakeRequest(context.Background(), creds, "/v1/customers", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestMakeRequest_OAKNoFlagsUsesContext(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "acct_a", r.Header.Get("Stripe-Context"))
		require.Empty(t, r.Header.Get("Stripe-Account"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)
	_, err := rb.MakeRequest(context.Background(), creds, "/v1/customers", &RequestParameters{}, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestMakeRequest_OAKStripeAccountOmitsContext(t *testing.T) {
	// --stripe-account with OAK: combined Stripe-Account, no Stripe-Context even with --stripe-context
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "acct_a/acct_b", r.Header.Get("Stripe-Account"))
		require.Empty(t, r.Header.Get("Stripe-Context"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost}
	params := &RequestParameters{stripeAccount: "acct_b", stripeContext: "ctx_c"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)
	_, err := rb.MakeRequest(context.Background(), creds, "/v1/customers", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestMakeRequest_OAKStripeAccountSameValue(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "acct_a", r.Header.Get("Stripe-Account"))
		require.Empty(t, r.Header.Get("Stripe-Context"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost}
	params := &RequestParameters{stripeAccount: "acct_a"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)
	_, err := rb.MakeRequest(context.Background(), creds, "/v1/customers", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func TestMakeRequest_OAKStripeContextSameValue(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "acct_a", r.Header.Get("Stripe-Context"))
		require.Empty(t, r.Header.Get("Stripe-Account"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodPost}
	params := &RequestParameters{stripeContext: "acct_a"}
	creds := stripe.NewOAKCredentials("oak_test_123", "acct_a", false)
	_, err := rb.MakeRequest(context.Background(), creds, "/v1/customers", params, make(map[string]interface{}), true, nil)
	require.NoError(t, err)
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	origStderr := os.Stderr
	defer func() { os.Stderr = origStderr }()

	stderrReader, stderrWriter, err := os.Pipe()
	require.NoError(t, err)
	os.Stderr = stderrWriter

	fn()

	stderrWriter.Close()
	out, err := io.ReadAll(stderrReader)
	require.NoError(t, err)
	return string(out)
}

func TestMakeRequest_StripeNotice(t *testing.T) {
	notice := "You are using an outdated API version (2024-01-01.ember). We recommend upgrading to the latest API version, 2025-01-27.acacia. See https://docs.stripe.com/upgrades"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Stripe-Notice", notice)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	out := captureStderr(t, func() {
		rb := Base{APIBaseURL: ts.URL}
		rb.Method = http.MethodGet
		params := &RequestParameters{}
		_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v1/charges", params, make(map[string]interface{}), false, nil)
		require.NoError(t, err)
	})

	require.Contains(t, out, notice)
}

func TestMakeRequest_StripeNoticeMultiNotice(t *testing.T) {
	multiNotice := "2 notices for this request: (1) You are using an outdated API version (2024-01-01.ember). We recommend upgrading to the latest API version, 2025-01-27.acacia. See https://docs.stripe.com/upgrades (2) We recommend building your integration using Accounts v2. See https://docs.stripe.com/api/v2/core/accounts"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Stripe-Notice", multiNotice)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	out := captureStderr(t, func() {
		rb := Base{APIBaseURL: ts.URL}
		rb.Method = http.MethodGet
		params := &RequestParameters{}
		_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v1/charges", params, make(map[string]interface{}), false, nil)
		require.NoError(t, err)
	})

	require.Contains(t, out, multiNotice)
}

func TestMakeRequest_NoUpgradeNotice(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	out := captureStderr(t, func() {
		rb := Base{APIBaseURL: ts.URL}
		rb.Method = http.MethodGet
		params := &RequestParameters{}
		_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v1/charges", params, make(map[string]interface{}), false, nil)
		require.NoError(t, err)
	})

	require.Empty(t, out)
}

func TestMakeRequest_UpgradeNoticeSuppressed(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Stripe-Notice", "You are using an outdated API version (2024-01-01.ember). We recommend upgrading to the latest API version, 2025-01-27.acacia. See https://docs.stripe.com/upgrades")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	out := captureStderr(t, func() {
		rb := Base{APIBaseURL: ts.URL, SuppressOutput: true}
		rb.Method = http.MethodGet
		params := &RequestParameters{}
		_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v1/charges", params, make(map[string]interface{}), false, nil)
		require.NoError(t, err)
	})

	require.Empty(t, out)
}

func TestParseJSONDataFlag(t *testing.T) {
	t.Run("no arguments", func(t *testing.T) {
		data, err := parseJSONDataFlag([]string{})
		require.Nil(t, err)
		require.Empty(t, data)
	})
	t.Run("empty data", func(t *testing.T) {
		_, err := parseJSONDataFlag([]string{""})
		require.ErrorIs(t, errJSONDataFlagInvalid, err)

		_, err = parseJSONDataFlag([]string{"  "})
		require.ErrorIs(t, errJSONDataFlagInvalid, err)
	})
	t.Run("multiple data arguments", func(t *testing.T) {
		_, err := parseJSONDataFlag([]string{`{}`, `{}`})
		require.ErrorIs(t, errJSONDataFlagInvalid, err)
	})
	t.Run("key-value data", func(t *testing.T) {
		_, err := parseJSONDataFlag([]string{"x=y"})
		require.ErrorIs(t, errJSONDataFlagInvalid, err)
	})
	t.Run("invalid JSON", func(t *testing.T) {
		_, err := parseJSONDataFlag([]string{`{"key": }`})
		require.Error(t, err)
	})
	t.Run("valid JSON", func(t *testing.T) {
		data, err := parseJSONDataFlag([]string{`{"key": "x=y"}`})
		require.Nil(t, err)
		require.Equal(t, map[string]interface{}{"key": "x=y"}, data)
	})
}

func TestMakeRequest_RejectsDisallowedAPIBase(t *testing.T) {
	requestCount := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
	}))
	defer ts.Close()

	// The allowlist accepts loopback IPs but not the name "localhost", so this
	// reaches the test server only if validation is skipped.
	apiBase := strings.Replace(ts.URL, "127.0.0.1", "localhost", 1)
	creds := stripe.NewAPIKeyCredentials("sk_test_1234")

	rb := Base{APIBaseURL: apiBase, Method: http.MethodGet}
	_, err := rb.MakeRequest(context.Background(), creds, "/v1/charges", &RequestParameters{}, nil, true, nil)
	require.ErrorContains(t, err, "invalid API base URL")

	rb = Base{APIBaseURL: apiBase, Method: http.MethodPost}
	_, err = rb.MakeMultiPartRequest(context.Background(), creds, "/v1/files", &RequestParameters{}, true)
	require.ErrorContains(t, err, "invalid API base URL")

	baseURL, err := url.Parse(apiBase)
	require.NoError(t, err)
	client := &stripe.Client{BaseURL: baseURL, Credentials: creds}
	rb = Base{Method: http.MethodGet}
	_, err = rb.MakeRequestWithClient(context.Background(), client, "/v1/charges", &RequestParameters{}, nil, true, nil)
	require.ErrorContains(t, err, "invalid API base URL")

	require.Zero(t, requestCount)
}

func TestMakeRequest_AllowsStripeFixtureAPIBase(t *testing.T) {
	// Fixtures send meter events to meter-events.stripe.com, which isn't a
	// valid --api-base but is an allowed Stripe API host.
	for _, apiBase := range []string{"https://meter-events.stripe.com", "https://files.stripe.com"} {
		baseURL, err := url.Parse(apiBase)
		require.NoError(t, err)
		client := &stripe.Client{BaseURL: baseURL, Credentials: stripe.NewAPIKeyCredentials("sk_test_1234")}
		rb := Base{Method: http.MethodGet}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = rb.MakeRequestWithClient(ctx, client, "/v1/charges", &RequestParameters{}, nil, true, nil)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "invalid API base URL", apiBase)
	}
}

func TestMakeRequest_AllowsDashboardBaseURL(t *testing.T) {
	// Signed-out plugin lookups go to the Dashboard host. The context is
	// already canceled, so nothing is sent: the request has to get past the
	// base URL check and fail only because of the cancellation.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rb := Base{APIBaseURL: stripe.DefaultDashboardBaseURL, Method: http.MethodGet}
	_, err := rb.MakeRequest(ctx, stripe.Credentials{}, "/ajax/stripecli/plugins_metadata", &RequestParameters{}, nil, true, nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestMakeRequest_V1GetEmbeddedQuery(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		params   *RequestParameters
		expected string
	}{
		{
			name:     "url only",
			path:     "/v1/subscription_items?subscription=sub_123&limit=1",
			params:   &RequestParameters{},
			expected: "subscription=sub_123&limit=1",
		},
		{
			name:     "same as data flags",
			path:     "/v1/subscription_items",
			params:   &RequestParameters{data: []string{"subscription=sub_123", "limit=1"}},
			expected: "subscription=sub_123&limit=1",
		},
		{
			name: "explicit values come after URL values",
			path: "/v1/subscription_items?a=1&b=2&limit=1&starting_after=x&expand[]=url",
			params: &RequestParameters{
				data:          []string{"a=9"},
				expand:        []string{"flag"},
				limit:         "5",
				startingAfter: "y",
			},
			expected: "a=1&b=2&limit=1&starting_after=x&expand[]=url&a=9&expand[]=flag&limit=5&starting_after=y",
		},
		{
			name:     "encoding, blanks, brackets and repeated keys are preserved",
			path:     "/v1/things?q=a%26b%3Dc&sp=x+y&plus=1%2B1&blank=&novalue&metadata[k]=v%20w&rep=1&rep=2",
			params:   &RequestParameters{},
			expected: "q=a%26b%3Dc&sp=x+y&plus=1%2B1&blank=&novalue=&metadata[k]=v+w&rep=1&rep=2",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			var rawQuery, body string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqBody, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				rawQuery, body = r.URL.RawQuery, string(reqBody)
				w.Write([]byte("{}"))
			}))
			defer ts.Close()

			rb := Base{APIBaseURL: ts.URL, Method: http.MethodGet}
			dataBefore := append([]string(nil), testCase.params.data...)

			_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), testCase.path, testCase.params, make(map[string]interface{}), true, nil)
			require.NoError(t, err)
			require.Equal(t, testCase.expected, rawQuery)
			require.Equal(t, "", body)
			require.Equal(t, dataBefore, testCase.params.data, "caller's parameters must not be mutated")
		})
	}
}

func TestMakeRequest_V1GetEmbeddedQueryMalformed(t *testing.T) {
	called := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer ts.Close()

	rb := Base{APIBaseURL: ts.URL, Method: http.MethodGet}
	_, err := rb.MakeRequest(context.Background(), stripe.NewAPIKeyCredentials("sk_test_1234"), "/v1/things?a=%zz", &RequestParameters{}, make(map[string]interface{}), true, nil)
	require.Error(t, err)
	require.False(t, called, "no request should be sent for a malformed query")
}

func TestBuildDryRunOutput_V1GetEmbeddedQuery(t *testing.T) {
	rb := Base{Method: http.MethodGet}
	params := &RequestParameters{
		data:   []string{"a=9"},
		expand: []string{"flag"},
		limit:  "5",
	}

	output, err := rb.BuildDryRunOutput(stripe.Credentials{}, "https://api.stripe.com", "/v1/things?a=1&b=2&limit=1&expand[]=url", params, map[string]interface{}{})
	require.NoError(t, err)
	require.Equal(t, "https://api.stripe.com/v1/things", output.DryRun.URL)
	require.Equal(t, map[string]interface{}{
		"a":      "9",
		"b":      "2",
		"limit":  "5",
		"expand": []interface{}{"url", "flag"},
	}, output.DryRun.Params)
}

// TestValidateClientBaseURL_AllowsDefaultHosts lists every host the CLI sends
// Base requests to on its own, without an override flag, and checks that the
// destination check accepts each one. Tests that point commands at an httptest
// server use loopback URLs, which every validator accepts, so they can't catch
// a real default host being rejected (as happened to signed-out
// `stripe plugin install` and dashboard.stripe.com). Add new default hosts here.
func TestValidateClientBaseURL_AllowsDefaultHosts(t *testing.T) {
	apiBaseURLs := []string{
		stripe.DefaultAPIBaseURL,
		"https://qa-api.stripe.com",
		"https://foo-lv5r9y--api-dev.dev.stripe.me",
		"https://foo-lv5r9y--api-iso.dev.stripe.me",
	}

	baseURLs := []string{
		stripe.DefaultFilesAPIBaseURL,
		"https://meter-events.stripe.com",
	}
	for _, apiBaseURL := range apiBaseURLs {
		// Signed-out plugin requests go to the Dashboard host derived from the
		// API host (dashboard.stripe.com for the default API host).
		baseURLs = append(baseURLs, apiBaseURL, stripe.DashboardBaseURLForAPIBaseURL(apiBaseURL))
	}

	for _, baseURL := range baseURLs {
		t.Run(baseURL, func(t *testing.T) {
			parsed, err := url.Parse(baseURL)
			require.NoError(t, err)
			require.NoError(t, validateClientBaseURL(&stripe.Client{BaseURL: parsed}))
		})
	}
}
