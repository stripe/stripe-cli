package stripe

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

func TestVerboseTransport(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Request-Id", "req_123")
		w.Header().Set("Non-Whitelisted-Header", "foo")
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	var b bytes.Buffer

	httpTransport := &http.Transport{}
	tr := &verboseTransport{
		Transport:        httpTransport,
		Out:              &b,
		PrintableHeaders: append(DefaultPrintableHeaders(), "X-Test-Header"),
	}
	client := &http.Client{Transport: tr}
	req, err := http.NewRequest("POST", ts.URL+"/test", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Test-Header", "custom-value")

	resp, err := client.Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	out := b.String()
	require.Regexp(t, regexp.MustCompile("> POST http://(.+)/test\n"), out)
	require.Contains(t, out, "> Authorization: Bearer [REDACTED]\n")
	require.Contains(t, out, "> Content-Type: application/x-www-form-urlencoded\n")
	require.Contains(t, out, "> X-Test-Header: custom-value\n")
	require.Contains(t, out, "< HTTP 200\n")
	require.Contains(t, out, "< Request-Id: req_123\n")
	require.NotContains(t, out, "Non-Whitelisted-Header")
}

func TestVerboseDownloadTransportLeavesOutSignedQueries(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/plugin" {
			http.Redirect(w, r, "/cdn/plugin?X-Amz-Signature=cdnsecret", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Set-Cookie", "session=cookiesecret")
		_, _ = w.Write([]byte("binary"))
	}))
	defer ts.Close()

	var b bytes.Buffer
	client := &http.Client{Transport: NewVerboseDownloadTransport(&http.Transport{}, &b)}

	resp, err := client.Get(ts.URL + "/plugin?X-Amz-Signature=originsecret")
	require.NoError(t, err)
	defer resp.Body.Close()

	out := b.String()
	require.Contains(t, out, "> GET "+ts.URL+"/plugin\n")
	require.Contains(t, out, "< HTTP 302\n")
	require.Contains(t, out, "< Location: /cdn/plugin\n")
	require.Contains(t, out, "> GET "+ts.URL+"/cdn/plugin\n")
	require.Contains(t, out, "< HTTP 200\n")
	require.Contains(t, out, "< Content-Type: application/octet-stream\n")
	require.NotContains(t, out, "originsecret")
	require.NotContains(t, out, "cdnsecret")
	require.NotContains(t, out, "cookiesecret")
}

func TestDebugRequests(t *testing.T) {
	original := log.GetLevel()
	defer log.SetLevel(original)

	log.SetLevel(log.InfoLevel)
	require.False(t, DebugRequests())
	log.SetLevel(log.DebugLevel)
	require.True(t, DebugRequests())
	log.SetLevel(log.TraceLevel)
	require.True(t, DebugRequests())
}
