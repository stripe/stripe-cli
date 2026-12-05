package resource

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/config"
	"github.com/stripe/stripe-cli/pkg/requests"
)

// runIndexedDryRun runs a v2 create command the way root.go does, registering
// indexed flags before parsing, and returns the dry-run params or the error.
func runIndexedDryRun(t *testing.T, args ...string) (map[string]interface{}, error) {
	t.Helper()
	viper.Reset()
	parent := &cobra.Command{Use: "test", Annotations: make(map[string]string), SilenceErrors: true, SilenceUsage: true}
	oc := NewOperationCmd(parent, &OperationSpec{
		Name: "create", Path: "/v2/core/accounts/{account_id}/persons", Method: http.MethodPost,
		Params: map[string]*ParamSpec{
			"given_name":              {Type: "string"},
			"address.line1":           {Type: "string"},
			"id_numbers":              {Type: JSONParamType},
			"id_numbers.N.type":       {Type: "string"},
			"id_numbers.N.value":      {Type: "string"},
			"documents.files":         {Type: JSONParamType},
			"documents.files.N.id":    {Type: "string"},
			"documents.files.N.pages": {Type: "integer"},
			"documents.files.N.front": {Type: "boolean"},
			"documents.files.N.tags":  {Type: "array"},
		},
	}, &config.Config{})
	var out bytes.Buffer
	oc.Cmd.SetOut(&out)

	args = append([]string{"create", "acct_123", "--dry-run"}, args...)
	RegisterIndexedRequestFlags(parent, args)
	parent.SetArgs(NormalizeBooleanRequestArgs(parent, args))
	if err := parent.Execute(); err != nil {
		return nil, err
	}
	var result requests.DryRunOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	return result.DryRun.Params, nil
}

func TestIndexedFlags_BuildArraysOfObjects(t *testing.T) {
	params, err := runIndexedDryRun(t,
		"--given-name=Jenny",
		"--address.line1=27 Fredrick Ave",
		"--id-numbers.0.type=us_ssn_last_4", "--id-numbers.0.value", "0000",
		"--id-numbers[1][type]=us_itin", "--id-numbers.1.value=9999",
		"--documents.files.0.id=file_1", "--documents.files.0.pages=2",
		"--documents.files.0.front", "false",
		"--documents.files.0.tags=a", "--documents.files.0.tags=b",
	)
	require.NoError(t, err)
	require.Equal(t, map[string]interface{}{
		"given_name": "Jenny",
		"address":    map[string]interface{}{"line1": "27 Fredrick Ave"},
		"id_numbers": []interface{}{
			map[string]interface{}{"type": "us_ssn_last_4", "value": "0000"},
			map[string]interface{}{"type": "us_itin", "value": "9999"},
		},
		"documents": map[string]interface{}{"files": []interface{}{
			map[string]interface{}{"id": "file_1", "pages": float64(2), "front": false, "tags": []interface{}{"a", "b"}},
		}},
	}, params)
}

func TestIndexedFlags_JSONValue(t *testing.T) {
	params, err := runIndexedDryRun(t,
		"--given-name=Jenny",
		`--id-numbers=[{"type":"us_ssn_last_4","value":"0000"}]`,
		`--documents.files=[{"id":"file_1"}]`,
	)
	require.NoError(t, err)
	require.Equal(t, map[string]interface{}{
		"given_name": "Jenny",
		"id_numbers": []interface{}{map[string]interface{}{"type": "us_ssn_last_4", "value": "0000"}},
		"documents":  map[string]interface{}{"files": []interface{}{map[string]interface{}{"id": "file_1"}}},
	}, params)
}

func TestIndexedFlags_Errors(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"index gap", []string{"--id-numbers.0.type=a", "--id-numbers.2.type=b"},
			"--id-numbers.1.* is missing: array indexes must start at 0 with no gaps"},
		{"literal placeholder", []string{"--id-numbers.N.type=a"},
			"--id-numbers.N.type: replace N with an array index, e.g. --id-numbers.0.type"},
		{"JSON and indexed flags", []string{"--id-numbers=[]", "--id-numbers.0.type=a"},
			"--id-numbers can't be combined with --id-numbers.0.type; set the array with either a JSON value or indexed flags"},
		{"invalid JSON", []string{"--id-numbers=[{"}, "--id-numbers: invalid JSON: unexpected end of JSON input"},
		{"index on a non-array param", []string{"--address.0.line1=x"}, "unknown flag: --address.0.line1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runIndexedDryRun(t, tc.args...)
			require.EqualError(t, err, tc.want)
		})
	}
}
