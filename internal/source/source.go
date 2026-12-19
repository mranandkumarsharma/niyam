// Package source defines how a regulator's website is crawled. Each regulator
// has an adapter in a sub-package; adapters only fetch and parse, and hand
// documents to the pipeline through an emit callback.
package source

import (
	"context"
	"log/slog"

	"github.com/mranandkumarsharma/niyam/internal/extract"
	"github.com/mranandkumarsharma/niyam/internal/fetch"
	"github.com/mranandkumarsharma/niyam/internal/model"
)

// State is the crawl bookkeeping an adapter may read and write.
type State interface {
	State(sourceID, key string) string
	SetState(sourceID, key, value string) error
	HasDocument(id string) bool
}

// Env is what an adapter gets to work with.
type Env struct {
	Fetch *fetch.Client
	State State
	PDF   *extract.PDFExtractor
	Log   *slog.Logger
}

// Options bounds the work of one crawl run.
type Options struct {
	// MaxNew caps new documents fetched this run (0 means no cap).
	MaxNew int
	// Backfill is how many older items to walk back through this run.
	Backfill int
	// Refresh is how many already-known items to re-check for updates.
	Refresh int
}

// Source is one regulator's adapter.
type Source interface {
	ID() string
	Name() string
	Home() string
	Crawl(ctx context.Context, env *Env, opt Options, emit func(*model.Document) error) error
}
