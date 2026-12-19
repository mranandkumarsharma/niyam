// Package enrich derives structure from a document's text with transparent
// rules: reference numbers, the amendment graph, entity and topic tags,
// effective dates and deadlines, obligations, an extractive summary, and
// passages for search. Rules are deliberately simple and testable; an LLM
// can refine the output later, but nothing here depends on one.
package enrich

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"math/bits"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/mranandkumarsharma/niyam/internal/model"
)

// Result is everything derived from one document.
type Result struct {
	Refs        []string
	Edges       []model.Edge
	Events      []model.Event
	Obligations []model.Obligation
	Passages    []model.Passage
	Entities    []string
	Topics      []string
	Summary     string
	TextHash    string
	SimHash     string
	Words       int
}

// Document enriches d in place (summary, entities, topics) and returns the
// derived records.
func Document(d *model.Document) Result {
	body := d.Body
	head := body
	if len(head) > 1500 {
		head = head[:1500]
	}
	var r Result

	// Own reference numbers: those near the top, plus any the source gave.
	own := map[string]bool{}
	for _, ref := range d.RefNumbers {
		own[NormalizeRef(ref)] = true
	}
	// The header (before the date line) holds the document's own numbers;
	// references after it usually point at other documents.
	headEnd := firstN(body, 250)
	if ds := FindDates(firstN(body, 600)); len(ds) > 0 {
		headEnd = body[:ds[0].Start]
	}
	topRefs := FindRefs(headEnd)
	for _, ref := range topRefs {
		own[ref] = true
	}
	if d.Number == "" && len(topRefs) > 0 {
		d.Number = topRefs[0]
	}
	if d.Number != "" {
		own[NormalizeRef(d.Number)] = true
	}
	for ref := range own {
		r.Refs = append(r.Refs, ref)
	}
	sort.Strings(r.Refs)

	r.Edges = Edges(d, own)
	r.Entities = Entities(d.Addressees + "\n" + d.Title + "\n" + head)
	r.Topics = Topics(d.Title + "\n" + firstN(body, 6000))
	r.Events = Events(body, d.IssuedOn)
	r.Obligations = Obligations(body)
	r.Passages = Passages(body)
	if d.Summary == "" {
		d.Summary = Summary(body, d.Title)
	}
	r.Summary = d.Summary
	norm := normalizeForHash(body)
	sum := sha256.Sum256([]byte(d.Title + "\n" + norm))
	r.TextHash = hex.EncodeToString(sum[:])
	r.SimHash = fmt.Sprintf("%016x", SimHash(norm))
	r.Words = len(strings.Fields(body))
	d.Entities, d.Topics = r.Entities, r.Topics
	return r
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// avoid cutting a UTF-8 sequence
	for n > 0 && n < len(s) && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func normalizeForHash(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// ---------------------------------------------------------------- sentences

var reSentenceEnd = regexp.MustCompile(`([.;:?!])\s+([("“'A-Z0-9])`)

// Sentences splits text into sentences, treating line breaks as boundaries
// and avoiding splits after common abbreviations.
func Sentences(s string) []string {
	var out []string
	for _, para := range strings.Split(s, "\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		marked := reSentenceEnd.ReplaceAllStringFunc(para, func(m string) string {
			return m[:1] + "\x00" + strings.TrimLeft(m[1:], " \t")
		})
		parts := strings.Split(marked, "\x00")
		var buf string
		for _, p := range parts {
			if buf != "" && endsWithAbbrev(buf) {
				buf += " " + p
				continue
			}
			if buf != "" {
				out = append(out, strings.TrimSpace(buf))
			}
			buf = p
		}
		if strings.TrimSpace(buf) != "" {
			out = append(out, strings.TrimSpace(buf))
		}
	}
	return out
}

var abbrevs = []string{"No.", "no.", "Rs.", "viz.", "i.e.", "e.g.", "Ltd.", "Co.", "Sr.", "Dr.", "Mr.", "Ms.", "Smt.", "Shri.", "St.", "para.", "Para.", "Sec.", "Vol.", "w.e.f.", "etc.", "Govt.", "Dept.", "Cir.", "Reg.", "Annex.", "Fig.", "S.", "R."}

