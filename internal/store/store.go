// Package store keeps the pipeline's data in SQLite, using the same schema as
// the Cloudflare D1 database the website reads.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/mranandkumarsharma/niyam"
	"github.com/mranandkumarsharma/niyam/internal/enrich"
	"github.com/mranandkumarsharma/niyam/internal/model"
)

// Store wraps the SQLite database.
type Store struct {
	DB  *sql.DB
	Now func() time.Time
}

// Open opens (creating if needed) the database at path and applies migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	// The busy timeout is set in the DSN so it applies before anything else
	// touches the file: two pipeline processes can share one database.
	dsn := "file:" + path + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	if path == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=busy_timeout(30000)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: one writer; keeps transactions simple
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{DB: db, Now: func() time.Time { return time.Now().UTC() }}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.DB.Close() }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS _migrations (name TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	names, err := fs.Glob(niyam.Schema, "schema/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		var x string
		err := s.DB.QueryRowContext(ctx, `SELECT name FROM _migrations WHERE name = ?`, name).Scan(&x)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		b, err := niyam.Schema.ReadFile(name)
		if err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx, string(b)); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO _migrations(name, applied_at) VALUES (?, ?)`, name, s.now()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) now() string { return s.Now().Format(time.RFC3339) }

// ---------------------------------------------------------------- http cache

// Validators implements fetch.Cache.
func (s *Store) Validators(url string) (string, string) {
	var etag, lm sql.NullString
	_ = s.DB.QueryRow(`SELECT etag, last_modified FROM http_cache WHERE url = ?`, url).Scan(&etag, &lm)
	return etag.String, lm.String
}

// Store implements fetch.Cache.
func (s *Store) Store(url, etag, lastModified string) {
	_, _ = s.DB.Exec(`INSERT INTO http_cache(url, etag, last_modified, fetched_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET etag = excluded.etag, last_modified = excluded.last_modified, fetched_at = excluded.fetched_at`,
		url, etag, lastModified, s.now())
}

// ---------------------------------------------------------------- crawl state

// State returns a crawl state value, or "".
func (s *Store) State(sourceID, key string) string {
	var v string
	_ = s.DB.QueryRow(`SELECT value FROM crawl_state WHERE source_id = ? AND key = ?`, sourceID, key).Scan(&v)
	return v
}

// SetState stores a crawl state value.
func (s *Store) SetState(sourceID, key, value string) error {
	_, err := s.DB.Exec(`INSERT INTO crawl_state(source_id, key, value) VALUES (?, ?, ?)
		ON CONFLICT(source_id, key) DO UPDATE SET value = excluded.value`, sourceID, key, value)
	return err
}

// HasDocument reports whether a document id is stored.
func (s *Store) HasDocument(id string) bool {
	var x int
	return s.DB.QueryRow(`SELECT 1 FROM documents WHERE id = ?`, id).Scan(&x) == nil
}

// ---------------------------------------------------------------- sources

// TouchSource records a crawl attempt and its outcome.
func (s *Store) TouchSource(ctx context.Context, id, name, url string, crawlErr error) error {
	now := s.now()
	errText := ""
	if crawlErr != nil {
		errText = crawlErr.Error()
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sources(id, name, url, last_crawl_at, last_success_at, last_error, documents)
		VALUES (?1, ?2, ?3, ?4, CASE WHEN ?5 = '' THEN ?4 END, NULLIF(?5, ''), (SELECT COUNT(*) FROM documents WHERE regulator = ?1))
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, url = excluded.url, last_crawl_at = excluded.last_crawl_at,
		  last_success_at = COALESCE(excluded.last_success_at, sources.last_success_at),
		  last_error = excluded.last_error, documents = excluded.documents`,
		id, name, url, now, errText)
	return err
}

// ---------------------------------------------------------------- documents

// SaveResult tells what Save did.
type SaveResult struct {
	Inserted bool
	Changed  bool // text or metadata changed
}

// Save stores a document with its derived records. If the text and
// metadata are unchanged, nothing is written.
func (s *Store) Save(ctx context.Context, d *model.Document, r enrich.Result) (SaveResult, error) {
	return s.save(ctx, d, r, false)
}

