package accountantcopy_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"buh/internal/accountantcopy"
)

func validPIB(firstEight int) string {
	prefix := fmt.Sprintf("%08d", firstEight)
	p := 10
	for _, ch := range prefix {
		p = (p + int(ch-'0')) % 10
		if p == 0 {
			p = 10
		}
		p = (p * 2) % 11
	}
	return prefix + fmt.Sprintf("%d", (11-p)%10)
}

func pibLines(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintln(&b, validPIB(i))
	}
	return b.String()
}

func TestParsePIBsAggregatesRecoverableFindingsAndRetainsCandidates(t *testing.T) {
	input := "100000008\nnot-a-pib\n100000016\n100000008\n"
	got, err := accountantcopy.ParsePIBs(strings.NewReader(input))
	if !errors.Is(err, accountantcopy.ErrInvalidPIB) || !errors.Is(err, accountantcopy.ErrDuplicatePIB) {
		t.Fatalf("error = %v, want invalid and duplicate findings", err)
	}
	if !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("error = %v, want line contexts", err)
	}
	if want := []string{"100000008", "100000016"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("PIBs = %#v, want %#v", got, want)
	}
}

func TestLoadRequestReturnsCandidatesWithRecoverableFindings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pibs.txt")
	if err := os.WriteFile(path, []byte("bad\n"+validPIB(1)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := accountantcopy.LoadRequest("from@example.test", "to@example.test", path, true)
	if !errors.Is(err, accountantcopy.ErrInvalidPIB) {
		t.Fatalf("error = %v, want invalid PIB", err)
	}
	if !reflect.DeepEqual(got.PIBs, []string{validPIB(1)}) || !got.DryRun {
		t.Fatalf("request = %#v, want retained candidate and dry-run", got)
	}
}

func TestParsePIBsTrimsIgnoresCommentsAndPreservesOrder(t *testing.T) {
	input := "\n  # ignored\n\t100000008  \n\n 100000016\n   # also ignored\n100000024\t\n"

	got, err := accountantcopy.ParsePIBs(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParsePIBs returned error: %v", err)
	}
	want := []string{"100000008", "100000016", "100000024"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PIBs = %#v, want %#v", got, want)
	}
}

func TestParsePIBsRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name  string
		input string
		err   error
	}{
		{"empty", "\n # only comments\n", accountantcopy.ErrEmptyInput},
		{"malformed", "12345678\n", accountantcopy.ErrInvalidPIB},
		{"invalid checksum", "100000009\n", accountantcopy.ErrInvalidPIB},
		{"duplicate", "100000008\n 100000008\n", accountantcopy.ErrDuplicatePIB},
		{"line too long", strings.Repeat(" ", accountantcopy.MaxPIBLineBytes+1) + "\n", accountantcopy.ErrLineTooLong},
		{"file too large", strings.Repeat("#x\n", accountantcopy.MaxPIBFileBytes/3+1), accountantcopy.ErrInputTooLarge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := accountantcopy.ParsePIBs(strings.NewReader(tt.input))
			if !errors.Is(err, tt.err) {
				t.Fatalf("error = %v, want errors.Is(..., %v)", err, tt.err)
			}
		})
	}
}

func TestParsePIBsAcceptsLineAtMaxBytes(t *testing.T) {
	pib := validPIB(42)
	input := pib + strings.Repeat(" ", accountantcopy.MaxPIBLineBytes-len(pib))

	got, err := accountantcopy.ParsePIBs(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParsePIBs(max-length line) returned error: %v", err)
	}
	if !reflect.DeepEqual(got, []string{pib}) {
		t.Fatalf("PIBs = %#v, want %#v", got, []string{pib})
	}
}

func TestParsePIBsAcceptsFileAtMaxBytesWithCommentPadding(t *testing.T) {
	pib := validPIB(43)
	paddingBytes := accountantcopy.MaxPIBFileBytes - len(pib) - 1
	padding := strings.Repeat("#\n", paddingBytes/2)
	if paddingBytes%2 != 0 {
		padding += "#"
	}
	input := pib + "\n" + padding
	if len(input) != accountantcopy.MaxPIBFileBytes {
		t.Fatalf("test input length = %d, want %d", len(input), accountantcopy.MaxPIBFileBytes)
	}

	got, err := accountantcopy.ParsePIBs(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParsePIBs(max-length file) returned error: %v", err)
	}
	if !reflect.DeepEqual(got, []string{pib}) {
		t.Fatalf("PIBs = %#v, want %#v", got, []string{pib})
	}
}

