// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pdf

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// buildPDF writes a minimal PDF with the given objects, numbered from 1;
// object 1 must be the catalog.
func buildPDF(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, 0, len(objs))
	for i, o := range objs {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func pdfStream(dict, data string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

func openPDF(t *testing.T, data []byte) *Reader {
	t.Helper()
	r, err := NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func rowTexts(t *testing.T, p Page) []string {
	t.Helper()
	rows, err := p.GetTextByRow()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, row := range rows {
		var b strings.Builder
		for _, x := range row.Content {
			b.WriteString(x.S)
		}
		if s := strings.TrimSpace(b.String()); s != "" {
			out = append(out, s)
		}
	}
	return out
}

const helvetica = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"

// formPage: the page itself has no text and no fonts; everything sits in a
// form XObject that the page paints with Do (as many invoice generators do).
func formPage() []byte {
	return buildPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /XObject << /Fm1 5 0 R >> >> /Contents 4 0 R >>",
		pdfStream("", "q 1 0 0 1 0 0 cm /Fm1 Do Q"),
		pdfStream("/Type /XObject /Subtype /Form /BBox [0 0 595 842] /Resources << /Font << /F1 6 0 R >> >>",
			"BT /F1 12 Tf 72 760 Td (Invoice 42) Tj 0 -20 Td (Total 9,99) Tj ET"),
		helvetica,
	)
}

func TestFormXObject_Text(t *testing.T) {
	p := openPDF(t, formPage()).Page(1)

	if got, want := rowTexts(t, p), []string{"Invoice 42", "Total 9,99"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("GetTextByRow = %q, want %q", got, want)
	}
	plain, err := p.GetPlainText(nil)
	if err != nil || !strings.Contains(plain, "Invoice 42") || !strings.Contains(plain, "Total 9,99") {
		t.Errorf("GetPlainText = %q, %v", plain, err)
	}
	var b strings.Builder
	for _, x := range p.Content().Text {
		b.WriteString(x.S)
	}
	if !strings.Contains(b.String(), "Invoice 42") {
		t.Errorf("Content = %q", b.String())
	}
}

func TestFormXObject_SelfReferenceIsBounded(t *testing.T) {
	// A form that paints itself twice: unbounded, this never ends.
	data := buildPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /Fm1 5 0 R >> >> /Contents 4 0 R >>",
		pdfStream("", "/Fm1 Do"),
		pdfStream("/Type /XObject /Subtype /Form /BBox [0 0 10 10] /Resources << /XObject << /Fm1 5 0 R >> /Font << /F1 6 0 R >> >>",
			"BT /F1 12 Tf (x) Tj ET /Fm1 Do /Fm1 Do"),
		helvetica,
	)
	p := openPDF(t, data).Page(1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rowTexts(t, p)
		_, _ = p.GetPlainText(nil)
		_ = p.Content()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("form recursion is not bounded")
	}
	plain, _ := p.GetPlainText(nil)
	if n := strings.Count(plain, "x"); n == 0 || n > maxFormCalls {
		t.Errorf("painted %d times, want 1..%d", n, maxFormCalls)
	}
}

func TestPage_CyclicPageTree(t *testing.T) {
	tests := []struct {
		name string
		objs []string
	}{
		{"pages node lists itself", []string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [2 0 R] /Count 5 >>",
		}},
		{"child lists its parent", []string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 5 >>",
			"<< /Type /Pages /Parent 2 0 R /Kids [2 0 R] /Count 5 >>",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := openPDF(t, buildPDF(tt.objs...))
			done := make(chan Page, 1)
			go func() { done <- r.Page(1) }()
			select {
			case p := <-done:
				if !p.V.IsNull() {
					t.Fatal("want no page")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("page lookup loops")
			}
		})
	}
}

func TestTextByRow_FlippedYAxis(t *testing.T) {
	// Browsers flip the y axis with cm and write lines top-down with growing y.
	data := buildPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		pdfStream("", "1 0 0 -1 0 842 cm BT /F1 12 Tf 1 0 0 -1 72 100 Tm (Top) Tj 1 0 0 -1 72 300 Tm (Bottom) Tj ET"),
		helvetica,
	)
	got := rowTexts(t, openPDF(t, data).Page(1))
	if strings.Join(got, "|") != "Top|Bottom" {
		t.Fatalf("rows = %q, want top line first", got)
	}
}

func TestTextByRow_WidthsAndAdvance(t *testing.T) {
	// Two pieces of one word, the second placed right after the first: the
	// first piece's extent must reach the second's start. /Widths 600 per glyph.
	widths := strings.TrimSpace(strings.Repeat("600 ", 95))
	data := buildPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		pdfStream("", "BT /F1 10 Tf 100 700 Td (11) Tj (00) Tj ET"),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier /FirstChar 32 /LastChar 126 /Widths ["+widths+"] >>",
	)
	rows, err := openPDF(t, data).Page(1).GetTextByRow()
	if err != nil || len(rows) != 1 || len(rows[0].Content) != 2 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	a, b := rows[0].Content[0], rows[0].Content[1]
	if a.X != 100 || a.W != 12 || b.X != 112 || a.FontSize != 10 {
		t.Fatalf("pieces %+v %+v: want X=100 W=12, next X=112, size 10", a, b)
	}
}

func TestTextByRow_CIDWidths(t *testing.T) {
	// Composite font, Identity-H (two-byte codes), widths from /W.
	data := buildPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		pdfStream("", "BT /F1 10 Tf 0 0 Td <00010002> Tj <0003> Tj ET"),
		"<< /Type /Font /Subtype /Type0 /BaseFont /X /Encoding /Identity-H /DescendantFonts [6 0 R] >>",
		"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /X /DW 1000 /W [1 [500 250] 3 3 800] >>",
	)
	rows, err := openPDF(t, data).Page(1).GetTextByRow()
	if err != nil || len(rows) != 1 || len(rows[0].Content) != 2 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	a, b := rows[0].Content[0], rows[0].Content[1]
	if a.W != 7.5 || b.X != 7.5 || b.W != 8 {
		t.Fatalf("pieces %+v %+v: want W=7.5, next X=7.5 W=8", a, b)
	}
}
