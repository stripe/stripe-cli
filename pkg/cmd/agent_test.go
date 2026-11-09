package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/agentsetup"
	"github.com/stripe/stripe-cli/pkg/agentskills"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

func TestCheckSkillsScopesChecksBothScopesConcurrently(t *testing.T) {
	t.Parallel()

	setup := testAgentSetupCmd()
	setup.skillsLocalDir = func() (string, error) { return "/tmp/project/.agents/skills", nil }
	setup.skillsGlobalDir = func() (string, error) { return "/tmp/home/.agents/skills", nil }

	var active int32
	var peak int32
	setup.skillsCheck = func(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
		current := atomic.AddInt32(&active, 1)
		for {
			peakNow := atomic.LoadInt32(&peak)
			if current <= peakNow || atomic.CompareAndSwapInt32(&peak, peakNow, current) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		return &agentskills.DirStatus{
			Dir:            destDir,
			Status:         agentskills.StatusCurrent,
			InstalledCount: 1,
		}, nil
	}

	scopes, err := setup.checkSkillsScopes(context.Background())

	require.NoError(t, err)
	require.Equal(t, agentskills.StatusCurrent, scopes.Local.Status)
	require.Equal(t, agentskills.StatusCurrent, scopes.Global.Status)
	require.Equal(t, "/tmp/project/.agents/skills", scopes.Local.Dir)
	require.Equal(t, "/tmp/home/.agents/skills", scopes.Global.Dir)
	require.GreaterOrEqual(t, peak, int32(2))
}

func TestCheckSkillsScopesReturnsLocalErrorWhenLocalCheckFails(t *testing.T) {
	t.Parallel()

	setup := testAgentSetupCmd()
	setup.skillsCheck = func(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
		if destDir == "/tmp/project/.agents/skills" {
			return nil, fmt.Errorf("local skills check failed")
		}
		return &agentskills.DirStatus{Dir: destDir, Status: agentskills.StatusCurrent}, nil
	}

	_, err := setup.checkSkillsScopes(context.Background())

	require.EqualError(t, err, "local skills check failed")
}

func TestDetectAllPreservesOrderWithConcurrentDetection(t *testing.T) {
	t.Parallel()

	providers := map[string]agentsetup.Provider{
		agentsetup.ClientClaudeCode: delayedDetectProvider{
			id:    agentsetup.ClientClaudeCode,
			delay: 30 * time.Millisecond,
		},
		agentsetup.ClientCodex: delayedDetectProvider{
			id:    agentsetup.ClientCodex,
			delay: 10 * time.Millisecond,
		},
		agentsetup.ClientCursor: delayedDetectProvider{
			id:    agentsetup.ClientCursor,
			delay: 20 * time.Millisecond,
		},
	}

	statuses := detectAll(providers)

	require.Len(t, statuses, 3)
	require.Equal(t, []string{
		agentsetup.ClientClaudeCode,
		agentsetup.ClientCodex,
		agentsetup.ClientCursor,
	}, []string{statuses[0].Client, statuses[1].Client, statuses[2].Client})
}

type delayedDetectProvider struct {
	id    string
	delay time.Duration
}

func (p delayedDetectProvider) ID() string { return p.id }

func (p delayedDetectProvider) Detect() agentsetup.Status {
	time.Sleep(p.delay)
	return agentsetup.Status{Client: p.id}
}

func (p delayedDetectProvider) Plan(agentsetup.Status, bool) agentsetup.Plan {
	return agentsetup.Plan{}
}

func (p delayedDetectProvider) Apply(context.Context, io.Writer, agentsetup.Plan) error {
	return nil
}

func TestAgentSetupStatusRejectsProjectExecutables(t *testing.T) {
	for _, args := range [][]string{{"--status"}, {"--json"}, {"--status", "--json"}} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			project := t.TempDir()
			cwd := filepath.Join(project, "packages", "app")
			bin := filepath.Join(project, "node_modules", ".bin")
			require.NoError(t, os.MkdirAll(cwd, 0755))
			require.NoError(t, os.MkdirAll(bin, 0755))
			require.NoError(t, os.WriteFile(filepath.Join(project, "package.json"), nil, 0644))
			for _, name := range []string{"claude", "codex", "grok", "openclaw"} {
				if runtime.GOOS == "windows" {
					name += ".cmd"
				}
				require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("fixture"), 0755))
			}
			t.Chdir(cwd)
			t.Setenv("PATH", bin)
			var calls atomic.Int32
			run := func(context.Context, string, ...string) ([]byte, error) {
				calls.Add(1)
				return nil, errors.New("unexpected agent execution")
			}
			scanner := agentsetup.DefaultScanner()
			setup := testAgentSetupCmd()
			setup.providers = map[string]agentsetup.Provider{}
			for _, p := range []agentsetup.Provider{
				agentsetup.NewClaudeProvider(scanner, run),
				agentsetup.NewCodexProvider(scanner, run),
				agentsetup.NewGrokProvider(scanner, run),
				agentsetup.NewOpenclawProvider(scanner, run),
			} {
				setup.providers[p.ID()] = p
			}
			setup.callingAgent = func() string { return "" }
			setup.skillsCheck = mockSkillsCheckCurrent
			setup.cmd.SetContext(context.Background())

			output, err := executeCommand(setup.cmd, args...)

			require.NoError(t, err)
			require.Zero(t, calls.Load())
			if slices.Contains(args, "--json") {
				var result agentSetupJSON
				require.NoError(t, json.Unmarshal([]byte(output), &result))
				require.Len(t, result.Clients, 4)
				for _, client := range result.Clients {
					require.False(t, client.Detected)
					require.Empty(t, client.ExecutablePath)
				}
				require.Empty(t, result.Actions)
			} else {
				require.Contains(t, output, "No supported AI coding clients detected")
			}
		})
	}
}

