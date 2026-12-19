package enrich

import (
	"regexp"
	"strings"
)

// Reference number patterns used by RBI and SEBI.
var refPatterns = []*regexp.Regexp{
	// RBI circular numbers: RBI/2026-27/338, RBI/DOR/2025-26/296, RBI/FED/2017-18/60
	regexp.MustCompile(`\bRBI/(?:[A-Z]{2,6}/)?\d{4}-\d{2,4}/\d{1,4}\b`),
	// RBI department references: DOR.LIC.REC.No.282/07-01-000/2026-27,
	// DPSS.CO.AD.No.724/02.27.005/2020-21, FMRD.DIRD.03/14.01.001/2018-19
	// (prefixes are sometimes mixed case: DoS.CO.PPG.66/11.01.005/2026-27)
	regexp.MustCompile(`\b[A-Z][A-Za-z]{1,7}(?:\.[A-Za-z0-9()&]{1,12}){1,6}\.?\s?(?:No\.?\s?)?\d{1,5}/[0-9A-Za-z.\-]{2,20}/\d{4}-\d{2,4}\b`),
	// SEBI: SEBI/HO/MRD/MRD-PoD-1/P/CIR/2024/123, SEBI/HO/IMD/DF2/CIR/P/2019/17
	regexp.MustCompile(`\bSEBI/HO/[A-Za-z0-9()_.\-]+(?:/[A-Za-z0-9()_.\-]+){1,7}/\d{4}/\d{1,5}\b`),
	// New SEBI style: HO/38/14/(8)2026-MIRSD-POD/I/28230/2026
	regexp.MustCompile(`\bHO/\d{1,4}/\d{1,4}/\(\d+\)\d{4}-[A-Z]+(?:-[A-Z0-9]+)*(?:/[A-Z0-9]+)+/\d{4}\b`),
	// Older SEBI: CIR/MRD/DP/12/2015, CIR/IMD/DF/21/2012, MRD/DoP/SE/Cir-14/2008
	regexp.MustCompile(`\b(?:SEBI/)?(?:CIR|MRD|IMD|CFD|MIRSD|DNPD|ISD|IMD)/[A-Za-z0-9()\-]+(?:/[A-Za-z0-9()\-]+){1,5}/\d{4}\b`),
	// Gazette notification numbers: SEBI/LAD-NRO/GN/2024/193, G.S.R. 123(E)
	regexp.MustCompile(`\bSEBI/LAD-NRO/GN/\d{4}(?:-\d{2})?/\d{1,4}\b`),
	regexp.MustCompile(`\b[GS]\.\s?[SO]\.\s?R\.\s?\d{1,5}\s?\(E\)`),
}

// RefSpan is a reference number found in text, with its position.
type RefSpan struct {
	Ref        string // normalised
	Start, End int
}

// FindRefSpans returns every reference number in s with its position, in order.
func FindRefSpans(s string) []RefSpan {
	var spans []RefSpan
	overlaps := func(a, b int) bool {
		for _, sp := range spans {
			if a < sp.End && b > sp.Start {
				return true
			}
		}
		return false
	}
	for _, re := range refPatterns {
		for _, m := range re.FindAllStringIndex(s, -1) {
			if overlaps(m[0], m[1]) {
				continue
			}
			if r := NormalizeRef(s[m[0]:m[1]]); r != "" {
				spans = append(spans, RefSpan{Ref: r, Start: m[0], End: m[1]})
			}
		}
	}
	for i := 1; i < len(spans); i++ {
		for j := i; j > 0 && spans[j].Start < spans[j-1].Start; j-- {
			spans[j], spans[j-1] = spans[j-1], spans[j]
		}
	}
	return spans
}

// FindRefs returns the distinct reference numbers in s, normalised, in order.
func FindRefs(s string) []string {
	type hit struct {
		start int
		ref   string
	}
	var hits []hit
	taken := func(a, b int, spans [][2]int) bool {
		for _, sp := range spans {
			if a < sp[1] && b > sp[0] {
				return true
			}
		}
		return false
	}
	var spans [][2]int
	for _, re := range refPatterns {
		for _, m := range re.FindAllStringIndex(s, -1) {
			if taken(m[0], m[1], spans) {
				continue
			}
			spans = append(spans, [2]int{m[0], m[1]})
			hits = append(hits, hit{m[0], NormalizeRef(s[m[0]:m[1]])})
		}
	}
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0 && hits[j].start < hits[j-1].start; j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, h := range hits {
		if h.ref != "" && !seen[h.ref] {
			seen[h.ref] = true
			out = append(out, h.ref)
		}
	}
	return out
}

// NormalizeRef makes reference numbers comparable: upper case, no spaces,
// "No" spelled one way.
func NormalizeRef(s string) string {
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	s = strings.ReplaceAll(s, "NO.", "NO.")
	s = strings.TrimRight(s, ".,;:")
	return s
}

// RefsInSpan returns the references whose text lies within s.
func RefsInSpan(s string) []string { return FindRefs(s) }
