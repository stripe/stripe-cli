package cmd

// overview_account_facts.go fetches the account's default API version for
// `stripe overview` from the CLI-only account facts endpoint.

import (
	"context"
	"fmt"
	"io"

	"github.com/stripe/stripe-cli/pkg/ansi"
	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

var lookupOverviewDefaultAPIVersion = defaultAPIVersion

var getAccountFacts = requests.GetAccountFacts

func defaultAPIVersion(ctx context.Context, apiBaseURL string, profile *config.Profile, creds stripe.Credentials, livemode bool) string {
	facts, err := getAccountFacts(ctx, apiBaseURL, profile, creds, livemode)
	if err != nil {
		return ""
	}
	return facts.DefaultAPIVersion
}

func renderDefaultAPIVersion(w io.Writer, version string) {
	if version == "" {
		return
	}
	fmt.Fprintf(w, "Your account's default API version is %s.\n\n", ansi.Bold(version))
}
