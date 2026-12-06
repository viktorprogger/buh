package accountantcopy

import (
	"fmt"
	"strings"
)

func formatCounts(c Counts) string {
	return fmt.Sprintf("profiles=%d slips=%d books=%d entries=%d history=%d omitted-merges=%d",
		c.Profiles, c.Slips, c.Books, c.Entries, c.History, c.OmittedMerges)
}

func formatItems(items []PlanItem) string {
	var b strings.Builder
	for i, item := range items {
		fmt.Fprintf(&b, "  %d. PIB %s", i+1, item.PIB)
		if item.SourceName != "" {
			fmt.Fprintf(&b, " (%s)", item.SourceName)
		}
		fmt.Fprintf(&b, ": %s; pairing-cleared=%t\n", formatCounts(item.Counts), item.PairingCleared)
	}
	return b.String()
}

// FormatPlan renders a stable, human-readable read-only operation plan.
func FormatPlan(plan Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Accountant copy plan\nsource: %s\ntarget: %s\nstatus: %s\npairing: cleared=%t\ncounts: %s\nitems:\n",
		plan.From, plan.To, StatusPlanned, plan.PairingCleared, formatCounts(plan.Counts))
	b.WriteString(formatItems(plan.Items))
	return b.String()
}

// FormatReport renders a stable, human-readable operation outcome.
func FormatReport(report Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Accountant copy report\nsource: %s\ntarget: %s\nstatus: %s\ncommitted: %t\nrolled-back: %t\npairing: cleared=%t\ncounts: %s\nitems:\n",
		report.From, report.To, report.Status, report.Committed, report.RolledBack,
		report.PairingCleared, formatCounts(report.Counts))
	b.WriteString(formatItems(report.Items))
	return b.String()
}
