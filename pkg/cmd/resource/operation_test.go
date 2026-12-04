package resource

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/requests"
)

func TestRunOperationCmdRequestEncoding(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "fixture.pdf")
	contents := []byte("fixture upload\x00\xff\n")
	require.NoError(t, os.WriteFile(filePath, contents, 0600))
	for _, tc := range []struct {
		name      string
		path      string
		mediaType string
		format    string
		args      []string
		upload    bool
		value     string
	}{
		{"binary flag", "/v1/example", "multipart/form-data", "binary", []string{"--file=" + filePath}, true, ""},
		{"prefixed binary flag", "/v1/example", "multipart/form-data", "binary", []string{"--file=@" + filePath}, true, ""},
		{"raw upload", "/v1/example", "multipart/form-data", "binary", []string{"-d", "file=@" + filePath}, true, ""},
		{"raw literal", "/v1/example", "multipart/form-data", "binary", []string{"-d", "file=literal"}, false, "literal"},
		{"ordinary string flag", "/v1/example", "multipart/form-data", "", []string{"--file=" + filePath}, false, filePath},
		{"v1 form", "/v1/example", "application/x-www-form-urlencoded", "binary", []string{"--file=" + filePath}, false, filePath},
		{"v1 default", "/v1/example", "", "binary", []string{"--file=" + filePath}, false, filePath},
		{"v2 json", "/v2/example", "application/json", "binary", []string{"--file=" + filePath}, false, filePath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			called := false
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				switch {
				case tc.mediaType == "multipart/form-data":
					require.Contains(t, r.Header.Get("Content-Type"), "multipart/form-data; boundary=")
					require.NoError(t, r.ParseMultipartForm(1<<20))
					defer r.MultipartForm.RemoveAll()
					require.Equal(t, "dispute_evidence", r.FormValue("purpose"))
					if tc.upload {
						file, header, err := r.FormFile("file")
						require.NoError(t, err)
						defer file.Close()
						require.Equal(t, "fixture.pdf", header.Filename)
						actual, err := io.ReadAll(file)
						require.NoError(t, err)
						require.Equal(t, contents, actual)
					} else {
						require.Empty(t, r.MultipartForm.File)
						require.Equal(t, tc.value, r.FormValue("file"))
					}
				case tc.path == "/v2/example":
					require.Equal(t, "application/json", r.Header.Get("Content-Type"))
					var data map[string]interface{}
					require.NoError(t, json.NewDecoder(r.Body).Decode(&data))
					require.Equal(t, tc.value, data["file"])
					require.Equal(t, "dispute_evidence", data["purpose"])
				default:
					require.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
					require.NoError(t, r.ParseForm())
					require.Equal(t, tc.value, r.PostForm.Get("file"))
					require.Equal(t, "dispute_evidence", r.PostForm.Get("purpose"))
				}
				w.Write([]byte(`{}`))
			}))
			defer ts.Close()
			parent := &cobra.Command{Use: "test", Annotations: make(map[string]string)}
			oc := NewOperationCmd(parent, &OperationSpec{
				Name: "create", Path: tc.path, Method: http.MethodPost,
				RequestMediaType: tc.mediaType, ServerURL: ts.URL,
				Params: map[string]*ParamSpec{
					"file":    {Type: "string", Format: tc.format},
					"purpose": {Type: "string"},
				},
			}, &config.Config{Profile: config.Profile{APIKey: "sk_test_placeholder"}})
			oc.SuppressOutput = true
			parent.SetArgs(append([]string{"create", "--purpose=dispute_evidence"}, tc.args...))
			require.NoError(t, parent.ExecuteContext(context.Background()))
			require.True(t, called)
		})
	}
}

func TestRunOperationCmdMultipartDryRun(t *testing.T) {
	for _, flag := range []string{"--file=", "--file=@", "--data=file=@"} {
		t.Run(flag, func(t *testing.T) {
			viper.Reset()
			missingPath := filepath.Join(t.TempDir(), "missing.pdf")
			parent := &cobra.Command{Use: "test", Annotations: make(map[string]string)}
			oc := NewOperationCmd(parent, &OperationSpec{
				Name: "create", Path: "/v1/example", Method: http.MethodPost,
				RequestMediaType: "multipart/form-data",
				Params:           map[string]*ParamSpec{"file": {Type: "string", Format: "binary", Required: true}},
			}, &config.Config{})
			var out bytes.Buffer
			oc.Cmd.SetOut(&out)
			parent.SetArgs([]string{"create", "--dry-run", flag + missingPath})
			require.NoError(t, parent.ExecuteContext(context.Background()))
			var output requests.DryRunOutput
			require.NoError(t, json.Unmarshal(out.Bytes(), &output))
			require.Equal(t, "multipart/form-data", output.DryRun.Headers["Content-Type"])
			require.Equal(t, "@"+missingPath, output.DryRun.Params["file"])
			require.Contains(t, buildExamples("test create", &OperationSpec{Params: map[string]*ParamSpec{"file": {Type: "string", Format: "binary", Required: true}}}), "--file <file-path>")
		})
	}
}

