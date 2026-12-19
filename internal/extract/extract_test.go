package extract

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestHTMLText(t *testing.T) {
	src := `<div><p>RBI/2026-27/338<br> DOR.LIC.REC.No.282/07-01-000/2026-27 </p>
<p align="right">December 15, 2026</p>
<p>Please refer to the <a href="https://rbi.org.in/Scripts/BS_ViewMasDirections.aspx?id=13205">Directions, 2025</a> (hereinafter).</p>
<table><tr><td>A</td><td>B</td></tr><tr><td>C</td><td>D</td></tr></table>
<script>bad()</script></div>`
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	text, anchors := HTMLText(doc)
	for _, want := range []string{"RBI/2026-27/338\nDOR.LIC.REC.No.282/07-01-000/2026-27", "December 15, 2026", "Please refer to the Directions, 2025 (hereinafter).", "A | B\nC | D"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "bad()") {
		t.Error("script content leaked")
	}
	if len(anchors) != 1 || anchors[0].Text != "Directions, 2025" || !strings.Contains(anchors[0].Href, "id=13205") {
		t.Fatalf("anchors = %+v", anchors)
	}
	if !strings.HasPrefix(text[anchors[0].Offset:], "Directions, 2025") {
		t.Errorf("anchor offset wrong: %q", text[anchors[0].Offset:])
	}
}

func TestReflowPDFText(t *testing.T) {
	in := "CIRCULAR\n\nSubject: Review of the frame-\nwork for stock brokers\nwhich is long.\n1. All brokers shall\ncomply.\n(a) first item\n(b) second item\n"
	got := ReflowPDFText(in)
	want := []string{"CIRCULAR", "Subject: Review of the framework for stock brokers which is long.", "1. All brokers shall comply.", "(a) first item", "(b) second item"}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}