func TestParsePIBsAcceptsMaxPIBs(t *testing.T) {
	got, err := accountantcopy.ParsePIBs(strings.NewReader(pibLines(accountantcopy.MaxPIBs)))
	if err != nil {
		t.Fatalf("ParsePIBs(max) returned error: %v", err)
	}
	if len(got) != accountantcopy.MaxPIBs {
		t.Fatalf("got %d PIBs, want %d", len(got), accountantcopy.MaxPIBs)
	}
	if got[0] != validPIB(0) || got[len(got)-1] != validPIB(accountantcopy.MaxPIBs-1) {
		t.Fatalf("boundary order = %q, %q", got[0], got[len(got)-1])
	}
}

func TestParsePIBsRejectsMoreThanMaxPIBs(t *testing.T) {
	_, err := accountantcopy.ParsePIBs(strings.NewReader(pibLines(accountantcopy.MaxPIBs + 1)))
	if !errors.Is(err, accountantcopy.ErrTooManyPIBs) {
		t.Fatalf("error = %v, want errors.Is(..., ErrTooManyPIBs)", err)
	}
}

func TestParsePIBsHardLimitRetainsOnlyFirstMaxPIBs(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		findings []error
	}{
		{name: "valid", input: pibLines(accountantcopy.MaxPIBs + 1)},
		{
			name:     "earlier_invalid_and_duplicate",
			input:    "not-a-pib\n" + validPIB(0) + "\n" + pibLines(accountantcopy.MaxPIBs+1),
			findings: []error{accountantcopy.ErrInvalidPIB, accountantcopy.ErrDuplicatePIB},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := accountantcopy.ParsePIBs(strings.NewReader(tt.input))
			if err == nil {
				t.Fatal("ParsePIBs accepted more than the hard PIB limit")
			}
			for _, want := range append(tt.findings, accountantcopy.ErrTooManyPIBs) {
				if !errors.Is(err, want) {
					t.Errorf("error = %v, want preserved errors.Is(..., %v)", err, want)
				}
			}
			if len(got) != accountantcopy.MaxPIBs {
				t.Errorf("retained %d PIBs, want exactly the first %d without the over-limit candidate", len(got), accountantcopy.MaxPIBs)
			}
			for i := 0; i < len(got) && i < accountantcopy.MaxPIBs; i++ {
				if want := validPIB(i); got[i] != want {
					t.Errorf("retained PIB %d = %q, want %q in input order", i+1, got[i], want)
				}
			}
			if message := strings.ToLower(err.Error()); !strings.Contains(message, "stopped") && !strings.Contains(message, "incomplete") {
				t.Errorf("error = %v, want explicit stopped/incomplete diagnostic", err)
			}
		})
	}
}

func TestLoadRequestMissingFileReturnsNotExist(t *testing.T) {
	got, err := accountantcopy.LoadRequest("from", "to", filepath.Join(t.TempDir(), "missing.txt"), true)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want errors.Is(..., os.ErrNotExist)", err)
	}
	if !reflect.DeepEqual(got, accountantcopy.Request{}) {
		t.Errorf("request = %#v, want zero request without candidates after file-open failure", got)
	}
	if message := strings.ToLower(err.Error()); !strings.Contains(message, "stopped") && !strings.Contains(message, "incomplete") {
		t.Errorf("error = %v, want explicit stopped/incomplete diagnostic", err)
	}
}

func TestLoadRequestPreservesRequestFieldsAndPIBOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pibs.txt")
	if err := os.WriteFile(path, []byte(validPIB(2)+"\n"+validPIB(1)+"\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := accountantcopy.LoadRequest("source@example.test", "target@example.test", path, true)
	if err != nil {
		t.Fatalf("LoadRequest returned error: %v", err)
	}
	want := accountantcopy.Request{
		From:   "source@example.test",
		To:     "target@example.test",
		PIBs:   []string{validPIB(2), validPIB(1)},
		DryRun: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("request = %#v, want %#v", got, want)
	}
}
