//go:generate go run ../gen/gen_resources_cmds.go
//go:generate go run ../gen/gen_events_list.go

// Package cmd implements all Stripe CLI commands.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"unicode"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/afero"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"golang.org/x/term"

	"github.com/stripe/stripe-cli/pkg/reporting"

	cmddocs "github.com/stripe/stripe-cli/pkg/cmd/docs"
	"github.com/stripe/stripe-cli/pkg/cmd/pluginhints"
	"github.com/stripe/stripe-cli/pkg/cmd/resource"
	"github.com/stripe/stripe-cli/pkg/cmd/resources"
	"github.com/stripe/stripe-cli/pkg/cmdutil"
	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/login"
	"github.com/stripe/stripe-cli/pkg/plugins"
	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
	"github.com/stripe/stripe-cli/pkg/stripeauth"
	"github.com/stripe/stripe-cli/pkg/useragent"
	"github.com/stripe/stripe-cli/pkg/validators"
	"github.com/stripe/stripe-cli/pkg/version"
)

// Config is the cli configuration for the user
var Config config.Config

var (
	rootAccessBaseURL    string
	rootAPIBaseURL       string
	rootDashboardBaseURL string
)

var fs = afero.NewOsFs()

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:           "stripe",
	SilenceUsage:  true,
	SilenceErrors: true,
	Annotations: map[string]string{
		"get":       "http",
		"post":      "http",
		"delete":    "http",
		"trigger":   "webhooks",
		"listen":    "webhooks",
		"logs":      "stripe",
		"resources": "resources",
		AIAgentHelpAnnotationKey: "  If you do not have an account, run `stripe sandboxes create` (provisions a claimable sandbox without a browser).\n" +
			"  Run `stripe agent setup` to install or update the Stripe plugin.\n" +
			"  Additional commands (apps, directory, generate, projects) are available as installable plugins — run the command directly to install, or use `stripe plugin install <name>`.",
	},
	Version: version.Version,
	Short:   "A CLI to help you integrate Stripe with your application",
	Long: fmt.Sprintf(`The official command-line tool to interact with Stripe.
%s`,
		getLogin(&fs, &Config),
	),
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if cmd.Name() == "help" {
			fullHelpMode = true
		}

		// Move the config file to the v2 layout before the command reads anything
		// out of it. This lives here rather than in InitConfig because Go plugins
		// call InitConfig directly, and would otherwise rewrite the user's config
		// file themselves at arbitrary times.
		migrateConfigIfNeeded(cmd)

		// --access-base is a hidden persistent flag accepted by every command, and
		// feeds the OAuth token refresher below, which runs silently on any command
		// using a stored OAuth session. Reject anything other than the real
		// access-srv origins before it's used for that (or any other) purpose, so
		// it can't be used to exfiltrate the UAT or refresh token.
		if err := login.ValidateAccessBaseURL(rootAccessBaseURL); err != nil {
			return err
		}

		// Make the --access-base value available to the OAuth token refresher,
		// which runs inside ResolveCredentials without access to cobra flags.
		Config.Profile.OAuthAccessBaseURL = rootAccessBaseURL

		reporting.SetCommandPath(cmd.CommandPath())

		// Warn here rather than in InitConfig: the profile name can come from the
		// persisted project-name key or STRIPE_PROJECT_NAME, and ReBindKeys applies
		// both of those after InitConfig has already run.
		Config.Profile.WarnIfLegacyProfileName()

		// if getting the config errors, don't fail running the command
		merchant, _ := Config.Profile.GetAccountID()
		telemetryMetadata := stripe.GetEventMetadata(cmd.Context())
		if telemetryMetadata != nil {
			telemetryMetadata.SetCobraCommandContext(cmd)
			if plugins.IsPluginCommand(cmd) {
				telemetryMetadata.SetCommandPath(resolvePluginTelemetryCommandPath(cmd, os.Args))
			}
			telemetryMetadata.SetMerchant(merchant)
			telemetryMetadata.SetMachineUUID(Config.GetMachineUUID())
			telemetryMetadata.SetUserAgent(useragent.GetEncodedUserAgent())

			flags := []string{}
			cmd.Flags().Visit(func(flag *pflag.Flag) {
				flags = append(flags, flag.Name)
			})
			flagsStr := strings.Join(flags, ",")
			telemetryMetadata.SetCommandFlags(flagsStr)
			setPluginCommandTelemetryMetadata(cmd, args)
		}

		// plugins send their own telemetry due to having richer context than the CLI does
		if !plugins.IsPluginCommand(cmd) {
			// record command invocation
			sendCommandInvocationEvent(cmd.Context())
		}
		return nil
	},
}

