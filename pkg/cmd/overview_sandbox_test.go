package cmd

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	genqlient "github.com/Khan/genqlient/graphql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/graphql"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

const (
	sandboxForceLiveFooter = "\nView recommendations in live mode\n" +
		"`stripe overview --force-live`\n"
	sandboxLoginFooter = "\nTo view recommendations for live mode, run `stripe login` to grant access.\n\n" +
		"Then view recommendations in live mode\n" +
		"`stripe overview --force-live`\n"
	overviewDPMAction = "Recommendations:\nUse dynamic payment methods. Run `stripe docs /payments/payment-methods/dynamic-payment-methods` and follow the guide to make this change.\n"
)

var sandboxCreds = stripe.NewOAKCredentials("oak_123", "acct_sandbox", false)

func stubOverviewSandboxParent(t *testing.T, parentID string, ok bool) *[]stripe.Credentials {
	t.Helper()
	var calls []stripe.Credentials
	orig := lookupOverviewSandboxParent
	lookupOverviewSandboxParent = func(_ context.Context, _ string, _ *config.Profile, creds stripe.Credentials) (string, bool) {
		calls = append(calls, creds)
		return parentID, ok
	}
	t.Cleanup(func() { lookupOverviewSandboxParent = orig })
	return &calls
}

func stubOverviewGatewayCapturingOptions(t *testing.T, server *httptest.Server) *graphql.Options {
	t.Helper()
	var got graphql.Options
	orig := newOverviewGraphQLClient
	newOverviewGraphQLClient = func(_ context.Context, opts graphql.Options) (genqlient.Client, error) {
		got = opts
		return gatewayClient(server), nil
	}
	t.Cleanup(func() { newOverviewGraphQLClient = orig })
	return &got
}

func runOverview(t *testing.T, args ...string) (string, error) {
	t.Helper()
	oc := newOverviewCmd()
	oc.cmd.SilenceUsage = true
	oc.cmd.SilenceErrors = true
	var out bytes.Buffer
	oc.cmd.SetOut(&out)
	oc.cmd.SetErr(&bytes.Buffer{})
	oc.cmd.SetArgs(args)
	err := oc.cmd.Execute()
	return out.String(), err
}

func TestOverviewCmd_SandboxWithAuthorizedLiveAccountPointsToForceLive(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "")
	stubOverviewCredentials(t, sandboxCreds)
	calls := stubOverviewSandboxParent(t, "acct_live", true)

	out, err := runOverview(t)
	require.NoError(t, err)

	assert.Equal(t, overviewDPMAction+sandboxForceLiveFooter, out)
	require.Len(t, *calls, 1)
	assert.Equal(t, "acct_sandbox", (*calls)[0].OAKContext)
}

func TestOverviewCmd_SandboxWithoutAuthorizedLiveAccountPointsToLogin(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "")
	stubOverviewCredentials(t, sandboxCreds)
	stubOverviewSandboxParent(t, "", true)

	out, err := runOverview(t)
	require.NoError(t, err)

	assert.Equal(t, overviewDPMAction+sandboxLoginFooter, out)
}

func TestOverviewCmd_SandboxParentLookupFailurePointsToForceLive(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "")
	stubOverviewCredentials(t, sandboxCreds)
	stubOverviewSandboxParent(t, "", false)

	out, err := runOverview(t)
	require.NoError(t, err)

	assert.Equal(t, overviewDPMAction+sandboxForceLiveFooter, out, "an unknown parent shouldn't tell an authorized user to log in")
}

func TestOverviewCmd_SandboxFooterFollowsEmptyStateButNotErrors(t *testing.T) {
	stubOverviewDefaultAPIVersion(t, "")
	stubOverviewCredentials(t, sandboxCreds)
	stubOverviewSandboxParent(t, "acct_live", true)

	t.Run("empty state", func(t *testing.T) {
		stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, `{"data": {"v2ListIntegHlthAlerts": {"alerts": []}}}`, nil))

		out, err := runOverview(t)
		require.NoError(t, err)
		assert.Equal(t, "No recommendations for your integration right now.\n"+sandboxForceLiveFooter, out)
	})

	t.Run("alerts error", func(t *testing.T) {
		stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusInternalServerError, `{"errors": [{"message": "gateway unavailable"}]}`, nil))

		out, err := runOverview(t)
		require.EqualError(t, err, overviewUnavailableMessage)
		assert.Empty(t, out, "the footer isn't shown when the alerts fail to load")
	})
}

func TestOverviewCmd_LiveAccountHasNoSandboxFooter(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "")
	calls := stubOverviewSandboxParent(t, "", true)

	out, err := runOverview(t)
	require.NoError(t, err)

	assert.Equal(t, overviewDPMAction, out)
	assert.Empty(t, *calls, "live accounts don't look up a parent")
}

