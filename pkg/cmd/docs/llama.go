package docs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/stripe/stripe-cli/pkg/docs/llama"
	"github.com/stripe/stripe-cli/pkg/docs/tui"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

func (r *RootCommand) newLlamaCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "llama",
		Short:  "Visit your llama",
		Long:   "Visit your llama. Feed it food found while reading and scrolling the docs, and give it a pet.",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE:   r.withSetup(r.runLlama),
	}
}

func (r *RootCommand) runLlama(cmd *cobra.Command, _ []string) error {
	if !r.useTUI(cmd) {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), llama.Art())
		return err
	}
	return r.show(cmd, nil, tui.WithLlamaOpen())
}

// llamaGame loads the llama saved in the CLI config folder, reporting
// gameplay to CLI telemetry. Without a config the llama lives in memory only.
func (r *RootCommand) llamaGame(ctx context.Context) *llama.Game {
	opts := []llama.GameOption{llama.WithReporter(telemetryReporter(ctx))}
	if r.cfg != nil {
		dir := r.cfg.GetConfigFolder(os.Getenv("XDG_CONFIG_HOME"))
		opts = append(opts, llama.WithStore(llama.NewFileStore(filepath.Join(dir, "docs", "llama.json"))))
	}
	return llama.NewGame(opts...)
}

// telemetryReporter sends llama events through the CLI telemetry client in
// ctx. Events carry the command's telemetry metadata, including the account
// ID. There is no client when the user has opted out of telemetry, so nothing
// is sent.
func telemetryReporter(ctx context.Context) llama.Reporter {
	return func(event, value string) {
		if ctx == nil {
			return
		}
		if client := stripe.GetTelemetryClient(ctx); client != nil {
			go client.SendEvent(ctx, event, value)
		}
	}
}
