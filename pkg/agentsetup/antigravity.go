package agentsetup

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
)

const (
	ClientAntigravity       = "antigravity"
	AntigravityBinaryName   = "agy"
	AntigravityPluginName   = "stripe"
	AntigravityMarketplace  = "antigravity-plugins-partners"
	TargetAntigravityPlugin = AntigravityPluginName + "@" + AntigravityMarketplace
	AntigravityDisplayName  = "Antigravity"

	antigravityListTimeout = 5 * time.Second
)

// AntigravityProvider detects and installs the Stripe plugin for Google Antigravity.
type AntigravityProvider struct {
	ProviderConfig
}

// NewAntigravityProvider returns an Antigravity setup provider.
func NewAntigravityProvider(scanner Scanner, runCommand RunCommandFunc) Provider {
	if runCommand == nil {
		runCommand = RunCommand
	}
	return AntigravityProvider{
		ProviderConfig: ProviderConfig{
			Scanner:     scanner,
			Client:      ClientAntigravity,
			BinaryName:  AntigravityBinaryName,
			DisplayName: AntigravityDisplayName,
			RunCommand:  runCommand,
		},
	}
}

func (p AntigravityProvider) ID() string { return p.Client }

func (p AntigravityProvider) Detect() Status {
	status := detectAgentExecutable(
		p.ProviderConfig,
		StatusMissing,
	)
	if !status.Detected {
		return status
	}

	ctx, cancel := context.WithTimeout(context.Background(), antigravityListTimeout)
	defer cancel()

	plugin, ok, supportsPlugins := p.stripePluginStatus(ctx, status.ExecutablePath)
	if !supportsPlugins {
		status.Error = "upgrade Antigravity CLI to enable plugin support"
		return status
	}
	if ok {
		status.Plugin = PluginStatus{
			Installed: true,
			ID:        plugin.Name + "@" + plugin.Source,
			Version:   plugin.Version,
			Scope:     "user",
			StatePath: plugin.Path,
		}
		status.Status = StatusInstalled
	}

	return status
}

func (p AntigravityProvider) Plan(status Status, force bool) Plan {
	// `agy plugin install` atomically replaces an existing installation, so
	// both fresh installs and `--force` updates use the same command.
	installOrReinstallCommand := [][]string{{status.ExecutablePath, "plugin", "install", TargetAntigravityPlugin}}
	return getPlanByStatus(status, force, installOrReinstallCommand, installOrReinstallCommand)
}

// Apply installs (or reinstalls) the Stripe Antigravity plugin. Like Grok's
// `plugin install`, `agy plugin install` exits non-zero on failure and 0 on
// success, so the exit code can be trusted without a post-install re-check.
func (p AntigravityProvider) Apply(ctx context.Context, _ io.Writer, plan Plan) error {
	if plan.Action == ActionNone {
		return nil
	}
	if len(plan.Commands) == 0 {
		return errorcategory.Errorf(errorcategory.Internal, "missing command for %s action", plan.Action)
	}
	command := plan.Commands[0]
	_, err := p.RunCommand(ctx, command[0], command[1:]...)
	return err
}

// stripePluginStatus runs `agy plugin list --json` and reports whether the
// Stripe plugin is installed. When the command fails (e.g. an old Antigravity
// CLI version without plugin support), supportsPlugins is false.
func (p AntigravityProvider) stripePluginStatus(ctx context.Context, executablePath string) (plugin antigravityInstalledPlugin, installed bool, supportsPlugins bool) {
	runCommand := p.RunCommand
	if runCommand == nil {
		runCommand = RunCommand
	}
	out, err := runCommand(ctx, executablePath, "plugin", "list", "--json")
	if err != nil {
		return antigravityInstalledPlugin{}, false, false
	}
	plugin, ok := findAntigravityStripePlugin(out)
	return plugin, ok, true
}

// antigravityInstalledPlugin is an entry in `agy plugin list --json` output.
type antigravityInstalledPlugin struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Version string `json:"version"`
	Source  string `json:"source"`
	Path    string `json:"path"`
}

// findAntigravityStripePlugin reports whether the official Stripe partner
// plugin appears in the output of `agy plugin list --json`. A disabled plugin
// still counts as installed so setup preserves the user's choice.
func findAntigravityStripePlugin(listJSON []byte) (antigravityInstalledPlugin, bool) {
	var plugins []antigravityInstalledPlugin
	if err := json.Unmarshal(listJSON, &plugins); err != nil {
		return antigravityInstalledPlugin{}, false
	}

	for _, plugin := range plugins {
		if antigravityPluginIsStripe(plugin) {
			return plugin, true
		}
	}
	return antigravityInstalledPlugin{}, false
}

func antigravityPluginIsStripe(plugin antigravityInstalledPlugin) bool {
	return strings.EqualFold(plugin.Name, AntigravityPluginName) &&
		strings.EqualFold(plugin.Source, AntigravityMarketplace)
}
