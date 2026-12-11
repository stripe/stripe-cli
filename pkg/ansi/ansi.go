// Package ansi provides helpers for terminal color and formatting.
package ansi

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/briandowns/spinner"
	"github.com/logrusorgru/aurora/v4"
	"github.com/tidwall/pretty"
	"golang.org/x/term"
)

var darkTerminalStyle = &pretty.Style{
	Key:    [2]string{"\x1B[34m", "\x1B[0m"},
	String: [2]string{"\x1B[30m", "\x1B[0m"},
	Number: [2]string{"\x1B[94m", "\x1B[0m"},
	True:   [2]string{"\x1B[35m", "\x1B[0m"},
	False:  [2]string{"\x1B[35m", "\x1B[0m"},
	Null:   [2]string{"\x1B[31m", "\x1B[0m"},
}

//
// Public variables
//

// ForceColors forces the use of colors and other ANSI sequences.
var ForceColors = false

// DisableColors disables all colors and other ANSI sequences.
var DisableColors = false

// EnvironmentOverrideColors overs coloring based on `CLICOLOR` and
// `CLICOLOR_FORCE`. Cf. https://bixense.com/clicolors/
var EnvironmentOverrideColors = true

// HostStdoutIsTerminal enables color on stdout output when this package is used in a plugin.
var HostStdoutIsTerminal = true

// HostStderrIsTerminal enables color on stderr output when this package is used in a plugin.
var HostStderrIsTerminal = true

//
// Public functions
//

// Bold returns bolded text if the writer supports colors
func Bold(text string) string {
	color := Color(os.Stdout)
	return color.Sprintf(color.Bold(text))
}

// Command formats a CLI command suggested to the user (e.g. "stripe login")
// for display on w: bold when w supports colors, wrapped in backticks
// otherwise so the command stays delimited in piped output, logs, and agent
// transcripts.
//
// Use this for human-facing output. Error messages should embed suggested
// commands in plain backticks instead, since errors may be rendered as JSON or
// consumed by non-terminal callers.
func Command(cmd string, w io.Writer) string {
	if shouldUseColors(w) {
		return Color(w).Sprintf(Color(w).Bold(cmd))
	}
	return "`" + cmd + "`"
}

// purpleIndex is the closest 8-bit terminal color (#875fff) to #746cff.
const purpleIndex = 99

// Purple returns purple text if the writer supports colors.
func Purple(text string) string {
	color := Color(os.Stdout)
	return color.Sprintf(color.Index(purpleIndex, text))
}

// Color returns an *aurora.Aurora instance with colors enabled or disabled
// depending on whether the writer supports colors.
func Color(w io.Writer) *aurora.Aurora {
	return aurora.New(aurora.WithColors(shouldUseColors(w)))
}

// ColorsEnabled reports whether ANSI color output should be used for the
// given writer, respecting ForceColors, DisableColors, CLICOLOR, and TTY state.
func ColorsEnabled(w io.Writer) bool {
	return shouldUseColors(w)
}

// ColorizeJSON returns a colorized version of the input JSON, if the writer
// supports colors.
func ColorizeJSON(json string, darkStyle bool, w io.Writer) string {
	if !shouldUseColors(w) {
		return json
	}

	style := (*pretty.Style)(nil)
	if darkStyle {
		style = darkTerminalStyle
	}

	return string(pretty.Color(pretty.Pretty([]byte(json)), style))
}

// ColorizeStatus returns a colorized number for HTTP status code
func ColorizeStatus(status int) aurora.Value {
	color := Color(os.Stdout)

	switch {
	case status >= 500:
		return color.Red(status).Bold()
	case status >= 300:
		return color.Yellow(status).Bold()
	default:
		return color.Green(status).Bold()
	}
}

// Faint returns slightly offset color text if the writer supports it
func Faint(text string) string {
	color := Color(os.Stdout)
	return color.Sprintf(color.Faint(text))
}

// Italic returns italicized text if the writer supports it.
func Italic(text string) string {
	color := Color(os.Stdout)
	return color.Sprintf(color.Italic(text))
}

