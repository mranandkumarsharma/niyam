package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// PDFResult is the text of a PDF. Pages are separated by form feeds in Text.
type PDFResult struct {
	Text    string
	Pages   int
	OCRUsed bool
}

// ErrNoPDFTools is returned when pdftotext is not installed.
var ErrNoPDFTools = errors.New("extract: pdftotext not found (install poppler)")

// PDFExtractor runs poppler's pdftotext, falling back to OCR with tesseract
// for scanned documents.
type PDFExtractor struct {
	// MaxOCRPages bounds OCR work per document (default 40).
	MaxOCRPages int
	// Timeout per document (default 3 minutes).
	Timeout time.Duration

	once  sync.Once
	langs string
}

// Available reports whether pdftotext is on PATH.
func (e *PDFExtractor) Available() bool {
	_, err := exec.LookPath("pdftotext")
	return err == nil
}

// Extract returns the text of a PDF.
func (e *PDFExtractor) Extract(ctx context.Context, pdf []byte) (PDFResult, error) {
	if !e.Available() {
		return PDFResult{}, ErrNoPDFTools
	}
	timeout := e.Timeout
	if timeout == 0 {
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "niyam-pdf-")
	if err != nil {
		return PDFResult{}, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "in.pdf")
	if err := os.WriteFile(in, pdf, 0o600); err != nil {
		return PDFResult{}, err
	}
	out, err := exec.CommandContext(ctx, "pdftotext", "-enc", "UTF-8", "-eol", "unix", in, "-").Output()
	if err != nil {
		return PDFResult{}, fmt.Errorf("pdftotext: %w", err)
	}
	pages := strings.Split(strings.TrimRight(string(out), "\f"), "\f")
	res := PDFResult{Pages: len(pages)}
	for i := range pages {
		pages[i] = ReflowPDFText(pages[i])
	}
	res.Text = strings.Join(pages, "\f")
	if !lowText(pages) {
		return res, nil
	}
	ocr, n, err := e.ocr(ctx, in, dir)
	if err != nil || strings.TrimSpace(ocr) == "" {
		return res, nil // keep whatever pdftotext found
	}
	res.Text, res.OCRUsed = ocr, true
	if n > res.Pages {
		res.Pages = n
	}
	return res, nil
}

// lowText reports a PDF whose text layer is missing or near-empty (a scan).
func lowText(pages []string) bool {
	total := 0
	for _, p := range pages {
		total += len(strings.TrimSpace(p))
	}
	return len(pages) == 0 || total/len(pages) < 200
}

// OCRLanguages returns the tesseract languages to use: English, plus Hindi
// when its traineddata is installed.
func (e *PDFExtractor) OCRLanguages() string {
	e.once.Do(func() {
		e.langs = "eng"
		out, err := exec.Command("tesseract", "--list-langs").CombinedOutput()
		if err == nil && bytes.Contains(out, []byte("\nhin")) {
			e.langs = "eng+hin"
		}
	})
	return e.langs
}

func (e *PDFExtractor) ocr(ctx context.Context, pdfPath, dir string) (string, int, error) {
	if _, err := exec.LookPath("tesseract"); err != nil {
		return "", 0, err
	}
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		return "", 0, err
	}
	maxPages := e.MaxOCRPages
	if maxPages == 0 {
		maxPages = 40
	}
	prefix := filepath.Join(dir, "page")
	cmd := exec.CommandContext(ctx, "pdftoppm", "-r", "150", "-gray", "-png", "-l", fmt.Sprint(maxPages), pdfPath, prefix)
	if err := cmd.Run(); err != nil {
		return "", 0, fmt.Errorf("pdftoppm: %w", err)
	}
	imgs, _ := filepath.Glob(prefix + "*.png")
	sort.Strings(imgs)
	langs := e.OCRLanguages()
	var pages []string
	for _, img := range imgs {
		out, err := exec.CommandContext(ctx, "tesseract", img, "-", "-l", langs, "--psm", "3").Output()
		if err != nil {
			return "", 0, fmt.Errorf("tesseract: %w", err)
		}
		pages = append(pages, ReflowPDFText(string(out)))
	}
	return strings.Join(pages, "\f"), len(pages), nil
}

// ReflowPDFText joins lines that were broken only for layout, keeping
// paragraph breaks, list items and numbered clauses on their own lines.
func ReflowPDFText(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	lines := strings.Split(s, "\n")
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, raw := range lines {
		line := strings.Join(strings.Fields(raw), " ")
		if line == "" {
			flush()
			out = append(out, "")
			continue
		}
		if cur.Len() == 0 {
			cur.WriteString(line)
			continue
		}
		prev := cur.String()
		if startsNewBlock(line) || endsBlock(prev) {
			flush()
			cur.WriteString(line)
			continue
		}
		if strings.HasSuffix(prev, "-") && !strings.HasSuffix(prev, " -") {
			cur.Reset()
			cur.WriteString(strings.TrimSuffix(prev, "-") + line)
			continue
		}
		cur.WriteByte(' ')
		cur.WriteString(line)
	}
	flush()
	return collapseBlankLines(strings.TrimSpace(strings.Join(out, "\n")))
}

func startsNewBlock(line string) bool {
	if line == "" {
		return true
	}
	// Numbered clauses: "1.", "2.1", "(a)", "(iv)", "a)", bullets.
	r := []rune(line)
	switch r[0] {
	case '•', '●', '▪', '◦', '-', '–', '*':
		return true
	case '(':
		if i := strings.IndexByte(line, ')'); i > 0 && i <= 6 {
			return true
		}
	}
	if len(r) > 1 && r[0] >= '0' && r[0] <= '9' {
		i := 0
		for i < len(r) && (r[i] >= '0' && r[i] <= '9' || r[i] == '.') {
			i++
		}
		if i < len(r) && i > 0 && (r[i-1] == '.' || r[i] == ')') && (i+1 >= len(r) || r[i] == ' ' || r[i] == ')') {
			return true
		}
	}
	return false
}

func endsBlock(prev string) bool {
	// A short line that ends a sentence (headings, signatures) ends the block.
	t := strings.TrimSpace(prev)
	if t == "" {
		return true
	}
	if len(t) < 45 && !strings.HasSuffix(t, ",") && !strings.HasSuffix(t, "-") {
		last := t[len(t)-1]
		if last == '.' || last == ':' || last == ';' || (last >= 'A' && last <= 'Z' && strings.ToUpper(t) == t) {
			return true
		}
	}
	return false
}
