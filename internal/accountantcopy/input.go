package accountantcopy

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"buh/internal/validate"
)

// LoadRequest opens and parses the operator's PIB file without applying any
// database or account validation.
func LoadRequest(from, to, pibsFile string, dryRun bool) (Request, error) {
	file, err := os.Open(pibsFile)
	if err != nil {
		return Request{}, fmt.Errorf("open PIB file %q: %w; validation stopped/incomplete", pibsFile, err)
	}
	defer file.Close()

	pibs, err := ParsePIBs(file)
	req := Request{From: from, To: to, PIBs: pibs, DryRun: dryRun}
	if err != nil {
		return req, fmt.Errorf("parse PIB file %q: %w", pibsFile, err)
	}
	return req, nil
}

// ParsePIBs reads one PIB per line, retaining valid values in input order.
func ParsePIBs(r io.Reader) ([]string, error) {
	reader := bufio.NewReader(r)
	var line []byte
	var total int
	var pibs []string
	seen := make(map[string]struct{})

	var findings []error
	lineNo := 0
	processLine := func(raw []byte) error {
		lineNo++
		if len(raw) > MaxPIBLineBytes {
			return fmt.Errorf("line %d (%q): %w: %d bytes; validation stopped/incomplete", lineNo, string(raw), ErrLineTooLong, len(raw))
		}
		value := strings.TrimSpace(string(raw))
		if value == "" || strings.HasPrefix(value, "#") {
			return nil
		}
		if !validate.PIB(value) {
			findings = append(findings, fmt.Errorf("line %d (%q): %w", lineNo, value, ErrInvalidPIB))
			return nil
		}
		if _, ok := seen[value]; ok {
			findings = append(findings, fmt.Errorf("line %d (%q): %w", lineNo, value, ErrDuplicatePIB))
			return nil
		}
		if len(pibs) == MaxPIBs {
			return fmt.Errorf("line %d (%q): %w: limit is %d; validation stopped/incomplete", lineNo, value, ErrTooManyPIBs, MaxPIBs)
		}
		seen[value] = struct{}{}
		pibs = append(pibs, value)
		return nil
	}
	finish := func(fatal error) ([]string, error) {
		if fatal != nil {
			findings = append(findings, fatal)
		}
		if len(pibs) == 0 && len(findings) == 0 {
			findings = append(findings, ErrEmptyInput)
		}
		if len(findings) != 0 {
			return pibs, errors.Join(findings...)
		}
		return pibs, nil
	}

	for {
		b, err := reader.ReadByte()
		if err != nil {
			if err == io.EOF {
				if len(line) > 0 {
					if err := processLine(line); err != nil {
						return finish(err)
					}
				}
				return finish(nil)
			}
			return finish(fmt.Errorf("read PIB input: %w; validation stopped/incomplete", err))
		}
		total++
		if total > MaxPIBFileBytes {
			return finish(fmt.Errorf("%w: limit is %d bytes; validation stopped/incomplete", ErrInputTooLarge, MaxPIBFileBytes))
		}
		if b == '\n' {
			if err := processLine(line); err != nil {
				return finish(err)
			}
			line = line[:0]
			continue
		}
		line = append(line, b)
		if len(line) > MaxPIBLineBytes {
			return finish(fmt.Errorf("line %d: %w: %d bytes; validation stopped/incomplete", lineNo+1, ErrLineTooLong, len(line)))
		}
	}
}
