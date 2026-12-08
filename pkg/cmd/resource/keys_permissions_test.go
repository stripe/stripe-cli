package resource

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/config"
)

func TestKeysPermissionsRejectsDisallowedAPIBase(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
	}))
	defer server.Close()

	cfg := &config.Config{Profile: config.Profile{APIKey: "sk_test_1234567890"}}
	parentCmd := &cobra.Command{Use: "keys"}
	NewKeysPermissionsCmd(parentCmd, cfg)

	// The allowlist accepts loopback IPs but not the name "localhost", so this
	// reaches the test server only if validation is skipped.
	parentCmd.SetArgs([]string{"permissions", "--api-base", strings.Replace(server.URL, "127.0.0.1", "localhost", 1), "GET /v1/customers"})
	parentCmd.SilenceUsage = true
	parentCmd.SilenceErrors = true

	err := parentCmd.Execute()
	require.ErrorContains(t, err, "invalid API base URL")
	assert.Zero(t, requestCount)
}
