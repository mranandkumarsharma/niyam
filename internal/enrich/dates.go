package enrich

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var months = map[string]time.Month{
	"jan": 1, "january": 1, "feb": 2, "february": 2, "mar": 3, "march": 3, "apr": 4, "april": 4,
	"may": 5, "jun": 6, "june": 6, "jul": 7, "july": 7, "aug": 8, "august": 8, "sep": 9, "sept": 9,
	"september": 9, "oct": 10, "october": 10, "nov": 11, "november": 11, "dec": 12, "december": 12,
}

const monthRe = `(?:Jan(?:uary)?|Feb(?:ruary)?|Mar(?:ch)?|Apr(?:il)?|May|June?|July?|Aug(?:ust)?|Sept?(?:ember)?|Oct(?:ober)?|Nov(?:ember)?|Dec(?:ember)?)`

var (
	// December 15, 2026 / Dec 15, 2026 / December 15 2026
	reMDY = regexp.MustCompile(`(?i)\b(` + monthRe + `)\.?\s+(\d{1,2})(?:st|nd|rd|th)?,?\s+(\d{4})\b`)
	// 15 December 2026 / 15th December, 2026
	reDMY = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s+(?:of\s+)?(` + monthRe + `)\.?,?\s+(\d{4})\b`)
	// 15.12.2026 / 15-12-2026 / 15/12/2026 (Indian day-first order)
	reNumeric = regexp.MustCompile(`\b(\d{1,2})[./-](\d{1,2})[./-](\d{4})\b`)
)

// DateMatch is a date found in text.
type DateMatch struct {
	Date       time.Time
	Start, End int
}

// FindDates returns every date in s, in order of appearance.
func FindDates(s string) []DateMatch {
	var out []DateMatch
	add := func(t time.Time, ok bool, start, end int) {
		if !ok {
			return
		}
		for _, d := range out {
			if start < d.End && end > d.Start {
				return // overlapping match already found
			}
		}
		out = append(out, DateMatch{Date: t, Start: start, End: end})
	}
	for _, m := range reMDY.FindAllStringSubmatchIndex(s, -1) {
		t, ok := mkDate(s[m[6]:m[7]], s[m[2]:m[3]], s[m[4]:m[5]])
		add(t, ok, m[0], m[1])
	}
	for _, m := range reDMY.FindAllStringSubmatchIndex(s, -1) {
		t, ok := mkDate(s[m[6]:m[7]], s[m[4]:m[5]], s[m[2]:m[3]])
		add(t, ok, m[0], m[1])
	}
	for _, m := range reNumeric.FindAllStringSubmatchIndex(s, -1) {
		d, _ := strconv.Atoi(s[m[2]:m[3]])
		mo, _ := strconv.Atoi(s[m[4]:m[5]])
		y, _ := strconv.Atoi(s[m[6]:m[7]])
		if mo < 1 || mo > 12 || d < 1 || d > 31 || y < 1900 || y > 2100 {
			continue
		}
		t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		add(t, t.Day() == d, m[0], m[1])
	}
	// sort by position
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Start < out[j-1].Start; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func mkDate(year, month, day string) (time.Time, bool) {
	y, err1 := strconv.Atoi(year)
	d, err2 := strconv.Atoi(day)
	m, ok := months[strings.ToLower(strings.TrimSuffix(month, "."))]
	if err1 != nil || err2 != nil || !ok || y < 1900 || y > 2100 || d < 1 || d > 31 {
		return time.Time{}, false
	}
	t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return t, t.Day() == d // rejects 31 February
}

// ParseDate parses the first date in s, returning "YYYY-MM-DD" or "".
func ParseDate(s string) string {
	ds := FindDates(s)
	if len(ds) == 0 {
		return ""
	}
	return ds[0].Date.Format("2006-01-02")
}
