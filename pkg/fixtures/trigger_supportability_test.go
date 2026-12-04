package fixtures

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/spec"
)

// Reviewed hypotheses, not an event-emission registry. List each exact name:
// a snapshot fixture or a v1 prefix alone is not evidence of thin delivery.
// Keep this data in test tooling so it is not shipped in the CLI binary.
type triggerWorkflow struct {
	id            string
	events        []string
	eventSchema   string
	condition     string
	fixture       string
	postPaths     []spec.Path
	workflow      string
	prerequisites string
}

var triggerWorkflows = []triggerWorkflow{
	{
		id: "meter-create", events: []string{"billing.meter.created", "v1.billing.meter.created"},
		eventSchema: "v1.billing.meter.created", condition: "Occurs when a meter is created.",
		fixture:       "triggers/v1.billing.meter.error_report_triggered.json",
		postPaths:     []spec.Path{"/v1/billing/meters"},
		workflow:      "Reuse the meter-creation step: display_name, unique event_name (${generate-uuid}), default_aggregation[formula]=sum; retain the returned meter ID.",
		prerequisites: "Billing Meters access; use a fresh event_name rather than the existing fixture's shared meter. Do not copy its meter-event-stream steps or expected-error behavior.",
	},
	{
		id: "meter-update", events: []string{"billing.meter.updated", "v1.billing.meter.updated"},
		eventSchema: "v1.billing.meter.updated", condition: "Occurs when a meter is updated.",
		fixture:       "triggers/v1.billing.meter.error_report_triggered.json",
		postPaths:     []spec.Path{"/v1/billing/meters", "/v1/billing/meters/{id}"},
		workflow:      "Create a fresh meter as in meter-create, then change its display_name using the returned ID; avoid a no-op update.",
		prerequisites: "Billing Meters access; a newly created meter owned by the test account.",
	},
	{
		id: "meter-deactivate", events: []string{"billing.meter.deactivated", "v1.billing.meter.deactivated"},
		eventSchema: "v1.billing.meter.deactivated", condition: "Occurs when a meter is deactivated.",
		fixture:       "triggers/v1.billing.meter.error_report_triggered.json",
		postPaths:     []spec.Path{"/v1/billing/meters", "/v1/billing/meters/{id}/deactivate"},
		workflow:      "Create a fresh active meter as in meter-create, then deactivate it. The endpoint documents stopping acceptance of meter events.",
		prerequisites: "Billing Meters access; use a disposable meter not attached to real usage or prices.",
	},
	{
		id: "meter-reactivate", events: []string{"billing.meter.reactivated", "v1.billing.meter.reactivated"},
		eventSchema: "v1.billing.meter.reactivated", condition: "Occurs when a meter is reactivated.",
		fixture:       "triggers/v1.billing.meter.error_report_triggered.json",
		postPaths:     []spec.Path{"/v1/billing/meters", "/v1/billing/meters/{id}/deactivate", "/v1/billing/meters/{id}/reactivate"},
		workflow:      "Create a fresh meter, deactivate it, then reactivate it. The endpoint documents accepting meter events again.",
		prerequisites: "Billing Meters access; the meter must actually be inactive before reactivation.",
	},
	{
		id: "payout-cancel", events: []string{"payout.canceled", "v1.payout.canceled"},
		eventSchema: "v1.payout.canceled", condition: "Occurs whenever a payout is canceled.",
		fixture:       "triggers/payout.created.json",
		postPaths:     []spec.Path{"/v1/payment_intents", "/v1/payouts", "/v1/payouts/{payout}/cancel"},
		workflow:      "Reuse the pm_card_bypassPending funding and manual payout setup, then cancel the returned payout while pending; the cancel endpoint refunds its balance.",
		prerequisites: "Payout-enabled test account, external payout destination and available balance. Only pending manual payouts can be canceled; settlement races require state checks, not fixed sleeps.",
	},
	{
		id: "topup-cancel", events: []string{"topup.canceled", "v1.topup.canceled"},
		eventSchema: "v1.topup.canceled", condition: "Occurs whenever a top-up is canceled.",
		fixture:       "triggers/topup.created.json",
		postPaths:     []spec.Path{"/v1/topups", "/v1/topups/{topup}/cancel"},
		workflow:      "Extend the top-up creation pattern with cancellation of the returned pending top-up; the cancel endpoint explicitly requires pending status.",
		prerequisites: "Top-ups entitlement and a usable test funding source. Existing minimal setup does not establish either; check pending state before canceling. No assumption about live-mode eligibility.",
	},
	{
		id: "issuing-dispute-create", events: []string{"issuing_dispute.created", "v1.issuing_dispute.created"},
		eventSchema: "v1.issuing_dispute.created", condition: "Occurs whenever a dispute is created.",
		fixture:       "triggers/issuing_transaction.created.json",
		postPaths:     []spec.Path{"/v1/issuing/cardholders", "/v1/issuing/cards", "/v1/test_helpers/issuing/transactions/create_force_capture", "/v1/issuing/disputes"},
		workflow:      "Reuse cardholder/card creation and test-helper force capture, then create a dispute with transaction=<returned ID> and evidence[reason]=fraudulent. Creation defers full evidence validation until submission.",
		prerequisites: "Issuing-enabled test account and a disputable captured transaction. Regional/account restrictions still apply; creating a dispute does not prove submitted, closed or funds-related events.",
	},
	{
		id: "issuing-dispute-update", events: []string{"issuing_dispute.updated", "v1.issuing_dispute.updated"},
		eventSchema: "v1.issuing_dispute.updated", condition: "Occurs whenever a dispute is updated.",
		fixture:       "triggers/issuing_transaction.created.json",
		postPaths:     []spec.Path{"/v1/issuing/cardholders", "/v1/issuing/cards", "/v1/test_helpers/issuing/transactions/create_force_capture", "/v1/issuing/disputes", "/v1/issuing/disputes/{dispute}"},
		workflow:      "Build an unsubmitted dispute as in issuing-dispute-create, then change its metadata using the update endpoint and returned dispute ID.",
		prerequisites: "Issuing-enabled test account and editable dispute; confirm that a metadata change produces each requested event rather than assuming any update does.",
	},
	{
		id: "subscription-resume", events: []string{"customer.subscription.resumed", "v1.customer.subscription.resumed"},
		eventSchema: "v1.customer.subscription.resumed", condition: "Only applies when a `status=paused` subscription is",
		fixture:       "triggers/customer.subscription.paused.json",
		postPaths:     []spec.Path{"/v1/customers", "/v1/products", "/v1/prices", "/v1/subscriptions", "/v1/subscriptions/{subscription_exposed_id}", "/v1/payment_methods", "/v1/payment_methods/{payment_method}/attach", "/v1/customers/{customer}", "/v1/subscriptions/{subscription}/resume"},
		workflow:      "Reuse trial-end/missing-payment-method=pause setup; wait for status=paused. Create a card PaymentMethod with card[token]=tok_visa, attach it to the customer, set invoice_settings[default_payment_method], then resume with payment_behavior=resume_on_payment_success.",
		prerequisites: "charge_automatically subscription; asynchronous pause and any resumption invoice must finish successfully. Resuming pause_collection is explicitly insufficient. Fixture sequencing alone does not provide polling.",
	},
	{
		id: "terminal-input-success", events: []string{"terminal.reader.action_succeeded", "v1.terminal.reader.action_succeeded"},
		eventSchema: "v1.terminal.reader.action_succeeded", condition: "Occurs whenever an action sent to a Terminal reader was successful.",
		postPaths:     []spec.Path{"/v1/terminal/readers/{reader}/collect_inputs", "/v1/test_helpers/terminal/readers/{reader}/succeed_input_collection"},
		workflow:      "On a simulated reader, start collect_inputs with a selection input (custom_text[title] and selection[choices]), then call succeed_input_collection. The helper explicitly triggers successful simulated input collection.",
		prerequisites: "Provisioned simulated reader/location with input-collection access; supply reader ID. No self-contained reader-registration fixture is established here. Check action completion asynchronously; no physical reader or live-mode inference.",
	},
	{
		id: "terminal-input-timeout", events: []string{"terminal.reader.action_failed", "v1.terminal.reader.action_failed"},
		eventSchema: "v1.terminal.reader.action_failed", condition: "Occurs whenever an action sent to a Terminal reader failed.",
		postPaths:     []spec.Path{"/v1/terminal/readers/{reader}/collect_inputs", "/v1/test_helpers/terminal/readers/{reader}/timeout_input_collection"},
		workflow:      "On a simulated reader, start collect_inputs as in terminal-input-success, then call timeout_input_collection. The helper explicitly completes collection with a timeout error.",
		prerequisites: "Provisioned simulated reader/location with input-collection access; supply reader ID. Check failed action and exact event delivery asynchronously; action_updated is not inferred.",
	},
	{
		id: "event-destination-ping", events: []string{"v2.core.event_destination.ping"},
		eventSchema: "v2.core.event_destination.ping", condition: "A ping event used to test the connection to an EventDestination.",
		postPaths:     []spec.Path{"/v2/core/event_destinations", "/v2/core/event_destinations/{id}/ping"},
		workflow:      "Create a test event destination with event_payload=thin, enabled_events including v2.core.event_destination.ping and a controlled webhook URL, then ping its returned ID. The endpoint explicitly sends a ping event; fixtures.go supports JSON POSTs to /v2/ paths.",
		prerequisites: "Event-destination access, supported API version and reachable controlled webhook target; asynchronous delivery still requires verification.",
	},
}

