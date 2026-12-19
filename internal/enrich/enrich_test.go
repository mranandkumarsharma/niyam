package enrich

import (
	"strings"
	"testing"

	"github.com/mranandkumarsharma/niyam/internal/model"
)

func TestFindDates(t *testing.T) {
	s := "issued on December 15, 2026 and effective from 1st April, 2027; see also 15.12.2026 and 31 February 2026."
	ds := FindDates(s)
	var got []string
	for _, d := range ds {
		got = append(got, d.Date.Format("2006-01-02"))
	}
	want := []string{"2026-12-15", "2027-04-01", "2026-12-15"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("dates = %v, want %v", got, want)
	}
}

func TestFindRefs(t *testing.T) {
	s := `RBI/2026-27/338
DOR.LIC.REC.No.282/07-01-000/2026-27
Please refer to circular DPSS.CO.AD.No.724/02.27.005/2020-21 and SEBI circular SEBI/HO/MRD/MRD-PoD-1/P/CIR/2024/123 and CIR/MRD/DP/12/2015 and HO/38/14/(8)2026-MIRSD-POD/I/28230/2026.`
	got := FindRefs(s)
	want := []string{"RBI/2026-27/338", "DOR.LIC.REC.NO.282/07-01-000/2026-27", "DPSS.CO.AD.NO.724/02.27.005/2020-21",
		"SEBI/HO/MRD/MRD-POD-1/P/CIR/2024/123", "CIR/MRD/DP/12/2015", "HO/38/14/(8)2026-MIRSD-POD/I/28230/2026"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("refs =\n%v\nwant\n%v", got, want)
	}
}

func TestRefEdgesUseTheGoverningClause(t *testing.T) {
	d := &model.Document{ID: "rbi-1", Title: "Concurrent Audit Directions", Body: "January 1, 2026\n\n26. With the issue of these Directions, the existing instructions stand repealed, as communicated vide circular no. DoS.CO.PPG.66/11.01.005/2026-27 dated July 31, 2026. The circular DBR.No.BP.BC.12/21.04.048/2015-16 stands withdrawn."}
	r := Document(d)
	rel := map[string]string{}
	for _, e := range r.Edges {
		rel[e.Target] = e.Relation
	}
	if rel["DOS.CO.PPG.66/11.01.005/2026-27"] != model.RelRefersTo || rel["DBR.NO.BP.BC.12/21.04.048/2015-16"] != model.RelWithdraws {
		t.Errorf("relations = %v", rel)
	}
}

func TestRelations(t *testing.T) {
	cases := map[string]string{
		"This circular supersedes the circular DOR.No.1/2020-21.":                     model.RelSupersedes,
		"In supersession of the earlier instructions, the following apply.":           model.RelSupersedes,
		"The Directions shall be amended as under.":                                   model.RelAmends,
		"In partial modification of circular dated May 2, 2022, it has been decided.": model.RelAmends,
		"The circulars listed in the Annex stand withdrawn.":                          model.RelWithdraws,
		"Please refer to our circular dated June 1, 2024 on the subject.":             model.RelRefersTo,
		"This Master Direction consolidates the instructions issued on the subject.":  model.RelConsolidates,
	}
	for s, want := range cases {
		if got := classifyRelation(s); got != want {
			t.Errorf("classify(%q) = %s, want %s", s, got, want)
		}
	}
}

func TestDocumentEnrichment(t *testing.T) {
	d := &model.Document{
		ID:       "rbi-13793",
		Title:    "Reserve Bank of India (Rural Co-operative Banks - Branch Authorisation) Amendment Directions, 2026",
		IssuedOn: "2026-12-15",
		Body: `RBI/2026-27/338
DOR.LIC.REC.No.282/07-01-000/2026-27

December 15, 2026

Reserve Bank of India (Rural Co-operative Banks - Branch Authorisation) Amendment Directions, 2026

Please refer to the Reserve Bank of India (Rural Co-operative Banks – Branch Authorisation) Directions, 2025 dated December 04, 2025.

2. On a review, it has been decided to permit Rural Co-operative Banks to engage Business Correspondents (BCs) for delivering banking services to customers in unbanked areas.

4. The above amendments shall come into effect from April 01, 2027.

5. Banks shall ensure that the Board approved policy on BCs is put in place on or before March 31, 2027.`,
		Links: []model.Link{{Target: "rbi:13205", Label: "Directions, 2025", Context: "Please refer to the Reserve Bank of India (Rural Co-operative Banks – Branch Authorisation) Directions, 2025 dated December 04, 2025."}},
	}
	r := Document(d)
	if d.Number != "RBI/2026-27/338" {
		t.Errorf("number = %q", d.Number)
	}
	if len(r.Refs) != 2 {
		t.Errorf("own refs = %v", r.Refs)
	}
	if len(r.Edges) != 1 || r.Edges[0].Target != "rbi:13205" || r.Edges[0].Relation != model.RelRefersTo {
		t.Errorf("edges = %+v", r.Edges)
	}
	var eff, dl bool
	for _, e := range r.Events {
		if e.Kind == "effective" && e.OnDate == "2027-04-01" {
			eff = true
		}
		if e.Kind == "deadline" && e.OnDate == "2027-03-31" {
			dl = true
		}
	}
	if !eff || !dl {
		t.Errorf("events = %+v", r.Events)
	}
	if len(r.Obligations) == 0 || !strings.Contains(r.Obligations[0].Text, "Banks shall ensure") || r.Obligations[0].DueOn != "2027-03-31" {
		t.Errorf("obligations = %+v", r.Obligations)
	}
	if !contains(d.Entities, "cooperative_bank") || !contains(d.Topics, "branch_authorisation") {
		t.Errorf("entities = %v topics = %v", d.Entities, d.Topics)
	}
	if !strings.Contains(d.Summary, "permit Rural Co-operative Banks to engage Business Correspondents") {
		t.Errorf("summary = %q", d.Summary)
	}
	if len(r.Passages) == 0 || r.TextHash == "" {
		t.Errorf("passages = %d hash = %q", len(r.Passages), r.TextHash)
	}
}