func endsWithAbbrev(s string) bool {
	for _, a := range abbrevs {
		if strings.HasSuffix(s, a) {
			return true
		}
	}
	// "2." in "Section 2. " style numbering or a single capital initial "A."
	f := strings.Fields(s)
	if len(f) > 0 {
		last := f[len(f)-1]
		if len(last) <= 3 && strings.HasSuffix(last, ".") {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- edges

var (
	reSupersede = regexp.MustCompile(`(?i)\bsupersed|\bin supersession of\b|\bstands? replaced\b|\breplaces?\b`)
	reWithdraw  = regexp.MustCompile(`(?i)\bwithdrawn\b|\brepeal(?:s|ed|ing)?\b|\brescind(?:s|ed|ing)?\b|\bwithdraws?\b|\bceases? to (?:be in force|have effect)`)
	// Verbs only: "amendments contained in X" or "the amendments proposed in X" only refer to X.
	reAmend       = regexp.MustCompile(`(?i)\bamend(?:s|ed|ing)?\b|\bpartial modification\b|\bmodif(?:y|ies|ied|ying)\b|\bsubstitut(?:e|ed|ing)\b|\binsert(?:s|ed|ing)?\b|\bdelet(?:e|ed|ing)\b|\brevis(?:e|es|ed|ing)\b`)
	reConsolidate = regexp.MustCompile(`(?i)\bconsolidat|\bmaster direction[s]? .{0,40}\bincorporat|\bcompil`)
)

// classifyRelation reads the sentence that mentions another document.
func classifyRelation(sentence string) string {
	switch {
	case reSupersede.MatchString(sentence):
		return model.RelSupersedes
	case reWithdraw.MatchString(sentence):
		return model.RelWithdraws
	case reAmend.MatchString(sentence):
		return model.RelAmends
	case reConsolidate.MatchString(sentence):
		return model.RelConsolidates
	default:
		return model.RelRefersTo
	}
}

var relRank = map[string]int{model.RelSupersedes: 5, model.RelWithdraws: 4, model.RelAmends: 3, model.RelConsolidates: 2, model.RelRefersTo: 1}

// Edges finds references to other documents, by hyperlink or by reference
// number, and labels each with a relation read from its sentence. One edge is
// kept per target, with the strongest relation found.
func Edges(d *model.Document, own map[string]bool) []model.Edge {
	best := map[string]*model.Edge{}
	addRel := func(target, label, sentence, rel string) {
		if target == "" || own[target] || target == selfKey(d) {
			return
		}
		ev := strings.TrimSpace(sentence)
		if len(ev) > 400 {
			ev = firstN(ev, 400) + "…"
		}
		if e, ok := best[target]; ok {
			if relRank[rel] > relRank[e.Relation] {
				e.Relation, e.Evidence = rel, ev
			}
			if e.TargetLabel == "" {
				e.TargetLabel = label
			}
			return
		}
		best[target] = &model.Edge{FromID: d.ID, Target: target, Relation: rel, TargetLabel: label, Evidence: ev}
	}
	for _, l := range d.Links {
		addRel(l.Target, l.Label, l.Context, classifyLink(l.Context, l.Label))
	}
	for _, s := range Sentences(d.Body) {
		for _, sp := range FindRefSpans(s) {
			addRel(sp.Ref, sp.Ref, s, classifyLink(s, s[sp.Start:sp.End]))
		}
	}
	keys := make([]string, 0, len(best))
	for k := range best {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]model.Edge, 0, len(keys))
	for _, k := range keys {
		out = append(out, *best[k])
	}
	return out
}

// classifyLink reads the relation from the words that govern a link: the
// clause before it ("in supersession of <X>", "hereby amends <X>") and, for
// supersession or withdrawal only, a few words after it ("<X> stands
// withdrawn"). "…adhere to <X>, and paragraph 7 shall be amended" or "<X>, as
// amended from time to time" are only references.
func classifyLink(sentence, label string) string {
	i := -1
	if label != "" {
		i = strings.Index(sentence, label)
	}
	if i < 0 {
		return classifyRelation(sentence)
	}
	// The governing clause starts after the last comma, semicolon or opening
	// bracket before the reference: in "…stand repealed, as communicated vide
	// circular no. X", the clause about X is "as communicated vide circular no.".
	before := sentence[:i]
	if j := strings.LastIndexAny(before, ",;(:"); j >= 0 {
		before = before[j+1:]
	}
	if len(before) > 220 {
		before = before[len(before)-220:]
		for len(before) > 0 && !utf8Start(before[0]) {
			before = before[1:]
		}
	}
	// After the reference only "<X> [dated …] is amended / stands withdrawn"
	// counts; ", and paragraph 7 shall be amended" is about something else.
	after := reDatePrefix.ReplaceAllString(strings.TrimSpace(sentence[i+len(label):]), "")
	if len(after) > 60 {
		after = firstN(after, 60)
	}
	before = reAsAmended.ReplaceAllString(before, " ")
	switch {
	case reSupersede.MatchString(before) || reSupersededAfter.MatchString(after):
		return model.RelSupersedes
	case reWithdraw.MatchString(before) || reWithdrawnAfter.MatchString(after):
		return model.RelWithdraws
	case reAmend.MatchString(before) || reAmendedAfter.MatchString(after):
		return model.RelAmends
	case reConsolidate.MatchString(before):
		return model.RelConsolidates
	default:
		return model.RelRefersTo
	}
}

var (
	reAsAmended       = regexp.MustCompile(`(?i)\bas amended(?: from time to time| up to date| till date)?`)
	reSupersededAfter = regexp.MustCompile(`(?i)^,?\s*(?:which\s+)?(?:stands?|is|are|shall stand|shall be|has been|have been|was|were) (?:hereby )?(?:superseded|replaced)`)
	reDatePrefix      = regexp.MustCompile(`(?i)^,?\s*(?:dated|of)\s+(?:\d{1,2}(?:st|nd|rd|th)?\s+)?[a-z]+\.?\s+(?:\d{1,2}(?:st|nd|rd|th)?,?\s+)?\d{4},?`)
	reAmendedAfter    = regexp.MustCompile(`(?i)^,?\s*(?:which\s+)?(?:stands?|is|are|shall stand|shall be|has been|have been|was|were) (?:hereby |further )?(?:amended|modified)`)
	reWithdrawnAfter  = regexp.MustCompile(`(?i)^,?\s*(?:which\s+)?(?:stands?|is|are|shall stand|shall be|has been|have been|was|were) (?:hereby )?(?:withdrawn|repealed|rescinded)`)
)

var (
	reAmendmentWord  = regexp.MustCompile(`(?i)\(?\b(?:(?:first|second|third|fourth|fifth|sixth|seventh|eighth|ninth|tenth|\d+(?:st|nd|rd|th))\s+)?amendments?\)?`)
	reYear           = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
	reNonWord        = regexp.MustCompile(`[^a-z0-9]+`)
	reAmendmentTitle = regexp.MustCompile(`(?i)\bamendment`)
)

// IsAmendmentTitle reports titles like "… (Amendment) Regulations, 2026" or
// "… Second Amendment Directions, 2026".
func IsAmendmentTitle(title string) bool {
	return reAmendmentTitle.MatchString(title)
}

// BaseTitle normalises a title for matching an amendment to what it amends:
// lower case, without "Amendment", ordinals, years and punctuation.
func BaseTitle(title string) string {
	t := reAmendmentWord.ReplaceAllString(title, " ")
	t = reYear.ReplaceAllString(t, " ")
	t = reNonWord.ReplaceAllString(strings.ToLower(t), " ")
	return strings.Join(strings.Fields(t), " ")
}

func selfKey(d *model.Document) string {
	// Source keys look like "rbi:13205"; document ids like "rbi-13205".
	if i := strings.IndexByte(d.ID, '-'); i > 0 {
		return d.ID[:i] + ":" + d.ID[i+1:]
	}
	return ""
}

// SentenceAround returns the sentence of text containing offset.
func SentenceAround(text string, offset int) string {
	if offset < 0 || offset > len(text) {
		return ""
	}
	start := strings.LastIndexAny(text[:offset], "\n") + 1
	// back up to the previous sentence end on this line
	for i := offset - 1; i > start; i-- {
		if (text[i] == '.' || text[i] == ';') && i+1 < len(text) && text[i+1] == ' ' && !endsWithAbbrev(text[start:i+1]) {
			start = i + 2
			break
		}
	}
	end := len(text)
	if j := strings.IndexByte(text[offset:], '\n'); j >= 0 {
		end = offset + j
	}
	for i := offset; i < end-1; i++ {
		if (text[i] == '.' || text[i] == ';') && text[i+1] == ' ' && !endsWithAbbrev(text[start:i+1]) {
			end = i + 1
			break
		}
	}
	return strings.TrimSpace(text[start:end])
}

// ---------------------------------------------------------------- tags

type tagRule struct {
	tag string
	re  *regexp.Regexp
}

var entityRules = []tagRule{
	{"commercial_bank", regexp.MustCompile(`(?i)\b(scheduled commercial banks?|all commercial banks|public sector banks?|private sector banks?|foreign banks?)\b`)},
	{"small_finance_bank", regexp.MustCompile(`(?i)\bsmall finance banks?\b`)},
	{"payments_bank", regexp.MustCompile(`(?i)\bpayments? banks?\b`)},
	{"cooperative_bank", regexp.MustCompile(`(?i)\b(urban co-?operative banks?|state co-?operative banks?|central co-?operative banks?|rural co-?operative banks?|ucbs?|stcbs?|dccbs?)\b`)},
	{"rrb", regexp.MustCompile(`(?i)\b(regional rural banks?|rrbs?)\b`)},
	{"local_area_bank", regexp.MustCompile(`(?i)\blocal area banks?\b`)},
	{"nbfc", regexp.MustCompile(`(?i)\b(nbfcs?|non-?banking financial compan(?:y|ies)|housing finance compan(?:y|ies)|hfcs?|asset reconstruction compan(?:y|ies)|arcs?|microfinance institutions?)\b`)},
	{"aifi", regexp.MustCompile(`(?i)\b(all india financial institutions?|aifis?|nabard|sidbi|exim bank|nhb)\b`)},
	{"payment_system_operator", regexp.MustCompile(`(?i)\b(payment system (?:operators?|providers?|participants?)|psos?|payment aggregators?|prepaid payment instruments?|ppi issuers?|card networks?|bbps)\b`)},
	{"authorised_dealer", regexp.MustCompile(`(?i)\b(authori[sz]ed dealers?|ad category|ad banks?|full fledged money changers?|ffmcs?)\b`)},
	{"credit_information_company", regexp.MustCompile(`(?i)\bcredit information compan(?:y|ies)\b`)},
	{"stock_broker", regexp.MustCompile(`(?i)\b(stock ?brokers?|trading members?|clearing members?)\b`)},
	{"depository", regexp.MustCompile(`(?i)\b(depositor(?:y|ies)|depository participants?|nsdl|cdsl)\b`)},
	{"exchange", regexp.MustCompile(`(?i)\b(stock exchanges?|recogni[sz]ed stock exchanges?|clearing corporations?|market infrastructure institutions?|miis?)\b`)},
	{"mutual_fund", regexp.MustCompile(`(?i)\b(mutual funds?|asset management compan(?:y|ies)|amcs?|trustees of mutual funds?)\b`)},
	{"listed_entity", regexp.MustCompile(`(?i)\b(listed (?:entit(?:y|ies)|compan(?:y|ies))|issuers?|lodr)\b`)},
	{"investment_adviser", regexp.MustCompile(`(?i)\b(investment advis[eo]rs?|research analysts?)\b`)},
	{"portfolio_manager", regexp.MustCompile(`(?i)\bportfolio managers?\b`)},
	{"aif", regexp.MustCompile(`(?i)\b(alternative investment funds?|aifs?|venture capital funds?)\b`)},
	{"fpi", regexp.MustCompile(`(?i)\b(foreign portfolio investors?|fpis?|designated depository participants?)\b`)},
	{"credit_rating_agency", regexp.MustCompile(`(?i)\b(credit rating agenc(?:y|ies)|cras?)\b`)},
	{"registrar_transfer_agent", regexp.MustCompile(`(?i)\b(registrars? to an issue|share transfer agents?|rtas?)\b`)},
	{"reit_invit", regexp.MustCompile(`(?i)\b(reits?|invits?|real estate investment trusts?|infrastructure investment trusts?)\b`)},
	{"merchant_banker", regexp.MustCompile(`(?i)\bmerchant bankers?\b`)},
	{"debenture_trustee", regexp.MustCompile(`(?i)\bdebenture trustees?\b`)},
	{"kyc_registration_agency", regexp.MustCompile(`(?i)\b(kyc registration agenc(?:y|ies)|kras?)\b`)},
}

var topicRules = []tagRule{
	{"kyc_aml", regexp.MustCompile(`(?i)\b(kyc|know your customer|anti-?money laundering|aml|cft|pmla|customer due diligence|beneficial owner)\b`)},
	{"digital_lending", regexp.MustCompile(`(?i)\b(digital lending|lending service providers?|dlas?|loan service providers?)\b`)},
	{"payments", regexp.MustCompile(`(?i)\b(upi|neft|rtgs|imps|payment systems?|prepaid payment|card transactions?|payment aggregators?|e-?mandate)\b`)},
	{"cyber_security_it", regexp.MustCompile(`(?i)\b(cyber ?security|information technology|it governance|cyber resilience|outsourcing of it|data localisation|cloud)\b`)},
	{"outsourcing", regexp.MustCompile(`(?i)\boutsourc`)},
	{"capital_adequacy", regexp.MustCompile(`(?i)\b(capital adequacy|basel|crar|risk weights?|tier i capital|leverage ratio)\b`)},
	{"asset_classification_provisioning", regexp.MustCompile(`(?i)\b(asset classification|provisioning|non-?performing assets?|npas?|income recognition|expected credit loss|ecl)\b`)},
	{"priority_sector", regexp.MustCompile(`(?i)\bpriority sector\b`)},
	{"interest_rates", regexp.MustCompile(`(?i)\b(interest rates? on (?:deposits|advances)|repo rate|external benchmark|mclr|base rate)\b`)},
	{"fema_forex", regexp.MustCompile(`(?i)\b(fema|foreign exchange management|external commercial borrowings?|ecbs?|liberalised remittance|lrs|overseas investment|fdi)\b`)},
	{"customer_service_grievance", regexp.MustCompile(`(?i)\b(customer service|grievance redress|ombudsman|complaints?|fair practices? code)\b`)},
	{"governance", regexp.MustCompile(`(?i)\b(corporate governance|board of directors|independent directors?|key managerial personnel|fit and proper|auditors?)\b`)},
	{"disclosures_reporting", regexp.MustCompile(`(?i)\b(disclosures?|reporting requirements?|returns? to be submitted|periodic reporting)\b`)},
	{"fraud", regexp.MustCompile(`(?i)\bfrauds?\b`)},
	{"credit_cards", regexp.MustCompile(`(?i)\b(credit cards?|debit cards?|co-?branded cards?)\b`)},
	{"gold", regexp.MustCompile(`(?i)\b(gold loans?|bullion|gold receipts?|sovereign gold)\b`)},
	{"ipo_issuance", regexp.MustCompile(`(?i)\b(initial public offer|ipos?|public issue|rights issue|icdr|qualified institutions placement)\b`)},
	{"insider_trading_market_abuse", regexp.MustCompile(`(?i)\b(insider trading|pit regulations|fraudulent and unfair trade|pfutp|market manipulation)\b`)},
	{"derivatives", regexp.MustCompile(`(?i)\b(derivatives?|futures|options|f&o|margin requirements?)\b`)},
	{"investor_protection", regexp.MustCompile(`(?i)\b(investor protection|investor grievance|scores|online dispute resolution|odr)\b`)},
	{"esg_climate", regexp.MustCompile(`(?i)\b(esg|brsr|climate|green deposits?|sustainab)\b`)},
	{"cooperative_banking", regexp.MustCompile(`(?i)\bco-?operative banks?\b`)},
	{"branch_authorisation", regexp.MustCompile(`(?i)\b(branch authori[sz]ation|business correspondents?|bcs?\b|banking outlets?)`)},
}

func applyRules(rules []tagRule, s string) []string {
	var out []string
	for _, r := range rules {
		if r.re.MatchString(s) {
			out = append(out, r.tag)
		}
	}
	return out
}

// Entities tags the kinds of regulated entity a document addresses.
func Entities(s string) []string { return applyRules(entityRules, s) }

// Topics tags subject areas.
func Topics(s string) []string { return applyRules(topicRules, s) }

// ---------------------------------------------------------------- events

var (
	reEffective = regexp.MustCompile(`(?i)(come into (?:force|effect)|comes? into (?:force|effect)|with effect from|w\.?e\.?f\.?|effective (?:from|date|on)|shall be effective|be applicable (?:from|with effect)|shall apply (?:from|with effect)|applicable from|in force from)`)
	reDeadline  = regexp.MustCompile(`(?i)(on or before|not later than|no later than|latest by|deadline|last date|by (?:the )?(?:end of|close of)|within (?:a period of )?\d+ (?:days|months)|timeline|due date|shall (?:submit|furnish|complete|comply|ensure)[^.]{0,80}\bby\b)`)
)

// Events finds effective dates and deadlines. Dates long before the issue
// date are ignored, since they are usually references to old circulars.
func Events(body, issuedOn string) []model.Event {
	var issued time.Time
	if issuedOn != "" {
		issued, _ = time.Parse("2006-01-02", issuedOn)
	}
	var out []model.Event
	seen := map[string]bool{}
	for _, s := range Sentences(body) {
		eff := reEffective.MatchString(s)
		dl := reDeadline.MatchString(s)
		if !eff && !dl {
			continue
		}
		for _, dm := range FindDates(s) {
			if !issued.IsZero() && dm.Date.Before(issued.AddDate(0, 0, -7)) {
				continue
			}
			kind := "effective"
			if dl && (!eff || deadlineCloser(s, dm.Start)) {
				kind = "deadline"
			}
			date := dm.Date.Format("2006-01-02")
			key := kind + date
			if seen[key] {
				continue
			}
			seen[key] = true
			text := s
			if len(text) > 500 {
				text = firstN(text, 500) + "…"
			}
			out = append(out, model.Event{Ord: len(out), Kind: kind, OnDate: date, Text: text})
			if len(out) >= 20 {
				return out
			}
		}
	}
	return out
}

// deadlineCloser reports whether a deadline phrase is nearer to the date at
// pos than an effective-date phrase.
func deadlineCloser(s string, pos int) bool {
	dist := func(re *regexp.Regexp) int {
		best := 1 << 30
		for _, m := range re.FindAllStringIndex(s, -1) {
			d := pos - m[1]
			if d < 0 {
				d = m[0] - pos
			}
			if d < 0 {
				d = -d
			}
			if d < best {
				best = d
			}
		}
		return best
	}
	return dist(reDeadline) < dist(reEffective)
}

// ---------------------------------------------------------------- obligations

var (
	reDuty    = regexp.MustCompile(`(?i)\b(shall (?:ensure|put in place|maintain|submit|furnish|report|disclose|obtain|adopt|implement|comply|not|have|be required|undertake|make|provide|frame|review|follow|keep|display|inform|intimate|carry out|conduct|appoint|establish|take|pay|file|upload|publish|place)|must|are (?:required|directed|advised|mandated) to|is (?:required|directed|mandated) to|should ensure|need to ensure|are hereby directed)\b`)
	reNotDuty = regexp.MustCompile(`(?i)\b(shall mean|shall have the (?:same )?meaning|shall be called|shall come into|shall be deemed|is hereby repealed|may be cited|shall stand)\b`)
)

// Obligations extracts sentences that place a duty on regulated entities.
func Obligations(body string) []model.Obligation {
	var out []model.Obligation
	seen := map[string]bool{}
	for _, s := range Sentences(body) {
		if len(s) < 30 || !reDuty.MatchString(s) || reNotDuty.MatchString(s) {
			continue
		}
		key := strings.ToLower(firstN(s, 120))
		if seen[key] {
			continue
		}
		seen[key] = true
		text := s
		if len(text) > 600 {
			text = firstN(text, 600) + "…"
		}
		due := ""
		if ds := FindDates(s); len(ds) > 0 && reDeadline.MatchString(s) {
			due = ds[0].Date.Format("2006-01-02")
		}
		out = append(out, model.Obligation{Ord: len(out), Text: text, DueOn: due})
		if len(out) >= 60 {
			break
		}
	}
	return out
}

// ---------------------------------------------------------------- summary

var reBoilerplate = regexp.MustCompile(`(?i)^(madam|dear sir|sir|to,?$|all |the chairman|the chief|the managing|yours faithfully|please refer|kindly refer|this has reference|attention is invited|you are aware|as you are aware|\(|annex|encl)`)

// Summary picks the first substantive sentences of the body, skipping the
// header block (numbers, dates, addressees, salutations).
func Summary(body, title string) string {
	var picked []string
	total := 0
	for _, s := range Sentences(body) {
		t := strings.TrimSpace(s)
		if len(t) < 60 || reBoilerplate.MatchString(t) || len(FindRefs(t)) > 0 && len(t) < 120 {
			continue
		}
		if strings.EqualFold(t, title) || isMostlyUpper(t) {
			continue
		}
		t = strings.TrimLeft(t, "0123456789.() ")
		picked = append(picked, t)
		total += len(t)
		if total > 280 || len(picked) == 2 {
			break
		}
	}
	out := strings.Join(picked, " ")
	if len(out) > 420 {
		out = firstN(out, 417)
		if i := strings.LastIndexByte(out, ' '); i > 300 {
			out = out[:i]
		}
		out += "…"
	}
	return out
}

func isMostlyUpper(s string) bool {
	up, letters := 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsUpper(r) {
				up++
			}
		}
	}
	return letters > 0 && up*10 > letters*7
}

