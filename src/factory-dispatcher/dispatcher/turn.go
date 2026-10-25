package dispatcher

import (
	"fmt"
	"strings"
)

// firstTurn renders the message that starts a Run. Kagent prompts are static
// per agent, so everything specific to this Run travels here (spec: Turn
// messages).
func firstTurn(run Run, t Ticket, limits RunLimits, c Contract) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run token: %s\n", run.Token)
	fmt.Fprintf(&b, "Repository: %s\n", t.Repo)
	fmt.Fprintf(&b, "Ticket: #%d %s\n", t.Number, t.Title)
	fmt.Fprintf(&b, "Base commit: %s\n", run.BaseCommit)
	fmt.Fprintf(&b, "Run Limits: %d minutes of active time, %d CI Rounds.\n\n",
		int(limits.ActiveTime.Minutes()), limits.CIRounds)
	writeCommands(&b, "Setup commands (run once after cloning)", c.Setup)
	writeCommands(&b, "Checks (run and pass these before submitting)", c.Checks)
	fmt.Fprintf(&b, "## Ticket body\n\n%s\n", t.Body)
	if len(t.Comments) > 0 {
		b.WriteString("\n## Comments\n")
		for _, c := range t.Comments {
			fmt.Fprintf(&b, "\n### %s\n\n%s\n", c.Author, c.Body)
		}
	}
	return b.String()
}

func writeCommands(b *strings.Builder, heading string, commands []string) {
	if len(commands) == 0 {
		return
	}
	fmt.Fprintf(b, "%s:\n", heading)
	for _, c := range commands {
		fmt.Fprintf(b, "- `%s`\n", c)
	}
	b.WriteString("\n")
}

// ciRoundTurn renders the Turn that sends failing required checks back to the
// Coder in the Run's existing Session.
func ciRoundTurn(run Run, round, limit int, failing []CheckResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run token: %s\n", run.Token)
	fmt.Fprintf(&b, "CI Round %d of %d: required checks failed on the pull request.\n", round, limit)
	fmt.Fprintf(&b, "Base commit: %s\n\n", run.BaseCommit)
	b.WriteString("Diagnose the failures below, fix them, run the Factory Contract checks, then call submit_changes with all your commits since the base commit and report_result again.\n")
	for _, f := range failing {
		fmt.Fprintf(&b, "\n## Failing check: %s\n\n```\n%s\n```\n", f.Name, strings.TrimRight(f.LogTail, "\n"))
	}
	return b.String()
}