func TestOverviewCmd_ForceLiveReadsTheLiveAccount(t *testing.T) {
	opts := stubOverviewGatewayCapturingOptions(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "")
	stubOverviewCredentials(t, sandboxCreds)
	stubOverviewSandboxParent(t, "acct_live", true)

	var versionCreds stripe.Credentials
	var versionLivemode bool
	origVersion := lookupOverviewDefaultAPIVersion
	lookupOverviewDefaultAPIVersion = func(_ context.Context, _ string, _ *config.Profile, creds stripe.Credentials, livemode bool) string {
		versionCreds = creds
		versionLivemode = livemode
		return "2024-06-20"
	}
	t.Cleanup(func() { lookupOverviewDefaultAPIVersion = origVersion })

	out, err := runOverview(t, "--force-live")
	require.NoError(t, err)

	assert.Equal(t, "Your account's default API version is 2024-06-20.\n\n"+overviewDPMAction, out)

	want := stripe.NewOAKCredentials("oak_123", "acct_live", true)
	require.NotNil(t, opts.Credentials)
	assert.Equal(t, want, *opts.Credentials, "alerts are read with the live account's credentials")
	assert.True(t, opts.Livemode)
	assert.Equal(t, want, versionCreds, "the default API version is the live account's")
	assert.True(t, versionLivemode)
}

func TestOverviewCmd_ForceLiveWithoutAuthorizedLiveAccount(t *testing.T) {
	stubOverviewDefaultAPIVersion(t, "")
	stubOverviewCredentials(t, sandboxCreds)
	stubOverviewSandboxParent(t, "", true)

	_, err := runOverview(t, "--force-live")

	require.EqualError(t, err, "To view recommendations for live mode, run `stripe login` to grant access.")
	category, ok := errorcategory.Get(err)
	require.True(t, ok)
	assert.Equal(t, errorcategory.UserInput, category)
}

func TestOverviewCmd_ForceLiveParentLookupFailure(t *testing.T) {
	stubOverviewDefaultAPIVersion(t, "")
	stubOverviewCredentials(t, sandboxCreds)
	stubOverviewSandboxParent(t, "", false)

	_, err := runOverview(t, "--force-live")

	require.EqualError(t, err, "We couldn't find the live account for your sandbox right now. Please try again later.")
}

func TestOverviewCmd_ForceLiveInLiveAccountIsANoOp(t *testing.T) {
	opts := stubOverviewGatewayCapturingOptions(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "")
	calls := stubOverviewSandboxParent(t, "", true)

	out, err := runOverview(t, "--force-live")
	require.NoError(t, err)

	assert.Equal(t, overviewDPMAction, out)
	assert.Empty(t, *calls)
	assert.Equal(t, "acct_live", opts.Credentials.OAKContext)
}

func TestSandboxParentAccount(t *testing.T) {
	serve := func(t *testing.T, status int, body string) string {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/v1/stripecli/context_statuses", r.URL.Path)
			assert.NoError(t, r.ParseForm())
			assert.Equal(t, "acct_sandbox", r.Form.Get("contexts[0][account_id]"))
			assert.Equal(t, "false", r.Form.Get("contexts[0][livemode]"))
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(server.Close)
		return server.URL
	}

	t.Run("authorized parent", func(t *testing.T) {
		url := serve(t, http.StatusOK, `{"contexts": [{"account_id": "acct_sandbox", "livemode": false, "valid": true, "parent_account_id": "acct_live"}]}`)
		parent, ok := sandboxParentAccount(context.Background(), url, nil, sandboxCreds)
		assert.True(t, ok)
		assert.Equal(t, "acct_live", parent)
	})

	t.Run("parent not authorized", func(t *testing.T) {
		url := serve(t, http.StatusOK, `{"contexts": [{"account_id": "acct_sandbox", "livemode": false, "valid": true}]}`)
		parent, ok := sandboxParentAccount(context.Background(), url, nil, sandboxCreds)
		assert.True(t, ok)
		assert.Empty(t, parent)
	})

	t.Run("lookup fails", func(t *testing.T) {
		url := serve(t, http.StatusInternalServerError, `{"error": {"message": "boom"}}`)
		_, ok := sandboxParentAccount(context.Background(), url, nil, sandboxCreds)
		assert.False(t, ok)
	})
}

