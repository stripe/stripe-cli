package fixtures

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/spec"
)

var triggerCoverageSpec = flag.String("trigger-coverage-spec", "", "GA OpenAPI catalog path for the offline trigger coverage report")

// TestTriggerCoverageReport is an opt-in report, not a coverage regression gate.
// Keeping it in this package gives it the same registry used by Trigger.
func TestTriggerCoverageReport(t *testing.T) {
	if *triggerCoverageSpec == "" {
		t.Skip("pass -trigger-coverage-spec to print the offline report")
	}
	api, err := spec.LoadSpec(*triggerCoverageSpec)
	require.NoError(t, err, "load trigger coverage catalog")
	report, err := triggerCoverageReport(api, *triggerCoverageSpec, getEvents())
	require.NoError(t, err, "read trigger coverage catalog")
	_, err = fmt.Fprint(os.Stdout, report)
	require.NoError(t, err)
}

func triggerCoverageReport(api *spec.Spec, catalog string, registered map[string]string) (string, error) {
	if api.Info == nil || api.Info.Version == "" {
		return "", fmt.Errorf("catalog is missing info.version")
	}
	post := api.Paths["/v1/webhook_endpoints"]["post"]
	if post == nil || post.RequestBody == nil {
		return "", fmt.Errorf("catalog is missing webhook_endpoints POST request body")
	}
	schema := post.RequestBody.Content["application/x-www-form-urlencoded"].Schema
	if schema == nil || schema.Properties["enabled_events"] == nil || schema.Properties["enabled_events"].Items == nil {
		return "", fmt.Errorf("catalog is missing enabled_events items")
	}
	snapshot := make(map[string]struct{})
	for _, value := range schema.Properties["enabled_events"].Items.Enum {
		name, ok := value.(string)
		if !ok || strings.TrimSpace(name) == "" {
			return "", fmt.Errorf("catalog enabled_events contains an invalid event name: %v", value)
		}
		if name != "*" {
			snapshot[name] = struct{}{}
		}
	}
	if len(snapshot) == 0 {
		return "", fmt.Errorf("catalog contains no snapshot event names")
	}
	if len(api.Components.Schemas) == 0 {
		return "", fmt.Errorf("catalog is missing components.schemas")
	}
	thin := make(map[string]struct{})
	for name, schema := range api.Components.Schemas {
		if schema == nil || schema.XStripeEvent == nil || schema.XStripeEvent.EventKind == nil || *schema.XStripeEvent.EventKind != "thin" {
			continue
		}
		event := schema.XStripeEvent.EventType
		if strings.TrimSpace(event) == "" {
			return "", fmt.Errorf("catalog thin event schema %q is missing its event type", name)
		}
		if event != "*" {
			thin[event] = struct{}{}
		}
	}
	if len(thin) == 0 {
		return "", fmt.Errorf("catalog contains no thin event names")
	}

	var out strings.Builder
	fmt.Fprintf(&out, "Catalog: %s\nAPI version: %s\n", catalog, api.Info.Version)
	out.WriteString("Scope: GA snapshot and thin events; preview and '*' excluded; exact registered names including aliases.\n")
	out.WriteString("Support means a registered trigger name, not verified event delivery.\n")
	for _, group := range []struct {
		name   string
		events map[string]struct{}
	}{{"Snapshot", snapshot}, {"Thin", thin}} {
		missing := missingTriggerEvents(group.events, registered)
		fmt.Fprintf(&out, "\n%s: total=%d supported=%d missing=%d\n", group.name, len(group.events), len(group.events)-len(missing), len(missing))
		for _, name := range missing {
			fmt.Fprintf(&out, "  %s\n", name)
		}
	}
	return out.String(), nil
}

