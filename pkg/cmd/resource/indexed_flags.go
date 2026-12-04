package resource

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
)

// Arrays of objects in v2 request bodies are set field by field with an index,
// e.g. --id-numbers.0.type=us_ssn_last_4 --id-numbers.0.value=0000. The generator
// declares one template flag per item field, such as "id-numbers.N.type", which
// carries the field's type and description for help output. Real indexes can't be
// declared ahead of time, so RegisterIndexedRequestFlags adds a hidden flag for
// each indexed name in the invocation, typed like its template, before Cobra
// parses the arguments.

const (
	indexTemplateAnnotation = "index_template"
	indexedFlagAnnotation   = "indexed"
)

// isIndexTemplate reports whether a param or flag name contains an index
// placeholder segment, e.g. "id_numbers.N.type".
func isIndexTemplate(name string) bool {
	for _, segment := range strings.Split(name, ".") {
		if segment == IndexPlaceholder {
			return true
		}
	}
	return false
}

// maxIndexDigits bounds indexes well below int overflow; no API array is that long.
const maxIndexDigits = 6

// isIndexSegment reports whether segment is an array index: a non-negative
// integer without leading zeros.
func isIndexSegment(segment string) bool {
	if segment == "" || len(segment) > maxIndexDigits || (len(segment) > 1 && segment[0] == '0') {
		return false
	}
	for _, c := range segment {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// indexTemplateName replaces every index segment of a flag name with the
// placeholder, e.g. "id-numbers.0.type" → "id-numbers.N.type". It returns false
// when the name has no index segment.
func indexTemplateName(name string) (string, bool) {
	segments := strings.Split(name, ".")
	found := false
	for i, segment := range segments {
		if i > 0 && isIndexSegment(segment) {
			segments[i] = IndexPlaceholder
			found = true
		}
	}
	return strings.Join(segments, "."), found
}

// newTypedFlag declares a flag that holds values the way OperationCmd's typed
// flag maps do for the given API type.
func newTypedFlag(flags *pflag.FlagSet, name, apiType, usage string) {
	switch apiType {
	case "array":
		flags.StringArray(name, []string{}, usage)
	case "integer":
		flags.Int(name, -1, usage)
	case "boolean":
		flags.Bool(name, false, usage)
	default:
		flags.String(name, "", usage)
	}
}

// RegisterIndexedRequestFlags declares a hidden flag for every indexed request
// flag in args (e.g. --id-numbers.0.type) whose template (--id-numbers.N.type)
// exists on the operation command that args invoke. It must run before the
// command parses args. It never changes args or sets flag values.
func RegisterIndexedRequestFlags(root *cobra.Command, args []string) {
	cmd, _, err := root.Find(args)
	if err != nil || cmd.Parent() == nil || cmd.Parent().Annotations[cmd.Name()] != "operation" {
		return
	}

	flags := cmd.Flags()
	normalize := flags.GetNormalizeFunc()
	for _, arg := range args {
		if arg == "--" {
			return
		}
		name, isLongFlag := strings.CutPrefix(arg, "--")
		if !isLongFlag {
			continue
		}
		name, _, _ = strings.Cut(name, "=")
		name = string(normalize(flags, name))
		if flags.Lookup(name) != nil {
			continue
		}
		templateName, indexed := indexTemplateName(name)
		if !indexed {
			continue
		}
		template := flags.Lookup(templateName)
		if template == nil || len(template.Annotations[indexTemplateAnnotation]) == 0 {
			continue
		}

		newTypedFlag(flags, name, template.Annotations["apitype"][0], template.Usage)
		flag := flags.Lookup(name)
		flag.Hidden = true
		for key, values := range template.Annotations {
			if key != indexTemplateAnnotation {
				flags.SetAnnotation(name, key, values)
			}
		}
		flags.SetAnnotation(name, indexedFlagAnnotation, []string{"true"})
	}
}

// indexedArray collects array elements by index until every indexed flag has
// been applied, so that missing indexes can be reported instead of sent as null.
type indexedArray map[int]interface{}

// addJSONRequestParams sets the params of JSON flags, e.g. --id-numbers='[...]'.
func (oc *OperationCmd) addJSONRequestParams(requestParams map[string]interface{}) error {
	for flagName, raw := range oc.jsonFlags {
		if !oc.Cmd.Flags().Changed(flagName) {
			continue
		}
		value, err := parseJSONFlagValue(flagName, *raw)
		if err != nil {
			return err
		}
		if err := setRequestParam(requestParams, flagName, value); err != nil {
			return err
		}
	}
	return nil
}

// addIndexedRequestParams sets the params of indexed flags, e.g.
// --id-numbers.0.type, building arrays of objects from them.
func (oc *OperationCmd) addIndexedRequestParams(requestParams map[string]interface{}) error {
	var indexedFlags []*pflag.Flag
	var templateErr error
	oc.Cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		if !flag.Changed {
			return
		}
		if len(flag.Annotations[indexTemplateAnnotation]) > 0 && templateErr == nil {
			example := strings.Replace(flag.Name, "."+IndexPlaceholder, ".0", 1)
			templateErr = errorcategory.Errorf(errorcategory.UserInput,
				"--%s: replace %s with an array index, e.g. --%s", flag.Name, IndexPlaceholder, example)
		}
		if len(flag.Annotations[indexedFlagAnnotation]) > 0 {
			indexedFlags = append(indexedFlags, flag)
		}
	})
	if templateErr != nil {
		return templateErr
	}
	if len(indexedFlags) == 0 {
		return nil
	}

	for _, flag := range indexedFlags {
		value, err := oc.indexedFlagValue(flag)
		if err != nil {
			return err
		}
		if err := setRequestParam(requestParams, flag.Name, value); err != nil {
			return err
		}
	}
	return finalizeIndexedArrays(requestParams, "")
}

