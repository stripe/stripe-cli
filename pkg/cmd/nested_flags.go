package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
)

// flagErrorWithNestedAPIHint wraps unknown-flag errors so a dotted API field
// path (the usual guess from API docs, e.g. --result_options.compress_file)
// points at the dedicated CLI flag and/or the accepted bracket form.
func flagErrorWithNestedAPIHint(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}

	// Cobra parses flags on the deepest command it found, so a mistyped or
	// missing subcommand followed by flags reports the flag instead. Report
	// the subcommand, which is the real problem.
	if unknownErr := checkUnknownSubcommand(cmd); unknownErr != nil {
		return unknownErr
	}

	flagName, ok := unknownLongFlagName(err.Error())
	if !ok {
		return err
	}

	hint := nestedAPIFieldHint(cmd, flagName)
	if hint == "" {
		return err
	}

	return errorcategory.UserInputErrorf("%s\n%s", err.Error(), hint)
}

// unknownSubcommandError reports a subcommand that doesn't exist below a
// command that only groups subcommands, e.g. "stripe preview v2 tax manual_rules".
type unknownSubcommandError struct {
	message string
}

func (e *unknownSubcommandError) Error() string { return e.message }

// checkUnknownSubcommand returns an unknownSubcommandError when cmd only groups
// subcommands and the first positional argument parsed before the flag error
// names none of them.
func checkUnknownSubcommand(cmd *cobra.Command) error {
	if cmd == nil || cmd.Runnable() || !cmd.HasSubCommands() {
		return nil
	}
	args := cmd.Flags().Args()
	if len(args) == 0 {
		return nil
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2 // Cobra's default, which it sets only while executing
	}
	if suggestions := cmd.SuggestionsFor(args[0]); len(suggestions) > 0 {
		msg += "\n\nDid you mean this?\n\t" + strings.Join(suggestions, "\n\t")
	}
	msg += fmt.Sprintf("\n\nRun '%s --help' for usage.", cmd.CommandPath())
	return errorcategory.With(&unknownSubcommandError{message: msg}, errorcategory.UserInput)
}

func unknownLongFlagName(message string) (string, bool) {
	const prefix = "unknown flag: --"
	if !strings.HasPrefix(message, prefix) {
		return "", false
	}
	name := strings.TrimSpace(strings.TrimPrefix(message, prefix))
	if name == "" || strings.Contains(name, "[") {
		return "", false
	}
	return name, true
}

func nestedAPIFieldHint(cmd *cobra.Command, flagName string) string {
	if !strings.Contains(flagName, ".") {
		return ""
	}

	// v2 request bodies have no bracket form: fields without a flag go in --data.
	raw := "--" + dottedAPIFieldToBracketFlag(flagName) + "=value"
	if isV2Command(cmd) {
		raw = "--data='" + dottedAPIFieldToJSON(flagName) + "'"
	}
	lastSegment := flagName[strings.LastIndex(flagName, ".")+1:]
	lastKebab := strings.ReplaceAll(lastSegment, "_", "-")
	hyphenDot := strings.ReplaceAll(flagName, "_", "-")

	var dedicated []string
	if hasLocalFlag(cmd, lastKebab) {
		dedicated = append(dedicated, "--"+lastKebab)
	}
	if hyphenDot != lastKebab && hyphenDot != flagName && hasLocalFlag(cmd, hyphenDot) {
		dedicated = append(dedicated, "--"+hyphenDot)
	}

	if len(dedicated) > 0 {
		return "Nested API fields are not dotted flags. Use " + strings.Join(dedicated, " or ") +
			", or the raw form " + raw + "."
	}

	if isV2Command(cmd) {
		return "This command has no --" + flagName + " flag. Set the field with " + raw + "."
	}
	return "Nested API fields use bracket notation, e.g. " + raw + " — not dotted --" + flagName + "."
}

// isV2Command reports whether cmd is under a v2 namespace, e.g.
// "stripe v2 core accounts create" or "stripe preview v2 ...".
func isV2Command(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "v2" {
			return true
		}
	}
	return false
}

// dottedAPIFieldToJSON converts a dotted flag name to a JSON body example,
// e.g. "location.country" → {"location":{"country":"value"}}.
func dottedAPIFieldToJSON(name string) string {
	parts := strings.Split(strings.ReplaceAll(name, "-", "_"), ".")
	out := `"value"`
	for i := len(parts) - 1; i >= 0; i-- {
		out = fmt.Sprintf(`{%q:%s}`, parts[i], out)
	}
	return out
}

func dottedAPIFieldToBracketFlag(name string) string {
	parts := strings.Split(name, ".")
	if len(parts) < 2 {
		return name
	}
	out := parts[0]
	for _, part := range parts[1:] {
		out += "[" + part + "]"
	}
	return out
}

func hasLocalFlag(cmd *cobra.Command, name string) bool {
	if cmd == nil || name == "" {
		return false
	}
	flag := cmd.Flags().Lookup(name)
	return flag != nil && !flag.Hidden
}
