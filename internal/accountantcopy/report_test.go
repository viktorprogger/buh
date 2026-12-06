package accountantcopy_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"buh/internal/accountantcopy"
)

func TestFormatPlanAndReportAreDeterministicAndSemantic(t *testing.T) {
	firstPIB := "100000008"
	secondPIB := "100000016"
	counts := accountantcopy.Counts{
		Profiles:      11,
		Slips:         12,
		Books:         13,
		Entries:       14,
		History:       15,
		OmittedMerges: 16,
	}
	plan := accountantcopy.Plan{
		From: "source@example.test",
		To:   "target@example.test",
		Items: []accountantcopy.PlanItem{
			{PIB: firstPIB, SourceName: "First", Counts: counts, PairingCleared: true},
			{PIB: secondPIB, SourceName: "Second", Counts: counts, PairingCleared: true},
		},
		Counts:         counts,
		PairingCleared: true,
	}
	report := accountantcopy.Report{
		Status:         accountantcopy.StatusCommitted,
		From:           plan.From,
		To:             plan.To,
		Items:          plan.Items,
		Counts:         plan.Counts,
		PairingCleared: true,
		Committed:      true,
	}

	planOutput := accountantcopy.FormatPlan(plan)
	if planOutput != accountantcopy.FormatPlan(plan) {
		t.Fatal("FormatPlan output changed between identical calls")
	}
	reportOutput := accountantcopy.FormatReport(report)
	if reportOutput != accountantcopy.FormatReport(report) {
		t.Fatal("FormatReport output changed between identical calls")
	}
	assertRenderedOperation(t, planOutput, accountantcopy.StatusPlanned, firstPIB, secondPIB, counts)
	assertRenderedOperation(t, reportOutput, accountantcopy.StatusCommitted, firstPIB, secondPIB, counts)
}

func assertRenderedOperation(t *testing.T, output, status, firstPIB, secondPIB string, counts accountantcopy.Counts) {
	t.Helper()
	for _, want := range []string{"source@example.test", "target@example.test", status, firstPIB, secondPIB, "pairing", "cleared", "history", "omitted"} {
		if !strings.Contains(strings.ToLower(output), strings.ToLower(want)) {
			t.Errorf("rendered output %q does not contain %q", output, want)
		}
	}
	if strings.Index(output, firstPIB) >= strings.Index(output, secondPIB) {
		t.Errorf("PIBs are not rendered in input order: %q", output)
	}
	for _, count := range []int{counts.Profiles, counts.Slips, counts.Books, counts.Entries, counts.History, counts.OmittedMerges} {
		if !strings.Contains(output, fmt.Sprint(count)) {
			t.Errorf("rendered output %q does not contain count %d", output, count)
		}
	}
}

func TestPlanAndReportContractsExposeCountsPairingHistoryAndStatuses(t *testing.T) {
	var zeroPlan accountantcopy.Plan
	var zeroReport accountantcopy.Report
	if !reflect.DeepEqual(zeroPlan, accountantcopy.Plan{}) {
		t.Fatalf("zero plan changed: %#v", zeroPlan)
	}
	if !reflect.DeepEqual(zeroReport, accountantcopy.Report{}) {
		t.Fatalf("zero report changed: %#v", zeroReport)
	}

	counts := accountantcopy.Counts{
		Profiles:      1,
		Slips:         2,
		Books:         3,
		Entries:       4,
		History:       5,
		OmittedMerges: 6,
	}
	item := accountantcopy.PlanItem{
		PIB:            "100000008",
		SourceName:     "Example entrepreneur",
		Counts:         counts,
		PairingCleared: true,
	}
	plan := accountantcopy.Plan{
		From:           "source@example.test",
		To:             "target@example.test",
		Items:          []accountantcopy.PlanItem{item},
		Counts:         counts,
		PairingCleared: true,
	}
	report := accountantcopy.Report{
		Status:         accountantcopy.StatusCommitted,
		From:           plan.From,
		To:             plan.To,
		Items:          plan.Items,
		Counts:         plan.Counts,
		PairingCleared: plan.PairingCleared,
		Committed:      true,
	}

	if report.Status != accountantcopy.StatusCommitted {
		t.Fatalf("status = %q, want %q", report.Status, accountantcopy.StatusCommitted)
	}
	if report.Counts != counts || report.Items[0].Counts != counts {
		t.Fatalf("populated counts were not retained: %#v", report)
	}
	if !report.PairingCleared || !report.Items[0].PairingCleared {
		t.Fatal("pairing-cleared indication was not retained")
	}
	if report.Committed != true || report.RolledBack {
		t.Fatalf("commit indicators = committed:%v rolled-back:%v", report.Committed, report.RolledBack)
	}

	copiedHistory := accountantcopy.Report{Status: accountantcopy.StatusPlanned, Counts: accountantcopy.Counts{History: 7}}
	if copiedHistory.Counts.History != 7 || copiedHistory.Counts.OmittedMerges != 0 {
		t.Fatalf("history/omitted merge contract mismatch: %#v", copiedHistory.Counts)
	}
	statuses := []string{accountantcopy.StatusPlanned, accountantcopy.StatusCommitted, accountantcopy.StatusRolledBack}
	seen := map[string]bool{}
	for _, status := range statuses {
		if status == "" || seen[status] {
			t.Fatalf("status values must be non-empty and distinct: %#v", statuses)
		}
		seen[status] = true
	}
}
