package accountantcopy

import (
	"bufio"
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
		return Request{}, fmt.Errorf("open PIB file %q: %w", pibsFile, err)
	}
	defer file.Close()

	pibs, err := ParsePIBs(file)
	if err != nil {
		return Request{}, fmt.Errorf("parse PIB file %q: %w", pibsFile, err)
	}
	return Request{From: from, To: to, PIBs: pibs, DryRun: dryRun}, nil
}

// ParsePIBs reads one PIB per line, retaining valid values in input order.
func ParsePIBs(r io.Reader) ([]string, error) {
	reader := bufio.NewReader(r)
	var line []byte
	var total int
	var pibs []string
	seen := make(map[string]struct{})

	processLine := func(raw []byte) error {
		if len(raw) > MaxPIBLineBytes {
			return fmt.Errorf("%w: %d bytes", ErrLineTooLong, len(raw))
		}
		value := strings.TrimSpace(string(raw))
		if value == "" || strings.HasPrefix(value, "#") {
			return nil
		}
		if !validate.PIB(value) {
			return fmt.Errorf("%w: %q", ErrInvalidPIB, value)
		}
		if _, ok := seen[value]; ok {
			return fmt.Errorf("%w: %q", ErrDuplicatePIB, value)
		}
		seen[value] = struct{}{}
		pibs = append(pibs, value)
		if len(pibs) > MaxPIBs {
			return fmt.Errorf("%w: limit is %d", ErrTooManyPIBs, MaxPIBs)
		}
		return nil
	}

	for {
		b, err := reader.ReadByte()
		if err != nil {
			if err == io.EOF {
				if len(line) > 0 {
					if err := processLine(line); err != nil {
						return nil, err
					}
				}
				if len(pibs) == 0 {
					return nil, ErrEmptyInput
				}
				return pibs, nil
			}
			return nil, fmt.Errorf("read PIB input: %w", err)
		}
		total++
		if total > MaxPIBFileBytes {
			return nil, fmt.Errorf("%w: limit is %d bytes", ErrInputTooLarge, MaxPIBFileBytes)
		}
		if b == '\n' {
			if err := processLine(line); err != nil {
				return nil, err
			}
			line = line[:0]
			continue
		}
		line = append(line, b)
		if len(line) > MaxPIBLineBytes {
			return nil, fmt.Errorf("%w: %d bytes", ErrLineTooLong, len(line))
		}
	}
}