func TestNewOperationCmd(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}

	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "foo",
		Path:   "/v1/bars/{id}",
		Method: http.MethodGet,
	}, &config.Config{})

	require.Equal(t, "foo", oc.Name)
	require.Equal(t, "/v1/bars/{id}", oc.Path)
	require.Equal(t, "GET", oc.HTTPVerb)
	require.Equal(t, []string{"{id}"}, oc.URLParams)
	require.True(t, parentCmd.HasSubCommands())
	val, ok := parentCmd.Annotations["foo"]
	require.True(t, ok)
	require.Equal(t, "operation", val)
	require.Contains(t, oc.Cmd.UsageTemplate(), "<id>")
}

func TestRunOperationCmd_InvalidPathSegmentsRejected(t *testing.T) {
	for _, value := range []string{"", ".", ".."} {
		for _, dryRun := range []bool{false, true} {
			t.Run(fmt.Sprintf("%q/dry-run=%t", value, dryRun), func(t *testing.T) {
				requests := make(chan struct{}, 1)
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests <- struct{}{}
					w.WriteHeader(http.StatusOK)
				}))
				defer ts.Close()

				viper.Reset()
				parentCmd := &cobra.Command{Annotations: make(map[string]string)}
				oc := NewOperationCmd(parentCmd, &OperationSpec{
					Name: "retrieve", Path: "/v1/customers/{customer}/sources/{source}", Method: http.MethodGet,
				}, &config.Config{Profile: config.Profile{APIKey: "sk_test_1234"}})
				oc.APIBaseURL = ts.URL
				oc.DryRun = dryRun
				err := oc.runOperationCmd(oc.Cmd, []string{value, "src_123"})
				require.Error(t, err)
				if value == "" {
					require.ErrorContains(t, err, "path arguments cannot be empty")
				} else {
					require.ErrorContains(t, err, "path arguments cannot be . or ..")
				}
				require.Empty(t, requests)
			})
		}
	}
}

func TestRunOperationCmd_EscapedPathOnWire(t *testing.T) {
	for _, tt := range []struct {
		name, id, wantURI string
	}{
		{"escaped traversal", "id1/../../customers/cus_123", "/v1/charges/id1%2F..%2F..%2Fcustomers%2Fcus_123"},
		{"dots with suffix", "..?", "/v1/charges/..%3F"},
		{"pre-encoded dots", "%2E%2E", "/v1/charges/%252E%252E"},
		{"backslash", `a\..\b`, "/v1/charges/a%5C..%5Cb"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requestPaths := make(chan [2]string, 1)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestPaths <- [2]string{r.RequestURI, r.URL.EscapedPath()}
				w.WriteHeader(http.StatusOK)
			}))
			defer ts.Close()

			viper.Reset()
			parentCmd := &cobra.Command{Annotations: make(map[string]string)}
			oc := NewOperationCmd(parentCmd, &OperationSpec{
				Name: "retrieve", Path: "/v1/charges/{charge}", Method: http.MethodGet,
			}, &config.Config{Profile: config.Profile{APIKey: "sk_test_1234"}})
			oc.APIBaseURL = ts.URL
			parentCmd.SetArgs([]string{"retrieve", tt.id})
			require.NoError(t, parentCmd.ExecuteContext(context.Background()))
			require.Equal(t, [2]string{tt.wantURI, tt.wantURI}, <-requestPaths)
		})
	}
}

func TestNewOperationCmd_NumberType(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}

	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "create",
		Path:   "/v1/test",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"percentage":   {Type: "number"},
			"percent_off":  {Type: "number"},
			"string_param": {Type: "string"},
			"int_param":    {Type: "integer"},
			"bool_param":   {Type: "boolean"},
		},
	}, &config.Config{})

	// Check that number type parameters create string flags
	_, err := oc.Cmd.Flags().GetString("percentage")
	require.NoError(t, err, "percentage flag should exist as string flag")

	_, err = oc.Cmd.Flags().GetString("percent-off")
	require.NoError(t, err, "percent-off flag should exist as string flag")

	// Verify other types still work correctly
	_, err = oc.Cmd.Flags().GetString("string-param")
	require.NoError(t, err)

	_, err = oc.Cmd.Flags().GetInt("int-param")
	require.NoError(t, err)

	_, err = oc.Cmd.Flags().GetBool("bool-param")
	require.NoError(t, err)
}