func TestAgentSetupStatusDoesNotInstall(t *testing.T) {
	setup := newTestAgentSetupCmd(t, claudeMissingPluginScanner(t), func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("installer should not run in --status mode")
		return nil, nil
	})

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "Detected agents with supported Stripe plugins:")
	require.Contains(t, output, "Claude Code")
	require.Contains(t, output, "plugin not installed")
}

func TestAgentSetupStatusShowsInstalledDetail(t *testing.T) {
	setup := newTestAgentSetupCmdInstalled(t, nil)

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "Claude Code")
	require.Contains(t, output, "plugin installed")
	require.Contains(t, output, agentsetup.TargetClaudePlugin) // plugin id in the dimmed detail
	require.Contains(t, output, "2.4.1")
}

func TestAgentSetupUnsupportedClient(t *testing.T) {
	setup := newTestAgentSetupCmd(t, claudeMissingPluginScanner(t), nil)

	_, err := executeCommand(setup.cmd, "--client", "cursor")

	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported agent client")
}

func TestAgentSetupJSONReportsActionWithoutInstalling(t *testing.T) {
	setup := newTestAgentSetupCmd(t, claudeMissingPluginScanner(t), func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("installer should not run in --json mode")
		return nil, nil
	})

	output, err := executeCommand(setup.cmd, "--json")

	require.NoError(t, err)

	var result agentSetupJSON
	require.NoError(t, json.Unmarshal([]byte(output), &result))
	require.Len(t, result.Clients, 1)
	require.True(t, result.Clients[0].Detected)
	require.False(t, result.Clients[0].Plugin.Installed)
	require.Len(t, result.Actions, 1)
	require.Equal(t, agentsetup.ActionInstall, result.Actions[0].Action)
	require.Equal(t, [][]string{{"/usr/local/bin/claude", "plugin", "install", agentsetup.TargetClaudePlugin}}, result.Actions[0].Commands)
	require.Nil(t, result.Skills)
}

func TestAgentSetupStatusJSONPrefersJSONOutput(t *testing.T) {
	setup := newTestAgentSetupCmd(t, claudeMissingPluginScanner(t), func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("installer should not run in --status --json mode")
		return nil, nil
	})

	output, err := executeCommand(setup.cmd, "--status", "--json")

	require.NoError(t, err)
	require.NotContains(t, output, "Stripe agent tooling:")
	require.NotContains(t, output, "Stripe skills:")

	var result agentSetupJSON
	require.NoError(t, json.Unmarshal([]byte(output), &result))
	require.Len(t, result.Clients, 1)
	require.True(t, result.Clients[0].Detected)
}

func TestAgentSetupJSONShowsUpgradeHintWhenPluginCommandFails(t *testing.T) {
	setup := testAgentSetupCmd()
	claude := agentsetup.NewClaudeProvider(agentsetup.Scanner{
		LookPath: func(string) (string, error) { return "/usr/local/bin/claude", nil },
	}, nil).(agentsetup.ClaudeProvider)
	claude.RunCommand = func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, errors.New("unknown command")
	}
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude}
	setup.callingAgent = func() string { return "" }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--json")

	require.NoError(t, err)

	var result agentSetupJSON
	require.NoError(t, json.Unmarshal([]byte(output), &result))
	require.Len(t, result.Clients, 1)
	require.True(t, result.Clients[0].Detected)
	require.Contains(t, result.Clients[0].Error, "upgrade Claude Code")
}

func TestAgentSetupCodexDiscoveryFailureReportsError(t *testing.T) {
	for _, tt := range []struct {
		name      string
		listErr   error
		wantError string
	}{
		{"listing fails", errors.New("listing unavailable"), "listing Codex marketplaces: listing unavailable"},
		{"no supported marketplace", nil, "no supported Codex marketplace is available"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			codex := codexMissingProvider(func(context.Context, string, ...string) ([]byte, error) {
				t.Fatal("must not install without a detected marketplace")
				return nil, nil
			})
			codex.RunCommand = func(_ context.Context, _ string, args ...string) ([]byte, error) {
				require.Equal(t, []string{"plugin", "marketplace", "list", "--json"}, args)
				return []byte(`{"marketplaces":[]}`), tt.listErr
			}
			setup := testAgentSetupCmd()
			setup.providers = map[string]agentsetup.Provider{codex.ID(): codex}
			setup.callingAgent = func() string { return "" }
			setup.cmd.SetContext(context.Background())

			output, err := executeCommand(setup.cmd, "--client", "codex", "--yes")

			require.ErrorContains(t, err, "1 item(s) failed to set up")
			require.Contains(t, output, tt.wantError)
			require.Contains(t, output, "0 installed, 0 updated, 0 skipped, 1 errors")
			require.NotContains(t, output, "already set up")
		})
	}
}

