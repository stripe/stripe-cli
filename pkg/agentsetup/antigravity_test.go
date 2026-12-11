package agentsetup

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAntigravity_NotDetected(t *testing.T) {
	scanner := Scanner{LookPath: func(string) (string, error) { return "", errors.New("missing") }}
	testCommand := func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("plugin list should not run when Antigravity is not detected")
		return nil, nil
	}
	provider := NewAntigravityProvider(scanner, testCommand)

	status := provider.Detect()

	require.Equal(t, ClientAntigravity, status.Client)
	require.Equal(t, AntigravityDisplayName, status.DisplayName)
	require.False(t, status.Detected)
	require.Equal(t, StatusNotDetected, status.Status)
	require.Equal(t, Plan{Action: ActionNone}, provider.Plan(status, false))
}

func TestAntigravity_OldVersionWithoutPluginSupport(t *testing.T) {
	provider := antigravityTestProvider(t, "", errors.New("unknown subcommand 'plugin'"))

	status := provider.Detect()

	require.True(t, status.Detected)
	require.Equal(t, StatusMissing, status.Status)
	require.Contains(t, status.Error, "upgrade Antigravity CLI")
}

func TestAntigravity_PluginMissing(t *testing.T) {
	provider := antigravityTestProvider(t, `[]`, nil)

	status := provider.Detect()

	require.True(t, status.Detected)
	require.Equal(t, StatusMissing, status.Status)
	require.Empty(t, status.Error)
	require.False(t, status.Plugin.Installed)
	require.Equal(t,
		Plan{Action: ActionInstall, Commands: [][]string{{"/usr/local/bin/agy", "plugin", "install", TargetAntigravityPlugin}}},
		provider.Plan(status, false))
}

func TestAntigravity_PluginInstalled(t *testing.T) {
	provider := antigravityTestProvider(t, `[
		{"name":"stripe","enabled":true,"version":"1.0.0",
		 "source":"antigravity-plugins-partners",
		 "path":"/Users/x/.gemini/config/plugins/stripe"}
	]`, nil)

	status := provider.Detect()

	require.Equal(t, StatusInstalled, status.Status)
	require.Empty(t, status.Error)
	require.True(t, status.Plugin.Installed)
	require.Equal(t, TargetAntigravityPlugin, status.Plugin.ID)
	require.Equal(t, "1.0.0", status.Plugin.Version)
	require.Equal(t, "user", status.Plugin.Scope)
	require.Equal(t, "/Users/x/.gemini/config/plugins/stripe", status.Plugin.StatePath)
	require.Equal(t, Plan{Action: ActionNone}, provider.Plan(status, false))
	require.Equal(t,
		Plan{Action: ActionUpdate, Commands: [][]string{{"/usr/local/bin/agy", "plugin", "install", TargetAntigravityPlugin}}},
		provider.Plan(status, true))
}

func TestAntigravity_DisabledPluginCountsAsInstalled(t *testing.T) {
	provider := antigravityTestProvider(t, `[
		{"name":"stripe","enabled":false,"version":"1.0.0",
		 "source":"antigravity-plugins-partners",
		 "path":"/Users/x/.gemini/config/plugins/stripe"}
	]`, nil)

	status := provider.Detect()

	require.Equal(t, StatusInstalled, status.Status)
	require.True(t, status.Plugin.Installed)
	require.Equal(t, Plan{Action: ActionNone}, provider.Plan(status, false))
}

func TestAntigravity_MalformedJSON(t *testing.T) {
	provider := antigravityTestProvider(t, `{nope`, nil)

	status := provider.Detect()

	require.Equal(t, StatusMissing, status.Status)
	require.False(t, status.Plugin.Installed)
}

func TestAntigravity_OtherPluginsAndNonPartnerStripeIgnored(t *testing.T) {
	provider := antigravityTestProvider(t, `[
		{"name":"firebase","enabled":true,"version":"1.0.3","source":"antigravity-plugins-official","path":"/Users/x/.gemini/config/plugins/firebase"},
		{"name":"stripe","enabled":true,"version":"0.1.0","source":"local","path":"/Users/x/.agents/plugins/stripe"}
	]`, nil)

	status := provider.Detect()

	require.Equal(t, StatusMissing, status.Status)
	require.False(t, status.Plugin.Installed)
	require.Equal(t,
		Plan{Action: ActionInstall, Commands: [][]string{{"/usr/local/bin/agy", "plugin", "install", TargetAntigravityPlugin}}},
		provider.Plan(status, false))
}

func TestAntigravityApply_RunsInstallCommand(t *testing.T) {
	var gotName string
	var gotArgs []string
	testCommand := func(_ context.Context, name string, args ...string) ([]byte, error) {
		gotName = name
		gotArgs = args
		return nil, nil
	}
	provider := NewAntigravityProvider(Scanner{}, testCommand)

	plan := provider.Plan(Status{Detected: true, ExecutablePath: "/usr/local/bin/agy"}, false)
	err := provider.Apply(context.Background(), nil, plan)

	require.NoError(t, err)
	require.Equal(t, "/usr/local/bin/agy", gotName)
	require.Equal(t, []string{"plugin", "install", TargetAntigravityPlugin}, gotArgs)
}

func TestAntigravityApply_ReturnsInstallError(t *testing.T) {
	installErr := errors.New("sign in required")
	testCommand := func(context.Context, string, ...string) ([]byte, error) {
		return nil, installErr
	}
	provider := NewAntigravityProvider(Scanner{}, testCommand)

	plan := provider.Plan(Status{Detected: true, ExecutablePath: "/usr/local/bin/agy"}, false)
	err := provider.Apply(context.Background(), nil, plan)

	require.ErrorIs(t, err, installErr)
}

func TestAntigravityApply_NoneIsNoop(t *testing.T) {
	testCommand := func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("RunCommand should not run for ActionNone")
		return nil, nil
	}
	provider := NewAntigravityProvider(Scanner{}, testCommand)

	err := provider.Apply(context.Background(), nil, Plan{Action: ActionNone})

	require.NoError(t, err)
}

func antigravityTestProvider(t *testing.T, listOutput string, listErr error) Provider {
	t.Helper()
	scanner := Scanner{LookPath: func(string) (string, error) { return "/usr/local/bin/agy", nil }}
	testCommand := func(_ context.Context, name string, args ...string) ([]byte, error) {
		require.Equal(t, "/usr/local/bin/agy", name)
		require.Equal(t, []string{"plugin", "list", "--json"}, args)
		if listErr != nil {
			return nil, listErr
		}
		return []byte(listOutput), nil
	}
	return NewAntigravityProvider(scanner, testCommand)
}