func TestRunOperationCmd(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/bars/bar_123", r.URL.Path)
		require.Equal(t, "Bearer sk_test_1234", r.Header.Get("Authorization"))
		vals, err := url.ParseQuery(string(body))
		require.NoError(t, err)
		require.Equal(t, 5, len(vals))
		require.Equal(t, "value1", vals["param1"][0])
		require.Equal(t, "value2", vals["param2"][0])
		require.Equal(t, "some_value", vals["param_with_underscores"][0])
		require.Equal(t, "some_other_value", vals["param[with][dots]"][0])
		require.Equal(t, []string{"data1", "data2"}, vals["param_array[]"])
	}))
	defer ts.Close()

	viper.Reset()

	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	profile := config.Profile{
		APIKey: "sk_test_1234",
	}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "foo",
		Path:   "/v1/bars/{id}",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"param1":                 {Type: "string"},
			"param2":                 {Type: "string"},
			"param_with_underscores": {Type: "string"},
			"param.with.dots":        {Type: "string"},
			"param_array":            {Type: "array"},
		},
	}, &config.Config{
		Profile: profile,
	})
	oc.APIBaseURL = ts.URL

	oc.Cmd.Flags().Set("param1", "value1")
	oc.Cmd.Flags().Set("param2", "value2")
	oc.Cmd.Flags().Set("param-with-underscores", "some_value")
	oc.Cmd.Flags().Set("param.with.dots", "some_other_value")
	oc.Cmd.Flags().Set("param-array", "data1")
	oc.Cmd.Flags().Set("param-array", "data2")

	parentCmd.SetArgs([]string{"foo", "bar_123"})
	err := parentCmd.ExecuteContext(context.Background())

	require.NoError(t, err)
}

func TestRunOperationCmd_ExtraParams(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/bars/bar_123", r.URL.Path)
		require.Equal(t, "Bearer sk_test_1234", r.Header.Get("Authorization"))
		vals, err := url.ParseQuery(string(body))
		require.NoError(t, err)
		require.Equal(t, "value1", vals["param1"][0])
		require.Equal(t, "123 Main St", vals["shipping[address][line1]"][0])
		require.Equal(t, "name", vals["shipping[name]"][0])
	}))
	defer ts.Close()

	viper.Reset()

	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	profile := config.Profile{
		APIKey: "sk_test_1234",
	}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "foo",
		Path:   "/v1/bars/{id}",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"param1": {Type: "string"},
		},
	}, &config.Config{
		Profile: profile,
	})
	oc.APIBaseURL = ts.URL

	oc.Cmd.Flags().Set("param1", "value1")
	oc.Cmd.Flags().Set("data", "shipping[address][line1]=123 Main St")
	oc.Cmd.Flags().Set("data", "shipping[name]=name")

	parentCmd.SetArgs([]string{"foo", "bar_123"})
	err := parentCmd.ExecuteContext(context.Background())

	require.NoError(t, err)
}

func TestRunOperationCmd_NoAPIKey(t *testing.T) {
	viper.Reset()

	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "foo",
		Path:   "/v1/bars/{id}",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"param1": {Type: "string"},
			"param2": {Type: "string"},
		},
	}, &config.Config{})

	err := oc.runOperationCmd(oc.Cmd, []string{"bar_123", "param1=value1", "param2=value2"})

	require.Error(t, err, "your API key has not been configured. Use `stripe login` to set your API key")
}

func TestRunOperationCmd_DryRun(t *testing.T) {
	serverCalled := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	viper.Reset()

	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	profile := config.Profile{APIKey: "sk_test_1234567890abcdef"}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "foo",
		Path:   "/v1/bars/{id}",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"param1": {Type: "string"},
		},
	}, &config.Config{Profile: profile})
	oc.APIBaseURL = ts.URL

	var buf bytes.Buffer
	oc.Cmd.SetOut(&buf)
	oc.Cmd.Flags().Set("param1", "value1")
	oc.Cmd.Flags().Set("dry-run", "true")

	err := oc.runOperationCmd(oc.Cmd, []string{"bar_123"})

	require.NoError(t, err)
	require.False(t, serverCalled, "HTTP server should not be called during dry-run")

	var result requests.DryRunOutput
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
	// "sk_test_1234567890abcdef" (24 chars) redacts to "sk_test_************cdef"
	require.Equal(t, requests.DryRunOutput{DryRun: requests.DryRunDetails{
		Method: "POST",
		URL:    ts.URL + "/v1/bars/bar_123",
		Params: map[string]interface{}{"param1": "value1"},
		Headers: map[string]string{
			"Authorization": "Bearer sk_test_************cdef",
			"Content-Type":  "application/x-www-form-urlencoded",
		},
	}}, result)
}

