package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/mranandkumarsharma/niyam/internal/llm"
	"github.com/mranandkumarsharma/niyam/internal/store"
)

const plainPrompt = `You summarise Indian financial regulations for practitioners.
Write a plain-language summary of the document below in at most 5 short bullet points:
who it applies to, what changes or is required, key dates, and anything withdrawn or replaced.
Use only facts stated in the document. Do not add advice. If a point is not stated, leave it out.`

const changedPrompt = `You explain regulatory amendments to practitioners.
The NEW document amends or replaces the OLD document. In at most 5 short bullet points, state
what changed: what is added, removed or modified, who is affected, and from when. Use only facts
stated in the two documents; if the text does not say, leave it out. Do not add advice.`

// runSummarize generates cached, ingestion-time summaries with an LLM. It is
// optional: without NIYAM_LLM_API_KEY it does nothing. Each document is
// summarised once; summaries are exported to D1 with the document.
func runSummarize(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("summarize", flag.ExitOnError)
	path := dbPath(fs)
	limit := fs.Int("limit", 50, "max model calls this run")
	fs.Parse(args)
	client := llm.FromEnv()
	if client == nil {
		log.Info("NIYAM_LLM_API_KEY not set; skipping summaries")
		return nil
	}
	s, err := store.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer s.Close()

	type job struct{ id, kind, oldID string }
	var jobs []job
	// What changed: amendments whose target is in the corpus, newest first.
	rows, err := s.DB.QueryContext(ctx, `SELECT e.from_id, e.to_id FROM edges e JOIN documents d ON d.id = e.from_id
		WHERE e.to_id IS NOT NULL AND e.relation IN ('amends','supersedes')
		AND NOT EXISTS (SELECT 1 FROM summaries s WHERE s.document_id = e.from_id AND s.kind = 'what_changed')
		ORDER BY d.issued_on DESC LIMIT ?`, *limit)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for rows.Next() {
		var from, to string
		rows.Scan(&from, &to)
		if !seen[from] {
			seen[from] = true
			jobs = append(jobs, job{from, "what_changed", to})
		}
	}
	rows.Close()
	rows, err = s.DB.QueryContext(ctx, `SELECT d.id FROM documents d WHERE d.duplicate_of IS NULL AND d.words > 80
		AND NOT EXISTS (SELECT 1 FROM summaries s WHERE s.document_id = d.id AND s.kind = 'plain')
		ORDER BY d.issued_on DESC LIMIT ?`, *limit)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		jobs = append(jobs, job{id: id, kind: "plain"})
	}
	rows.Close()

	done := 0
	for _, j := range jobs {
		if done >= *limit {
			break
		}
		text, title, err := docText(ctx, s, j.id, 12000)
		if err != nil {
			return err
		}
		var msgs []llm.Message
		if j.kind == "plain" {
			msgs = []llm.Message{{Role: "system", Content: plainPrompt}, {Role: "user", Content: "Title: " + title + "\n\n" + text}}
		} else {
			oldText, oldTitle, err := docText(ctx, s, j.oldID, 6000)
			if err != nil {
				return err
			}
			msgs = []llm.Message{{Role: "system", Content: changedPrompt}, {Role: "user", Content: fmt.Sprintf("OLD: %s\n%s\n\nNEW: %s\n%s", oldTitle, oldText, title, text)}}
		}
		out, err := client.Complete(ctx, msgs, 600)
		if errors.Is(err, llm.ErrRateLimited) {
			log.Info("rate limited; stopping for this run", "done", done)
			break
		}
		if err != nil {
			log.Warn("summary failed", "id", j.id, "err", err)
			continue
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO summaries(document_id, kind, text, model, created_at) VALUES (?,?,?,?,?)
			ON CONFLICT(document_id, kind) DO UPDATE SET text = excluded.text, model = excluded.model, created_at = excluded.created_at`,
			j.id, j.kind, out, client.Model, now); err != nil {
			return err
		}
		// Bump the document so the next export carries the summary.
		s.DB.ExecContext(ctx, `UPDATE documents SET updated_at = ? WHERE id = ?`, now, j.id)
		done++
		log.Info("summarised", "id", j.id, "kind", j.kind)
	}
	log.Info("summaries done", "count", done)
	return nil
}

func docText(ctx context.Context, s *store.Store, id string, max int) (string, string, error) {
	var title string
	if err := s.DB.QueryRowContext(ctx, `SELECT title FROM documents WHERE id = ?`, id).Scan(&title); err != nil {
		return "", "", err
	}
	text, err := s.DocumentText(ctx, id)
	if err != nil {
		return "", "", err
	}
	if len(text) > max {
		text = strings.ToValidUTF8(text[:max], "") + "\n[truncated]"
	}
	return text, title, nil
}