func sendCommandInvocationEvent(ctx context.Context) {
	telemetryClient := stripe.GetTelemetryClient(ctx)
	if telemetryClient != nil {
		// RunE may enrich the command's metadata while this request is pending.
		// Keep the invocation's target fixed before starting the sender.
		if metadata := stripe.GetEventMetadata(ctx); metadata != nil {
			invocationMetadata := *metadata
			ctx = stripe.WithEventMetadata(ctx, &invocationMetadata)
		}
		go telemetryClient.SendEvent(ctx, "Command Invoked", "Cobra")
	}
}

func showSuggestion() {
	suggStr := "\nS"

	suggestions := rootCmd.SuggestionsFor(os.Args[1])
	if len(suggestions) > 0 {
		suggStr = fmt.Sprintf(" Did you mean \"%s\"?\nIf not, s", suggestions[0])
	}

	fmt.Println(fmt.Sprintf("Unknown command \"%s\" for \"%s\".%s"+
		"ee \"stripe --help\" for a list of available commands.",
		os.Args[1], rootCmd.CommandPath(), suggStr))
}

// installPluginReaper guarantees every plugin subprocess this CLI launched -- including
// peer plugins started on another plugin's behalf via CoreCLIHelper.RunPeerPlugin -- gets
// killed if this process is interrupted or terminated, not just when a plugin's blocking
// RunCommand call returns normally. Without this, a peer plugin can be left running
// indefinitely past the end of the command that started it: the OS doesn't reliably deliver
// the parent's signal to it, and the host's RPC call to its own direct child plugin isn't
// wired to any cancellable context, so nothing here today reaps it on its own.
//
// plugins.CleanupAllClients kills every client go-plugin is tracking for this process, so one
// handler covers both the plain "launch one plugin" case and the nested peer-plugin case.
func installPluginReaper() {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		plugins.CleanupAllClients()
		os.Exit(1)
	}()
}

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute(ctx context.Context) {
	installPluginReaper()

	emitClaudeCodePluginHint()

	reporting.SetAccountIDProvider(Config.Profile.GetAccountID)

	// Reuse metadata the caller already attached to ctx (main.go does this so
	// a panic recovered outside Execute still shares the same populated
	// metadata pointer) rather than always creating a fresh one.
	telemetryMetadata := stripe.GetEventMetadata(ctx)
	if telemetryMetadata == nil {
		telemetryMetadata = stripe.NewEventMetadata()
	}
	updatedCtx := stripe.WithEventMetadata(ctx, telemetryMetadata)

	rootCmd.SetUsageTemplate(getUsageTemplate())
	rootCmd.SetVersionTemplate(version.Template)

	// Handle --map before ExecuteContext so it works for non-runnable
	// commands (namespaces, root) where PersistentPreRun never fires.
	if mode := getMapMode(os.Args[1:]); mode != mapModeDefault {
		remaining := stripMapFlag(os.Args[1:])
		targetCmd, _, _ := rootCmd.Find(remaining)
		if targetCmd == nil || (targetCmd == rootCmd && len(remaining) > 0) {
			fmt.Fprintf(os.Stderr, "Unknown command %q — showing full command tree.\n\n", strings.Join(remaining, " "))
			targetCmd = rootCmd
		}
		printCommandMap(os.Stdout, targetCmd, mode)
		return
	}

	args := os.Args[1:]
	resource.RegisterIndexedRequestFlags(rootCmd, args)
	if normalized := resource.NormalizeBooleanRequestArgs(rootCmd, args); !slices.Equal(args, normalized) {
		rootCmd.SetArgs(normalized)
	}

	if err := rootCmd.ExecuteContext(updatedCtx); err != nil {
		errString := err.Error()

		isLoginRequiredError := errString == validators.ErrAPIKeyNotConfigured.Error() || errString == validators.ErrDeviceNameNotConfigured.Error()
		projectNameFlag := rootCmd.Flag("project-name").Value.String()

		switch {
		case errors.Is(err, errNotAuthenticated):
			// whoami already printed output; just exit non-zero
		case errors.Is(err, errCommandRemoved):
			// the shim already printed the removal guidance; just exit non-zero
		case errors.Is(err, errFeedbackConfig):
			// the JSON error body was already printed to stdout; just exit non-zero
		case requests.IsAPIKeyExpiredError(err):
			fmt.Fprintln(os.Stderr, apiKeyExpiredMessage(projectNameFlag))
		case isMorePermissionsRequiredError(err):
			fmt.Fprintln(os.Stderr, morePermissionsRequiredMessage(err))
		case isLoginRequiredError && projectNameFlag != "default":
			fmt.Fprintf(os.Stderr, "You provided the project name \"%[1]s\" (either via the \"--project-name\" flag or the \"STRIPE_PROJECT_NAME\" environment variable), but no config for that project was found.\nPlease run `stripe login --project-name=%[1]s` to enable commands for this project.\n", projectNameFlag)
		case isLoginRequiredError:
			// capitalize first letter of error because linter
			errRunes := []rune(errString)
			errRunes[0] = unicode.ToUpper(errRunes[0])

			if !shouldAutoLogin(os.Getenv, term.IsTerminal(int(os.Stdin.Fd()))) {
				fmt.Fprintln(os.Stderr, string(errRunes))
				fmt.Fprintln(os.Stderr, "  If you already have a key: set STRIPE_API_KEY or pass --api-key <key>.")
				fmt.Fprintln(os.Stderr, "  To authenticate to an existing account: run `stripe login` (outputs a browser URL for the user).")
				if useragent.DetectAIAgent(os.Getenv) != "" {
					fmt.Fprintln(os.Stderr, "  If you do not have an account, run `stripe sandboxes create` (provisions a claimable sandbox).")
				}
			} else {
				fmt.Fprintf(os.Stderr, "%s. Running `stripe login`...\n", string(errRunes))

				err = login.Login(updatedCtx, stripe.DefaultDashboardBaseURL, rootAccessBaseURL, rootAPIBaseURL, &Config)

				if err != nil {
					fmt.Fprintln(os.Stderr, err)
				}
			}

		case strings.Contains(errString, "unknown command"):
			var subcommandErr *unknownSubcommandError
			if errors.As(err, &subcommandErr) {
				fmt.Fprintln(os.Stderr, err)
			} else {
				showSuggestion()
			}
			recordUnknownCommand(updatedCtx, sanitizeUnknownCommand(os.Args[1:]))

		default:
			reporting.CaptureException(updatedCtx, err)
			fmt.Fprintln(os.Stderr, err)
		}

		reporting.Flush()
		os.Exit(1)
	} else {
		userInput := os.Args[1:]
		// --color on/off/auto
		if len(userInput) == 2 && userInput[0] == "--color" {
			fmt.Println("You provided the \"--color\" flag but did not specify any command. The \"--color\" flag configures the color output of a specified command.")
		}
	}
}

