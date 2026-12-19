// Package sebi crawls SEBI's legal documents (circulars, master circulars,
// regulations, guidelines, gazette notifications and others). New documents
// are discovered from the public RSS feed and the first page of each legal
// listing; each document page links a PDF, whose text is extracted.
//
// SEBI's older pages are only reachable through an AJAX paging endpoint that
// its firewall reserves for browsers, so Niyam does not use it: history
// builds up from the day crawling starts, plus what the listings show.
package sebi

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mranandkumarsharma/niyam/internal/enrich"
	"github.com/mranandkumarsharma/niyam/internal/extract"
	"github.com/mranandkumarsharma/niyam/internal/model"
	"github.com/mranandkumarsharma/niyam/internal/source"
)

const (
	home     = "https://www.sebi.gov.in"
	rssURL   = home + "/sebirss.xml"
	listURL  = home + "/sebiweb/home/HomeAction.do?doListing=yes&sid=1&ssid=%d&smid=0"
	sourceID = "sebi"
)

// Categories are SEBI's "Legal" sub-sections and the doc type each maps to.
var Categories = []struct {
	SSID    int
	DocType string
}{
	{7, "circular"}, {6, "master_circular"}, {3, "regulation"}, {5, "guideline"},
	{82, "gazette_notification"}, {2, "rule"}, {1, "act"}, {4, "general_order"},
	{96, "advisory"}, {85, "guidance_note"},
}

// SEBI is the adapter.
type SEBI struct{}

// New returns the adapter.
func New() *SEBI { return &SEBI{} }

func (*SEBI) ID() string   { return sourceID }
func (*SEBI) Name() string { return "Securities and Exchange Board of India" }
func (*SEBI) Home() string { return home }

// Item is a document found on a listing or in the feed.
type Item struct {
	URL     string
	Title   string
	Date    string // YYYY-MM-DD
	DocType string
}

// Crawl discovers items and fetches the ones not yet stored.
func (s *SEBI) Crawl(ctx context.Context, env *source.Env, opt source.Options, emit func(*model.Document) error) error {
	items := map[string]Item{}
	var order []string
	add := func(it Item) {
		id := DocID(it.URL)
		if id == "" {
			return
		}
		if _, ok := items[id]; !ok {
			order = append(order, id)
			items[id] = it
		}
	}
	if res, err := env.Fetch.Get(ctx, rssURL); err != nil {
		env.Log.Warn("sebi: rss", "err", err)
	} else if res.Status == http.StatusOK {
		for _, it := range ParseRSS(res.Body) {
			add(it)
		}
	}
	for _, c := range Categories {
		res, err := env.Fetch.Get(ctx, fmt.Sprintf(listURL, c.SSID))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			env.Log.Warn("sebi: listing", "ssid", c.SSID, "err", err)
			continue
		}
		if res.Status != http.StatusOK {
			continue
		}
		for _, it := range ParseListing(res.Body, c.DocType) {
			add(it)
		}
	}

	fetched := 0
	for _, id := range order {
		if opt.MaxNew > 0 && fetched >= opt.MaxNew {
			break
		}
		if env.State.HasDocument(id) {
			continue
		}
		it := items[id]
		d, err := s.fetchDocument(ctx, env, it)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			env.Log.Warn("sebi: document", "url", it.URL, "err", err)
			continue
		}
		fetched++
		if err := emit(d); err != nil {
			return err
		}
	}
	return nil
}

