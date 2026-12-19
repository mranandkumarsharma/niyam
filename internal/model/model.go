// Package model defines the records the pipeline produces.
package model

// Document is one regulatory document: a circular, notification, master
// direction and so on. Body is the full extracted text; it is stored as
// passages, not on the document row.
type Document struct {
	ID          string
	Regulator   string // rbi, sebi
	DocType     string // notification, master_direction, master_circular, circular, regulation, ...
	Number      string // the main reference number, e.g. RBI/2026-27/338
	Title       string
	Slug        string
	IssuedOn    string // YYYY-MM-DD, empty if unknown
	OfficialURL string
	PDFURL      string
	Addressees  string
	Entities    []string
	Topics      []string
	Status      string // active, withdrawn, superseded
	StatusNote  string
	Summary     string
	Body        string
	Pages       int
	OCRUsed     bool

	// RefNumbers are every reference number the document is known by.
	RefNumbers []string
	// Links are hyperlinks to other documents found in the body (HTML sources).
	Links []Link
}

// Link is a hyperlink from a document's body to another document.
type Link struct {
	Target  string // source key, e.g. "rbi:13205"
	Label   string // anchor text
	Context string // the sentence around the link
}

// Passage is a slice of a document's text, a few paragraphs long.
type Passage struct {
	Ord     int
	Page    int
	Heading string
	Text    string
}

// Edge is one relation in the amendment graph.
type Edge struct {
	FromID      string
	Target      string // normalised reference number or source key
	Relation    string // amends, supersedes, withdraws, consolidates, refers_to
	ToID        string // resolved document id, empty until resolved
	TargetLabel string
	Evidence    string
}

// Event is a date the document sets: when it takes effect or a deadline.
type Event struct {
	Ord    int
	Kind   string // effective, deadline
	OnDate string // YYYY-MM-DD
	Text   string
}

// Obligation is a sentence that places a duty on regulated entities.
type Obligation struct {
	Ord   int
	Text  string
	DueOn string
}

// Relations, strongest first.
const (
	RelSupersedes   = "supersedes"
	RelWithdraws    = "withdraws"
	RelAmends       = "amends"
	RelConsolidates = "consolidates"
	RelRefersTo     = "refers_to"
)
