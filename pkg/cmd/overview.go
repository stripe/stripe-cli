package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	genqlient "github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/stripe/stripe-cli/pkg/ansi"
	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/graphql"
	"github.com/stripe/stripe-cli/pkg/login"
	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
	"github.com/stripe/stripe-cli/pkg/validators"
)

var (
	newOverviewGraphQLClient       = graphql.NewClient
	resolveOverviewCredentials     = activeOverviewCredentials
	listOverviewAuthorizedAccounts = login.ListAuthorizedAccounts
)

// Error messages `stripe overview` shows.
const (
	overviewUnsupportedFormatMessage        = "unsupported --format %q (supported: json)"
	overviewRequiresLoginMessage            = "`stripe overview` requires `stripe login`. Run `stripe login`, then try again."
	overviewLiveAccountNotAuthorizedMessage = "To view recommendations for live mode, run `stripe login` to grant access."
	overviewLiveAccountLookupFailedMessage  = "We couldn't find the live account for your sandbox right now. Please try again later."
	overviewCredentialsRejectedMessage      = "Your credentials were rejected. Run `stripe login` to log in again."
	overviewUnavailableMessage              = "We're having trouble loading recommendations for your integration right now. Please try again later."
)

// overviewJSON is the --format json output. It carries what the text output
// shows, in a stable shape for scripts and agents.
type overviewJSON struct {
	Account            overviewJSONAccount  `json:"account"`
	DefaultAPIVersion  string               `json:"default_api_version,omitempty"`
	RecommendedActions []overviewJSONAction `json:"recommended_actions"`
	Notice             *overviewJSONNotice  `json:"notice,omitempty"`
}

type overviewJSONAccount struct {
	ID   string `json:"id,omitempty"`
	Mode string `json:"mode"`
}

type overviewJSONAction struct {
	Title string            `json:"title"`
	Guide overviewJSONGuide `json:"guide"`
}

type overviewJSONGuide struct {
	Command string `json:"command"`
}

type overviewJSONNotice struct {
	Message   string             `json:"message"`
	NextSteps []overviewJSONStep `json:"next_steps"`
}

type overviewJSONStep struct {
	Command string `json:"command"`
	Purpose string `json:"purpose"`
}

func newOverviewJSON(target overviewTarget, version string, alerts []integHlthAlert) overviewJSON {
	out := overviewJSON{
		Account:            overviewJSONAccount{ID: target.creds.OAKContext, Mode: overviewAccountMode(target.creds)},
		DefaultAPIVersion:  version,
		RecommendedActions: make([]overviewJSONAction, 0, len(alerts)),
		Notice:             sandboxNotice(target.footer),
	}
	for _, a := range alerts {
		out.RecommendedActions = append(out.RecommendedActions, overviewJSONAction{
			Title: integHlthAlertActionTitle(a),
			Guide: overviewJSONGuide{Command: integHlthAlertDocsCommand(a)},
		})
	}
	return out
}

func overviewAccountMode(creds stripe.Credentials) string {
	if creds.Livemode() {
		return "live"
	}
	return "sandbox"
}

type overviewCmd struct {
	cmd        *cobra.Command
	format     string
	forceLive  bool
	apiBaseURL string
}

func newOverviewCmd() *overviewCmd {
	oc := &overviewCmd{}

	oc.cmd = &cobra.Command{
		Use:    "overview",
		Args:   validators.NoArgs,
		Hidden: true,
		Short:  "Show recommendations for your integration",
		Long: `Show recommendations Stripe has for your integration, along with how to
make each change, and your account's default API version.

Uses the mode of your active account context. If you're in a sandbox, run
'stripe overview --force-live' to see recommendations for your live account.`,
		Example: `stripe overview
  stripe overview --force-live
  stripe overview --format json`,
		RunE: oc.runOverviewCmd,
	}

	oc.cmd.Flags().StringVar(&oc.format, "format", "", "Output format: 'json' for a stable JSON schema (suitable for scripts and agents)")
	oc.cmd.Flags().BoolVar(&oc.forceLive, "force-live", false, "In a sandbox, show recommendations for the live account that owns it")
	oc.cmd.Flags().StringVar(&oc.apiBaseURL, "api-base", stripe.DefaultAPIBaseURL, "Sets the API base URL")
	oc.cmd.Flags().MarkHidden("api-base") //nolint:errcheck

	return oc
}

