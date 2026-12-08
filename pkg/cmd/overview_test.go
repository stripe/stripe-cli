package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	genqlient "github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/graphql"
	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

func TestOverviewCmd_UsesActiveContextModeAndPreviewVersion(t *testing.T) {
	server := newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil)

	var gotOpts graphql.Options
	orig := newOverviewGraphQLClient
	newOverviewGraphQLClient = func(_ context.Context, opts graphql.Options) (genqlient.Client, error) {
		gotOpts = opts
		return gatewayClient(server), nil
	}
	t.Cleanup(func() { newOverviewGraphQLClient = orig })
	stubOverviewDefaultAPIVersion(t, "")

	oc := newOverviewCmd()
	var out bytes.Buffer
	oc.cmd.SetOut(&out)
	oc.cmd.SetArgs([]string{})
	require.NoError(t, oc.cmd.Execute())

	assert.True(t, gotOpts.Livemode)
	assert.Equal(t, requests.StripePreviewVersionHeaderValue, gotOpts.StripeVersion)
	assert.Contains(t, out.String(), "Run `stripe docs /payments/payment-methods/dynamic-payment-methods` and follow the guide to make this change.")
	assert.NotContains(t, out.String(), "default API version")
}

func TestOverviewCmd_PrintsDefaultAPIVersion(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "2024-06-20")

	oc := newOverviewCmd()
	var out bytes.Buffer
	oc.cmd.SetOut(&out)
	oc.cmd.SetArgs([]string{})
	require.NoError(t, oc.cmd.Execute())

	assert.Equal(t, "Your account's default API version is 2024-06-20.\n\n"+
		"Recommendations:\nUse dynamic payment methods. Run `stripe docs /payments/payment-methods/dynamic-payment-methods` and follow the guide to make this change.\n", out.String())
}

func TestOverviewCmd_JSONIncludesDefaultAPIVersion(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil))
	stubOverviewDefaultAPIVersion(t, "2024-06-20")

	oc := newOverviewCmd()
	var out bytes.Buffer
	oc.cmd.SetOut(&out)
	oc.cmd.SetArgs([]string{"--format", "json"})
	require.NoError(t, oc.cmd.Execute())

	assert.JSONEq(t, `{
		"account": {"id": "acct_live", "mode": "live"},
		"default_api_version": "2024-06-20",
		"recommended_actions": [
			{"title": "Use dynamic payment methods", "guide": {"command": "stripe docs /payments/payment-methods/dynamic-payment-methods"}}
		]
	}`, out.String())
}

func TestOverviewCmd_RejectsAPIKeys(t *testing.T) {
	stubOverviewCredentials(t, stripe.NewAPIKeyCredentials("sk_test_123"))
	orig := newOverviewGraphQLClient
	newOverviewGraphQLClient = func(context.Context, graphql.Options) (genqlient.Client, error) {
		t.Fatal("the gateway should not be called with an API key")
		return nil, nil
	}
	t.Cleanup(func() { newOverviewGraphQLClient = orig })

	oc := newOverviewCmd()
	oc.cmd.SilenceUsage = true
	oc.cmd.SetOut(&bytes.Buffer{})
	oc.cmd.SetErr(&bytes.Buffer{})
	oc.cmd.SetArgs([]string{})
	err := oc.cmd.Execute()

	require.EqualError(t, err, overviewRequiresLoginMessage)
	category, ok := errorcategory.Get(err)
	require.True(t, ok)
	assert.Equal(t, errorcategory.Auth, category)
}

func TestDefaultAPIVersion_UsesOAuthCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/stripecli/account_facts", r.URL.Path)
		assert.Equal(t, "acct_123", r.Header.Get("Stripe-Context"))
		_, _ = w.Write([]byte(`{"api_versions":["2024-06-20"],"default_api_version":"2024-06-20"}`))
	}))
	t.Cleanup(server.Close)

	creds := stripe.NewOAKCredentials("oak_test_123", "acct_123", true)
	assert.Equal(t, "2024-06-20", defaultAPIVersion(context.Background(), server.URL, nil, creds, true))
}

