// Package rbi crawls Reserve Bank of India notifications and master
// directions. Notification pages are numbered sequentially
// (NotificationUser.aspx?Id=N) and carry the full text as HTML, so no PDF
// parsing is needed; a master direction shares its id with the notification
// that issued it and is read from its own, kept-up-to-date page.
package rbi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mranandkumarsharma/niyam/internal/enrich"
	"github.com/mranandkumarsharma/niyam/internal/extract"
	"github.com/mranandkumarsharma/niyam/internal/model"
	"github.com/mranandkumarsharma/niyam/internal/source"
)

const (
	home      = "https://www.rbi.org.in"
	rssURL    = home + "/notifications_rss.xml"
	mdListURL = home + "/Scripts/BS_ViewMasDirections.aspx"
	notifURL  = home + "/Scripts/NotificationUser.aspx?Id=%d&Mode=0"
	mdURL     = home + "/Scripts/BS_ViewMasDirections.aspx?id=%d"
	sourceID  = "rbi"
)

// RBI is the adapter.
type RBI struct{}

// New returns the adapter.
func New() *RBI { return &RBI{} }

func (*RBI) ID() string   { return sourceID }
func (*RBI) Name() string { return "Reserve Bank of India" }
func (*RBI) Home() string { return home }

// Crawl fetches new notifications (ids above the highest seen), walks back
// through older ones for backfill, and re-checks a few master directions.
func (r *RBI) Crawl(ctx context.Context, env *source.Env, opt source.Options, emit func(*model.Document) error) error {
	md := r.loadMDIDs(env)
	if ids, err := r.fetchMDIDs(ctx, env); err != nil {
		env.Log.Warn("rbi: master direction list", "err", err)
	} else if len(ids) > 0 {
		for id := range ids {
			md[id] = true
		}
		r.saveMDIDs(env, md)
	}

	latest, err := r.latestID(ctx, env)
	if err != nil {
		return fmt.Errorf("rbi: find latest id: %w", err)
	}
	maxID, _ := strconv.Atoi(env.State.State(sourceID, "max_id"))
	minID, _ := strconv.Atoi(env.State.State(sourceID, "min_id"))
	if maxID == 0 {
		maxID, minID = latest, latest+1 // first run: backfill downward from the latest
	}

	fetched := 0
	budget := func() bool { return opt.MaxNew == 0 || fetched < opt.MaxNew }

	// New documents, oldest first so a cut-off run resumes cleanly.
	for id := maxID + 1; id <= latest && budget(); id++ {
		if err := r.crawlID(ctx, env, id, md[id], emit); err != nil {
			return err
		}
		fetched++
		if err := env.State.SetState(sourceID, "max_id", strconv.Itoa(id)); err != nil {
			return err
		}
	}
	if maxID < latest && !budget() {
		env.Log.Info("rbi: stopped at MaxNew; the rest come next run")
	}
	if minID == latest+1 && maxID == latest {
		// first run: make sure the latest itself is fetched
		if err := r.crawlID(ctx, env, latest, md[latest], emit); err != nil {
			return err
		}
		minID = latest
		env.State.SetState(sourceID, "min_id", strconv.Itoa(minID))
		env.State.SetState(sourceID, "max_id", strconv.Itoa(latest))
	}

	// Backfill older ids.
	for n := 0; n < opt.Backfill && minID > 1; n++ {
		minID--
		if err := r.crawlID(ctx, env, minID, md[minID], emit); err != nil {
			return err
		}
		if err := env.State.SetState(sourceID, "min_id", strconv.Itoa(minID)); err != nil {
			return err
		}
	}

	// Master directions are updated in place when amended: re-check some each
	// run (conditional requests make unchanged ones cheap), and fetch any we
	// have never seen.
	ids := make([]int, 0, len(md))
	for id := range md {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	cursor, _ := strconv.Atoi(env.State.State(sourceID, "md_cursor"))
	refreshed := 0
	for _, id := range ids {
		if !env.State.HasDocument(docID(id)) && budget() {
			if err := r.crawlID(ctx, env, id, true, emit); err != nil {
				return err
			}
			fetched++
		}
	}
	for i := 0; i < len(ids) && refreshed < opt.Refresh; i++ {
		id := ids[(cursor+i)%len(ids)]
		if err := r.crawlID(ctx, env, id, true, emit); err != nil {
			return err
		}
		refreshed++
	}
	if len(ids) > 0 {
		env.State.SetState(sourceID, "md_cursor", strconv.Itoa((cursor+refreshed)%len(ids)))
	}
	return nil
}

func docID(id int) string { return fmt.Sprintf("rbi-%d", id) }

func (r *RBI) crawlID(ctx context.Context, env *source.Env, id int, isMD bool, emit func(*model.Document) error) error {
	u := fmt.Sprintf(notifURL, id)
	if isMD {
		u = fmt.Sprintf(mdURL, id)
	}
	res, err := env.Fetch.Get(ctx, u)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		env.Log.Warn("rbi: fetch failed", "id", id, "err", err)
		return nil // skip this id; it is retried on a refresh or a full re-crawl
	}
	if res.NotModified || res.Status == http.StatusNotFound {
		return nil
	}
	if res.Status != http.StatusOK {
		env.Log.Warn("rbi: unexpected status", "id", id, "status", res.Status)
		return nil
	}
	d, err := Parse(res.Body, id, isMD)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		env.Log.Warn("rbi: parse failed", "id", id, "err", err)
		return nil
	}
	d.OfficialURL = u
	return emit(d)
}