func apiKeyExpiredMessage(profileName string) string {
	if profileName == "default" {
		return "The API key for the default profile has expired. Run `stripe login` to re-authenticate.\n" +
			"If you recently ran `stripe login` and still see this error, it may have authenticated a different profile — run `stripe whoami` to confirm."
	}
	return fmt.Sprintf("The API key for profile %q has expired. Run `stripe login --project-name=%s` to re-authenticate.", profileName, profileName)
}

// isMorePermissionsRequiredError reports whether err was caused by a Stripe
// API request failing because the API key's role lacks the permissions
// required for that request. Requests made through pkg/requests surface this
// as a requests.RequestError; the websocket session-auth flows used by
// `stripe listen` and `stripe logs tail` surface it as a
// stripeauth.AuthorizeHTTPError instead.
func isMorePermissionsRequiredError(err error) bool {
	return requests.IsMorePermissionsRequiredError(err) || stripeauth.IsMorePermissionsRequiredError(err)
}

// morePermissionsRequiredMessage returns the message to show the user for a
// more_permissions_required error. Requests authenticated with a plain API
// key have no notion of "role", so the raw message from the Stripe API is
// shown instead of the role-reassignment message.
func morePermissionsRequiredMessage(err error) string {
	var reqErr requests.RequestError
	if errors.As(err, &reqErr) && !reqErr.HasOAKContext {
		return reqErr.Message
	}

	var authErr *stripeauth.AuthorizeHTTPError
	if errors.As(err, &authErr) && !authErr.HasOAKContext {
		return authErr.Message
	}

	return morePermissionsRequiredRoleMessage
}

const morePermissionsRequiredRoleMessage = "You don't have permission to do this with your current role. Ask an account administrator to assign you a different role with more permissions."

var keysToReBind []string

