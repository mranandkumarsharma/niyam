// Command niyam runs Niyam's data pipeline: crawl regulators' websites,
// extract and enrich the text, and export it to the website's database.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/niyam/internal/enrich"
	"github.com/mranandkumarsharma/niyam/internal/export"
	"github.com/mranandkumarsharma/niyam/internal/extract"
	"github.com/mranandkumarsharma/niyam/internal/fetch"
	"github.com/mranandkumarsharma/niyam/internal/model"
	"github.com/mranandkumarsharma/niyam/internal/source"
	"github.com/mranandkumarsharma/niyam/internal/source/rbi"
	"github.com/mranandkumarsharma/niyam/internal/source/sebi"
	"github.com/mranandkumarsharma/niyam/internal/store"
)

const usage = `niyam: the Niyam data pipeline

Usage:
  niyam crawl     [--sources rbi,sebi] [--max-new N] [--backfill N] [--refresh N]
  niyam link      resolve the amendment graph, statuses and duplicates
  niyam reindex   re-run enrichment on stored documents (after rule changes)
  niyam export    --out FILE [--since RFC3339] [--max-docs N]   SQL for Cloudflare D1
  niyam search    QUERY                                         quick local search
  niyam stats
  niyam summarize [--limit N]      plain-language and what-changed summaries (needs NIYAM_LLM_API_KEY)
  niyam eval      --api URL [--file eval/golden.jsonl]          measure search quality

Common flags:
  --db PATH   database file (default data/niyam.db, or $NIYAM_DB)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "crawl":
		err = runCrawl(ctx, log, args)
	case "link":
		err = withStore(ctx, args, func(s *store.Store, _ *flag.FlagSet) error { return s.Link(ctx) })
	case "reindex":
		err = runReindex(ctx, log, args)
	case "export":
		err = runExport(ctx, log, args)
	case "search":
		err = runSearch(ctx, args)
	case "stats":
		err = runStats(ctx, args)
	case "summarize":
		err = runSummarize(ctx, log, args)
	case "eval":
		err = runEval(ctx, args)
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Error(cmd+" failed", "err", err)
		os.Exit(1)
	}
}

func dbPath(fs *flag.FlagSet) *string {
	def := os.Getenv("NIYAM_DB")
	if def == "" {
		def = "data/niyam.db"
	}
	return fs.String("db", def, "database file")
}

func withStore(ctx context.Context, args []string, fn func(*store.Store, *flag.FlagSet) error) error {
	fs := flag.NewFlagSet("niyam", flag.ExitOnError)
	path := dbPath(fs)
	fs.Parse(args)
	s, err := store.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer s.Close()
	return fn(s, fs)
}

// ---------------------------------------------------------------- crawl

func allSources() []source.Source { return []source.Source{rbi.New(), sebi.New()} }

func runCrawl(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("crawl", flag.ExitOnError)
	path := dbPath(fs)
	which := fs.String("sources", "rbi,sebi", "comma-separated source ids")
	maxNew := fs.Int("max-new", 0, "max new documents per source (0 = no cap)")
	backfill := fs.Int("backfill", 50, "older items to walk back per source")
	refresh := fs.Int("refresh", 10, "known items to re-check per source")
	interval := fs.Duration("interval", time.Second, "minimum gap between requests to one host")
	deadline := fs.Duration("time-limit", 0, "stop after this long (0 = no limit)")
	fs.Parse(args)

	if *deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *deadline)
		defer cancel()
	}
	s, err := store.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer s.Close()

	ua := fetch.DefaultUserAgent
	if c := os.Getenv("NIYAM_CONTACT_URL"); c != "" {
		ua = strings.TrimSuffix(ua, ")") + "; +" + c + ")"
	}
	env := &source.Env{
		Fetch: fetch.New(fetch.Options{UserAgent: ua, MinInterval: *interval, Cache: s}),
		State: s,
		PDF:   &extract.PDFExtractor{},
		Log:   log,
	}
	if !env.PDF.Available() {
		log.Warn("pdftotext not found: PDF-only sources (SEBI) will be skipped; install poppler")
	}
	opt := source.Options{MaxNew: *maxNew, Backfill: *backfill, Refresh: *refresh}

	wanted := map[string]bool{}
	for _, id := range strings.Split(*which, ",") {
		wanted[strings.TrimSpace(id)] = true
	}
	var firstErr error
	for _, src := range allSources() {
		if !wanted[src.ID()] {
			continue
		}
		if src.ID() == "sebi" && !env.PDF.Available() {
			continue
		}
		var inserted, changed int
		start := time.Now()
		err := src.Crawl(ctx, env, opt, func(d *model.Document) error {
			r := prepare(d)
			res, err := s.Save(ctx, d, r)
			if err != nil {
				return err
			}
			if res.Inserted {
				inserted++
			} else if res.Changed {
				changed++
			}
			log.Info("saved", "id", d.ID, "title", truncate(d.Title, 80), "new", res.Inserted, "changed", res.Changed)
			return nil
		})
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			log.Info("stopped early (time limit or interrupt); progress is saved", "source", src.ID())
			err = nil
		}
		if tErr := s.TouchSource(context.Background(), src.ID(), src.Name(), src.Home(), err); tErr != nil && err == nil {
			err = tErr
		}
		log.Info("crawl done", "source", src.ID(), "new", inserted, "changed", changed, "took", time.Since(start).Round(time.Second), "err", err)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	if err := s.Link(context.Background()); err != nil {
		return err
	}
	return firstErr
}

// prepare fills defaults and runs enrichment.
func prepare(d *model.Document) enrich.Result {
	if d.Status == "" {
		d.Status = "active"
	}
	if d.Slug == "" {
		d.Slug = enrich.Slug(d.Title)
	}
	d.Title = strings.TrimSpace(d.Title)
	return enrich.Document(d)
}

// ---------------------------------------------------------------- reindex

func runReindex(ctx context.Context, log *slog.Logger, args []string) error {
	return withStore(ctx, args, func(s *store.Store, _ *flag.FlagSet) error {
		rows, err := s.DB.QueryContext(ctx, `SELECT id, regulator, doc_type, COALESCE(number,''), title, slug, COALESCE(issued_on,''), official_url,
			COALESCE(pdf_url,''), COALESCE(addressees,''), status, COALESCE(status_note,''), COALESCE(pages,0), ocr_used FROM documents`)
		if err != nil {
			return err
		}
		var docs []*model.Document
		for rows.Next() {
			d := &model.Document{}
			var ocr int
			if err := rows.Scan(&d.ID, &d.Regulator, &d.DocType, &d.Number, &d.Title, &d.Slug, &d.IssuedOn, &d.OfficialURL,
				&d.PDFURL, &d.Addressees, &d.Status, &d.StatusNote, &d.Pages, &ocr); err != nil {
				rows.Close()
				return err
			}
			d.OCRUsed = ocr == 1
			docs = append(docs, d)
		}
		rows.Close()
		for i, d := range docs {
			body, err := s.DocumentText(ctx, d.ID)
			if err != nil {
				return err
			}
			d.Body = body
			if d.Number != "" {
				d.RefNumbers = []string{d.Number}
			}
			// Keep hyperlink-based edges: they came from the HTML, which is not stored.
			lr, err := s.DB.QueryContext(ctx, `SELECT target, COALESCE(target_label,''), COALESCE(evidence,'') FROM edges WHERE from_id = ? AND target LIKE '%:%'`, d.ID)
			if err != nil {
				return err
			}
			for lr.Next() {
				var l model.Link
				lr.Scan(&l.Target, &l.Label, &l.Context)
				d.Links = append(d.Links, l)
			}
			lr.Close()
			if d.Status == "superseded" {
				d.Status = "active" // Link recomputes it
			}
			if _, err := s.SaveForce(ctx, d, prepare(d)); err != nil {
				return err
			}
			if (i+1)%200 == 0 {
				log.Info("reindexed", "done", i+1, "of", len(docs))
			}
		}
		log.Info("reindex done", "documents", len(docs))
		return s.Link(ctx)
	})
}

// ---------------------------------------------------------------- export

func runExport(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	path := dbPath(fs)
	out := fs.String("out", "", "output SQL file (required)")
	since := fs.String("since", "", "export documents updated after this RFC3339 time")
	maxDocs := fs.Int("max-docs", 0, "max documents in this export")
	maxRows := fs.Int("max-rows", 0, "stop before writing more than this many rows in D1 (free plan: 100000 per day)")
	stateFile := fs.String("state", "", "file holding the last exported timestamp; read as --since and updated after export")
	fs.Parse(args)
	if *out == "" {
		return errors.New("--out is required")
	}
	if *stateFile != "" && *since == "" {
		if b, err := os.ReadFile(*stateFile); err == nil {
			*since = strings.TrimSpace(string(b))
		}
	}
	s, err := store.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer s.Close()
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	res, err := export.D1(ctx, s.DB, f, export.Options{Since: *since, MaxDocs: *maxDocs, MaxRows: *maxRows})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if *stateFile != "" && res.Until != "" {
		if err := os.WriteFile(*stateFile, []byte(res.Until+"\n"), 0o644); err != nil {
			return err
		}
	}
	log.Info("export done", "documents", res.Documents, "rows", res.Rows, "statements", res.Statements, "until", res.Until, "file", *out)
	return nil
}

// ---------------------------------------------------------------- search & stats

func runSearch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	path := dbPath(fs)
	limit := fs.Int("limit", 10, "results")
	fs.Parse(args)
	q := strings.Join(fs.Args(), " ")
	if q == "" {
		return errors.New("usage: niyam search QUERY")
	}
	s, err := store.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer s.Close()
	rows, err := s.DB.QueryContext(ctx, `SELECT d.id, d.regulator, COALESCE(d.issued_on,''), d.title, snippet(passages_fts, 0, '[', ']', '…', 16)
		FROM passages_fts JOIN passages p ON p.rowid = passages_fts.rowid JOIN documents d ON d.id = p.document_id
		WHERE passages_fts MATCH ? AND d.duplicate_of IS NULL ORDER BY bm25(passages_fts) LIMIT ?`, ftsQuery(q), *limit*3)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	n := 0
	for rows.Next() && n < *limit {
		var id, reg, date, title, snip string
		if err := rows.Scan(&id, &reg, &date, &title, &snip); err != nil {
			return err
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		n++
		fmt.Printf("%d. [%s %s] %s (%s)\n   %s\n", n, strings.ToUpper(reg), date, title, id, snip)
	}
	return rows.Err()
}

// ftsQuery turns words into an FTS5 AND query with each term quoted.
func ftsQuery(q string) string {
	var parts []string
	for _, w := range strings.Fields(q) {
		w = strings.Trim(w, `"'.,;:()?!`)
		if w == "" {
			continue
		}
		parts = append(parts, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
	}
	return strings.Join(parts, " AND ")
}

func runStats(ctx context.Context, args []string) error {
	return withStore(ctx, args, func(s *store.Store, _ *flag.FlagSet) error {
		st, err := s.GetStats(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("documents   %d  %v\npassages    %d\nedges       %d (%d resolved)\nevents      %d\nobligations %d\n",
			st.Documents, st.ByRegulator, st.Passages, st.Edges, st.Resolved, st.Events, st.Obligations)
		return nil
	})
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