// ---------------------------------------------------------------- passages

// Passages splits the body into chunks of roughly target size along
// paragraph boundaries, tracking the page (pages are separated by \f).
func Passages(body string) []model.Passage {
	const target, hardMax = 1800, 3200
	var out []model.Passage
	page := 1
	var buf strings.Builder
	bufPage := 1
	heading := ""
	flush := func() {
		t := strings.TrimSpace(buf.String())
		if t != "" {
			out = append(out, model.Passage{Ord: len(out), Page: bufPage, Heading: heading, Text: t})
		}
		buf.Reset()
	}
	for _, pageText := range strings.Split(body, "\f") {
		for _, para := range strings.Split(pageText, "\n") {
			para = strings.TrimSpace(para)
			if para == "" {
				continue
			}
			if looksLikeHeading(para) {
				if buf.Len() > target/2 {
					flush()
				}
				heading = para
			}
			for len(para) > hardMax { // very long paragraph: split on sentences
				cut := strings.LastIndex(para[:hardMax], ". ")
				if cut < hardMax/2 {
					cut = strings.LastIndexByte(para[:hardMax], ' ')
				}
				if cut <= 0 {
					cut = hardMax
					for cut > 0 && !utf8Start(para[cut]) {
						cut-- // do not split a multi-byte character
					}
					cut--
				}
				if buf.Len() > 0 {
					flush()
				}
				bufPage = page
				buf.WriteString(para[:cut+1])
				flush()
				para = strings.TrimSpace(para[cut+1:])
			}
			if buf.Len() > 0 && buf.Len()+len(para) > target {
				flush()
			}
			if buf.Len() == 0 {
				bufPage = page
			} else {
				buf.WriteByte('\n')
			}
			buf.WriteString(para)
		}
		page++
	}
	flush()
	return out
}