// ---------------------------------------------------------------- discovery

var reNotifID = regexp.MustCompile(`(?i)NotificationUser\.aspx\?Id=(\d+)`)
var reMDID = regexp.MustCompile(`(?i)BS_ViewMasDirections\.aspx\?id=(\d+)`)

func (r *RBI) latestID(ctx context.Context, env *source.Env) (int, error) {
	res, err := env.Fetch.Get(ctx, rssURL)
	best := 0
	if err == nil && res.Status == http.StatusOK {
		best = maxID(res.Body)
	}
	if best == 0 {
		res, err = env.Fetch.Get(ctx, home+"/Scripts/NotificationUser.aspx")
		if err != nil {
			return 0, err
		}
		best = maxID(res.Body)
	}
	if best == 0 {
		// The feed may be unchanged (304); fall back to what we know.
		if v, _ := strconv.Atoi(env.State.State(sourceID, "max_id")); v > 0 {
			return v, nil
		}
		return 0, errors.New("no notification ids found")
	}
	return best, nil
}

func maxID(b []byte) int {
	best := 0
	for _, m := range reNotifID.FindAllSubmatch(b, -1) {
		if n, _ := strconv.Atoi(string(m[1])); n > best {
			best = n
		}
	}
	return best
}

// MDIDs returns the master direction ids linked from the list page.
func MDIDs(page []byte) map[int]bool {
	out := map[int]bool{}
	for _, m := range reMDID.FindAllSubmatch(page, -1) {
		if n, _ := strconv.Atoi(string(m[1])); n > 0 {
			out[n] = true
		}
	}
	return out
}

func (r *RBI) fetchMDIDs(ctx context.Context, env *source.Env) (map[int]bool, error) {
	res, err := env.Fetch.Get(ctx, mdListURL)
	if err != nil {
		return nil, err
	}
	if res.NotModified || res.Status != http.StatusOK {
		return nil, nil
	}
	return MDIDs(res.Body), nil
}

func (r *RBI) loadMDIDs(env *source.Env) map[int]bool {
	out := map[int]bool{}
	var ids []int
	if json.Unmarshal([]byte(env.State.State(sourceID, "md_ids")), &ids) == nil {
		for _, id := range ids {
			out[id] = true
		}
	}
	return out
}