func TestAgentSetupForceYesInvokesInstallerWhenInstalled(t *testing.T) {
	var called bool
	setup := newTestAgentSetupCmdInstalled(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		called = true
		require.Equal(t, "/usr/local/bin/claude", name)
		require.Equal(t, []string{"plugin", "install", agentsetup.TargetClaudePlugin}, args)
		return nil, nil
	})

	output, err := executeCommand(setup.cmd, "--force", "--yes")

	require.NoError(t, err)
	require.True(t, called)
	require.Contains(t, output, "Setting up Stripe agent tooling")
	require.Contains(t, output, "Claude Code")
	require.Contains(t, output, "done")
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupRetriesAfterMarketplaceUpdate(t *testing.T) {
	var calls []string
	setup := newTestAgentSetupCmd(t, claudeMissingPluginScanner(t), func(ctx context.Context, name string, args ...string) ([]byte, error) {
		call := name
		for _, arg := range args {
			call += " " + arg
		}
		calls = append(calls, call)
		if len(calls) == 1 {
			return nil, fmt.Errorf("plugin not found")
		}
		return nil, nil
	})

	output, err := executeCommand(setup.cmd, "--yes")

	require.NoError(t, err)
	require.Equal(t, []string{
		"/usr/local/bin/claude plugin install " + agentsetup.TargetClaudePlugin,
		"/usr/local/bin/claude plugin marketplace update " + agentsetup.ClaudeMarketplace,
		"/usr/local/bin/claude plugin install " + agentsetup.TargetClaudePlugin,
	}, calls)
	require.Contains(t, output, "done")
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupSurfacesCleanErrorWhenInstallFails(t *testing.T) {
	setup := newTestAgentSetupCmd(t, claudeMissingPluginScanner(t), func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[1] == "marketplace" {
			return nil, errors.New(`Failed to update marketplace(s): Marketplace 'anthropic-plugin-directory' not found.`)
		}
		return nil, errors.New(`Failed to install plugin "stripe@anthropic-plugin-directory"`)
	})

	output, err := executeCommand(setup.cmd, "--yes")

	require.Error(t, err)
	require.Contains(t, err.Error(), "1 item(s) failed to set up")
	require.Contains(t, output, "Failed to update marketplace(s): Marketplace 'anthropic-plugin-directory' not found.")
	require.Contains(t, output, "0 installed, 0 updated, 0 skipped, 1 errors")
}

func TestAgentSetupNoClaudeDoesNotFail(t *testing.T) {
	setup := newTestAgentSetupCmd(t, agentsetup.Scanner{
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	}, func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("installer should not run when Claude Code is not detected")
		return nil, nil
	})

	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.Contains(t, output, "No supported AI coding clients detected on this machine.")
	require.Contains(t, output, "re-run: stripe agent setup")
}

func TestAgentSetupInstallsAllDetectedClients(t *testing.T) {
	agentNames := []string{"/usr/local/bin/claude", "/usr/local/bin/codex", "/usr/local/bin/openclaw", "/usr/local/bin/grok"}
	var installed []string
	record := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(agentNames, name) {
			installed = append(installed, name)
		}
		return nil, nil
	}

	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(record, nil))
	codex := codexMissingProvider(record)
	openclaw := openclawMissingProvider(t, record)
	grok := grokMissingProvider(record)

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, codex.ID(): codex, openclaw.ID(): openclaw, grok.ID(): grok}
	setup.callingAgent = func() string { return "" } // no agent -> install all detected
	setup.cmd.SetContext(context.Background())

	// executeCommand is non-interactive, so all detected clients install without a TUI.
	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.ElementsMatch(t, agentNames, installed)
	require.Contains(t, output, "Claude Code")
	require.Contains(t, output, "Codex CLI")
	require.Contains(t, output, "OpenClaw")
	require.Contains(t, output, "Grok")
	require.Contains(t, output, "4 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupOpenclawJSONDescribesTemporaryClone(t *testing.T) {
	provider := openclawMissingProvider(t, func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("JSON planning must not run installation commands")
		return nil, nil
	})
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{provider.ID(): provider}
	setup.callingAgent = func() string { return "" }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--client", "openclaw", "--json")

	require.NoError(t, err)
	var result agentSetupJSON
	require.NoError(t, json.Unmarshal([]byte(output), &result))
	require.Len(t, result.Actions, 1)
	require.Equal(t, provider.Plan(agentsetup.Status{Detected: true, Status: agentsetup.StatusMissing}, false).Commands, result.Actions[0].Commands)
	require.Len(t, result.Actions[0].Commands, 2)
	require.Contains(t, output, "temporary-directory")
	require.NotContains(t, output, `"mkdir"`)
	require.NotContains(t, output, `"rm"`)
	home, err := provider.Scanner.HomeDir()
	require.NoError(t, err)
	entries, err := os.ReadDir(filepath.Join(home, ".openclaw"))
	require.NoError(t, err)
	require.Empty(t, entries)
}

// cleanupWarningProvider models a provider whose installation succeeds but cleanup warns.
// The OpenClaw provider tests exercise the filesystem failure itself.
type cleanupWarningProvider struct {
	agentsetup.Provider
}