func TestPassagesRespectSizeAndPages(t *testing.T) {
	para := strings.Repeat("The regulated entity shall maintain records. ", 20) // ~900 chars
	body := para + "\n" + para + "\n" + para + "\f" + para + "\n" + strings.Repeat("x", 7000)
	ps := Passages(body)
	if len(ps) < 4 {
		t.Fatalf("passages = %d", len(ps))
	}
	for _, p := range ps {
		if len(p.Text) > 3300 {
			t.Errorf("passage too long: %d", len(p.Text))
		}
	}
	if ps[len(ps)-1].Page != 2 {
		t.Errorf("last passage page = %d", ps[len(ps)-1].Page)
	}
}

func TestSimHashNearDuplicates(t *testing.T) {
	a := strings.Repeat("banks shall report frauds to the reserve bank within seven days of detection. ", 30)
	b := a + " minor change"
	c := strings.Repeat("stock brokers must segregate client funds and report weekly balances to exchanges. ", 30)
	if Hamming(SimHash(a), SimHash(b)) > 3 {
		t.Errorf("near-duplicates too far apart: %d", Hamming(SimHash(a), SimHash(b)))
	}
	if Hamming(SimHash(a), SimHash(c)) < 10 {
		t.Errorf("different texts too close: %d", Hamming(SimHash(a), SimHash(c)))
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestAmendmentTitles(t *testing.T) {
	a := "Reserve Bank of India (Rural Co-operative Banks - Branch Authorisation) Amendment Directions, 2026"
	b := "Reserve Bank of India (Rural Co-operative Banks – Branch Authorisation) Directions, 2025"
	if !IsAmendmentTitle(a) || IsAmendmentTitle(b) {
		t.Fatal("amendment title detection")
	}
	if BaseTitle(a) != BaseTitle(b) {
		t.Errorf("bases differ:\n%q\n%q", BaseTitle(a), BaseTitle(b))
	}
	s1 := "Securities and Exchange Board of India (Mutual Funds) (Second Amendment) Regulations, 2026"
	s2 := "Securities and Exchange Board of India (Mutual Funds) Regulations, 1996"
	if BaseTitle(s1) != BaseTitle(s2) {
		t.Errorf("sebi bases differ:\n%q\n%q", BaseTitle(s1), BaseTitle(s2))
	}
}

func TestLinkWindowIgnoresLaterWords(t *testing.T) {
	s := "While entering into such agreement, the bank shall strictly adhere to instructions contained in the Outsourcing Directions, 2025, and paragraph 7 shall be amended as follows to insert a new clause about agreements entered by banks."
	if got := classifyLink(s, "Outsourcing Directions, 2025"); got != model.RelRefersTo {
		t.Errorf("relation = %s", got)
	}
	cases := map[string]string{
		"In supersession of the Master Circular on Fraud dated July 1, 2016, the following directions are issued.": model.RelSupersedes,
		"The Master Circular on Fraud dated July 1, 2016 stands withdrawn with immediate effect.":                  model.RelWithdraws,
		"It has been decided to amend the Master Circular on Fraud dated July 1, 2016 as under.":                   model.RelAmends,
		"Banks shall follow the Master Circular on Fraud dated July 1, 2016, as amended from time to time.":        model.RelRefersTo,
	}
	for sentence, want := range cases {
		if got := classifyLink(sentence, "Master Circular on Fraud"); got != want {
			t.Errorf("classifyLink(%q) = %s, want %s", sentence, got, want)
		}
	}
}
