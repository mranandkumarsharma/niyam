package store

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mranandkumarsharma/niyam/internal/enrich"
	"github.com/mranandkumarsharma/niyam/internal/export"
	"github.com/mranandkumarsharma/niyam/internal/model"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func doc(id, title, date, body string, links ...model.Link) *model.Document {
	return &model.Document{ID: id, Regulator: "rbi", DocType: "notification", Title: title, Slug: enrich.Slug(title),
		IssuedOn: date, OfficialURL: "https://example.org/" + id, Status: "active", Body: body, Links: links}
}

func TestSaveLinkAndExport(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	old := doc("rbi-100", "Guidelines on Fraud Reporting", "2020-01-10",
		"RBI/2019-20/150\nDOR.No.12/21.04.048/2019-20\n\nJanuary 10, 2020\n\nBanks shall report all frauds above Rs. 1 lakh to the Reserve Bank within seven days of detection.")
	newer := doc("rbi-200", "Master Direction on Fraud Risk Management", "2024-07-15",
		"RBI/2024-25/40\nDOS.No.5/23.04.001/2024-25\n\nJuly 15, 2024\n\nThis Master Direction supersedes the circular RBI/2019-20/150 dated January 10, 2020 on fraud reporting. Banks shall put in place a board approved policy on fraud risk management.",
		model.Link{Target: "rbi:100", Label: "circular", Context: "This Master Direction supersedes the circular dated January 10, 2020."})

	for _, d := range []*model.Document{old, newer} {
		r := enrich.Document(d)
		res, err := s.Save(ctx, d, r)
		if err != nil || !res.Inserted {
			t.Fatalf("save %s: %+v %v", d.ID, res, err)
		}
	}
	// Saving the same text again is a no-op.
	again := doc("rbi-100", old.Title, old.IssuedOn, old.Body)
	if res, err := s.Save(ctx, again, enrich.Document(again)); err != nil || res.Changed {
		t.Fatalf("unchanged save wrote: %+v %v", res, err)
	}
	if err := s.Link(ctx); err != nil {
		t.Fatal(err)
	}
	var toID, rel, status string
	if err := s.DB.QueryRow(`SELECT to_id, relation FROM edges WHERE from_id = 'rbi-200' AND target = 'rbi:100'`).Scan(&toID, &rel); err != nil {
		t.Fatal(err)
	}
	if toID != "rbi-100" || rel != model.RelSupersedes {
		t.Errorf("edge = %s %s", toID, rel)
	}
	s.DB.QueryRow(`SELECT status FROM documents WHERE id = 'rbi-100'`).Scan(&status)
	if status != "superseded" {
		t.Errorf("old status = %s", status)
	}
	// The reference-number edge resolves too (same target document).
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM edges WHERE from_id = 'rbi-200' AND to_id = 'rbi-100'`).Scan(&n)
	if n != 2 {
		t.Errorf("resolved edges = %d", n)
	}
	// Full-text search over passages works.
	s.DB.QueryRow(`SELECT COUNT(*) FROM passages_fts WHERE passages_fts MATCH '"fraud" AND "policy"'`).Scan(&n)
	if n != 1 {
		t.Errorf("fts hits = %d", n)
	}

	var buf bytes.Buffer
	res, err := export.D1(ctx, s.DB, &buf, export.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sql := buf.String()
	if res.Documents != 2 || !strings.Contains(sql, "INSERT INTO passages") || !strings.Contains(sql, "'superseded'") {
		t.Errorf("export: %+v\n%s", res, sql[:min(len(sql), 500)])
	}
	if strings.Contains(sql, "http_cache") || strings.Contains(sql, "crawl_state") {
		t.Error("crawler bookkeeping leaked into export")
	}
	// Incremental export after Until exports nothing new.
	buf.Reset()
	res2, _ := export.D1(ctx, s.DB, &buf, export.Options{Since: res.Until})
	if res2.Documents != 0 {
		t.Errorf("incremental export = %d docs", res2.Documents)
	}
	// A row budget stops between documents, and the cursor resumes exactly
	// where it stopped even though both documents share an updated_at.
	s.DB.Exec(`UPDATE documents SET updated_at = '2030-01-01T00:00:00Z'`)
	buf.Reset()
	first, _ := export.D1(ctx, s.DB, &buf, export.Options{Since: res.Until, MaxRows: 1})
	buf.Reset()
	second, _ := export.D1(ctx, s.DB, &buf, export.Options{Since: first.Until, MaxRows: 1})
	buf.Reset()
	third, _ := export.D1(ctx, s.DB, &buf, export.Options{Since: second.Until})
	if first.Documents != 1 || second.Documents != 1 || third.Documents != 0 {
		t.Errorf("budgeted exports = %d, %d, %d", first.Documents, second.Documents, third.Documents)
	}
}

func TestDuplicates(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	body := strings.Repeat("Stock brokers shall segregate and monitor the funds of their clients on a daily basis. ", 20)
	a := doc("sebi-1", "Segregation of client funds", "2024-01-01", body)
	b := doc("sebi-2", "Segregation of client funds", "2024-01-02", body)
	for _, d := range []*model.Document{a, b} {
		d.Regulator = "sebi"
		if _, err := s.Save(ctx, d, enrich.Document(d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Link(ctx); err != nil {
		t.Fatal(err)
	}
	var dup string
	s.DB.QueryRow(`SELECT COALESCE(duplicate_of,'') FROM documents WHERE id = 'sebi-2'`).Scan(&dup)
	if dup != "sebi-1" {
		t.Errorf("duplicate_of = %q", dup)
	}
}

func TestAmendmentByTitle(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	base := doc("rbi-10", "Reserve Bank of India (Urban Co-operative Banks – Branch Authorisation) Directions, 2025", "2025-12-04", "December 4, 2025\n\nThese Directions apply to urban co-operative banks opening branches.")
	amend := doc("rbi-20", "Reserve Bank of India (Urban Co-operative Banks - Branch Authorisation) Amendment Directions, 2026", "2026-12-15", "December 15, 2026\n\nOn a review it has been decided to permit business correspondents.")
	for _, d := range []*model.Document{base, amend} {
		if _, err := s.Save(ctx, d, enrich.Document(d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Link(ctx); err != nil {
		t.Fatal(err)
	}
	var to string
	if err := s.DB.QueryRow(`SELECT to_id FROM edges WHERE from_id = 'rbi-20' AND relation = 'amends'`).Scan(&to); err != nil || to != "rbi-10" {
		t.Fatalf("amends edge: %q %v", to, err)
	}
}