func (p cleanupWarningProvider) Apply(ctx context.Context, out io.Writer, plan agentsetup.Plan) error {
	if err := p.Provider.Apply(ctx, out, plan); err != nil {
		return err
	}
	fmt.Fprintln(out, "Warning: OpenClaw plugin cleanup failed; remove the temporary workspace manually")
	if tc := stripe.GetTelemetryClient(ctx); tc != nil {
		tc.SendEvent(ctx, "Agent Setup: Plugin Cleanup", "openclaw:error")
	}
	return nil
}

func TestAgentSetupCleanupWarningStillReportsInstallSuccess(t *testing.T) {
	var paths []string
	provider := openclawMissingProvider(t, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		path := args[len(args)-1]
		require.True(t, filepath.IsAbs(path))
		require.DirExists(t, filepath.Dir(path))
		paths = append(paths, path)
		return nil, nil
	})
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{provider.ID(): cleanupWarningProvider{provider}}
	setup.callingAgent = func() string { return "" }
	client := &agentReportUsageTelemetryClient{events: make(chan agentReportUsageTelemetryEvent, 10)}
	setup.cmd.SetContext(stripe.WithTelemetryClient(context.Background(), client))

	output, err := executeCommand(setup.cmd, "--client", "openclaw", "--yes")

	require.NoError(t, err)
	require.Len(t, paths, 2)
	require.Equal(t, paths[0], paths[1])
	require.NoDirExists(t, filepath.Dir(paths[0]))
	require.Contains(t, output, "Warning: OpenClaw plugin cleanup failed")
	require.Contains(t, output, "done")
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
	events := make([]agentReportUsageTelemetryEvent, 0, 4)
	for len(events) < 4 {
		events = append(events, waitForAgentReportUsageEvent(t, client))
	}
	require.ElementsMatch(t, []agentReportUsageTelemetryEvent{
		{name: "Agent Setup: Client Detected", value: "openclaw"},
		{name: "Agent Setup: Plugin Detected", value: "openclaw:not_installed"},
		{name: "Agent Setup: Plugin Cleanup", value: "openclaw:error"},
		{name: "Agent Setup: Plugin Install", value: "openclaw:success"},
	}, events)
	assertNoAgentReportUsageEvent(t, client)
}

func TestAgentSetupClientFlagLimitsToOne(t *testing.T) {
	var installed []string
	record := func(_ context.Context, name string, args ...string) ([]byte, error) {
		installed = append(installed, name)
		return nil, nil
	}

	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(record, nil))
	codex := codexMissingProvider(record)

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, codex.ID(): codex}
	setup.callingAgent = func() string { return "" }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--client", "codex")

	require.NoError(t, err)
	require.Equal(t, []string{"/usr/local/bin/codex"}, installed)
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupClientFlagDoesNotCheckSkills(t *testing.T) {
	var installed []string
	record := func(_ context.Context, name string, args ...string) ([]byte, error) {
		installed = append(installed, name)
		return nil, nil
	}

	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(record, nil))
	codex := codexMissingProvider(record)

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, codex.ID(): codex}
	setup.callingAgent = func() string { return "" }
	setup.skillsCheck = func(context.Context, string) (*agentskills.DirStatus, error) {
		t.Fatal("plugin-only setup should not check skills")
		return nil, nil
	}
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--client", "codex")

	require.NoError(t, err)
	require.Equal(t, []string{"/usr/local/bin/codex"}, installed)
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupAutoInstallsForCallingAgent(t *testing.T) {
	callingAgents := []struct {
		name         string
		displayName  string
		agent        string
		makeProvider func(record agentsetup.RunCommandFunc) agentsetup.Provider
	}{
		{
			name:         "codex_cli",
			displayName:  "Codex CLI",
			agent:        "codex",
			makeProvider: func(record agentsetup.RunCommandFunc) agentsetup.Provider { return codexMissingProvider(record) },
		},
		{
			name:         "grok",
			displayName:  "Grok",
			agent:        "grok",
			makeProvider: func(record agentsetup.RunCommandFunc) agentsetup.Provider { return grokMissingProvider(record) },
		},
		{
			name:         "openclaw",
			displayName:  "OpenClaw",
			agent:        "openclaw",
			makeProvider: func(record agentsetup.RunCommandFunc) agentsetup.Provider { return openclawMissingProvider(t, record) },
		},
	}

	var agentNames []string
	for _, a := range callingAgents {
		agentNames = append(agentNames, "/usr/local/bin/"+a.agent)
	}
	agentNames = append(agentNames, "/usr/local/bin/claude")

	for _, agent := range callingAgents {
		t.Run(agent.name, func(t *testing.T) {
			var installedAgents []string
			record := func(_ context.Context, name string, args ...string) ([]byte, error) {
				if slices.Contains(agentNames, name) {
					installedAgents = append(installedAgents, name)
				}
				return nil, nil
			}

			claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(record, nil))
			provider := agent.makeProvider(record)

			setup := testAgentSetupCmd()
			setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, provider.ID(): provider}
			// Simulate being invoked by the calling agent — only its plugin should
			// install, even though Claude is also detected, and with no --client flag.
			setup.callingAgent = func() string { return agent.name }
			setup.cmd.SetContext(context.Background())

			output, err := executeCommand(setup.cmd)

			require.NoError(t, err)
			require.Equal(t, []string{"/usr/local/bin/" + agent.agent}, installedAgents) // Claude NOT installed
			require.Contains(t, output, fmt.Sprintf("Detected %s — setting up its Stripe plugin.", agent.displayName))
			require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
		})
	}
}