var reHeading = regexp.MustCompile(`^(?:chapter|part|section|annex(?:ure)?|appendix|schedule)\b|^[A-Z][A-Z ,&\-()]{6,80}$|^[IVX]+\.\s|^\d+\.\s+[A-Z][^.]{3,80}$`)

func looksLikeHeading(p string) bool {
	return len(p) < 100 && reHeading.MatchString(strings.TrimSpace(p))
}

// ---------------------------------------------------------------- hashing

// SimHash is a 64-bit similarity hash over word 3-shingles; near-identical
// texts differ in few bits.
func SimHash(s string) uint64 {
	words := strings.Fields(s)
	if len(words) == 0 {
		return 0
	}
	var v [64]int
	for i := 0; i+3 <= len(words) || i == 0; i++ {
		end := i + 3
		if end > len(words) {
			end = len(words)
		}
		h := fnv.New64a()
		h.Write([]byte(strings.Join(words[i:end], " ")))
		x := h.Sum64()
		for b := 0; b < 64; b++ {
			if x&(1<<uint(b)) != 0 {
				v[b]++
			} else {
				v[b]--
			}
		}
		if end == len(words) {
			break
		}
	}
	var out uint64
	for b := 0; b < 64; b++ {
		if v[b] > 0 {
			out |= 1 << uint(b)
		}
	}
	return out
}

// Hamming is the number of differing bits.
func Hamming(a, b uint64) int { return bits.OnesCount64(a ^ b) }

// ---------------------------------------------------------------- slugs

var reNonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug makes a URL slug from a title, at most 80 characters.
func Slug(title string) string {
	s := reNonSlug.ReplaceAllString(strings.ToLower(title), "-")
	s = strings.Trim(s, "-")
	if len(s) > 80 {
		s = s[:80]
		if i := strings.LastIndexByte(s, '-'); i > 40 {
			s = s[:i]
		}
	}
	if s == "" {
		s = "document"
	}
	return s
}