func TestOverviewCmd_JSONInSandbox(t *testing.T) {
	dpmAction := `{"title": "Use dynamic payment methods", "guide": {"command": "stripe docs /payments/payment-methods/dynamic-payment-methods"}}`

	t.Run("live account authorized", func(t *testing.T) {
		stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
		stubOverviewDefaultAPIVersion(t, "2024-06-20")
		stubOverviewCredentials(t, sandboxCreds)
		stubOverviewSandboxParent(t, "acct_live", true)

		out, err := runOverview(t, "--format", "json")
		require.NoError(t, err)
		assert.JSONEq(t, `{
			"account": {"id": "acct_sandbox", "mode": "sandbox"},
			"default_api_version": "2024-06-20",
			"recommended_actions": [`+dpmAction+`],
			"notice": {
				"message": "View recommendations in live mode",
				"next_steps": [
					{"command": "stripe overview --force-live", "purpose": "View recommendations in live mode."}
				]
			}
		}`, out)
	})

	t.Run("live account not authorized", func(t *testing.T) {
		stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, `{"data": {"v2ListIntegHlthAlerts": {"alerts": []}}}`, nil))
		stubOverviewDefaultAPIVersion(t, "")
		stubOverviewCredentials(t, sandboxCreds)
		stubOverviewSandboxParent(t, "", true)

		out, err := runOverview(t, "--format", "json")
		require.NoError(t, err)
		assert.JSONEq(t, `{
			"account": {"id": "acct_sandbox", "mode": "sandbox"},
			"recommended_actions": [],
			"notice": {
				"message": "To view recommendations for live mode, run `+"`stripe login`"+` to grant access.",
				"next_steps": [
					{"command": "stripe login", "purpose": "Grant access to live mode."},
					{"command": "stripe overview --force-live", "purpose": "View recommendations in live mode."}
				]
			}
		}`, out)
	})

	t.Run("force live", func(t *testing.T) {
		stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
		stubOverviewDefaultAPIVersion(t, "")
		stubOverviewCredentials(t, sandboxCreds)
		stubOverviewSandboxParent(t, "acct_live", true)

		out, err := runOverview(t, "--force-live", "--format", "json")
		require.NoError(t, err)
		assert.JSONEq(t, `{
			"account": {"id": "acct_live", "mode": "live"},
			"recommended_actions": [`+dpmAction+`]
		}`, out)
	})
}

func TestOverviewAccountMode(t *testing.T) {
	assert.Equal(t, "live", overviewAccountMode(stripe.NewOAKCredentials("oak_123", "acct_live", true)))
	assert.Equal(t, "sandbox", overviewAccountMode(stripe.NewOAKCredentials("oak_123", "acct_sandbox", false)))
}

func stubOverviewAuthorizedAccounts(t *testing.T, accounts []config.AuthorizedAccount, err error) *[]string {
	t.Helper()
	var tokens []string
	orig := listOverviewAuthorizedAccounts
	listOverviewAuthorizedAccounts = func(ctx context.Context, _ string, token string) ([]config.AuthorizedAccount, error) {
		_, hasDeadline := ctx.Deadline()
		assert.True(t, hasDeadline, "the account name lookup should be bounded by a timeout")
		tokens = append(tokens, token)
		return accounts, err
	}
	t.Cleanup(func() { listOverviewAuthorizedAccounts = orig })
	return &tokens
}

func TestOverviewTargetName_ForceLiveLooksUpTheLiveAccountName(t *testing.T) {
	tokens := stubOverviewAuthorizedAccounts(t, []config.AuthorizedAccount{
		{ID: "acct_sandbox", Name: "My Sandbox"},
		{ID: "acct_live", Name: "My Business"},
	}, nil)
	target := overviewTarget{creds: stripe.NewOAKCredentials("oak_123", "acct_live", true), forcedLive: true}

	assert.Equal(t, "My Business", overviewTargetName(context.Background(), "https://access.stripe.com", target))
	assert.Equal(t, []string{"oak_123"}, *tokens)
}

func TestOverviewTargetName_ActiveContextSkipsTheLookup(t *testing.T) {
	tokens := stubOverviewAuthorizedAccounts(t, nil, nil)

	assert.Empty(t, overviewTargetName(context.Background(), "https://access.stripe.com", overviewTarget{creds: sandboxCreds}))
	assert.Empty(t, *tokens)
}

func TestOverviewTargetName_FallsBackWhenTheLookupFailsOrMisses(t *testing.T) {
	target := overviewTarget{creds: stripe.NewOAKCredentials("oak_123", "acct_live", true), forcedLive: true}

	stubOverviewAuthorizedAccounts(t, nil, errors.New("boom"))
	assert.Empty(t, overviewTargetName(context.Background(), "https://access.stripe.com", target))

	stubOverviewAuthorizedAccounts(t, []config.AuthorizedAccount{{ID: "acct_other", Name: "Other"}}, nil)
	assert.Empty(t, overviewTargetName(context.Background(), "https://access.stripe.com", target))
}

func TestOverviewCmd_ForceLiveMarksTheTargetAsForcedLive(t *testing.T) {
	stubOverviewCredentials(t, sandboxCreds)
	stubOverviewSandboxParent(t, "acct_live", true)

	oc := newOverviewCmd()
	oc.forceLive = true
	target, err := oc.resolveOverviewTarget(context.Background(), &config.Profile{})
	require.NoError(t, err)
	assert.True(t, target.forcedLive)

	oc.forceLive = false
	target, err = oc.resolveOverviewTarget(context.Background(), &config.Profile{})
	require.NoError(t, err)
	assert.False(t, target.forcedLive)
}