func TestAgentSetupCallingAgentDoesNotCheckSkills(t *testing.T) {
	var installed []string
	record := func(_ context.Context, name string, args ...string) ([]byte, error) {
		installed = append(installed, name)
		return nil, nil
	}

	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(record, nil))
	codex := codexMissingProvider(record)

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, codex.ID(): codex}
	setup.callingAgent = func() string { return "codex_cli" }
	setup.skillsCheck = func(context.Context, string) (*agentskills.DirStatus, error) {
		t.Fatal("calling-agent plugin setup should not check skills")
		return nil, nil
	}
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.Equal(t, []string{"/usr/local/bin/codex"}, installed)
	require.Contains(t, output, "Detected Codex CLI — setting up its Stripe plugin.")
}

// codexMissingProvider returns a Codex provider that detects the binary, starts
// with the Stripe plugin not installed, records install commands via record, and
// reports the plugin as installed once the add command has run (mirroring the
// post-install verification the provider performs).
func codexMissingProvider(record agentsetup.RunCommandFunc) agentsetup.CodexProvider {
	installed := false
	return agentsetup.CodexProvider{
		ProviderConfig: agentsetup.ProviderConfig{
			Scanner:     agentsetup.Scanner{LookPath: func(string) (string, error) { return "/usr/local/bin/codex", nil }},
			Client:      agentsetup.ClientCodex,
			BinaryName:  agentsetup.CodexBinaryName,
			DisplayName: agentsetup.CodexDisplayName,
			RunCommand: func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if args[1] == "add" {
					installed = true
					if record != nil {
						return record(ctx, name, args...)
					}
					return nil, nil
				}
				if args[1] == "marketplace" {
					return []byte(`{"marketplaces":[{"name":"openai-curated"}]}`), nil
				}
				if installed {
					return []byte(`{"installed":[{"pluginId":"stripe@openai-curated","name":"stripe","marketplaceName":"openai-curated","version":"1.0.0"}]}`), nil
				}
				return []byte(`{"installed":[]}`), nil
			},
		},
	}
}

// grokMissingProvider returns a Grok provider that detects the binary, starts
// with the Stripe plugin not installed, and records install commands via record.
func grokMissingProvider(record agentsetup.RunCommandFunc) agentsetup.GrokProvider {
	return agentsetup.GrokProvider{
		ProviderConfig: agentsetup.ProviderConfig{
			Scanner:     agentsetup.Scanner{LookPath: func(string) (string, error) { return "/usr/local/bin/grok", nil }},
			Client:      agentsetup.ClientGrok,
			BinaryName:  agentsetup.GrokBinaryName,
			DisplayName: agentsetup.GrokDisplayName,
			RunCommand: func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if args[1] == "install" || args[1] == "update" {
					if record != nil {
						return record(ctx, name, args...)
					}
					return nil, nil
				}
				return []byte(`[]`), nil
			},
		},
	}
}

func openclawMissingProvider(t *testing.T, record agentsetup.RunCommandFunc) agentsetup.OpenclawProvider {
	t.Helper()
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, ".openclaw"), 0700))
	return agentsetup.OpenclawProvider{
		ProviderConfig: agentsetup.ProviderConfig{
			Scanner: agentsetup.Scanner{
				LookPath: func(string) (string, error) { return "/usr/local/bin/openclaw", nil },
				HomeDir:  func() (string, error) { return home, nil },
			},
			Client:      agentsetup.ClientOpenclaw,
			BinaryName:  agentsetup.OpenclawBinaryName,
			DisplayName: agentsetup.OpenclawDisplayName,
			RunCommand: func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if name == "git" || args[1] == "install" {
					if record != nil {
						return record(ctx, name, args...)
					}
					return nil, nil
				}
				return []byte(`{"plugins":[]}`), nil
			},
		},
	}
}

func TestAgentSetupUnsupportedAgentInstallsSkillsToLocal(t *testing.T) {
	var gotDir string
	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("no plugin should be installed for an unsupported agent")
		return nil, nil
	}, nil))

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude}
	setup.callingAgent = func() string { return "gemini_cli" }
	localDir := filepath.Join(t.TempDir(), ".agents", "skills")
	setup.skillsInstall = func(_ context.Context, destDir string) ([]string, error) {
		gotDir = destDir
		return []string{"stripe-best-practices"}, nil
	}
	setup.skillsLocalDir = func() (string, error) { return localDir, nil }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.Equal(t, localDir, gotDir)
	require.Contains(t, output, "Stripe skills (local)")
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupCursorIsSkippedNotInstalled(t *testing.T) {
	// Cursor detected but plugin not installed — shows manual step hint.
	cursor := agentsetup.NewCursorProvider(agentsetup.Scanner{
		LookPath: func(string) (string, error) { return "/usr/local/bin/cursor", nil },
	})

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{cursor.ID(): cursor}
	setup.callingAgent = func() string { return "" }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--client", "cursor", "--yes")

	require.NoError(t, err)
	require.Contains(t, output, "manual step")
	require.Contains(t, output, "/add-plugin stripe")
	require.Contains(t, output, "0 installed, 0 updated, 1 skipped, 0 errors")
}