func TestRunOperationCmd_DryRunEscapedURL(t *testing.T) {
	viper.Reset()
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name: "retrieve", Path: "/v1/charges/{charge}", Method: http.MethodGet,
	}, &config.Config{})
	var buf bytes.Buffer
	oc.Cmd.SetOut(&buf)
	require.NoError(t, oc.Cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, oc.runOperationCmd(oc.Cmd, []string{"id1/../../customers/cus_123"}))

	var result requests.DryRunOutput
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
	require.Equal(t, "https://api.stripe.com/v1/charges/id1%2F..%2F..%2Fcustomers%2Fcus_123", result.DryRun.URL)
}

func TestRunOperationCmd_DryRun_NoAPIKey(t *testing.T) {
	viper.Reset()

	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "foo",
		Path:   "/v1/bars/{id}",
		Method: http.MethodPost,
	}, &config.Config{})

	var buf bytes.Buffer
	oc.Cmd.SetOut(&buf)
	oc.Cmd.Flags().Set("dry-run", "true")

	err := oc.runOperationCmd(oc.Cmd, []string{"bar_123"})

	require.NoError(t, err, "dry-run should succeed even without an API key")

	var result requests.DryRunOutput
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
	require.Equal(t, requests.DryRunOutput{DryRun: requests.DryRunDetails{
		Method:  "POST",
		URL:     "https://api.stripe.com/v1/bars/bar_123",
		Params:  map[string]interface{}{},
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
	}}, result)
}

// assertDryRunParityV1 checks that structured dry-run params are semantically
// consistent with the URL-encoded body received by a test server.
// One-directional: every param in dry-run must appear in the server request.
func assertDryRunParityV1(t *testing.T, serverBody []byte, dryRunParams map[string]interface{}) {
	t.Helper()
	serverVals, err := url.ParseQuery(string(serverBody))
	require.NoError(t, err)
	flattenAndAssert(t, serverVals, dryRunParams, "")
}

func flattenAndAssert(t *testing.T, serverVals url.Values, params map[string]interface{}, prefix string) {
	t.Helper()
	for k, v := range params {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "[" + k + "]"
		}
		switch val := v.(type) {
		case string:
			require.Equal(t, val, serverVals.Get(fullKey), "param %q mismatch", fullKey)
		case map[string]interface{}:
			flattenAndAssert(t, serverVals, val, fullKey)
		case []interface{}:
			for _, item := range val {
				require.Contains(t, serverVals[fullKey+"[]"], fmt.Sprint(item))
			}
		default:
			require.Equal(t, fmt.Sprint(val), serverVals.Get(fullKey), "param %q mismatch", fullKey)
		}
	}
}

func TestRunOperationCmd_DryRunParity_V1(t *testing.T) {
	var capturedPath string
	var capturedBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		capturedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	viper.Reset()
	profile := config.Profile{APIKey: "sk_test_1234"}
	propFlags := map[string]string{
		"param1":    "string",
		"int-param": "integer",
		"arr-param": "array",
	}

	newOC := func(dryRun bool) (*OperationCmd, *cobra.Command) {
		parentCmd := &cobra.Command{Annotations: make(map[string]string)}
		params := make(map[string]*ParamSpec, len(propFlags))
		for name, typ := range propFlags {
			params[name] = &ParamSpec{Type: typ}
		}
		oc := NewOperationCmd(parentCmd, &OperationSpec{
			Name:   "foo",
			Path:   "/v1/bars/{id}",
			Method: http.MethodPost,
			Params: params,
		}, &config.Config{Profile: profile})
		oc.APIBaseURL = ts.URL
		oc.Cmd.Flags().Set("param1", "value1")
		oc.Cmd.Flags().Set("int-param", "42")
		oc.Cmd.Flags().Set("arr-param", "x")
		oc.Cmd.Flags().Set("arr-param", "y")
		oc.Cmd.Flags().Set("data", "metadata[env]=staging")
		oc.Cmd.Flags().Set("data", "metadata[version]=2")
		if dryRun {
			oc.Cmd.Flags().Set("dry-run", "true")
		}
		parentCmd.SetArgs([]string{"foo", "bar_123"})
		return oc, parentCmd
	}

	// --- LIVE RUN ---
	_, liveCmd := newOC(false)
	require.NoError(t, liveCmd.ExecuteContext(t.Context()))

	// --- DRY-RUN ---
	dryOC, dryCmd := newOC(true)
	var buf bytes.Buffer
	dryOC.Cmd.SetOut(&buf)
	require.NoError(t, dryCmd.ExecuteContext(t.Context()))

	var dryOut requests.DryRunOutput
	require.NoError(t, json.Unmarshal(buf.Bytes(), &dryOut))

	require.Equal(t, "/v1/bars/bar_123", capturedPath)
	require.Contains(t, dryOut.DryRun.URL, "/v1/bars/bar_123")
	assertDryRunParityV1(t, capturedBody, dryOut.DryRun.Params)
}