const unknownTriggerWorkflow = "No reviewed event-specific workflow with its cited API evidence present; supportability is unknown, not impossible."

func candidateTriggerWorkflow(api *spec.Spec, event string) *triggerWorkflow {
	for i := range triggerWorkflows {
		workflow := &triggerWorkflows[i]
		if !slices.Contains(workflow.events, event) {
			continue
		}
		schema := api.Components.Schemas[workflow.eventSchema]
		if schema == nil || schema.XStripeEvent == nil || schema.XStripeEvent.EventKind == nil || *schema.XStripeEvent.EventKind != "thin" || schema.XStripeEvent.EventType != workflow.eventSchema || !strings.Contains(schema.Description, workflow.condition) {
			return nil
		}
		for _, path := range workflow.postPaths {
			if api.Paths[path]["post"] == nil {
				return nil
			}
		}
		return workflow
	}
	return nil
}

func TestTriggerWorkflowEvidence(t *testing.T) {
	api, err := spec.LoadSpec("../../api/openapi-spec/spec3.cli.json")
	require.NoError(t, err)
	ids, events := make(map[string]bool), make(map[string]bool)
	for _, workflow := range triggerWorkflows {
		t.Run(workflow.id, func(t *testing.T) {
			require.NotEmpty(t, workflow.id)
			require.False(t, ids[workflow.id], "duplicate workflow ID")
			ids[workflow.id] = true
			require.NotEmpty(t, workflow.events)
			require.NotEmpty(t, workflow.condition)
			require.NotEmpty(t, workflow.workflow)
			require.NotEmpty(t, workflow.prerequisites)
			require.NotEmpty(t, workflow.postPaths)
			for _, path := range workflow.postPaths {
				require.NotNil(t, api.Paths[path]["post"], "missing evidence: POST %s", path)
				require.NotEmpty(t, api.Paths[path]["post"].Description)
			}
			if workflow.fixture != "" {
				_, err := triggers.ReadFile(workflow.fixture)
				require.NoError(t, err, "missing setup evidence")
			}
			for _, event := range workflow.events {
				require.False(t, events[event], "duplicate event assessment: %s", event)
				events[event] = true
				candidate := candidateTriggerWorkflow(api, event)
				require.NotNil(t, candidate, "cited event condition and endpoints must still exist: %s", event)
				require.Equal(t, workflow.id, candidate.id)
			}
		})
	}
}