func (oc *overviewCmd) runOverviewCmd(cmd *cobra.Command, args []string) error {
	if oc.format != "" && oc.format != "json" {
		return errorcategory.UserInputErrorf(overviewUnsupportedFormatMessage, oc.format)
	}
	if err := stripe.ValidateAPIBaseURL(oc.apiBaseURL); err != nil {
		return err
	}

	profile := Config.GetProfile()
	target, err := oc.resolveOverviewTarget(cmd.Context(), profile)
	if err != nil {
		return err
	}

	client, err := newOverviewGraphQLClient(cmd.Context(), graphql.Options{
		Profile:       profile,
		Livemode:      target.creds.Livemode(),
		Credentials:   &target.creds,
		APIBaseURL:    oc.apiBaseURL,
		StripeVersion: requests.StripePreviewVersionHeaderValue,
	})
	if err != nil {
		return overviewUnavailableError()
	}

	// Fetch the alerts first: a not_found means the command isn't available
	// for the account, so nothing else needs to be looked up.
	resp, err := fetchIntegHlthAlerts(cmd.Context(), client)
	if errors.Is(err, errOverviewNotAvailable) {
		return overviewUnknownCommandError(cmd)
	}

	profile.PrintContextBanner(&config.ActiveContext{
		AccountID: target.creds.OAKContext,
		Livemode:  target.creds.Livemode(),
	}, overviewTargetName(cmd.Context(), rootAccessBaseURL, target))

	if err != nil && oc.format == "json" {
		return err
	}

	version := lookupOverviewDefaultAPIVersion(cmd.Context(), oc.apiBaseURL, profile, target.creds, target.creds.Livemode())

	out := cmd.OutOrStdout()
	if err != nil {
		// Still show the default API version, but not the sandbox footer:
		// it points to recommendations that couldn't be loaded.
		renderDefaultAPIVersion(out, version)
		return err
	}

	addIntegHlthAlertDoctorDocs(cmd.Context(), client, resp.Alerts)
	resp.Alerts = actionableIntegHlthAlerts(resp.Alerts)

	if oc.format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(newOverviewJSON(target, version, resp.Alerts))
	}

	renderDefaultAPIVersion(out, version)
	renderIntegHlthAlerts(out, resp.Alerts)
	renderSandboxFooter(out, target.footer)
	return nil
}

// overviewTarget is the account `stripe overview` reads recommendations for.
type overviewTarget struct {
	creds      stripe.Credentials
	footer     sandboxFooter
	forcedLive bool
}

const overviewTargetNameTimeout = 5 * time.Second

// overviewTargetName returns the display name of the live account --force-live
// reads, looked up from the accounts the OAuth session is authorized for. It
// returns "" otherwise, or if the lookup fails, so the banner falls back to
// the stored display name or the account ID.
func overviewTargetName(ctx context.Context, accessBaseURL string, target overviewTarget) string {
	if !target.forcedLive {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, overviewTargetNameTimeout)
	defer cancel()
	accounts, err := listOverviewAuthorizedAccounts(ctx, accessBaseURL, target.creds.Token)
	if err != nil {
		return ""
	}
	for _, a := range accounts {
		if a.ID == target.creds.OAKContext {
			return a.Name
		}
	}
	return ""
}

// resolveOverviewTarget picks the credentials to read recommendations with: the
// active account's, or with --force-live in a sandbox, its live account's.
func (oc *overviewCmd) resolveOverviewTarget(ctx context.Context, profile *config.Profile) (overviewTarget, error) {
	creds, err := resolveOverviewCredentials(profile)
	if err != nil {
		return overviewTarget{}, err
	}
	if creds.OAKContext == "" {
		return overviewTarget{}, errorcategory.New(errorcategory.Auth, overviewRequiresLoginMessage)
	}

	if creds.Livemode() {
		return overviewTarget{creds: creds}, nil
	}

	parentID, ok := lookupOverviewSandboxParent(ctx, oc.apiBaseURL, profile, creds)
	if !oc.forceLive {
		if ok && parentID == "" {
			return overviewTarget{creds: creds, footer: sandboxFooterLogin}, nil
		}
		// If the lookup failed, still point to --force-live, which reports
		// whether the live account needs authorizing.
		return overviewTarget{creds: creds, footer: sandboxFooterForceLive}, nil
	}

	if !ok {
		return overviewTarget{}, errorcategory.New(errorcategory.API, overviewLiveAccountLookupFailedMessage)
	}
	if parentID == "" {
		return overviewTarget{}, errorcategory.New(errorcategory.UserInput, overviewLiveAccountNotAuthorizedMessage)
	}
	live := stripe.NewOAKCredentials(creds.Token, parentID, true)
	return overviewTarget{creds: live, forcedLive: true}, nil
}