func TestRunOperationCmd_DryRunParity_V2(t *testing.T) {
	var capturedBody []byte
	var capturedQuery string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedBody, _ = io.ReadAll(r.Body)
		capturedQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	viper.Reset()
	profile := config.Profile{APIKey: "sk_test_1234"}
	jsonData := `{"event_name": "foo", "value": 100}`

	newOC := func(dryRun bool) (*OperationCmd, *cobra.Command) {
		parentCmd := &cobra.Command{Annotations: make(map[string]string)}
		oc := NewOperationCmd(parentCmd, &OperationSpec{
			Name:   "create",
			Path:   "/v2/billing/meter_events",
			Method: http.MethodPost,
		}, &config.Config{Profile: profile})
		oc.APIBaseURL = ts.URL
		oc.Cmd.Flags().Set("data", jsonData)
		if dryRun {
			oc.Cmd.Flags().Set("dry-run", "true")
		}
		parentCmd.SetArgs([]string{"create"})
		return oc, parentCmd
	}

	// --- LIVE RUN ---
	_, liveCmd := newOC(false)
	require.NoError(t, liveCmd.ExecuteContext(t.Context()))

	// --- DRY-RUN ---
	dryOC, dryCmd := newOC(true)
	var buf bytes.Buffer
	dryOC.Cmd.SetOut(&buf)
	require.NoError(t, dryCmd.ExecuteContext(t.Context()))

	var dryOut requests.DryRunOutput
	require.NoError(t, json.Unmarshal(buf.Bytes(), &dryOut))

	require.Equal(t, "", capturedQuery)
	var liveParams map[string]interface{}
	require.NoError(t, json.Unmarshal(capturedBody, &liveParams))

	require.Equal(t, liveParams, dryOut.DryRun.Params)
	require.NotContains(t, dryOut.DryRun.URL, "?")
}

func TestConstructParamFromDot(t *testing.T) {
	param := constructParamFromDot("shipping.address.line1")
	require.Equal(t, "shipping[address][line1]", param)
}

func TestBracketFlagToGeneratedName(t *testing.T) {
	require.Equal(t, "result-options.compress-file", bracketFlagToGeneratedName("result_options[compress_file]"))
	require.Equal(t, "shipping.address.line1", bracketFlagToGeneratedName("shipping[address][line1]"))
}

func TestNewOperationCmd_UnderscoreAliases(t *testing.T) {
	for _, spelling := range []string{"underscore", "hyphen", "mixed"} {
		t.Run(spelling, func(t *testing.T) {
			viper.Reset()
			parent := &cobra.Command{Use: "test", Annotations: make(map[string]string)}
			oc := NewOperationCmd(parent, &OperationSpec{
				Name: "create", Path: "/v1/example", Method: http.MethodPost,
				Params: map[string]*ParamSpec{
					"display_name":   {Type: "string"},
					"unit_amount":    {Type: "integer"},
					"is_active":      {Type: "boolean"},
					"product_names":  {Type: "array"},
					"tax_percentage": {Type: "number"},
					"extra_fields":   {Type: "clearable_object"},
				},
			}, &config.Config{})
			args := []string{"create", "--dry-run"}
			for _, param := range []struct{ name, value string }{
				{"display_name", "Sales_tax-with-hyphens [unchanged]"},
				{"unit_amount", "123"}, {"is_active", "true"},
				{"product_names", "first_product"}, {"product_names", "second-product"},
				{"tax_percentage", "1.25"}, {"extra_fields", ""},
			} {
				name := param.name
				if spelling == "hyphen" || (spelling == "mixed" && name != "display_name") {
					name = strings.ReplaceAll(name, "_", "-")
				}
				args = append(args, "--"+name+"="+param.value)
			}
			args = append(args, "-d", "metadata[raw_key-with-hyphen]=raw_value-with-hyphen")
			var out bytes.Buffer
			oc.Cmd.SetOut(&out)
			parent.SetArgs(args)
			require.NoError(t, parent.Execute())
			var result requests.DryRunOutput
			require.NoError(t, json.Unmarshal(out.Bytes(), &result))
			require.Equal(t, map[string]interface{}{
				"display_name": "Sales_tax-with-hyphens [unchanged]",
				"unit_amount":  float64(123), "is_active": true,
				"product_names":  []interface{}{"first_product", "second-product"},
				"tax_percentage": "1.25", "extra_fields": "",
				"metadata": map[string]interface{}{"raw_key-with-hyphen": "raw_value-with-hyphen"},
			}, result.DryRun.Params)
			require.Same(t, oc.Cmd.Flags().Lookup("display-name"), oc.Cmd.Flags().Lookup("display_name"))
			require.Equal(t, "display-name", oc.Cmd.Flags().Lookup("display_name").Name)
		})
	}
}