func coverageTestMeterEvidence(api *spec.Spec) {
	thin := "thin"
	api.Components.Schemas["v1.billing.meter.created"] = &spec.Schema{
		Description:  "Occurs when a meter is created.",
		XStripeEvent: &spec.StripeEvent{EventKind: &thin, EventType: "v1.billing.meter.created"},
	}
	api.Paths["/v1/billing/meters"] = map[spec.HTTPVerb]*spec.Operation{"post": {Description: "Creates a billing meter."}}
}

func TestTriggerWorkflowUnknownFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  string
		change func(*spec.Spec)
	}{
		{"unreviewed", "v2.missing", func(*spec.Spec) {}},
		{"granular not inferred", "v1.billing.meter.created.extra", func(*spec.Spec) {}},
		{"prefix not inferred", "v2.billing.meter.created", func(*spec.Spec) {}},
		{"missing endpoint", "v1.billing.meter.created", func(api *spec.Spec) { delete(api.Paths, "/v1/billing/meters") }},
		{"missing event evidence", "billing.meter.created", func(api *spec.Spec) { delete(api.Components.Schemas, "v1.billing.meter.created") }},
		{"changed event condition", "v1.billing.meter.created", func(api *spec.Spec) {
			api.Components.Schemas["v1.billing.meter.created"].Description = "Different behavior."
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := coverageTestSpec(t)
			coverageTestMeterEvidence(api)
			tc.change(api)
			require.Nil(t, candidateTriggerWorkflow(api, tc.event))
		})
	}
}