// ReBindKeys applies the value found in viper config to the cobra flag when viper has a value (possibly from env)
func ReBindKeys() {
	for _, k := range keysToReBind {
		// If the flag was explicitly set on the command line, don't override it.
		// viper.Reset() (called when writing config) clears the pflag binding, which
		// would otherwise prevent viper from respecting flag > env precedence.
		if f := rootCmd.PersistentFlags().Lookup(k); f != nil && f.Changed {
			continue
		}
		if viper.IsSet(k) {
			rootCmd.Flags().Set(k, viper.GetString(k))
		}
	}
}

// wraps viper's bindEnv and ensures we write values back to the Config
// value precedence is:
// 1. flag
// 2. env
// 3. default
func bindEnv(key, envKey string) {
	viper.BindPFlag(key, rootCmd.PersistentFlags().Lookup(key))
	viper.BindEnv(key, envKey)
	keysToReBind = append(keysToReBind, key)
}

func init() {
	cobra.OnInitialize(Config.InitConfig, ReBindKeys)

	rootCmd.PersistentFlags().StringVar(&Config.Profile.APIKey, "api-key", "", "Your API key to use for the command, instead of your logged in session. Overridden by the STRIPE_API_KEY environment variable, if set")
	rootCmd.PersistentFlags().StringVar(&Config.Color, "color", "", "turn on/off color output (on, off, auto)")
	rootCmd.PersistentFlags().StringVar(&Config.ProfilesFile, "config", "", "config file (default is $HOME/.config/stripe/config.toml)")
	rootCmd.PersistentFlags().StringVar(&Config.Profile.DeviceName, "device-name", "", "device name")
	rootCmd.PersistentFlags().StringVar(&Config.LogLevel, "log-level", "info", "log level (debug, info, trace, warn, error)")
	rootCmd.PersistentFlags().StringVarP(&Config.Profile.ProfileName, "project-name", "p", "default", "the project name to read from for config")
	rootCmd.PersistentFlags().String("map", "", "Print a command tree [tree|compact|paths|json|json-manual]")
	rootCmd.PersistentFlags().Lookup("map").NoOptDefVal = "tree"
	rootCmd.Flags().BoolP("version", "v", false, "Get the version of the Stripe CLI")
	rootCmd.PersistentFlags().StringVar(&rootAccessBaseURL, "access-base", login.DefaultAccessBaseURL, "Sets the access base URL")
	rootCmd.PersistentFlags().MarkHidden("access-base") //nolint:errcheck
	// --api-base and --dashboard-base are hidden persistent flags used by the plugin
	// subsystem (install/upgrade/uninstall/provision/etc.) to target a non-default
	// environment (e.g. QA/dev). They're only forwarded to plugins when the user
	// explicitly sets them (see the explicitFlagValue helpers alongside their callers).
	rootCmd.PersistentFlags().StringVar(&rootAPIBaseURL, "api-base", stripe.DefaultAPIBaseURL, "Sets the API base URL")
	rootCmd.PersistentFlags().MarkHidden("api-base") //nolint:errcheck
	rootCmd.PersistentFlags().StringVar(&rootDashboardBaseURL, "dashboard-base", "", "Sets the Dashboard base URL")
	rootCmd.PersistentFlags().MarkHidden("dashboard-base") //nolint:errcheck
	rootCmd.SetFlagErrorFunc(flagErrorWithNestedAPIHint)

	// tell viper to monitor the following flags:
	// they will be available via viper.get(KEY), but not mapped back to the Config (by default; see below)
	viper.BindPFlag("color", rootCmd.PersistentFlags().Lookup("color"))

	// also, bind flags to the environment variables
	bindEnv("project-name", "STRIPE_PROJECT_NAME")

	rootCmd.AddCommand(newReportingCmd().cmd)
	rootCmd.AddCommand(newAgentCmd().cmd)
	rootCmd.AddCommand(newDataCmd().cmd)
	rootCmd.AddCommand(cmddocs.New().WithOptions(cmddocs.WithConfig(&Config)).Root())
	rootCmd.AddCommand(newCompletionCmd().cmd)
	rootCmd.AddCommand(newConfigCmd().cmd)
	rootCmd.AddCommand(newDaemonCmd(&Config).cmd)
	rootCmd.AddCommand(newFeedbackCmd().cmd)
	rootCmd.AddCommand(newFixturesCmd(&Config).Cmd)
	rootCmd.AddCommand(newListenCmd().cmd)
	rootCmd.AddCommand(newLoginCmd().cmd)
	rootCmd.AddCommand(newLogoutCmd().cmd)
	rootCmd.AddCommand(newLogsCmd(&Config).Cmd)
	rootCmd.AddCommand(newOpenCmd().cmd)
	rootCmd.AddCommand(newOverviewCmd().cmd)
	rootCmd.AddCommand(newReauthCmd().cmd)
	rootCmd.AddCommand(newResourcesCmd().cmd)
	rootCmd.AddCommand(newSamplesCmd())
	rootCmd.AddCommand(newServeCmd())
	rootCmd.AddCommand(newStatusCmd())
	rootCmd.AddCommand(newSwitchCmd().cmd)
	rootCmd.AddCommand(newTriggerCmd().cmd)
	rootCmd.AddCommand(newVersionCmd().cmd)
	rootCmd.AddCommand(newWhoamiCmd().cmd)
	rootCmd.AddCommand(newPostinstallCmd(&Config).cmd)
	rootCmd.AddCommand(newProvisionCmd().cmd)
	rootCmd.AddCommand(newCommunityCmd().cmd)
	rootCmd.AddCommand(newSandboxCmd().cmd)
	rootCmd.AddCommand(newPluginCmd().cmd)
	rootCmd.AddCommand(newUpgradeCmd())
	resources.AddAllResourcesCmds(rootCmd, &Config)
	if terminalCmd, ok := cmdutil.FindSubCmd(rootCmd, "terminal"); ok {
		terminalCmd.AddCommand(newTerminalQuickstartCmd())
	}
	registerHTTPCmds(rootCmd)
	addV2BillingStubs(rootCmd)

	err := resource.PostProcessResourceCommands(rootCmd, &Config)
	if err != nil {
		log.Fatal(err)
	}

	// config is not initialized by cobra at this point, so we need to temporarily initialize it
	Config.InitConfig()

	installedPluginSet := registerInstalledPlugins(rootCmd, &Config, afero.NewOsFs())

	// For known plugins not yet installed, add a hint command so users get
	// a helpful message instead of "unknown command". Plugins that auto-install
	// use runPluginByName to run the user's command once the install finishes.
	pluginhints.AddHintCommands(rootCmd, &Config, installedPluginSet, runPluginByName)
}