func TestNewOperationCmd_AliasesShareFlagState(t *testing.T) {
	parent := &cobra.Command{Annotations: make(map[string]string)}
	oc := NewOperationCmd(parent, &OperationSpec{
		Name: "create", Method: http.MethodPost,
		Params: map[string]*ParamSpec{"display_name": {Type: "string"}},
	}, &config.Config{})
	require.NoError(t, oc.Cmd.ParseFlags([]string{"--display_name=first", "--display-name=last"}))
	require.Equal(t, "last", *oc.stringFlags["display-name"])
	require.True(t, oc.Cmd.Flags().Changed("display_name"))
	require.True(t, oc.Cmd.Flags().Changed("display-name"))
}

func TestNewOperationCmd_RejectsUnderscoreAliasesForNonAPIFlags(t *testing.T) {
	for _, flag := range []string{"dry_run", "api_base", "stripe_account", "unregistered_param"} {
		t.Run(flag, func(t *testing.T) {
			parent := &cobra.Command{Annotations: make(map[string]string)}
			oc := NewOperationCmd(parent, &OperationSpec{Name: "create", Method: http.MethodPost}, &config.Config{})
			require.ErrorContains(t, oc.Cmd.ParseFlags([]string{"--" + flag + "=value"}), "unknown flag: --"+flag)
		})
	}
}

func TestNewOperationCmd_CanonicalFlagOutput(t *testing.T) {
	parent := &cobra.Command{Use: "test", Annotations: make(map[string]string)}
	oc := NewOperationCmd(parent, &OperationSpec{
		Name: "create", Method: http.MethodPost,
		Params: map[string]*ParamSpec{"display_name": {Type: "string"}},
	}, &config.Config{})
	var out bytes.Buffer
	usages := oc.Cmd.Flags().FlagUsages()
	require.Contains(t, usages, "--display-name")
	require.NotContains(t, usages, "--display_name")
	parent.SetOut(&out)
	parent.SetArgs([]string{"__complete", "create", "--display"})
	require.NoError(t, parent.Execute())
	require.Contains(t, out.String(), "--display-name")
	require.NotContains(t, out.String(), "--display_name")
}

func TestNewOperationCmd_RejectsCanonicalFlagCollisions(t *testing.T) {
	parent := &cobra.Command{Annotations: make(map[string]string)}
	require.Panics(t, func() {
		NewOperationCmd(parent, &OperationSpec{
			Name: "create", Method: http.MethodPost,
			Params: map[string]*ParamSpec{
				"display_name": {Type: "string"},
				"display-name": {Type: "string"},
			},
		}, &config.Config{})
	})
}

func TestNewOperationCmd_AcceptsBracketNestedFlag(t *testing.T) {
	for _, flag := range []string{
		"result_options[compress_file]", "result-options[compress-file]",
		"result_options[compress-file]", "result-options.compress-file",
	} {
		t.Run(flag, func(t *testing.T) {
			parentCmd := &cobra.Command{Annotations: make(map[string]string)}
			oc := NewOperationCmd(parentCmd, &OperationSpec{
				Name:   "create",
				Path:   "/v2/data/reporting/query_runs",
				Method: http.MethodPost,
				Params: map[string]*ParamSpec{
					"result_options.compress_file": {Type: "boolean", ShortDescription: "Compress the result file"},
					"sql":                          {Type: "string", ShortDescription: "The SQL to execute"},
				},
			}, &config.Config{})

			err := oc.Cmd.ParseFlags([]string{"--" + flag + "=true"})
			require.NoError(t, err)
			require.True(t, oc.Cmd.Flags().Changed("result-options.compress-file"))
			require.NotNil(t, oc.boolFlags["result-options.compress-file"])
			require.True(t, *oc.boolFlags["result-options.compress-file"])
		})
	}
}

func TestNewOperationCmd_DottedNestedFlagIsUnknown(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "create",
		Path:   "/v2/data/reporting/query_runs",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"result_options.compress_file": {Type: "boolean", ShortDescription: "Compress the result file"},
		},
	}, &config.Config{})

	err := oc.Cmd.ParseFlags([]string{"--result_options.compress_file=true"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown flag: --result_options.compress_file")
}

func TestNewOperationCmd_FlagUsageFromDescription(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}

	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "create",
		Path:   "/v1/customers",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"email": {Type: "string", ShortDescription: "The customer's email address"},
		},
	}, &config.Config{})

	flag := oc.Cmd.Flags().Lookup("email")
	require.NotNil(t, flag)
	require.Equal(t, "The customer's email address", flag.Usage)
}

