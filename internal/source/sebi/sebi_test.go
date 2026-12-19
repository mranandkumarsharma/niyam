package sebi

import (
	"os"
	"strings"
	"testing"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../../testdata/sebi/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseListing(t *testing.T) {
	items := ParseListing(read(t, "sebi_list.html"), "circular")
	if len(items) != 25 {
		t.Fatalf("items = %d", len(items))
	}
	direct := 0
	for _, it := range items {
		if strings.HasPrefix(DocID(it.URL), "sebi-p") {
			direct++
		}
	}
	if direct != 1 {
		t.Errorf("direct PDF items = %d", direct)
	}
	first := items[0]
	if first.Date != "2026-12-18" || first.Title != "Common Advertisement Code for Specified SEBI Regulated Entities" {
		t.Errorf("first = %+v", first)
	}
	if DocID(first.URL) != "sebi-106360" {
		t.Errorf("id = %q", DocID(first.URL))
	}
}

func TestParseRSSKeepsOnlyLegal(t *testing.T) {
	for _, it := range ParseRSS(read(t, "sebi_rss.xml")) {
		if DocID(it.URL) == "" {
			t.Errorf("non-legal item kept: %s", it.URL)
		}
	}
}

func TestParseDetail(t *testing.T) {
	it := Item{URL: "https://www.sebi.gov.in/legal/circulars/dec-2026/common-advertisement-code-for-specified-sebi-regulated-entities_106360.html", DocType: "circular"}
	d, err := ParseDetail(read(t, "sebi_detail.html"), it)
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Common Advertisement Code for Specified SEBI Regulated Entities" || d.IssuedOn != "2026-12-18" {
		t.Errorf("title/date = %q %q", d.Title, d.IssuedOn)
	}
	if d.Number != "HO/38/14/(8)2026-MIRSD-POD/I/28230/2026" {
		t.Errorf("number = %q", d.Number)
	}
	if d.PDFURL != "https://www.sebi.gov.in/sebi_data/attachdocs/dec-2026/1797592530615.pdf" {
		t.Errorf("pdf = %q", d.PDFURL)
	}
}

func TestTypeFromURL(t *testing.T) {
	cases := map[string]string{
		"https://www.sebi.gov.in/legal/master-circulars/jun-2024/x_1.html": "master_circular",
		"https://www.sebi.gov.in/legal/regulations/jan-2025/x_2.html":      "regulation",
		"https://www.sebi.gov.in/legal/circulars/dec-2026/x_3.html":        "circular",
	}
	for u, want := range cases {
		if got := TypeFromURL(u); got != want {
			t.Errorf("TypeFromURL(%s) = %q, want %q", u, got, want)
		}
	}
}