func missingTriggerEvents(catalog map[string]struct{}, registered map[string]string) []string {
	var missing []string
	for name := range catalog {
		if _, ok := registered[name]; !ok {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

func coverageTestSpec(t *testing.T) *spec.Spec {
	t.Helper()
	var api spec.Spec
	require.NoError(t, json.Unmarshal([]byte(`{
		"info": {"version": "test.ga"},
		"paths": {"/v1/webhook_endpoints": {"post": {"requestBody": {"content": {
			"application/x-www-form-urlencoded": {"schema": {"properties": {
				"enabled_events": {"items": {"enum": ["*", "z.missing", "customer.updated", "a.missing", "z.missing", "refund.updated"]}}
			}}}
		}}}}},
		"components": {"schemas": {
			"auto_alias": {"x-stripeEvent": {"kind": "thin", "type": "v1.customer.updated"}},
			"meta_alias": {"x-stripeEvent": {"kind": "thin", "type": "v1.refund.updated"}},
			"missing": {"x-stripeEvent": {"kind": "thin", "type": "v2.missing"}},
			"duplicate": {"x-stripeEvent": {"kind": "thin", "type": "v2.missing"}},
			"wildcard": {"x-stripeEvent": {"kind": "thin", "type": "*"}},
			"snapshot": {"x-stripeEvent": {"type": "ignored.snapshot"}},
			"other": {"x-stripeEvent": {"kind": "other", "type": "ignored.other"}}
		}}
	}`), &api))
	return &api
}

func TestTriggerCoverageOutput(t *testing.T) {
	api := coverageTestSpec(t)
	want := `Catalog: test.json
API version: test.ga
Scope: GA snapshot and thin events; preview and '*' excluded; exact registered names including aliases.
Support means a registered trigger name, not verified event delivery.

Snapshot: total=4 supported=2 missing=2
  a.missing
  z.missing

Thin: total=3 supported=2 missing=1
  v2.missing
`
	for range 10 {
		got, err := triggerCoverageReport(api, "test.json", getEvents())
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestMissingTriggerEventsExactNames(t *testing.T) {
	catalog := map[string]struct{}{"customer.updated": {}, "v1.customer.updated": {}}
	require.Equal(t, []string{"v1.customer.updated"}, missingTriggerEvents(catalog, map[string]string{"customer.updated": "fixture"}))
	require.Empty(t, missingTriggerEvents(catalog, map[string]string{"customer.updated": "fixture", "v1.customer.updated": "fixture"}))
	require.Equal(t, []string{"customer.updated", "v1.customer.updated"}, missingTriggerEvents(catalog, nil))
}

func TestTriggerCoverageInvalidCatalog(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*spec.Spec)
		want   string
	}{
		{"version", func(api *spec.Spec) { api.Info = nil }, "info.version"},
		{"paths", func(api *spec.Spec) { api.Paths = nil }, "request body"},
		{"request body", func(api *spec.Spec) { api.Paths["/v1/webhook_endpoints"]["post"].RequestBody = nil }, "request body"},
		{"content", func(api *spec.Spec) { api.Paths["/v1/webhook_endpoints"]["post"].RequestBody.Content = nil }, "enabled_events items"},
		{"enum", func(api *spec.Spec) { coverageTestEnum(api).Enum = nil }, "no snapshot event names"},
		{"wildcard only", func(api *spec.Spec) { coverageTestEnum(api).Enum = []interface{}{"*"} }, "no snapshot event names"},
		{"non-string", func(api *spec.Spec) { coverageTestEnum(api).Enum = []interface{}{42} }, "invalid event name"},
		{"empty name", func(api *spec.Spec) { coverageTestEnum(api).Enum = []interface{}{""} }, "invalid event name"},
		{"schemas", func(api *spec.Spec) { api.Components.Schemas = nil }, "components.schemas"},
		{"no thin events", func(api *spec.Spec) { api.Components.Schemas = map[string]*spec.Schema{"other": {}} }, "no thin event names"},
		{"thin type", func(api *spec.Spec) { api.Components.Schemas["missing"].XStripeEvent.EventType = "" }, "missing its event type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := coverageTestSpec(t)
			tc.change(api)
			out, err := triggerCoverageReport(api, "test.json", nil)
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, out)
		})
	}
}

func coverageTestEnum(api *spec.Spec) *spec.Schema {
	return api.Paths["/v1/webhook_endpoints"]["post"].RequestBody.Content["application/x-www-form-urlencoded"].Schema.Properties["enabled_events"].Items
}