func TestTriggerCoverageCandidateOutput(t *testing.T) {
	api := coverageTestSpec(t)
	coverageTestMeterEvidence(api)
	coverageTestEnum(api).Enum = append(coverageTestEnum(api).Enum, "billing.meter.created")
	for range 10 {
		out, err := triggerCoverageReport(api, "test.json", getEvents())
		require.NoError(t, err)
		require.Contains(t, out, "Snapshot: total=5 supported=2 missing=3 candidates=1 unknown=2\nCandidate missing events:\n  billing.meter.created [meter-create]\nUnknown missing events:\n  a.missing\n  z.missing\n")
		require.Contains(t, out, "Thin: total=4 supported=2 missing=2 candidates=1 unknown=1\nCandidate missing events:\n  v1.billing.meter.created [meter-create]\nUnknown missing events:\n  v2.missing\n")
		require.Contains(t, out, "Thin event evidence: components.schemas[v1.billing.meter.created].description: Occurs when a meter is created.")
		require.Contains(t, out, "API evidence (catalog paths): POST /v1/billing/meters;")
		require.Contains(t, out, "Setup pattern: pkg/fixtures/triggers/v1.billing.meter.error_report_triggered.json")
		require.Contains(t, out, "Prerequisites/limits: Billing Meters access;")
		require.Contains(t, out, "Unknown reason: "+unknownTriggerWorkflow)
		require.Equal(t, 1, strings.Count(out, "Workflow [meter-create]:"), "shared evidence is printed once")
		require.NotContains(t, out, "Workflow [payout-cancel]", "do not print workflows outside the missing catalog subset")
	}
	registered := map[string]string{"billing.meter.created": "fixture", "v1.billing.meter.created": "fixture"}
	out, err := triggerCoverageReport(api, "test.json", registered)
	require.NoError(t, err)
	require.NotContains(t, out, "[meter-create]", "only classify missing names, not registered names")
}

func TestTriggerWorkflowEvidenceOrder(t *testing.T) {
	api := coverageTestSpec(t)
	coverageTestMeterEvidence(api)
	thin := "thin"
	api.Components.Schemas["v1.billing.meter.updated"] = &spec.Schema{
		Description:  "Occurs when a meter is updated.",
		XStripeEvent: &spec.StripeEvent{EventKind: &thin, EventType: "v1.billing.meter.updated"},
	}
	api.Paths["/v1/billing/meters/{id}"] = map[spec.HTTPVerb]*spec.Operation{"post": {}}
	used := map[string]*triggerWorkflow{
		"meter-update": candidateTriggerWorkflow(api, "v1.billing.meter.updated"),
		"meter-create": candidateTriggerWorkflow(api, "v1.billing.meter.created"),
	}
	var want string
	for range 10 {
		var out strings.Builder
		writeTriggerWorkflowEvidence(&out, api, used)
		if want == "" {
			want = out.String()
		}
		require.Equal(t, want, out.String())
		require.Less(t, strings.Index(out.String(), "Workflow [meter-create]"), strings.Index(out.String(), "Workflow [meter-update]"))
	}
}