func TestNewOperationCmd_FormatAnnotation(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}

	NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "create",
		Path:   "/v1/charges",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"created":     {Type: "integer", Format: "unix-time"},
			"currency":    {Type: "string", Format: "currency"},
			"description": {Type: "string"},
		},
	}, &config.Config{})

	cmd := parentCmd.Commands()[0]

	// Params with a format get the "format" annotation.
	createdFlag := cmd.Flags().Lookup("created")
	require.NotNil(t, createdFlag)
	require.Equal(t, []string{"unix-time"}, createdFlag.Annotations["format"])

	currencyFlag := cmd.Flags().Lookup("currency")
	require.NotNil(t, currencyFlag)
	require.Equal(t, []string{"currency"}, currencyFlag.Annotations["format"])

	// Params without a format have no "format" annotation.
	descFlag := cmd.Flags().Lookup("description")
	require.NotNil(t, descFlag)
	require.Nil(t, descFlag.Annotations["format"])
}

func TestNewOperationCmd_WithServerURL(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}

	serverURL := "https://files.stripe.com/"
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:      "pdf",
		Path:      "/v1/quotes/{quote}/pdf",
		Method:    http.MethodGet,
		ServerURL: serverURL,
	}, &config.Config{})

	require.Equal(t, "pdf", oc.Name)
	require.Equal(t, "/v1/quotes/{quote}/pdf", oc.Path)
	require.Equal(t, serverURL, oc.APIBaseURL)

	// Verify the flag default value is also set
	flag := oc.Cmd.Flags().Lookup("api-base")
	require.NotNil(t, flag)
	require.Equal(t, serverURL, flag.DefValue)
}

func TestHiddenParams(t *testing.T) {
	opSpec := &OperationSpec{
		Name: "create", Path: "/v2/money_management/outbound_payments", Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"amount.value":           {Type: "integer", Required: true},
			"outbound_payment_quote": {Type: "string", Required: true, Hidden: true},
		},
	}
	parent := &cobra.Command{Use: "outbound_payments", Annotations: make(map[string]string)}
	oc := NewOperationCmd(parent, opSpec, &config.Config{})

	// Accepted, but left out of help and examples.
	require.NoError(t, oc.Cmd.ParseFlags([]string{"--outbound-payment-quote=obpq_123"}))
	require.True(t, oc.Cmd.Flags().Lookup("outbound-payment-quote").Hidden)
	require.NotContains(t, buildExamples("stripe v2 money_management outbound_payments create", opSpec), "outbound-payment-quote")

	params := make(map[string]interface{})
	oc.addStringRequestParams(params)
	require.Equal(t, map[string]interface{}{"outbound_payment_quote": "obpq_123"}, params)
}

func TestBuildExamples_RequiredAndMostCommon(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/payment_intents",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"amount":      {Type: "integer", Required: true},
			"currency":    {Type: "string", Required: true},
			"description": {Type: "string", MostCommon: true},
		},
	}
	result := buildExamples("stripe payment_intents create", opSpec)
	lines := strings.Split(result, "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "  # required fields", lines[0])
	require.Contains(t, lines[1], "--amount")
	require.Contains(t, lines[1], "--currency")
	require.NotContains(t, lines[1], "--description")
}

func TestBuildExamples_MostCommonOnly(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/customers",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"email": {Type: "string", MostCommon: true},
			"name":  {Type: "string", MostCommon: true},
		},
	}
	result := buildExamples("stripe customers create", opSpec)
	require.Contains(t, result, "--email")
	require.Contains(t, result, "--name")
	require.NotContains(t, result, "# common usage")
	require.NotContains(t, result, "...")
}

func TestBuildExamples_NoRequiredNoMostCommon(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "list",
		Path:   "/v1/customers",
		Method: http.MethodGet,
		Params: map[string]*ParamSpec{
			"limit": {Type: "integer"},
		},
	}
	result := buildExamples("stripe customers list", opSpec)
	require.Equal(t, "", result)
}

func TestBuildExamples_EnumValue(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/test",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"status": {
				Type:     "string",
				Required: true,
				Enum:     []EnumSpec{{Value: "active"}, {Value: "inactive"}},
			},
		},
	}
	result := buildExamples("stripe test create", opSpec)
	require.Contains(t, result, "# required fields")
	require.Contains(t, result, "$ stripe test create --status <enum>")
}

