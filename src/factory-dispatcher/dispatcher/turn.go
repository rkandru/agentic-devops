package dispatcher

import (
	"fmt"
	"strings"
)

// firstTurn renders the message that starts a Run. Kagent prompts are static
// per agent, so everything specific to this Run travels here (spec: Turn
// messages).
func firstTurn(run Run, t Ticket, limits RunLimits) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run token: %s\n", run.Token)
	fmt.Fprintf(&b, "Repository: %s\n", t.Repo)
	fmt.Fprintf(&b, "Ticket: #%d %s\n", t.Number, t.Title)
	fmt.Fprintf(&b, "Base commit: %s\n", run.BaseCommit)
	fmt.Fprintf(&b, "Run Limits: %d minutes of active time, %d CI Rounds.\n\n",
		int(limits.ActiveTime.Minutes()), limits.CIRounds)
	fmt.Fprintf(&b, "## Ticket body\n\n%s\n", t.Body)
	if len(t.Comments) > 0 {
		b.WriteString("\n## Comments\n")
		for _, c := range t.Comments {
			fmt.Fprintf(&b, "\n### %s\n\n%s\n", c.Author, c.Body)
		}
	}
	return b.String()
}
