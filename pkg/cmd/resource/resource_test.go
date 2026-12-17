package resource

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestNewResourceCmd(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}

	rc := NewResourceCmd(parentCmd, "foo")

	require.Equal(t, "foo", rc.Name)
	require.True(t, parentCmd.HasSubCommands())
	val, ok := parentCmd.Annotations["foo"]
	require.True(t, ok)
	require.Equal(t, "resource", val)
	require.Contains(t, rc.Cmd.UsageTemplate(), "Available Operations")
}

func TestGetResourceCmdName(t *testing.T) {
	for name, want := range map[string]string{
		"customer":                "customers",
		"key":                     "keys",
		"balance":                 "balance",
		"capability":              "capabilities",
		"account_activity":        "account_activities",
		"claimable_sandbox":       "claimable_sandboxes",
		"financial_address":       "financial_addresses",
		"transaction_entry":       "transaction_entries",
		"generated_microdeposits": "generated_microdeposits",
		"usage_record_summary":    "usage_record_summaries",
	} {
		require.Equal(t, want, GetResourceCmdName(name), name)
	}
}

func TestNewResourceCmdKeepsLegacyName(t *testing.T) {
	parentCmd := &cobra.Command{Annotations: make(map[string]string)}
	NewResourceCmd(parentCmd, "claimable_sandboxes")

	cmd, _, err := parentCmd.Find([]string{"claimable_sandboxs"})
	require.NoError(t, err)
	require.Equal(t, "claimable_sandboxes", cmd.Name())
}