// SaveForce rewrites a document and its derived records even if unchanged
// (used after enrichment rules change).
func (s *Store) SaveForce(ctx context.Context, d *model.Document, r enrich.Result) (SaveResult, error) {
	return s.save(ctx, d, r, true)
}

func (s *Store) save(ctx context.Context, d *model.Document, r enrich.Result, force bool) (SaveResult, error) {
	var res SaveResult
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	var oldHash, oldStatus, oldType, oldTitle sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT text_hash, status, doc_type, title FROM documents WHERE id = ?`, d.ID).Scan(&oldHash, &oldStatus, &oldType, &oldTitle)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	if !force && exists && oldHash.String == r.TextHash && oldStatus.String == d.Status && oldType.String == d.DocType && oldTitle.String == d.Title {
		return res, nil
	}
	if !force && exists && oldStatus.String == "superseded" && d.Status == "active" {
		d.Status = "superseded" // set by Link; a re-crawl does not undo it (a reindex recomputes it)
	}
	now := s.now()
	ents, _ := json.Marshal(nonNil(d.Entities))
	tops, _ := json.Marshal(nonNil(d.Topics))
	_, err = tx.ExecContext(ctx, `INSERT INTO documents(id, regulator, doc_type, number, title, slug, issued_on, official_url, pdf_url,
		addressees, entities, topics, status, status_note, summary, words, pages, ocr_used, text_hash, simhash, first_seen_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET regulator=excluded.regulator, doc_type=excluded.doc_type, number=excluded.number,
		  title=excluded.title, slug=excluded.slug, issued_on=excluded.issued_on, official_url=excluded.official_url,
		  pdf_url=excluded.pdf_url, addressees=excluded.addressees, entities=excluded.entities, topics=excluded.topics,
		  status=excluded.status, status_note=excluded.status_note, summary=excluded.summary, words=excluded.words,
		  pages=excluded.pages, ocr_used=excluded.ocr_used, text_hash=excluded.text_hash, simhash=excluded.simhash,
		  updated_at=excluded.updated_at`,
		d.ID, d.Regulator, d.DocType, nullStr(d.Number), d.Title, d.Slug, nullStr(d.IssuedOn), d.OfficialURL, nullStr(d.PDFURL),
		nullStr(d.Addressees), string(ents), string(tops), d.Status, nullStr(d.StatusNote), nullStr(d.Summary), r.Words,
		nullInt(d.Pages), boolInt(d.OCRUsed), r.TextHash, r.SimHash, now, now)
	if err != nil {
		return res, fmt.Errorf("save %s: %w", d.ID, err)
	}
	for _, q := range []string{`DELETE FROM passages WHERE document_id = ?`, `DELETE FROM refs WHERE document_id = ?`,
		`DELETE FROM edges WHERE from_id = ?`, `DELETE FROM events WHERE document_id = ?`, `DELETE FROM obligations WHERE document_id = ?`} {
		if _, err := tx.ExecContext(ctx, q, d.ID); err != nil {
			return res, err
		}
	}
	for _, p := range r.Passages {
		if _, err := tx.ExecContext(ctx, `INSERT INTO passages(id, document_id, ord, page, heading, text) VALUES (?,?,?,?,?,?)`,
			fmt.Sprintf("%s#%d", d.ID, p.Ord), d.ID, p.Ord, nullInt(p.Page), nullStr(p.Heading), p.Text); err != nil {
			return res, err
		}
	}
	for _, ref := range r.Refs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO refs(ref, document_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, ref, d.ID); err != nil {
			return res, err
		}
	}
	for _, e := range r.Edges {
		if _, err := tx.ExecContext(ctx, `INSERT INTO edges(from_id, target, relation, target_label, evidence) VALUES (?,?,?,?,?)
			ON CONFLICT DO NOTHING`, d.ID, e.Target, e.Relation, nullStr(e.TargetLabel), nullStr(e.Evidence)); err != nil {
			return res, err
		}
	}
	for _, ev := range r.Events {
		if _, err := tx.ExecContext(ctx, `INSERT INTO events(document_id, ord, kind, on_date, text) VALUES (?,?,?,?,?)`,
			d.ID, ev.Ord, ev.Kind, ev.OnDate, ev.Text); err != nil {
			return res, err
		}
	}
	for _, o := range r.Obligations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO obligations(document_id, ord, text, due_on) VALUES (?,?,?,?)`,
			d.ID, o.Ord, o.Text, nullStr(o.DueOn)); err != nil {
			return res, err
		}
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	res.Inserted, res.Changed = !exists, true
	return res, nil
}