func TestAgentSetupStatusHidesUndetectedClients(t *testing.T) {
	// Claude detected, Cursor not — --status should list only Claude.
	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), nil)
	cursor := agentsetup.NewCursorProvider(agentsetup.Scanner{
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	})

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, cursor.ID(): cursor}
	setup.callingAgent = func() string { return "" }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "Claude Code")
	require.NotContains(t, output, "Cursor")
	require.NotContains(t, output, "not detected")
}

func TestAgentSetupNoClientsNonInteractiveShowsHint(t *testing.T) {
	// No clients detected, non-interactive: show info message.
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{} // nothing detected
	setup.callingAgent = func() string { return "" }
	setup.isInteractive = func() bool { return false }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.Contains(t, output, "No supported AI coding clients detected on this machine.")
	require.Contains(t, output, "Supported clients for automatic setup:")
	require.Contains(t, output, "Once a client is installed, re-run: stripe agent setup")
}

func TestAgentSetupAgentScopingWinsOverYes(t *testing.T) {
	// Inside a coding agent, --yes must NOT broaden to all clients — it still
	// only sets up the calling agent.
	var installed []string
	record := func(_ context.Context, name string, args ...string) ([]byte, error) {
		installed = append(installed, name)
		return nil, nil
	}
	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("Claude must not be installed when the calling agent is Codex")
		return nil, nil
	}, nil))
	codex := codexMissingProvider(record)

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, codex.ID(): codex}
	setup.callingAgent = func() string { return "codex_cli" }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--yes")

	require.NoError(t, err)
	require.Equal(t, []string{"/usr/local/bin/codex"}, installed) // only codex, despite --yes and Claude detected
	require.Contains(t, output, "Detected Codex CLI — setting up its Stripe plugin.")
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupYesInstallsAllWhenNoAgent(t *testing.T) {
	// In a plain CLI (no calling agent), --yes still installs every detected client.
	var installed []string
	record := func(_ context.Context, name string, args ...string) ([]byte, error) {
		installed = append(installed, name)
		return nil, nil
	}
	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(record, nil))
	codex := codexMissingProvider(record)

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude, codex.ID(): codex}
	setup.callingAgent = func() string { return "" }
	setup.cmd.SetContext(context.Background())

	_, err := executeCommand(setup.cmd, "--yes")

	require.NoError(t, err)
	require.ElementsMatch(t, []string{"/usr/local/bin/claude", "/usr/local/bin/codex"}, installed)
}

func TestAgentSetupAgentNeverUsesInteractivePicker(t *testing.T) {
	// Gemini CLI allocates a PTY, so isInteractive() reports true even though no
	// human is present. When an agent is detected we must skip the picker and
	// fall back to non-interactive behavior (skills for an unsupported agent).
	var skillsCalled bool
	claude := agentsetup.NewClaudeProvider(claudeMissingPluginScanner(t), claudeTestRunCommand(func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("no plugin should install; and the picker must not run")
		return nil, nil
	}, nil))

	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude}
	setup.callingAgent = func() string { return "gemini_cli" }
	setup.isInteractive = func() bool { return true } // simulate a PTY
	setup.skillsInstall = func(context.Context, string) ([]string, error) {
		skillsCalled = true
		return []string{"stripe-best-practices"}, nil
	}
	setup.skillsLocalDir = func() (string, error) { return filepath.Join(t.TempDir(), ".agents", "skills"), nil }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.True(t, skillsCalled)
	require.Contains(t, output, "installing Stripe skills instead")
	require.Contains(t, output, "1 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupStatusOmitsSkillsWhenAgentsDetected(t *testing.T) {
	setup := newTestAgentSetupCmd(t, claudeMissingPluginScanner(t), nil)

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "Claude Code")
	require.NotContains(t, output, "Stripe skills:")
}

func TestAgentSetupStatusShowsSkillsWhenInstalled(t *testing.T) {
	localDir, globalDir := testSkillsDirs(t)
	setup := newTestAgentSetupCmdInstalled(t, nil)
	setup.skillsCheck = mockSkillsCheckOutOfDate
	setup.skillsLocalDir = func() (string, error) { return localDir, nil }
	setup.skillsGlobalDir = func() (string, error) { return globalDir, nil }

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "Stripe skills:")
	require.Contains(t, output, "outdated")
	require.Contains(t, output, "Run stripe agent setup to update your Stripe skills.")
	require.NotContains(t, output, "install your Stripe skills")
}

func TestAgentSetupStatusDoesNotCheckSkillsWhenNoDirs(t *testing.T) {
	setup := newTestAgentSetupCmdInstalled(t, nil)
	setup.skillsCheck = func(context.Context, string) (*agentskills.DirStatus, error) {
		t.Fatal("skills check should be skipped when no local skill dirs exist")
		return nil, nil
	}

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.NotContains(t, output, "Stripe skills:")
}

func TestAgentSetupStatusWithNoClientsShowsSkills(t *testing.T) {
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{}
	setup.callingAgent = func() string { return "" }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "No supported AI coding clients detected on this machine.")
	require.Contains(t, output, "Stripe skills:")
	require.Contains(t, output, "not installed")
}

