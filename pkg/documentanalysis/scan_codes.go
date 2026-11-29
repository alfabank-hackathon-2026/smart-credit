package documentanalysis

import (
	"regexp"
	"slices"
	"strings"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
)

func hasOCRCheck(report Report) bool {
	return slices.ContainsFunc(report.Checks, func(check Check) bool { return check.Code == ocrCheck })
}

const scanPurposeKey = "purpose"

type scanCodeLine struct {
	index int
	label string
	value string
}

// Confusions observed in Russian/English OCR of the Latin RUB token.
var possibleRubleCode = regexp.MustCompile("^[RКKР][UУОO][BВ]$")

// Only use a second reading when the same labeled field occurs exactly once in each pass.
func scanCodeLines(text string) map[string]scanCodeLine {
	fields := make(map[string]scanCodeLine)
	for i, line := range strings.Split(text, "\n") {
		label, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(label))
		switch key {
		case "цель", "цель кредита":
			key = scanPurposeKey
		case "валюта", "валюта счёта", "валюта счета":
			key = currencyKey
		default:
			continue
		}
		if _, duplicate := fields[key]; duplicate {
			fields[key] = scanCodeLine{index: -1}
			continue
		}
		fields[key] = scanCodeLine{index: i, label: label, value: strings.TrimSpace(value)}
	}
	return fields
}

func uncertainScanCodes(text string) map[string]scanCodeLine {
	fields := scanCodeLines(text)
	for key, line := range fields {
		if line.index >= 0 {
			switch key {
			case currencyKey:
				if line.value != currencyRUB && possibleRubleCode.MatchString(line.value) {
					continue
				}
			case scanPurposeKey:
				if normalized := strings.Join(strings.Fields(line.value), "_"); normalized != line.value && common.PurposeTag(normalized).Valid() {
					continue
				}
			}
		}
		delete(fields, key)
	}
	return fields
}

func reconcileScanCodes(original, alternate string, uncertain map[string]scanCodeLine) string {
	lines := strings.Split(original, "\n")
	for key, read := range scanCodeLines(alternate) {
		first, ok := uncertain[key]
		if !ok || first.index != read.index || first.label != read.label {
			continue
		}
		switch key {
		case currencyKey:
			if read.value != currencyRUB {
				continue
			}
		case scanPurposeKey:
			if read.value != strings.Join(strings.Fields(first.value), "_") {
				continue
			}
		}
		lines[first.index] = first.label + ": " + read.value
	}
	return strings.Join(lines, "\n")
}