func (r *RBI) saveMDIDs(env *source.Env, md map[int]bool) {
	ids := make([]int, 0, len(md))
	for id := range md {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	b, _ := json.Marshal(ids)
	env.State.SetState(sourceID, "md_ids", string(b))
}

// ---------------------------------------------------------------- parsing

// ErrNotFound means the page exists but holds no document (unused id).
var ErrNotFound = errors.New("rbi: no document on page")

var (
	reWithdrawn  = regexp.MustCompile(`(?i)^\s*(withdrawn|superseded|repealed)\b`)
	reSalutation = regexp.MustCompile(`(?i)^(madam|dear sir|sir|dear madam|madam / dear sir|madam/ ?dear sir)\b`)
)

// Parse reads a notification or master direction page.
func Parse(page []byte, id int, isMD bool) (*model.Document, error) {
	root, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil, err
	}
	titleCell := extract.Find(root, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.DataAtom == atom.Td && extract.HasClass(n, "tableheader") &&
			extract.Find(n, extract.IsElement(atom.B)) != nil && strings.TrimSpace(extract.InnerText(n)) != ""
	})
	if titleCell == nil {
		return nil, ErrNotFound
	}
	title := extract.InnerText(extract.Find(titleCell, extract.IsElement(atom.B)))
	if title == "" {
		return nil, ErrNotFound
	}

	d := &model.Document{
		ID:        docID(id),
		Regulator: sourceID,
		DocType:   "notification",
		Title:     title,
		Slug:      enrich.Slug(title),
		Status:    "active",
	}
	if isMD || strings.Contains(strings.ToLower(title), "master direction") {
		d.DocType = "master_direction"
	} else if strings.Contains(strings.ToLower(title), "master circular") {
		d.DocType = "master_circular"
	}

	// PDF link: an anchor to a .pdf inside a header cell.
	if a := extract.Find(root, func(n *html.Node) bool {
		if n.Type != html.ElementNode || n.DataAtom != atom.A {
			return false
		}
		href := strings.ToLower(extract.Attr(n, "href"))
		return strings.HasSuffix(href, ".pdf") && strings.Contains(href, "rbidocs")
	}); a != nil {
		d.PDFURL = extract.Attr(a, "href")
	}

	// Withdrawn banner (red text above the document).
	for _, sp := range extract.FindAll(root, func(n *html.Node) bool {
		return n.Type == html.ElementNode && (n.DataAtom == atom.Span || n.DataAtom == atom.P) &&
			strings.Contains(strings.ReplaceAll(strings.ToLower(extract.Attr(n, "style")), " ", ""), "color:red")
	}) {
		t := extract.InnerText(sp)
		if reWithdrawn.MatchString(t) {
			d.Status, d.StatusNote = "withdrawn", t
			break
		}
	}

	content := extract.Find(root, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.DataAtom == atom.Tr && extract.HasClass(n, "tablecontent2")
	})
	if content == nil {
		return nil, ErrNotFound
	}
	text, anchors := extract.HTMLText(content)
	d.Body = text

	head := text
	if len(head) > 700 {
		head = head[:700]
	}
	if dates := enrich.FindDates(head); len(dates) > 0 {
		d.IssuedOn = dates[0].Date.Format("2006-01-02")
		d.RefNumbers = enrich.FindRefs(head[:dates[0].Start])
		d.Addressees = addressees(text[dates[0].End:], title)
	} else {
		d.RefNumbers = enrich.FindRefs(firstLine(text, 3))
	}
	if len(d.RefNumbers) > 0 {
		d.Number = d.RefNumbers[0]
	}

	seen := map[string]bool{}
	for _, a := range anchors {
		target := linkTarget(a.Href)
		if target == "" || target == fmt.Sprintf("rbi:%d", id) || seen[target] {
			continue
		}
		seen[target] = true
		d.Links = append(d.Links, model.Link{Target: target, Label: a.Text, Context: enrich.SentenceAround(text, a.Offset)})
	}
	return d, nil
}

// sameText compares two strings ignoring case, punctuation and spacing.
func sameText(a, b string) bool {
	norm := func(s string) string {
		var sb strings.Builder
		for _, r := range strings.ToLower(s) {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				sb.WriteRune(r)
			}
		}
		return sb.String()
	}
	return norm(a) != "" && norm(a) == norm(b)
}

func linkTarget(href string) string {
	if m := reNotifID.FindStringSubmatch(href); m != nil {
		return "rbi:" + m[1]
	}
	if m := reMDID.FindStringSubmatch(href); m != nil {
		return "rbi:" + m[1]
	}
	return ""
}

func firstLine(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

// addressees returns the lines between the date and the salutation or title.
func addressees(after, title string) string {
	var out []string
	for _, line := range strings.Split(after, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(out) > 0 {
				break
			}
			continue
		}
		if reSalutation.MatchString(line) || sameText(line, title) || len(out) >= 6 {
			break
		}
		out = append(out, line)
	}
	s := strings.Join(out, "; ")
	if len(s) > 400 {
		s = s[:400]
	}
	return s
}