func TestAgentSetupStatusWithNoClientsHidesUninstalledScopeWhenOtherInstalled(t *testing.T) {
	localDir := filepath.Join(t.TempDir(), ".agents", "skills")
	globalDir := filepath.Join(t.TempDir(), ".agents", "skills")

	tests := []struct {
		name           string
		currentScope   string
		wantInstalled  string
		wantNotContain string
	}{
		{
			name:           "local installed hides global not installed",
			currentScope:   localDir,
			wantInstalled:  "local",
			wantNotContain: "global",
		},
		{
			name:           "global installed hides local not installed",
			currentScope:   globalDir,
			wantInstalled:  "global",
			wantNotContain: "local",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setup := testAgentSetupCmd()
			setup.providers = map[string]agentsetup.Provider{}
			setup.callingAgent = func() string { return "" }
			setup.skillsLocalDir = func() (string, error) { return localDir, nil }
			setup.skillsGlobalDir = func() (string, error) { return globalDir, nil }
			setup.skillsCheck = func(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
				if destDir == tc.currentScope {
					return mockSkillsCheckCurrent(context.Background(), destDir)
				}
				return mockSkillsCheckNotInstalled(context.Background(), destDir)
			}
			setup.cmd.SetContext(context.Background())

			output, err := executeCommand(setup.cmd, "--status")

			require.NoError(t, err)
			require.Contains(t, output, "Stripe skills:")
			require.Contains(t, output, tc.wantInstalled)
			require.Contains(t, output, "installed")
			require.NotContains(t, output, "not installed")
			require.NotContains(t, output, tc.wantNotContain)
			require.NotContains(t, output, "install your Stripe skills")
		})
	}
}

func TestAgentSetupJSONOmitsUninstalledScopeWhenOtherInstalled(t *testing.T) {
	localDir := filepath.Join(t.TempDir(), ".agents", "skills")
	globalDir := filepath.Join(t.TempDir(), ".agents", "skills")

	tests := []struct {
		name         string
		currentScope string
	}{
		{name: "local installed omits global", currentScope: localDir},
		{name: "global installed omits local", currentScope: globalDir},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setup := testAgentSetupCmd()
			setup.providers = map[string]agentsetup.Provider{}
			setup.callingAgent = func() string { return "" }
			setup.skillsLocalDir = func() (string, error) { return localDir, nil }
			setup.skillsGlobalDir = func() (string, error) { return globalDir, nil }
			setup.skillsCheck = func(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
				if destDir == tc.currentScope {
					return mockSkillsCheckCurrent(context.Background(), destDir)
				}
				return mockSkillsCheckNotInstalled(context.Background(), destDir)
			}
			setup.cmd.SetContext(context.Background())

			output, err := executeCommand(setup.cmd, "--json")

			require.NoError(t, err)

			var result agentSetupJSON
			require.NoError(t, json.Unmarshal([]byte(output), &result))
			require.NotNil(t, result.Skills)
			if tc.currentScope == localDir {
				require.NotNil(t, result.Skills.Local)
				require.Equal(t, agentskills.StatusCurrent, result.Skills.Local.Status)
				require.Nil(t, result.Skills.Global)
			} else {
				require.NotNil(t, result.Skills.Global)
				require.Equal(t, agentskills.StatusCurrent, result.Skills.Global.Status)
				require.Nil(t, result.Skills.Local)
			}
			for _, action := range result.Actions {
				require.NotEqual(t, "install_skills", action.Action)
			}
		})
	}
}

func TestAgentSetupStatusShowsCTAWhenOutOfDate(t *testing.T) {
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{}
	setup.callingAgent = func() string { return "" }
	setup.skillsCheck = mockSkillsCheckOutOfDate
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "outdated")
	require.Contains(t, output, "Run stripe agent setup to update your Stripe skills.")
}

func TestAgentSetupSkillsSkipWhenCurrent(t *testing.T) {
	var installCalled bool
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{}
	setup.callingAgent = func() string { return "gemini_cli" }
	setup.skillsCheck = mockSkillsCheckCurrent
	setup.skillsInstall = func(context.Context, string) ([]string, error) {
		installCalled = true
		return nil, nil
	}
	setup.skillsLocalDir = func() (string, error) { return filepath.Join(t.TempDir(), ".agents", "skills"), nil }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.False(t, installCalled)
	require.Contains(t, output, "already up to date")
	require.Contains(t, output, "0 installed, 0 updated, 0 skipped, 0 errors")
}

func TestAgentSetupSkillsUpdateWhenOutOfDate(t *testing.T) {
	var installCalled bool
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{}
	setup.callingAgent = func() string { return "gemini_cli" }
	setup.skillsCheck = mockSkillsCheckOutOfDate
	setup.skillsInstall = func(_ context.Context, _ string) ([]string, error) {
		installCalled = true
		return []string{"stripe-best-practices"}, nil
	}
	setup.skillsLocalDir = func() (string, error) { return filepath.Join(t.TempDir(), ".agents", "skills"), nil }
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd)

	require.NoError(t, err)
	require.True(t, installCalled)
	require.Contains(t, output, "updated 1 skill(s)")
	require.Contains(t, output, "0 installed, 1 updated, 0 skipped, 0 errors")
}