// TestBuildExamples_RequiredMostCommonAndCommonOnly covers the case where some params are
// both Required and MostCommon alongside params that are only MostCommon. Only the required
// section should appear; MostCommon-only params are not shown.
func TestBuildExamples_RequiredMostCommonAndCommonOnly(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/test",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"currency":    {Type: "string", Required: true},
			"amount":      {Type: "integer", Required: true, MostCommon: true},
			"description": {Type: "string", MostCommon: true},
		},
	}
	result := buildExamples("stripe test create", opSpec)
	lines := strings.Split(result, "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "  # required fields", lines[0])
	require.Contains(t, lines[1], "--amount")
	require.Contains(t, lines[1], "--currency")
	require.NotContains(t, lines[1], "--description")
}

func TestBuildExamples_FallbackMostCommon_All(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/customers",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"email": {Type: "string", MostCommon: true},
			"name":  {Type: "string", MostCommon: true},
			"phone": {Type: "string"},
		},
	}
	result := buildExamples("stripe customers create", opSpec)
	// Both MostCommon params shown; plain param omitted; no ellipsis needed
	require.Contains(t, result, "--email")
	require.Contains(t, result, "--name")
	require.NotContains(t, result, "--phone")
	require.NotContains(t, result, "...")
}

func TestBuildExamples_FallbackMostCommon_Truncated(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/customers",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"description": {Type: "string", MostCommon: true},
			"email":       {Type: "string", MostCommon: true},
			"name":        {Type: "string", MostCommon: true},
		},
	}
	result := buildExamples("stripe customers create", opSpec)
	// First two alphabetically (description, email); name omitted; ellipsis appended
	require.Contains(t, result, "--description")
	require.Contains(t, result, "--email")
	require.NotContains(t, result, "--name")
	require.Contains(t, result, "...")
}

func TestBuildExamples_FallbackNoMostCommon_Empty(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "list",
		Path:   "/v1/charges",
		Method: http.MethodGet,
		Params: map[string]*ParamSpec{
			"created":  {Type: "integer"},
			"currency": {Type: "string"},
			"limit":    {Type: "integer"},
		},
	}
	result := buildExamples("stripe charges list", opSpec)
	require.Equal(t, "", result)
}

func TestBuildExamples_FallbackExcludesClearableObject(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/customers",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"email":   {Type: "string", MostCommon: true},
			"address": {Type: "clearable_object", MostCommon: true},
		},
	}
	result := buildExamples("stripe customers create", opSpec)
	// clearable_object should be excluded; only scalar depth-0 params shown
	require.Contains(t, result, "--email")
	require.NotContains(t, result, "--address")
}

func TestBuildExamples_FallbackExcludesDepth1(t *testing.T) {
	opSpec := &OperationSpec{
		Name:   "create",
		Path:   "/v1/customers",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"email":        {Type: "string", MostCommon: true},
			"address.city": {Type: "string", MostCommon: true},
		},
	}
	result := buildExamples("stripe customers create", opSpec)
	// depth-1 sub-fields should be excluded; only depth-0 scalar params shown
	require.Contains(t, result, "--email")
	require.NotContains(t, result, "--address")
}

func TestClearableObject_BracesTranslatedToEmptyString(t *testing.T) {
	var gotBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	viper.Reset()
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "update",
		Path:   "/v1/customers/{id}",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"shipping": {Type: "clearable_object"},
		},
	}, &config.Config{Profile: config.Profile{APIKey: "sk_test_1234"}})
	oc.APIBaseURL = ts.URL

	oc.Cmd.Flags().Set("shipping", "{}")
	parentCmd.SetArgs([]string{"update", "cus_123"})
	require.NoError(t, parentCmd.ExecuteContext(context.Background()))

	vals, err := url.ParseQuery(gotBody)
	require.NoError(t, err)
	require.Equal(t, "", vals["shipping"][0], "{} should be translated to empty string for clearable_object")
}

func TestClearableObject_BracesNotTranslatedForPlainString(t *testing.T) {
	var gotBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	viper.Reset()
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	oc := NewOperationCmd(parentCmd, &OperationSpec{
		Name:   "create",
		Path:   "/v1/things",
		Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"name": {Type: "string"},
		},
	}, &config.Config{Profile: config.Profile{APIKey: "sk_test_1234"}})
	oc.APIBaseURL = ts.URL

	oc.Cmd.Flags().Set("name", "{}")
	parentCmd.SetArgs([]string{"create"})
	require.NoError(t, parentCmd.ExecuteContext(context.Background()))

	vals, err := url.ParseQuery(gotBody)
	require.NoError(t, err)
	require.Equal(t, "{}", vals["name"][0], "{} should be sent as-is for plain string params")
}
