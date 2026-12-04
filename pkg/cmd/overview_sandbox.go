package cmd

// overview_sandbox.go looks up the live account that owns the active sandbox
// for `stripe overview --force-live`, and renders the sandbox header and
// footer that tell the reader how to see their live account's insights.

import (
	"context"
	"fmt"
	"io"

	"github.com/stripe/stripe-cli/pkg/ansi"
	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

var lookupOverviewSandboxParent = sandboxParentAccount

type sandboxFooter int

const (
	noSandboxFooter sandboxFooter = iota
	sandboxFooterForceLive
	sandboxFooterLogin
)

// sandboxParentAccount returns the live account that owns the sandbox in
// creds, through context_statuses, which only returns the parent when it's
// within the CLI's permission grant.
func sandboxParentAccount(ctx context.Context, apiBaseURL string, profile *config.Profile, creds stripe.Credentials) (string, bool) {
	statuses, err := requests.GetContextStatuses(ctx, apiBaseURL, profile, creds, []requests.ContextStatusQuery{
		{AccountID: creds.OAKContext, Livemode: false},
	})
	if err != nil {
		return "", false
	}
	for _, s := range statuses {
		if s.AccountID == creds.OAKContext && !s.Livemode && s.Valid {
			return s.ParentAccountID, true
		}
	}
	return "", true
}

const (
	sandboxNoticeMessage = "View recommendations in live mode"
	loginCommand         = "stripe login"
	forceLiveCommand     = "stripe overview --force-live"
)

func renderSandboxFooter(w io.Writer, footer sandboxFooter) {
	forceLive := ansi.Bold("`" + forceLiveCommand + "`")
	switch footer {
	case sandboxFooterForceLive:
		fmt.Fprintln(w)
		fmt.Fprintln(w, sandboxNoticeMessage)
		fmt.Fprintln(w, forceLive)
	case sandboxFooterLogin:
		fmt.Fprintln(w)
		fmt.Fprintf(w, "To view recommendations for live mode, run %s to grant access.\n", ansi.Bold("`"+loginCommand+"`"))
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Then view recommendations in live mode")
		fmt.Fprintln(w, forceLive)
	case noSandboxFooter:
	}
}

func sandboxNotice(footer sandboxFooter) *overviewJSONNotice {
	forceLive := overviewJSONStep{Command: forceLiveCommand, Purpose: sandboxNoticeMessage + "."}
	switch footer {
	case sandboxFooterForceLive:
		return &overviewJSONNotice{Message: sandboxNoticeMessage, NextSteps: []overviewJSONStep{forceLive}}
	case sandboxFooterLogin:
		login := overviewJSONStep{Command: loginCommand, Purpose: "Grant access to live mode."}
		return &overviewJSONNotice{Message: overviewLiveAccountNotAuthorizedMessage, NextSteps: []overviewJSONStep{login, forceLive}}
	case noSandboxFooter:
	}
	return nil
}