func activeOverviewCredentials(profile *config.Profile) (stripe.Credentials, error) {
	return profile.ResolveCredentialsForAnyMode(false)
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func overviewUnavailableError() error {
	return errorcategory.New(errorcategory.API, overviewUnavailableMessage)
}

// errOverviewNotAvailable means the integration health alerts API isn't
// available for the account, which gates the command's rollout.
var errOverviewNotAvailable = errorcategory.New(errorcategory.UserInput, "`stripe overview` isn't available for this account")

func overviewGraphQLError(err error) error {
	if isGraphQLNotFound(err) {
		return errOverviewNotAvailable
	}

	var httpErr *genqlient.HTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusUnauthorized:
			return errorcategory.New(errorcategory.Auth, overviewCredentialsRejectedMessage)
		// The gateway rejects accounts that aren't enabled before the alerts API can return not_found.
		case http.StatusForbidden:
			return errOverviewNotAvailable
		}
	}

	return overviewUnavailableError()
}

func isGraphQLNotFound(err error) bool {
	var errs gqlerror.List
	if !errors.As(err, &errs) {
		return false
	}
	for _, e := range errs {
		apiErr, _ := e.Extensions["error"].(map[string]interface{})
		if code, _ := apiErr["code"].(string); code == "not_found" {
			return true
		}
	}
	return false
}

func overviewUnknownCommandError(cmd *cobra.Command) error {
	parent := "stripe"
	if cmd.HasParent() {
		parent = cmd.Parent().CommandPath()
	}
	return errorcategory.Errorf(errorcategory.UserInput, "unknown command %q for %q", cmd.Name(), parent)
}

func renderIntegHlthAlerts(w io.Writer, alerts []integHlthAlert) {
	if len(alerts) == 0 {
		fmt.Fprintln(w, "No recommendations for your integration right now.")
		return
	}

	fmt.Fprintln(w, ansi.Bold("Recommendations:"))
	for _, a := range alerts {
		fmt.Fprintln(w, integHlthAlertRecommendation(a))
	}
}

func integHlthAlertRecommendation(a integHlthAlert) string {
	return integHlthAlertActionTitle(a) + ". " + integHlthAlertNextStep(a)
}

func integHlthAlertActionTitle(a integHlthAlert) string {
	insight := a.HealthInsight
	if insight == nil || insight.RecommendedAction == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(insight.RecommendedAction.Title), ".")
}

func actionableIntegHlthAlerts(alerts []integHlthAlert) []integHlthAlert {
	actionable := make([]integHlthAlert, 0, len(alerts))
	for _, a := range alerts {
		if integHlthAlertActionTitle(a) == "" {
			continue
		}
		if _, ok := integHlthAlertDocsPath(a); !ok {
			continue
		}
		actionable = append(actionable, a)
	}
	return actionable
}

func integHlthAlertDocsPath(a integHlthAlert) (string, bool) {
	if a.DoctorDoc == nil {
		return "", false
	}
	return stripeDocsPath(*a.DoctorDoc)
}

func integHlthAlertNextStep(a integHlthAlert) string {
	// TODO: point to `stripe doctor <topic>` once the command exists.
	// if a.DoctorTopic != nil && *a.DoctorTopic != "" {
	// 	return "Run " + ansi.Bold("`stripe doctor "+*a.DoctorTopic+"`") + " and follow its steps to make this change."
	// }
	return "Run " + ansi.Bold("`"+integHlthAlertDocsCommand(a)+"`") + " and follow the guide to make this change."
}

func integHlthAlertDocsCommand(a integHlthAlert) string {
	path, _ := integHlthAlertDocsPath(a)
	return "stripe docs " + path
}

func stripeDocsPath(rawURL string) (string, bool) {
	const docsOrigin = "https://docs.stripe.com"
	if rawURL != docsOrigin && !strings.HasPrefix(rawURL, docsOrigin+"/") {
		return "", false
	}
	path := strings.TrimPrefix(rawURL, docsOrigin)
	if path == "" {
		path = "/"
	}
	return path, true
}