func newTestAgentSetupCmd(t *testing.T, scanner agentsetup.Scanner, runInstall agentsetup.RunCommandFunc) *agentSetupCmd {
	t.Helper()
	setup := testAgentSetupCmd()
	claude := agentsetup.NewClaudeProvider(scanner, claudeTestRunCommand(runInstall, claudeListEmpty)).(agentsetup.ClaudeProvider)
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude}
	setup.callingAgent = func() string { return "" }
	setup.skillsCheck = mockSkillsCheckNotInstalled
	setup.cmd.SetContext(context.Background())
	return setup
}

func newTestAgentSetupCmdInstalled(t *testing.T, runInstall agentsetup.RunCommandFunc) *agentSetupCmd {
	t.Helper()
	setup := testAgentSetupCmd()
	claude := agentsetup.NewClaudeProvider(agentsetup.Scanner{
		LookPath: func(string) (string, error) { return "/usr/local/bin/claude", nil },
	}, claudeTestRunCommand(runInstall, claudeListInstalled)).(agentsetup.ClaudeProvider)
	setup.providers = map[string]agentsetup.Provider{claude.ID(): claude}
	setup.callingAgent = func() string { return "" }
	setup.skillsCheck = mockSkillsCheckNotInstalled
	setup.cmd.SetContext(context.Background())
	return setup
}

func mockSkillsCheckNotInstalled(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
	return &agentskills.DirStatus{Dir: destDir, Status: agentskills.StatusNotInstalled}, nil
}

func mockSkillsCheckCurrent(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
	return &agentskills.DirStatus{
		Dir:            destDir,
		Status:         agentskills.StatusCurrent,
		InstalledCount: 4,
		Skills:         []agentskills.SkillCheck{{Name: "stripe-best-practices", Status: agentskills.StatusCurrent}},
	}, nil
}

func mockSkillsCheckOutOfDate(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
	return &agentskills.DirStatus{
		Dir:            destDir,
		Status:         agentskills.StatusOutOfDate,
		InstalledCount: 1,
		OutOfDateCount: 1,
		Skills:         []agentskills.SkillCheck{{Name: "stripe-best-practices", Status: agentskills.StatusOutOfDate, ChangedFiles: []string{"SKILL.md"}}},
	}, nil
}

func mockSkillsCheckError(_ context.Context, destDir string) (*agentskills.DirStatus, error) {
	err := fmt.Errorf("fetching skills index: request failed")
	return &agentskills.DirStatus{
		Dir:    destDir,
		Status: agentskills.StatusError,
		Error:  err.Error(),
	}, err
}

func TestAgentSetupStatusWithSkillsCheckError(t *testing.T) {
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{}
	setup.callingAgent = func() string { return "" }
	setup.skillsCheck = mockSkillsCheckError
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--status")

	require.NoError(t, err)
	require.Contains(t, output, "Stripe skills:")
	require.Contains(t, output, "error: fetching skills index: request failed")
}

func TestAgentSetupJSONWithSkillsCheckError(t *testing.T) {
	setup := testAgentSetupCmd()
	setup.providers = map[string]agentsetup.Provider{}
	setup.callingAgent = func() string { return "" }
	setup.skillsCheck = mockSkillsCheckError
	setup.cmd.SetContext(context.Background())

	output, err := executeCommand(setup.cmd, "--json")

	require.NoError(t, err)

	var result agentSetupJSON
	require.NoError(t, json.Unmarshal([]byte(output), &result))
	require.NotNil(t, result.Skills)
	require.Equal(t, agentskills.StatusError, result.Skills.Local.Status)
	require.Equal(t, agentskills.StatusError, result.Skills.Global.Status)
	require.Contains(t, result.Skills.Local.Error, "fetching skills index")
	require.Empty(t, result.Errors)
}

func testAgentSetupCmd() *agentSetupCmd {
	setup := newAgentSetupCmd()
	setup.skillsCheck = mockSkillsCheckNotInstalled
	setup.skillsLocalDir = func() (string, error) { return "/tmp/project/.agents/skills", nil }
	setup.skillsGlobalDir = func() (string, error) { return "/tmp/home/.agents/skills", nil }
	return setup
}

func testSkillsDirs(t *testing.T) (localDir, globalDir string) {
	t.Helper()
	localRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(localRoot, ".agents", "skills", "stripe-best-practices"), 0755))
	return filepath.Join(localRoot, ".agents", "skills"), filepath.Join(t.TempDir(), ".agents", "skills")
}

func claudeMissingPluginScanner(t *testing.T) agentsetup.Scanner {
	t.Helper()
	return agentsetup.Scanner{
		LookPath: func(string) (string, error) { return "/usr/local/bin/claude", nil },
	}
}

func claudeTestRunCommand(install, list agentsetup.RunCommandFunc) agentsetup.RunCommandFunc {
	if install == nil {
		install = agentsetup.RunCommand
	}
	if list == nil {
		list = claudeListEmpty
	}
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[1] == "list" {
			return list(ctx, name, args...)
		}
		return install(ctx, name, args...)
	}
}

func claudeListEmpty(_ context.Context, _ string, _ ...string) ([]byte, error) {
	return []byte(`[]`), nil
}

func claudeListInstalled(_ context.Context, _ string, _ ...string) ([]byte, error) {
	return []byte(`[{"id":"stripe@anthropic-plugin-directory","version":"2.4.1","scope":"user","enabled":true}]`), nil
}
