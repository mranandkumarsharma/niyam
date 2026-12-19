// Package export writes the pipeline's data as SQL statements for Cloudflare
// D1 (`wrangler d1 execute --file`). D1 limits a statement to 100 KB, so rows
// are written one statement each and passages stay small.
package export

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// Options selects what to export.
type Options struct {
	Since   string // RFC3339; export documents updated after this (empty = all)
	MaxDocs int    // stop after this many documents (0 = no limit)
	// MaxRows stops before the export would write more than this many rows
	// (documents, passages and their full-text rows, refs, edges, dates,
	// obligations). D1's free plan allows 100,000 rows written per day.
	MaxRows int
}

// Result reports what was written.
type Result struct {
	Documents  int
	Statements int
	Rows       int // estimated rows written in D1
	// Until is the cursor after the last exported document ("updated_at|id"):
	// pass it as Since next time.
	Until string
}

// splitCursor reads "updated_at|id" (or a bare timestamp).
func splitCursor(c string) (string, string) {
	if c == "" {
		return "0", ""
	}
	if t, id, ok := strings.Cut(c, "|"); ok {
		return t, id
	}
	return c, "\uffff" // bare time: everything at that time was exported
}

// D1 writes the export to w.
func D1(ctx context.Context, db *sql.DB, w io.Writer, opt Options) (Result, error) {
	bw := bufio.NewWriterSize(w, 1<<20)
	defer bw.Flush()
	var res Result
	emit := func(stmt string) {
		bw.WriteString(stmt)
		bw.WriteString(";\n")
		res.Statements++
	}

	// Sources are tiny; always export them.
	if err := rows(ctx, db, `SELECT id, name, url, last_crawl_at, last_success_at, last_error, documents FROM sources`, nil, func(v []any) {
		emit(fmt.Sprintf(`INSERT INTO sources(id, name, url, last_crawl_at, last_success_at, last_error, documents) VALUES (%s) `+
			`ON CONFLICT(id) DO UPDATE SET name=excluded.name, url=excluded.url, last_crawl_at=excluded.last_crawl_at, `+
			`last_success_at=excluded.last_success_at, last_error=excluded.last_error, documents=excluded.documents`, values(v)))
	}); err != nil {
		return res, err
	}

	q := `SELECT id, regulator, doc_type, number, title, slug, issued_on, official_url, pdf_url, addressees, entities, topics,
		status, status_note, summary, words, pages, ocr_used, text_hash, simhash, duplicate_of, first_seen_at, updated_at
		FROM documents WHERE updated_at > ?1 OR (updated_at = ?1 AND id > ?2) ORDER BY updated_at, id`
	sinceTime, sinceID := splitCursor(opt.Since)
	type docRow struct {
		id, updated string
		stmt        string
	}
	var docs []docRow
	cols := "id, regulator, doc_type, number, title, slug, issued_on, official_url, pdf_url, addressees, entities, topics, status, status_note, summary, words, pages, ocr_used, text_hash, simhash, duplicate_of, first_seen_at, updated_at"
	var set []string
	for _, c := range strings.Split(cols, ", ") {
		if c != "id" && c != "first_seen_at" {
			set = append(set, c+"=excluded."+c)
		}
	}
	err := rows(ctx, db, q, []any{sinceTime, sinceID}, func(v []any) {
		if opt.MaxDocs > 0 && len(docs) >= opt.MaxDocs {
			return
		}
		docs = append(docs, docRow{id: str(v[0]), updated: str(v[22]),
			stmt: fmt.Sprintf("INSERT INTO documents(%s) VALUES (%s) ON CONFLICT(id) DO UPDATE SET %s", cols, values(v), strings.Join(set, ", "))})
	})
	if err != nil {
		return res, err
	}
	children := []struct {
		sel, ins string
		fts      bool // each row also writes an FTS row in D1
	}{
		{`SELECT id, document_id, ord, page, heading, text FROM passages WHERE document_id = ? ORDER BY ord`, "INSERT INTO passages(id, document_id, ord, page, heading, text) VALUES (%s)", true},
		{`SELECT ref, document_id FROM refs WHERE document_id = ?`, "INSERT INTO refs(ref, document_id) VALUES (%s) ON CONFLICT DO NOTHING", false},
		{`SELECT from_id, target, relation, to_id, target_label, evidence FROM edges WHERE from_id = ?`, "INSERT INTO edges(from_id, target, relation, to_id, target_label, evidence) VALUES (%s) ON CONFLICT DO NOTHING", false},
		{`SELECT document_id, ord, kind, on_date, text FROM events WHERE document_id = ?`, "INSERT INTO events(document_id, ord, kind, on_date, text) VALUES (%s)", false},
		{`SELECT document_id, ord, text, due_on FROM obligations WHERE document_id = ?`, "INSERT INTO obligations(document_id, ord, text, due_on) VALUES (%s)", false},
		{`SELECT document_id, kind, text, model, created_at FROM summaries WHERE document_id = ?`, "INSERT INTO summaries(document_id, kind, text, model, created_at) VALUES (%s) ON CONFLICT(document_id, kind) DO UPDATE SET text=excluded.text, model=excluded.model, created_at=excluded.created_at", false},
	}
	for _, d := range docs {
		// Build this document's statements first, so the row budget can stop
		// cleanly between documents.
		stmts := []string{d.stmt}
		written := 2 // document row + its FTS row
		lit := quote(d.id)
		for _, t := range []string{"passages WHERE document_id", "refs WHERE document_id", "edges WHERE from_id", "events WHERE document_id", "obligations WHERE document_id"} {
			stmts = append(stmts, fmt.Sprintf("DELETE FROM %s = %s", t, lit))
		}
		for _, c := range children {
			c := c
			if err := rows(ctx, db, c.sel, []any{d.id}, func(v []any) {
				stmts = append(stmts, fmt.Sprintf(c.ins, values(v)))
				written++
				if c.fts {
					written++
				}
			}); err != nil {
				return res, err
			}
		}
		if opt.MaxRows > 0 && res.Documents > 0 && res.Rows+written > opt.MaxRows {
			break
		}
		for _, st := range stmts {
			emit(st)
		}
		res.Rows += written
		res.Documents++
		res.Until = d.updated + "|" + d.id
	}
	// Edges in documents exported earlier may now point at newly exported
	// ones: resolve them in D1 too.
	emit(`UPDATE edges SET to_id = (SELECT r.document_id FROM refs r WHERE r.ref = edges.target AND r.document_id <> edges.from_id ORDER BY r.document_id LIMIT 1) WHERE to_id IS NULL AND target NOT LIKE '%:%'`)
	emit(`UPDATE edges SET to_id = (SELECT d.id FROM documents d WHERE d.id = replace(edges.target, ':', '-') AND d.id <> edges.from_id) WHERE to_id IS NULL AND target LIKE '%:%'`)
	emit(fmt.Sprintf(`INSERT INTO meta(key, value) VALUES ('last_publish', %s) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, quote(time.Now().UTC().Format(time.RFC3339))))
	if res.Until == "" {
		res.Until = opt.Since
	}
	return res, bw.Flush()
}

func rows(ctx context.Context, db *sql.DB, q string, args []any, fn func([]any)) error {
	r, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer r.Close()
	cols, err := r.Columns()
	if err != nil {
		return err
	}
	for r.Next() {
		v := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range v {
			ptrs[i] = &v[i]
		}
		if err := r.Scan(ptrs...); err != nil {
			return err
		}
		fn(v)
	}
	return r.Err()
}

func values(v []any) string {
	parts := make([]string, len(v))
	for i, x := range v {
		parts[i] = literal(x)
	}
	return strings.Join(parts, ", ")
}

func literal(x any) string {
	switch t := x.(type) {
	case nil:
		return "NULL"
	case int64:
		return fmt.Sprint(t)
	case float64:
		return fmt.Sprint(t)
	case bool:
		if t {
			return "1"
		}
		return "0"
	case []byte:
		return quote(string(t))
	case string:
		return quote(t)
	case time.Time:
		return quote(t.UTC().Format(time.RFC3339))
	default:
		return quote(fmt.Sprint(t))
	}
}

func str(x any) string {
	switch t := x.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

// quote makes a SQL string literal: valid UTF-8, no NUL bytes, quotes doubled.
func quote(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	s = strings.ReplaceAll(s, "\x00", "")
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