func (s *SEBI) fetchDocument(ctx context.Context, env *source.Env, it Item) (*model.Document, error) {
	var d *model.Document
	if isDirectPDF(it.URL) {
		if it.Title == "" {
			return nil, errors.New("direct PDF without a title")
		}
		d = &model.Document{ID: DocID(it.URL), Regulator: sourceID, DocType: it.DocType, Title: it.Title,
			Slug: enrich.Slug(it.Title), IssuedOn: it.Date, OfficialURL: it.URL, PDFURL: it.URL, Status: "active"}
	} else {
		res, err := env.Fetch.Get(ctx, it.URL)
		if err != nil {
			return nil, err
		}
		if res.Status != http.StatusOK {
			return nil, fmt.Errorf("status %d", res.Status)
		}
		if d, err = ParseDetail(res.Body, it); err != nil {
			return nil, err
		}
	}
	if d.PDFURL != "" {
		pr, err := env.Fetch.Get(ctx, d.PDFURL)
		if err != nil {
			return nil, fmt.Errorf("pdf: %w", err)
		}
		if pr.Status != http.StatusOK {
			return nil, fmt.Errorf("pdf status %d", pr.Status)
		}
		if !bytes.HasPrefix(bytes.TrimSpace(pr.Body), []byte("%PDF")) {
			return nil, errors.New("pdf link did not return a PDF")
		}
		out, err := env.PDF.Extract(ctx, pr.Body)
		if err != nil {
			return nil, err
		}
		d.Body, d.Pages, d.OCRUsed = out.Text, out.Pages, out.OCRUsed
	}
	if strings.TrimSpace(d.Body) == "" {
		return nil, errors.New("no text")
	}
	if d.IssuedOn == "" {
		d.IssuedOn = enrich.ParseDate(firstN(d.Body, 600))
	}
	if d.Number == "" {
		if refs := enrich.FindRefs(firstN(d.Body, 600)); len(refs) > 0 {
			d.Number = refs[0]
			d.RefNumbers = append(d.RefNumbers, refs[0])
		}
	}
	d.Addressees = addressees(d.Body)
	return d, nil
}

// ---------------------------------------------------------------- parsing

var reDocID = regexp.MustCompile(`_(\d+)\.html?$`)

// DocID derives Niyam's id from a SEBI document URL ("..._106360.html").
// Only legal documents are accepted. Listings sometimes link a PDF directly;
// those get an id from a hash of the URL.
func DocID(u string) string {
	if isDirectPDF(u) {
		h := sha1.Sum([]byte(u))
		return "sebi-p" + hex.EncodeToString(h[:])[:10]
	}
	if !strings.Contains(u, "/legal/") {
		return ""
	}
	m := reDocID.FindStringSubmatch(u)
	if m == nil {
		return ""
	}
	return "sebi-" + m[1]
}

func isDirectPDF(u string) bool {
	l := strings.ToLower(u)
	return strings.HasPrefix(l, home) && strings.HasSuffix(l, ".pdf") && strings.Contains(l, "/sebi_data/")
}

// TypeFromURL maps "/legal/master-circulars/..." to "master_circular".
func TypeFromURL(u string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return "document"
	}
	parts := strings.Split(strings.Trim(pu.Path, "/"), "/")
	for i, p := range parts {
		if p == "legal" && i+1 < len(parts) {
			seg := parts[i+1]
			switch seg {
			case "circulars":
				return "circular"
			case "master-circulars":
				return "master_circular"
			case "regulations":
				return "regulation"
			case "guidelines":
				return "guideline"
			case "rules":
				return "rule"
			case "acts":
				return "act"
			case "general-orders":
				return "general_order"
			case "gazette-notification", "gazette-notifications":
				return "gazette_notification"
			case "guidance-note", "guidance-notes":
				return "guidance_note"
			}
			return strings.ReplaceAll(strings.TrimSuffix(seg, "s"), "-", "_")
		}
	}
	return "document"
}

type rss struct {
	Items []struct {
		Title   string `xml:"title"`
		Link    string `xml:"link"`
		PubDate string `xml:"pubDate"`
	} `xml:"channel>item"`
}

// ParseRSS returns the legal documents in SEBI's feed.
func ParseRSS(b []byte) []Item {
	var feed rss
	if err := xml.Unmarshal(b, &feed); err != nil {
		return nil
	}
	var out []Item
	for _, it := range feed.Items {
		link := strings.TrimSpace(it.Link)
		if DocID(link) == "" {
			continue
		}
		out = append(out, Item{URL: link, Title: strings.TrimSpace(it.Title), Date: enrich.ParseDate(it.PubDate), DocType: TypeFromURL(link)})
	}
	return out
}

// ParseListing reads a listing page's table of documents.
func ParseListing(b []byte, docType string) []Item {
	root, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	table := extract.Find(root, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.DataAtom == atom.Table && extract.Attr(n, "id") == "sample_1"
	})
	if table == nil {
		return nil
	}
	var out []Item
	for _, tr := range extract.FindAll(table, extract.IsElement(atom.Tr)) {
		tds := extract.FindAll(tr, extract.IsElement(atom.Td))
		if len(tds) < 2 {
			continue
		}
		a := extract.Find(tr, extract.IsElement(atom.A))
		if a == nil {
			continue
		}
		href := extract.Attr(a, "href")
		if DocID(href) == "" {
			continue
		}
		title := extract.Attr(a, "title")
		if title == "" {
			title = extract.InnerText(a)
		}
		t := docType
		if t == "" {
			t = TypeFromURL(href)
		}
		out = append(out, Item{URL: href, Title: strings.TrimSpace(title), Date: enrich.ParseDate(extract.InnerText(tds[0])), DocType: t})
	}
	return out
}