func (oc *OperationCmd) indexedFlagValue(flag *pflag.Flag) (interface{}, error) {
	flags := oc.Cmd.Flags()
	switch flag.Annotations["apitype"][0] {
	case "array":
		items, err := flags.GetStringArray(flag.Name)
		if err != nil {
			return nil, err
		}
		values := make([]interface{}, len(items))
		for i, item := range items {
			values[i] = item
		}
		return values, nil
	case "integer":
		return flags.GetInt(flag.Name)
	case "boolean":
		return flags.GetBool(flag.Name)
	case JSONParamType:
		return parseJSONFlagValue(flag.Name, flag.Value.String())
	default:
		return flag.Value.String(), nil
	}
}

func parseJSONFlagValue(flagName, raw string) (interface{}, error) {
	var value interface{}
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, errorcategory.Errorf(errorcategory.UserInput, "--%s: invalid JSON: %s", flagName, err)
	}
	return value, nil
}

// setRequestParam sets value at the param path of flagName, creating objects for
// field segments and indexedArrays for index segments.
func setRequestParam(requestParams map[string]interface{}, flagName string, value interface{}) error {
	segments := strings.Split(getParamName(flagName), ".")
	var container interface{} = requestParams
	for i, segment := range segments {
		last := i == len(segments)-1
		nextIsIndex := !last && isIndexSegment(segments[i+1])

		switch c := container.(type) {
		case map[string]interface{}:
			if last {
				c[segment] = value
				return nil
			}
			child, exists := c[segment]
			switch {
			case !exists && nextIsIndex:
				child = indexedArray{}
				c[segment] = child
			case !exists:
				child = map[string]interface{}{}
				c[segment] = child
			}
			if _, isArray := child.(indexedArray); isArray != nextIsIndex {
				return conflictingFlagsError(segments[:i+1], flagName)
			}
			if _, isObject := child.(map[string]interface{}); !nextIsIndex && !isObject {
				return conflictingFlagsError(segments[:i+1], flagName)
			}
			container = child
		case indexedArray:
			index, _ := strconv.Atoi(segment)
			if last {
				c[index] = value
				return nil
			}
			if _, exists := c[index]; !exists {
				c[index] = map[string]interface{}{}
			}
			container = c[index]
		}
	}
	return nil
}

func conflictingFlagsError(paramPath []string, flagName string) error {
	return errorcategory.Errorf(errorcategory.UserInput,
		"--%s can't be combined with --%s; set the array with either a JSON value or indexed flags",
		paramFlagName(strings.Join(paramPath, ".")), flagName)
}

// finalizeIndexedArrays replaces every indexedArray under value with a slice,
// returning an error if any array skips an index.
func finalizeIndexedArrays(value interface{}, flagPath string) error {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, child := range v {
			childPath := paramFlagName(key)
			if flagPath != "" {
				childPath = flagPath + "." + childPath
			}
			if array, ok := child.(indexedArray); ok {
				slice, err := indexedArrayToSlice(array, childPath)
				if err != nil {
					return err
				}
				v[key] = slice
				child = slice
			}
			if err := finalizeIndexedArrays(child, childPath); err != nil {
				return err
			}
		}
	case []interface{}:
		for i, child := range v {
			childPath := fmt.Sprintf("%s.%d", flagPath, i)
			if array, ok := child.(indexedArray); ok {
				slice, err := indexedArrayToSlice(array, childPath)
				if err != nil {
					return err
				}
				v[i] = slice
				child = slice
			}
			if err := finalizeIndexedArrays(child, childPath); err != nil {
				return err
			}
		}
	}
	return nil
}

func indexedArrayToSlice(array indexedArray, flagPath string) ([]interface{}, error) {
	indexes := make([]int, 0, len(array))
	for index := range array {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	for want, got := range indexes {
		if got != want {
			return nil, errorcategory.Errorf(errorcategory.UserInput,
				"--%s.%d.* is missing: array indexes must start at 0 with no gaps", flagPath, want)
		}
	}
	slice := make([]interface{}, len(indexes))
	for _, index := range indexes {
		slice[index] = array[index]
	}
	return slice, nil
}