// Link resolves edge targets to documents, marks superseded or withdrawn
// documents, and flags near-duplicate documents. It is cheap enough to run
// after every crawl.
func (s *Store) Link(ctx context.Context) error {
	now := s.now()
	stmts := []string{
		// Resolve by reference number.
		`UPDATE edges SET to_id = (SELECT r.document_id FROM refs r WHERE r.ref = edges.target AND r.document_id <> edges.from_id ORDER BY r.document_id LIMIT 1)
		 WHERE to_id IS NULL AND target NOT LIKE '%:%'`,
		// Resolve by source key ("rbi:13205" -> "rbi-13205").
		`UPDATE edges SET to_id = (SELECT d.id FROM documents d WHERE d.id = replace(edges.target, ':', '-') AND d.id <> edges.from_id)
		 WHERE to_id IS NULL AND target LIKE '%:%'`,
		// A document superseded or withdrawn by a later one is no longer in force,
		// unless the source itself said otherwise.
		`UPDATE documents SET status = 'superseded', updated_at = ?1,
		   status_note = COALESCE(status_note, (SELECT 'Superseded by ' || f.title FROM edges e JOIN documents f ON f.id = e.from_id
		     WHERE e.to_id = documents.id AND e.relation IN ('supersedes','withdraws') ORDER BY f.issued_on DESC LIMIT 1))
		 WHERE status = 'active' AND EXISTS (SELECT 1 FROM edges e JOIN documents f ON f.id = e.from_id
		   WHERE e.to_id = documents.id AND e.relation IN ('supersedes','withdraws')
		   AND (f.issued_on IS NULL OR documents.issued_on IS NULL OR f.issued_on >= documents.issued_on))`,
	}
	for i, q := range stmts {
		var err error
		if i == 2 {
			_, err = s.DB.ExecContext(ctx, q, now)
		} else {
			_, err = s.DB.ExecContext(ctx, q)
		}
		if err != nil {
			return fmt.Errorf("link step %d: %w", i, err)
		}
	}
	if err := s.linkAmendmentsByTitle(ctx); err != nil {
		return err
	}
	return s.markDuplicates(ctx)
}