// ParseDetail reads a document page: title, date, circular number and the
// PDF link (or inline text when there is no PDF).
func ParseDetail(b []byte, it Item) (*model.Document, error) {
	root, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	d := &model.Document{
		ID:          DocID(it.URL),
		Regulator:   sourceID,
		DocType:     it.DocType,
		OfficialURL: it.URL,
		Status:      "active",
		IssuedOn:    it.Date,
	}
	if d.DocType == "" {
		d.DocType = TypeFromURL(it.URL)
	}
	if h1 := extract.Find(root, extract.IsElement(atom.H1)); h1 != nil {
		d.Title = extract.InnerText(h1)
	}
	if d.Title == "" {
		d.Title = it.Title
	}
	if d.Title == "" {
		return nil, errors.New("no title")
	}
	d.Slug = enrich.Slug(d.Title)
	if dv := extract.Find(root, func(n *html.Node) bool { return n.Type == html.ElementNode && extract.HasClass(n, "date_value") }); dv != nil {
		if date := enrich.ParseDate(extract.InnerText(dv)); date != "" {
			d.IssuedOn = date
		}
	}
	if ia := extract.Find(root, func(n *html.Node) bool { return n.Type == html.ElementNode && extract.HasClass(n, "id_area") }); ia != nil {
		spans := extract.FindAll(ia, extract.IsElement(atom.Span))
		if len(spans) >= 2 {
			num := strings.TrimSpace(extract.InnerText(spans[1]))
			if num != "" {
				d.Number = num
				d.RefNumbers = []string{num}
			}
		}
	}
	if fr := extract.Find(root, extract.IsElement(atom.Iframe)); fr != nil {
		d.PDFURL = pdfFromIframe(extract.Attr(fr, "src"), it.URL)
	}
	if d.PDFURL == "" {
		if a := extract.Find(root, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.DataAtom == atom.A && strings.HasSuffix(strings.ToLower(extract.Attr(n, "href")), ".pdf")
		}); a != nil {
			d.PDFURL = resolve(it.URL, extract.Attr(a, "href"))
		}
	}
	if d.PDFURL == "" {
		// Inline document: take the main section's text.
		if sec := extract.Find(root, func(n *html.Node) bool {
			return n.Type == html.ElementNode && extract.HasClass(n, "main_section")
		}); sec != nil {
			d.Body, _ = extract.HTMLText(sec)
		}
	}
	return d, nil
}

func pdfFromIframe(src, base string) string {
	if src == "" {
		return ""
	}
	if i := strings.Index(src, "file="); i >= 0 {
		f := src[i+len("file="):]
		if j := strings.IndexByte(f, '&'); j >= 0 {
			f = f[:j]
		}
		if un, err := url.QueryUnescape(f); err == nil {
			f = un
		}
		return resolve(base, f)
	}
	if strings.HasSuffix(strings.ToLower(src), ".pdf") {
		return resolve(base, src)
	}
	return ""
}

func resolve(base, ref string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

var reTo = regexp.MustCompile(`(?im)^\s*(?:to,?|all )`)

// addressees finds the "To" block near the top of a SEBI circular.
func addressees(body string) string {
	head := firstN(body, 1500)
	lines := strings.Split(head, "\n")
	for i, l := range lines {
		if reTo.MatchString(l) {
			var out []string
			for _, x := range lines[i:] {
				x = strings.TrimSpace(x)
				if x == "" || strings.HasPrefix(strings.ToLower(x), "madam") || strings.HasPrefix(strings.ToLower(x), "dear sir") ||
					strings.HasPrefix(strings.ToLower(x), "sub") || len(out) >= 8 {
					break
				}
				if strings.EqualFold(strings.TrimRight(x, ",:"), "to") {
					continue
				}
				out = append(out, x)
			}
			s := strings.Join(out, "; ")
			if len(s) > 400 {
				s = firstN(s, 400)
			}
			return s
		}
	}
	return ""
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
