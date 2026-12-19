package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// A golden question: a query people would type, and the documents (by id or
// reference number) a good answer must surface.
type golden struct {
	Query  string   `json:"query"`
	Expect []string `json:"expect"`
	Note   string   `json:"note,omitempty"`
}

// runEval measures search quality against the live API: recall@5, recall@10
// and mean reciprocal rank over a golden set. Run it before and after any
// ranking change.
func runEval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("eval", flag.ExitOnError)
	api := fs.String("api", "http://localhost:8787", "Niyam site URL")
	file := fs.String("file", "eval/golden.jsonl", "golden questions (JSON lines)")
	verbose := fs.Bool("v", false, "print misses")
	fs.Parse(args)

	f, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer f.Close()
	var set []golden
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var g golden
		if err := json.Unmarshal([]byte(line), &g); err != nil {
			return fmt.Errorf("bad line %q: %w", line, err)
		}
		set = append(set, g)
	}
	if len(set) == 0 {
		return errors.New("no questions")
	}
	client := &http.Client{Timeout: 20 * time.Second}
	var r5, r10, mrr float64
	for _, g := range set {
		u := strings.TrimRight(*api, "/") + "/api/search?limit=10&q=" + url.QueryEscape(g.Query)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		var body struct {
			Results []struct {
				ID     string `json:"id"`
				Number string `json:"number"`
			} `json:"results"`
		}
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", g.Query, err)
		}
		rank := 0
		for i, r := range body.Results {
			if matches(g.Expect, r.ID, r.Number) {
				rank = i + 1
				break
			}
		}
		if rank > 0 {
			mrr += 1 / float64(rank)
			if rank <= 5 {
				r5++
			}
			r10++
		} else if *verbose {
			fmt.Printf("MISS  %q (expected %v)\n", g.Query, g.Expect)
		}
	}
	n := float64(len(set))
	fmt.Printf("questions %d  recall@5 %.2f  recall@10 %.2f  MRR %.3f\n", len(set), r5/n, r10/n, mrr/n)
	return nil
}

func matches(expect []string, id, number string) bool {
	for _, e := range expect {
		if strings.EqualFold(e, id) || (number != "" && strings.EqualFold(strings.ReplaceAll(e, " ", ""), strings.ReplaceAll(number, " ", ""))) {
			return true
		}
	}
	return false
}
