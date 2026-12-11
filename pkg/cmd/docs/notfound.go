package docs

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/stripe/stripe-cli/pkg/ansi"
	"github.com/stripe/stripe-cli/pkg/docs/llama"
	"github.com/stripe/stripe-cli/pkg/useragent"
)

// PageNotFoundError indicates the requested docs page doesn't exist. The
// command has already explained this to the user, so callers shouldn't print
// it again.
type PageNotFoundError struct {
	cause error
}

func (e *PageNotFoundError) Error() string {
	return fmt.Sprintf("fetching page: %v", e.cause)
}

func (e *PageNotFoundError) Unwrap() error {
	return e.cause
}

// isNotFound reports whether err carries an HTTP 404 status.
func isNotFound(err error) bool {
	var statusErr interface{ HTTPStatusCode() int }
	return errors.As(err, &statusErr) && statusErr.HTTPStatusCode() == http.StatusNotFound
}

// bubbleTop is how many rows down the llama's face the speech bubble starts,
// so that its tail points at the llama's mouth.
const bubbleTop = 3

// printNotFound has the llama tell the user, in a speech bubble, that page
// doesn't exist. AI agents get the message as a plain string instead.
func (r *RootCommand) printNotFound(cmd *cobra.Command, page string) {
	w := cmd.ErrOrStderr()
	if useragent.DetectAIAgent(os.Getenv) != "" {
		_, _ = fmt.Fprintln(w, "Page not found, try `stripe docs search`.")
		return
	}
	_, _ = fmt.Fprintln(w, r.renderNotFound(page, r.useColor(w)))
}

func (r *RootCommand) renderNotFound(page string, color bool) string {
	const search = "stripe docs search"

	bubble := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1)
	pageText := "'" + page + "'"
	cmdText := "`" + search + "`"
	llamaArt := llama.Art()
	if color {
		s := r.styles()
		bubble = bubble.BorderForeground(s.Muted.GetForeground())
		pageText = s.Title.Render(page)
		cmdText = s.Title.Render(search)
		llamaArt = s.Spinner.Render(llamaArt)
	}
	body := strings.Split(bubble.Render(fmt.Sprintf("I couldn't find page %s,\nmaybe try %s?", pageText, cmdText)), "\n")

	// The tail sits beside the bubble's last line of text, one row above its
	// bottom border, and joins the border there.
	bubbleRows := len(body)
	body[bubbleRows-2] = strings.Replace(body[bubbleRows-2], "│", "┤", 1)
	tail := make([]string, bubbleTop+bubbleRows)
	for i := range tail {
		tail[i] = "  "
	}
	tail[bubbleTop+bubbleRows-2] = " ─"
	tailCol := strings.Join(tail, "\n")
	if color {
		tailCol = lipgloss.NewStyle().Foreground(r.styles().Muted.GetForeground()).Render(tailCol)
	}

	out := lipgloss.JoinHorizontal(lipgloss.Top,
		llamaArt,
		tailCol,
		strings.Repeat("\n", bubbleTop)+strings.Join(body, "\n"),
	)
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.Join(lines, "\n")
}

// useColor reports whether output to w should be colored: not when color is
// turned off, when an AI agent is running the CLI (unless color is forced on),
// or when w isn't a color terminal.
func (r *RootCommand) useColor(w io.Writer) bool {
	switch r.color() {
	case colorValueOff:
		return false
	case "on":
		return true
	}
	return useragent.DetectAIAgent(os.Getenv) == "" && ansi.ColorsEnabled(w)
}