func TestDefaultAPIVersion_SwallowsErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"Unrecognized request URL"}}`))
	}))
	t.Cleanup(server.Close)

	creds := stripe.NewOAKCredentials("oak_test_123", "acct_123", true)
	assert.Empty(t, defaultAPIVersion(context.Background(), server.URL, nil, creds, true))
}

func stubOverviewGateway(t *testing.T, server *httptest.Server) {
	t.Helper()
	orig := newOverviewGraphQLClient
	newOverviewGraphQLClient = func(context.Context, graphql.Options) (genqlient.Client, error) {
		return gatewayClient(server), nil
	}
	t.Cleanup(func() { newOverviewGraphQLClient = orig })
}

// stubOverviewDefaultAPIVersion also stubs the active account as a live OAuth
// account; sandbox tests override that with stubOverviewCredentials.
func stubOverviewDefaultAPIVersion(t *testing.T, version string) {
	t.Helper()
	orig := lookupOverviewDefaultAPIVersion
	lookupOverviewDefaultAPIVersion = func(context.Context, string, *config.Profile, stripe.Credentials, bool) string {
		return version
	}
	t.Cleanup(func() { lookupOverviewDefaultAPIVersion = orig })
	stubOverviewCredentials(t, stripe.NewOAKCredentials("oak_123", "acct_live", true))
}

func stubOverviewCredentials(t *testing.T, creds stripe.Credentials) {
	t.Helper()
	orig := resolveOverviewCredentials
	resolveOverviewCredentials = func(*config.Profile) (stripe.Credentials, error) {
		return creds, nil
	}
	t.Cleanup(func() { resolveOverviewCredentials = orig })
}

func TestOverviewCmd_UnknownCommandWhenAlertsAPINotAvailable(t *testing.T) {
	type gatewayResponse struct {
		status int
		body   string
	}
	responses := map[string]gatewayResponse{
		"not_found":         {http.StatusOK, integHlthNotFoundBody},
		"gateway_forbidden": {http.StatusForbidden, integHlthGatewayForbiddenBody},
	}
	for name, creds := range map[string]stripe.Credentials{
		"live":    stripe.NewOAKCredentials("oak_123", "acct_live", true),
		"sandbox": sandboxCreds,
	} {
		for respName, resp := range responses {
			for _, format := range []string{"text", "json"} {
				t.Run(name+"/"+respName+"/"+format, func(t *testing.T) {
					stubOverviewGateway(t, newIntegHlthGateway(t, resp.status, resp.body, nil))
					stubOverviewDefaultAPIVersion(t, "2024-06-20")
					stubOverviewCredentials(t, creds)
					stubOverviewSandboxParent(t, "acct_live", true)
					failOverviewDefaultAPIVersionLookup(t)

					args := []string{"overview"}
					if format == "json" {
						args = append(args, "--format", "json")
					}
					root := &cobra.Command{Use: "stripe", SilenceUsage: true, SilenceErrors: true}
					root.AddCommand(newOverviewCmd().cmd)
					var out bytes.Buffer
					root.SetOut(&out)
					root.SetArgs(args)
					err := root.Execute()

					require.EqualError(t, err, `unknown command "overview" for "stripe"`)
					category, ok := errorcategory.Get(err)
					require.True(t, ok)
					assert.Equal(t, errorcategory.UserInput, category)
					assert.Empty(t, out.String(), "nothing else is printed")
				})
			}
		}
	}
}

// failOverviewDefaultAPIVersionLookup fails the test if the default API
// version is looked up.
func failOverviewDefaultAPIVersionLookup(t *testing.T) {
	t.Helper()
	orig := lookupOverviewDefaultAPIVersion
	lookupOverviewDefaultAPIVersion = func(context.Context, string, *config.Profile, stripe.Credentials, bool) string {
		t.Error("the default API version should not be looked up")
		return ""
	}
	t.Cleanup(func() { lookupOverviewDefaultAPIVersion = orig })
}

func TestOverviewCmd_AlertsErrorShowsOnlyTheDefaultAPIVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		creds stripe.Credentials
		args  []string
	}{
		"live":       {creds: stripe.NewOAKCredentials("oak_123", "acct_live", true)},
		"sandbox":    {creds: sandboxCreds},
		"force-live": {creds: sandboxCreds, args: []string{"--force-live"}},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(name+"/"+format, func(t *testing.T) {
				stubOverviewGateway(t, newIntegHlthGateway(t, http.StatusInternalServerError, `{"errors":[{"message":"internal error"}]}`, nil))
				stubOverviewCredentials(t, tc.creds)
				stubOverviewSandboxParent(t, "acct_live", true)

				args := tc.args
				want := "Your account's default API version is 2024-06-20.\n\n"
				if format == "json" {
					args = append(append([]string{}, args...), "--format", "json")
					want = ""
					failOverviewDefaultAPIVersionLookup(t)
				} else {
					stubOverviewDefaultAPIVersion(t, "2024-06-20")
				}
				out, err := runOverview(t, args...)

				require.EqualError(t, err, overviewUnavailableMessage)
				assert.Equal(t, want, out, "only the default API version, and no sandbox footer")
			})
		}
	}
}

func TestOverviewCmd_RejectsInvalidAPIBase(t *testing.T) {
	stubOverviewDefaultAPIVersion(t, "")

	_, err := runOverview(t, "--api-base", "https://example.com")
	require.Error(t, err)
}

func TestOverviewCmd_ReturnsEveryAlert(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthPagedGateway(t, map[string]string{
		"": integHlthAlertsPage("", integHlthDPMAlertJSON("heins_1"), integHlthDPMAlertJSON("heins_2")),
	}, nil))
	stubOverviewDefaultAPIVersion(t, "")

	oc := newOverviewCmd()
	var out bytes.Buffer
	oc.cmd.SetOut(&out)
	oc.cmd.SetArgs([]string{"--format", "json"})
	require.NoError(t, oc.cmd.Execute())

	var got map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &got))
	assert.Len(t, got["recommended_actions"], 2)
}

func TestRenderIntegHlthAlerts_PointsToStripeDocsForDocsStripeComDoctorDoc(t *testing.T) {
	server := newIntegHlthGateway(t, http.StatusOK, integHlthAlertsBody, nil)
	resp, err := fetchIntegHlthAlerts(context.Background(), gatewayClient(server))
	require.NoError(t, err)
	addIntegHlthAlertDoctorDocs(context.Background(), gatewayClient(server), resp.Alerts)

	var buf bytes.Buffer
	renderIntegHlthAlerts(&buf, resp.Alerts)

	assert.Equal(t, "Recommendations:\nUse dynamic payment methods. Run `stripe docs /payments/payment-methods/dynamic-payment-methods` and follow the guide to make this change.\n", buf.String())
}

func TestActionableIntegHlthAlerts_KeepsAlertsWithATitleAndStripeDocsFix(t *testing.T) {
	docsPage := "https://docs.stripe.com/payments/payment-methods/dynamic-payment-methods"
	otherPage := "https://stripe.com/guides/dynamic-payment-methods"
	summary := "Your integration pins payment_method_types"
	withTitle := &integHlthAlertInsight{RecommendedAction: &integHlthRecommendedAction{Title: "Use dynamic payment methods"}}
	alerts := []integHlthAlert{
		{HealthInsightID: "heins_title", HealthInsight: withTitle, DoctorDoc: &docsPage},
		{HealthInsightID: "heins_summary_only", HealthInsight: &integHlthAlertInsight{Summary: &summary}, DoctorDoc: &docsPage},
		{HealthInsightID: "heins_no_title", PredicateName: "LEGACY_PAYMENT_METHODS", DoctorDoc: &docsPage},
		{HealthInsightID: "heins_other_url", HealthInsight: withTitle, DoctorDoc: &otherPage},
		{HealthInsightID: "heins_no_doc", HealthInsight: withTitle},
	}

	var ids []string
	for _, a := range actionableIntegHlthAlerts(alerts) {
		ids = append(ids, a.HealthInsightID)
	}
	assert.Equal(t, []string{"heins_title"}, ids)
	assert.NotNil(t, actionableIntegHlthAlerts(nil), "an empty list still encodes as [] in JSON")
}

func TestStripeDocsPath(t *testing.T) {
	for rawURL, want := range map[string]string{
		"https://docs.stripe.com":           "/",
		"https://docs.stripe.com/":          "/",
		"https://docs.stripe.com/payments":  "/payments",
		"https://docs.stripe.com.evil.test": "",
		"http://docs.stripe.com/payments":   "",
		"https://stripe.com/docs/payments":  "",
	} {
		path, ok := stripeDocsPath(rawURL)
		assert.Equal(t, want != "", ok, rawURL)
		assert.Equal(t, want, path, rawURL)
	}
}

func TestRenderIntegHlthAlerts_ListsEachActionTitle(t *testing.T) {
	summary := "Your requests don't set an API version."
	doc := "https://docs.stripe.com/upgrades"
	withTitle := func(title string) *integHlthAlertInsight {
		return &integHlthAlertInsight{RecommendedAction: &integHlthRecommendedAction{Title: title}, Summary: &summary}
	}
	var buf bytes.Buffer
	renderIntegHlthAlerts(&buf, []integHlthAlert{
		{HealthInsightID: "heins_123", DoctorDoc: &doc, HealthInsight: withTitle("Add the Stripe-Version header to your requests")},
		{HealthInsightID: "heins_456", DoctorDoc: &doc, HealthInsight: withTitle("Upgrade to the latest API version.")},
	})

	assert.Equal(t, "Recommendations:\nAdd the Stripe-Version header to your requests. Run `stripe docs /upgrades` and follow the guide to make this change.\n"+
		"Upgrade to the latest API version. Run `stripe docs /upgrades` and follow the guide to make this change.\n", buf.String())
}

func TestOverviewCmd_ShowsEmptyStateWhenNoAlertHasAnActionTitle(t *testing.T) {
	stubOverviewGateway(t, newIntegHlthPagedGateway(t, map[string]string{
		"": integHlthAlertsPage("", `{"health_insight_id": "heins_1", "predicate_name": "LEGACY_PAYMENT_METHODS", "status": "open", "doctor_topic": "dpm", `+
			`"health_insight": {"summary": "Your integration pins payment_method_types"}}`),
	}, nil))
	stubOverviewDefaultAPIVersion(t, "")

	oc := newOverviewCmd()
	var out bytes.Buffer
	oc.cmd.SetOut(&out)
	oc.cmd.SetArgs([]string{})
	require.NoError(t, oc.cmd.Execute())

	assert.Equal(t, "No recommendations for your integration right now.\n", out.String())
}

func TestOverviewCmd_ShowsEmptyStateWhenNoAlertHasAFix(t *testing.T) {
	// The alert has no doctor topic, so there's no doc to point to.
	stubOverviewGateway(t, newIntegHlthPagedGateway(t, map[string]string{
		"": integHlthAlertsPage("", integHlthAlertJSON("heins_1", "LEGACY_PAYMENT_METHODS")),
	}, nil))
	stubOverviewDefaultAPIVersion(t, "")

	oc := newOverviewCmd()
	var out bytes.Buffer
	oc.cmd.SetOut(&out)
	oc.cmd.SetArgs([]string{})
	require.NoError(t, oc.cmd.Execute())

	assert.Equal(t, "No recommendations for your integration right now.\n", out.String())
}

func TestOverviewCmd_ClientSetupErrorShowsFriendlyMessage(t *testing.T) {
	stubOverviewDefaultAPIVersion(t, "")
	orig := newOverviewGraphQLClient
	newOverviewGraphQLClient = func(context.Context, graphql.Options) (genqlient.Client, error) {
		return nil, errors.New(`could not resolve the workspace for acct_123: Request failed, status=400, body={"error": {}}`)
	}
	t.Cleanup(func() { newOverviewGraphQLClient = orig })

	oc := newOverviewCmd()
	oc.cmd.SilenceUsage = true
	oc.cmd.SetOut(&bytes.Buffer{})
	oc.cmd.SetErr(&bytes.Buffer{})
	oc.cmd.SetArgs([]string{})

	assert.EqualError(t, oc.cmd.Execute(), overviewUnavailableMessage)
}

func TestRenderIntegHlthAlerts_Empty(t *testing.T) {
	var buf bytes.Buffer
	renderIntegHlthAlerts(&buf, nil)

	assert.Equal(t, "No recommendations for your integration right now.\n", buf.String())
}
