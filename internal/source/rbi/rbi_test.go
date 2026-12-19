package rbi

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../../testdata/rbi/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseAmendmentDirections(t *testing.T) {
	d, err := Parse(read(t, "rbi_13793.html"), 13793, false)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "rbi-13793" || !strings.HasPrefix(d.Title, "Reserve Bank of India (Rural Co-operative Banks - Branch Authorisation) Amendment Directions, 2026") {
		t.Errorf("id/title = %q / %q", d.ID, d.Title)
	}
	if d.Number != "RBI/2026-27/338" {
		t.Errorf("number = %q (refs %v)", d.Number, d.RefNumbers)
	}
	if len(d.RefNumbers) != 2 || d.RefNumbers[1] != "DOR.LIC.REC.NO.282/07-01-000/2026-27" {
		t.Errorf("refs = %v", d.RefNumbers)
	}
	if d.IssuedOn != "2026-12-15" {
		t.Errorf("issued = %q", d.IssuedOn)
	}
	if d.Status != "active" || d.DocType != "notification" {
		t.Errorf("status/type = %q/%q", d.Status, d.DocType)
	}
	if !strings.Contains(d.PDFURL, "rbidocs.rbi.org.in") {
		t.Errorf("pdf = %q", d.PDFURL)
	}
	if !strings.Contains(d.Body, "come into effect from April 01, 2027") {
		t.Errorf("body missing effective clause:\n%s", d.Body[:min(len(d.Body), 800)])
	}
	var found bool
	for _, l := range d.Links {
		if l.Target == "rbi:13205" {
			found = true
			if !strings.Contains(l.Context, "Please refer") {
				t.Errorf("link context = %q", l.Context)
			}
		}
	}
	if !found {
		t.Errorf("link to the amended directions not found: %+v", d.Links)
	}
}

func TestParseWithdrawnCircular(t *testing.T) {
	d, err := Parse(read(t, "rbi_12000.html"), 12000, false)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != "withdrawn" || !strings.Contains(d.StatusNote, "Withdrawn with effect from") {
		t.Errorf("status = %q note = %q", d.Status, d.StatusNote)
	}
	if d.Number != "RBI/2020-21/72" || d.IssuedOn != "2020-12-04" {
		t.Errorf("number/date = %q %q", d.Number, d.IssuedOn)
	}
	if !strings.Contains(d.Addressees, "Payment System Operators") {
		t.Errorf("addressees = %q", d.Addressees)
	}
}

func TestParseMasterDirectionAndMissing(t *testing.T) {
	d, err := Parse(read(t, "rbi_13205.html"), 13205, true)
	if err != nil {
		t.Fatal(err)
	}
	if d.DocType != "master_direction" || d.Number == "" {
		t.Errorf("type/number = %q %q", d.DocType, d.Number)
	}
	if _, err := Parse(read(t, "rbi_99999.html"), 99999, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing id: err = %v", err)
	}
}

func TestDiscovery(t *testing.T) {
	if got := maxID(read(t, "rbi_rss.xml")); got != 13793 {
		t.Errorf("latest id from feed = %d", got)
	}
	ids := MDIDs(read(t, "md_list.html"))
	if len(ids) < 30 || !ids[11322] {
		t.Errorf("master direction ids = %d, has 11322 = %v", len(ids), ids[11322])
	}
}
