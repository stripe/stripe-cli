package resource

import (
	"strings"

	"github.com/spf13/pflag"
)

// normalizeOperationFlag accepts bracket nesting and underscore aliases for
// generated top-level API parameters, preserving existing dotted flag semantics.
func normalizeOperationFlag(flags *pflag.FlagSet, name string) pflag.NormalizedName {
	if strings.Contains(name, "[") {
		name = bracketFlagToGeneratedName(name)
	} else if strings.Contains(name, "_") && !strings.Contains(name, ".") {
		canonical := strings.ReplaceAll(name, "_", "-")
		if flag := flags.Lookup(canonical); flag != nil && len(flag.Annotations["request"]) > 0 {
			name = canonical
		}
	}
	return pflag.NormalizedName(name)
}

func bracketFlagToGeneratedName(name string) string {
	dotted := strings.ReplaceAll(strings.ReplaceAll(name, "[", "."), "]", "")
	return strings.ReplaceAll(dotted, "_", "-")
}