// Linkify returns an ANSI escape sequence with an hyperlink, if the writer
// supports colors.
func Linkify(text, url string, w io.Writer) string {
	if !shouldUseColors(w) {
		return text
	}

	// See https://gist.github.com/egmontkob/eb114294efbcd5adb1944c9f3cb5feda
	// for more information about this escape sequence.
	return fmt.Sprintf("\x1b]8;;%s\x1b\\%s\x1b]8;;\x1b\\", url, text)
}

type charset = []string

func getCharset() charset {
	// See https://github.com/briandowns/spinner#available-character-sets for
	// list of available charsets
	if runtime.GOOS == "windows" {
		// Less fancy, but uses ASCII characters so works with Windows default
		// console.
		return spinner.CharSets[8]
	}
	return spinner.CharSets[11]
}

const duration = time.Duration(100) * time.Millisecond

// StartNewSpinner starts a new spinner with the given message. If the writer is not
// a terminal or doesn't support colors, it simply prints the message.
func StartNewSpinner(msg string, w io.Writer) *spinner.Spinner {
	return startNewSpinner(msg, w, false)
}

// StartNewTransientSpinner animates on terminals without leaving progress lines
// in redirected output or when colors are disabled.
func StartNewTransientSpinner(msg string, w io.Writer) *spinner.Spinner {
	return startNewSpinner(msg, w, true)
}

func startNewSpinner(msg string, w io.Writer, transient bool) *spinner.Spinner {
	if !isTerminal(w) || !shouldUseColors(w) {
		if !transient {
			fmt.Fprintln(w, msg)
		}
		return nil
	}

	s := spinner.New(getCharset(), duration, spinner.WithHiddenCursor(false))
	s.Writer = w

	if msg != "" {
		s.Suffix = " " + msg
	}

	s.Start()

	return s
}

// StartSpinner updates an existing spinner's message, and starts it if it was stopped
func StartSpinner(s *spinner.Spinner, msg string, w io.Writer) {
	if s == nil {
		fmt.Fprintln(w, msg)
		return
	}
	if msg != "" {
		s.Suffix = " " + msg
	}
	if !s.Active() {
		s.Start()
	}
}

// StopSpinner stops a spinner with the given message. If the writer is not
// a terminal or doesn't support colors, it simply prints the message.
func StopSpinner(s *spinner.Spinner, msg string, w io.Writer) {
	if !isTerminal(w) || !shouldUseColors(w) {
		fmt.Fprintln(w, msg)
		return
	}

	if msg != "" {
		s.FinalMSG = "> " + msg + "\n"
	}

	s.Stop()
}

// ClearLine erases the current line and returns the cursor to its start, if
// the writer is a terminal that supports it. Useful for erasing a stray ^C
// the terminal driver echoed on interrupt before printing a replacement
// message. It's a no-op otherwise.
func ClearLine(w io.Writer) {
	if !isTerminal(w) || !shouldUseColors(w) {
		return
	}
	fmt.Fprint(w, "\r\x1b[K")
}

// StrikeThrough returns struck though text if the writer supports colors
func StrikeThrough(text string) string {
	color := Color(os.Stdout)
	return color.Sprintf(color.StrikeThrough(text))
}

//
// Private functions
//

func isTerminal(w io.Writer) bool {
	switch v := w.(type) {
	case *os.File:
		return term.IsTerminal(int(v.Fd()))
	default:
		return false
	}
}

func isPlugin() bool {
	_, isSet := os.LookupEnv("CLIPLUGIN")
	return isSet
}

// isHostTerminal returns true if called by a plugin and
// the host's stdout/stderr stream has not been piped or redirected
func isHostTerminal(w io.Writer) bool {
	if !isPlugin() {
		return false
	}

	v, ok := w.(*os.File)
	if !ok {
		return false
	}

	switch v.Fd() {
	case os.Stdout.Fd():
		return HostStdoutIsTerminal
	case os.Stderr.Fd():
		return HostStderrIsTerminal
	default:
		return false
	}
}

func shouldUseColors(w io.Writer) bool {
	useColors := ForceColors || isTerminal(w) || isHostTerminal(w)

	if EnvironmentOverrideColors {
		force, ok := os.LookupEnv("CLICOLOR_FORCE")

		switch {
		case ok && force != "0":
			useColors = true
		case ok && force == "0":
			useColors = false
		case os.Getenv("CLICOLOR") == "0":
			useColors = false
		}
	}

	return useColors && !DisableColors
}