func registerInstalledPlugins(root *cobra.Command, cfg *config.Config, fs afero.Fs) map[string]bool {
	dashboardBaseURL := stripe.DashboardBaseURLForAPIBaseURL(stripe.DefaultAPIBaseURL)
	if err := plugins.BackfillMissingInstalledPluginMetadata(context.Background(), cfg, fs, stripe.DefaultAPIBaseURL, dashboardBaseURL); err != nil {
		log.WithFields(log.Fields{
			"prefix": "cmd.registerInstalledPlugins",
		}).Debugf("could not backfill installed plugin metadata: %s", err)
	}

	pluginNames, err := plugins.GetInstalledPluginNames(cfg, fs)
	if err != nil {
		log.WithFields(log.Fields{
			"prefix": "cmd.registerInstalledPlugins",
		}).Debugf("could not list installed plugins: %s", err)
		pluginNames = cfg.GetInstalledPlugins()
	}

	installedPluginSet := make(map[string]bool)
	for _, pluginName := range pluginNames {
		plugin, err := plugins.LookUpPlugin(context.Background(), cfg, fs, pluginName)
		if err != nil {
			if plugins.IsUnsafePluginStorage(err) && plugins.ValidatePluginShortname(pluginName) == nil && strings.IndexFunc(pluginName, unicode.IsSpace) < 0 {
				// Keep built-ins available, but do not route a known installed
				// plugin through first-use installation after a trust failure.
				if _, exists := cmdutil.FindSubCmd(root, pluginName); !exists {
					storageErr := err
					root.AddCommand(&cobra.Command{
						Use: pluginName, DisableFlagParsing: true,
						RunE: func(cmd *cobra.Command, args []string) error { return storageErr },
					})
				}
				installedPluginSet[pluginName] = true
			}
			continue
		}
		installedPluginSet[pluginName] = true
		root.AddCommand(newPluginTemplateCmd(cfg, &plugin).cmd)
		root.Annotations[pluginName] = "installed_plugin"
	}

	return installedPluginSet
}

func addV2BillingStubs(rootCmd *cobra.Command) {
	if billingCmd, ok := cmdutil.FindSubCmd(rootCmd, "v2", "billing"); ok {
		rBillingMeterEventStreamCmd := resource.NewResourceCmd(billingCmd, "meter_event_stream")
		resource.NewUnsupportedV2BillingOperationCmd(rBillingMeterEventStreamCmd.Cmd, "create", "/v2/billing/meter_event_stream")
	}
}