// linkAmendmentsByTitle adds "amends" edges from documents titled like
// "X (Amendment) Regulations, 2026" or "X Second Amendment Directions, 2026"
// to the latest earlier document titled "X Regulations/Directions, <year>".
// This is how both RBI and SEBI name amendments, and it catches amendments
// whose text refers to the amended document only as "the Directions".
func (s *Store) linkAmendmentsByTitle(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, regulator, title, COALESCE(issued_on, '') FROM documents WHERE duplicate_of IS NULL ORDER BY issued_on DESC`)
	if err != nil {
		return err
	}
	type doc struct{ id, reg, title, date string }
	var amendments []doc
	bases := map[string][]doc{}
	for rows.Next() {
		var d doc
		if err := rows.Scan(&d.id, &d.reg, &d.title, &d.date); err != nil {
			rows.Close()
			return err
		}
		if enrich.IsAmendmentTitle(d.title) {
			amendments = append(amendments, d)
			continue
		}
		key := d.reg + "|" + enrich.BaseTitle(d.title)
		bases[key] = append(bases[key], d) // newest first
	}
	rows.Close()
	now := s.now()
	for _, a := range amendments {
		base := enrich.BaseTitle(a.title)
		if len(strings.Fields(base)) < 3 {
			continue // too generic to match safely
		}
		var target *doc
		for _, c := range bases[a.reg+"|"+base] {
			if a.date == "" || c.date == "" || c.date <= a.date {
				c := c
				target = &c
				break
			}
		}
		if target == nil {
			continue
		}
		key := strings.Replace(target.id, "-", ":", 1)
		res, err := s.DB.ExecContext(ctx, `INSERT INTO edges(from_id, target, relation, to_id, target_label, evidence) VALUES (?, ?, 'amends', ?, ?, ?)
			ON CONFLICT DO NOTHING`, a.id, key, target.id, target.title, "Matched by title: "+a.title)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			if _, err := s.DB.ExecContext(ctx, `UPDATE documents SET updated_at = ? WHERE id = ?`, now, a.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// markDuplicates flags documents whose text is the same as an earlier one
// (the same circular published twice), so search shows it once.
func (s *Store) markDuplicates(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, text_hash, simhash, words FROM documents WHERE words > 50 ORDER BY issued_on, id`)
	if err != nil {
		return err
	}
	type doc struct {
		id, hash string
		sim      uint64
		words    int
	}
	var docs []doc
	for rows.Next() {
		var d doc
		var sim string
		if err := rows.Scan(&d.id, &d.hash, &sim, &d.words); err != nil {
			rows.Close()
			return err
		}
		fmt.Sscanf(sim, "%x", &d.sim)
		docs = append(docs, d)
	}
	rows.Close()
	byHash := map[string]string{}
	dup := map[string]string{}
	// Exact duplicates by hash; near duplicates by simhash within a size band.
	// Candidates come from four 16-bit bands: two hashes within Hamming
	// distance 3 must agree exactly on at least one band.
	var bands [4]map[uint16][]int
	for b := range bands {
		bands[b] = map[uint16][]int{}
	}
	for i, d := range docs {
		if first, ok := byHash[d.hash]; ok {
			dup[d.id] = first
			continue
		}
		byHash[d.hash] = d.id
		found := ""
		for b := 0; b < 4 && found == ""; b++ {
			key := uint16(d.sim >> (16 * b))
			for _, j := range bands[b][key] {
				o := docs[j]
				if enrich.Hamming(d.sim, o.sim) <= 2 && within(d.words, o.words, 0.05) {
					found = o.id
					break
				}
			}
		}
		if found != "" {
			dup[d.id] = found
			continue
		}
		for b := 0; b < 4; b++ {
			key := uint16(d.sim >> (16 * b))
			bands[b][key] = append(bands[b][key], i)
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Only touch rows whose value changes, and bump updated_at so the change
	// is exported to D1.
	now := s.now()
	for _, d := range docs {
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET duplicate_of = ?, updated_at = ? WHERE id = ? AND duplicate_of IS NOT ?`,
			nullStr(dup[d.id]), now, d.id, nullStr(dup[d.id])); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func within(a, b int, frac float64) bool {
	if a == 0 || b == 0 {
		return false
	}
	d := float64(a - b)
	if d < 0 {
		d = -d
	}
	m := float64(a)
	if b > a {
		m = float64(b)
	}
	return d/m <= frac
}

// DocumentText reassembles a stored document's body from its passages.
func (s *Store) DocumentText(ctx context.Context, id string) (string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT text FROM passages WHERE document_id = ? ORDER BY ord`, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return "", err
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, "\n"), rows.Err()
}

// Stats summarises the corpus.
type Stats struct {
	Documents, Passages, Edges, Resolved, Events, Obligations int
	ByRegulator                                               map[string]int
}

// GetStats counts records.
func (s *Store) GetStats(ctx context.Context) (Stats, error) {
	st := Stats{ByRegulator: map[string]int{}}
	q := func(sql string, dst *int) error { return s.DB.QueryRowContext(ctx, sql).Scan(dst) }
	for sql, dst := range map[string]*int{
		`SELECT COUNT(*) FROM documents`:                     &st.Documents,
		`SELECT COUNT(*) FROM passages`:                      &st.Passages,
		`SELECT COUNT(*) FROM edges`:                         &st.Edges,
		`SELECT COUNT(*) FROM edges WHERE to_id IS NOT NULL`: &st.Resolved,
		`SELECT COUNT(*) FROM events`:                        &st.Events,
		`SELECT COUNT(*) FROM obligations`:                   &st.Obligations,
	} {
		if err := q(sql, dst); err != nil {
			return st, err
		}
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT regulator, COUNT(*) FROM documents GROUP BY regulator`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var r string
		var n int
		if err := rows.Scan(&r, &n); err != nil {
			return st, err
		}
		st.ByRegulator[r] = n
	}
	return st, rows.Err()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
