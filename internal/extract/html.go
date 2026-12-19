// Package extract turns HTML and PDF documents into clean text.
package extract

import (
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Anchor is a hyperlink found while converting HTML to text.
type Anchor struct {
	Href string
	Text string
	// Offset is the position of the anchor text in the produced text.
	Offset int
}

// HTMLText converts an HTML fragment to readable text: block elements become
// line breaks, table cells are separated by " | ", and runs of whitespace are
// collapsed. It also returns the anchors with their position in the text.
func HTMLText(n *html.Node) (string, []Anchor) {
	w := &textWriter{}
	w.walk(n)
	return w.finish()
}

type textWriter struct {
	b            strings.Builder
	anchors      []Anchor
	pendingSpace bool
}

var blockAtoms = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Br: true, atom.Tr: true, atom.Li: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Table: true, atom.Ul: true, atom.Ol: true, atom.Blockquote: true, atom.Section: true,
	atom.Article: true, atom.Header: true, atom.Footer: true, atom.Pre: true, atom.Hr: true,
	atom.Dt: true, atom.Dd: true, atom.Center: true,
}

func (w *textWriter) newline(double bool) {
	s := w.b.String()
	trimmed := strings.TrimRight(s, " ")
	if len(trimmed) != len(s) {
		w.b.Reset()
		w.b.WriteString(trimmed)
		s = trimmed
	}
	w.pendingSpace = false
	if s == "" {
		return
	}
	want := "\n"
	if double {
		want = "\n\n"
	}
	if strings.HasSuffix(s, want) {
		return
	}
	if double && strings.HasSuffix(s, "\n") {
		w.b.WriteString("\n")
		return
	}
	w.b.WriteString(want)
}

func (w *textWriter) text(t string) {
	for _, r := range t {
		if unicode.IsSpace(r) || r == '\u00a0' {
			w.pendingSpace = true
			continue
		}
		if w.pendingSpace {
			s := w.b.String()
			if s != "" && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, " ") {
				w.b.WriteByte(' ')
			}
			w.pendingSpace = false
		}
		w.b.WriteRune(r)
	}
}

func (w *textWriter) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return
	case html.ElementNode:
		switch n.DataAtom {
		case atom.Script, atom.Style, atom.Noscript, atom.Head, atom.Img, atom.Iframe, atom.Select, atom.Button:
			return
		case atom.Td, atom.Th:
			s := w.b.String()
			if s != "" && !strings.HasSuffix(s, "\n") {
				w.b.WriteString(" | ")
				w.pendingSpace = false
			}
		case atom.A:
			href := attr(n, "href")
			start := w.b.Len()
			if w.pendingSpace && start > 0 {
				w.text(" ")
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				w.walk(c)
			}
			txt := strings.TrimSpace(w.b.String()[min(start, w.b.Len()):])
			if href != "" {
				w.anchors = append(w.anchors, Anchor{Href: href, Text: txt, Offset: start})
			}
			return
		}
		block := blockAtoms[n.DataAtom]
		if block {
			w.newline(n.DataAtom == atom.P || n.DataAtom == atom.Table || isHeading(n.DataAtom))
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			w.walk(c)
		}
		if block && n.DataAtom != atom.Br {
			w.newline(n.DataAtom == atom.P || n.DataAtom == atom.Table || isHeading(n.DataAtom))
		}
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c)
	}
}

func isHeading(a atom.Atom) bool {
	return a == atom.H1 || a == atom.H2 || a == atom.H3 || a == atom.H4 || a == atom.H5 || a == atom.H6
}

func (w *textWriter) finish() (string, []Anchor) {
	s := w.b.String()
	// Trim trailing spaces on each line and leading/trailing blank lines.
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(strings.TrimLeft(l, " |"), " |")
	}
	out := strings.Join(lines, "\n")
	// Offsets were computed on the untrimmed text; the trimming above only
	// removes characters at line edges, so recompute anchor offsets by search.
	var anchors []Anchor
	from := 0
	for _, a := range w.anchors {
		if a.Text == "" {
			a.Offset = min(from, len(out))
			anchors = append(anchors, a)
			continue
		}
		if i := strings.Index(out[from:], a.Text); i >= 0 {
			a.Offset = from + i
			from = a.Offset
		} else if i := strings.Index(out, a.Text); i >= 0 {
			a.Offset = i
		}
		anchors = append(anchors, a)
	}
	return collapseBlankLines(strings.TrimSpace(out)), anchors
}

func collapseBlankLines(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// Attr returns an attribute value, or "".
func Attr(n *html.Node, key string) string { return attr(n, key) }

// HasClass reports whether n has the CSS class.
func HasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if strings.EqualFold(c, class) {
			return true
		}
	}
	return false
}

// Find returns the first node (depth first) for which match is true.
func Find(n *html.Node, match func(*html.Node) bool) *html.Node {
	if match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := Find(c, match); f != nil {
			return f
		}
	}
	return nil
}

// FindAll returns every node for which match is true, in document order.
func FindAll(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if match(n) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

// InnerText is the plain text of a node with whitespace collapsed.
func InnerText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		if n.Type == html.ElementNode && (n.DataAtom == atom.Script || n.DataAtom == atom.Style) {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(strings.ReplaceAll(b.String(), "\u00a0", " ")), " ")
}

// IsElement returns a matcher for an element with the given atom.
func IsElement(a atom.Atom) func(*html.Node) bool {
	return func(n *html.Node) bool { return n.Type == html.ElementNode && n.DataAtom == a }
}
