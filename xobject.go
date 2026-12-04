// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pdf

// Form XObjects are self-contained content streams that a page (or another
// form) paints with the Do operator. Many invoice and report generators put
// all of a page's text into forms, so the text methods descend into them.
//
// Forms may reference each other, and a hostile file can make a form paint
// itself, so both the nesting depth and the total number of form invocations
// per page are bounded.
const (
	maxFormDepth = 8
	maxFormCalls = 256
)

// formWalker resolves Do operators to form XObjects within the limits above.
type formWalker struct {
	calls int
}

// form returns the form XObject a Do operator paints and the resources its
// content refers to, or ok=false if args name no form (images, unknown names)
// or a limit is reached.
func (w *formWalker) form(res Value, args []Value, depth int) (form, formRes Value, ok bool) {
	if len(args) != 1 || depth >= maxFormDepth || w.calls >= maxFormCalls {
		return Value{}, Value{}, false
	}
	x := res.Key("XObject").Key(args[0].Name())
	if x.Kind() != Stream || x.Key("Subtype").Name() != "Form" {
		return Value{}, Value{}, false
	}
	w.calls++
	formRes = x.Key("Resources")
	if formRes.Kind() != Dict {
		// Old files let forms inherit the resources of whatever paints them.
		formRes = res
	}
	return x, formRes, true
}

// formMatrix returns the form's /Matrix (form space to user space).
func formMatrix(form Value) matrix {
	m := ident
	if v := form.Key("Matrix"); v.Kind() == Array && v.Len() == 6 {
		for i := 0; i < 6; i++ {
			m[i/2][i%2] = v.Index(i).Float64()
		}
		m[2][2] = 1
	}
	return m
}

// matrixOf builds a matrix from the six operands of cm or Tm.
func matrixOf(args []Value) matrix {
	var m matrix
	for i := 0; i < 6; i++ {
		m[i/2][i%2] = args[i].Float64()
	}
	m[2][2] = 1
	return m
}

// fontsOf returns the fonts of a resource dictionary keyed by name, parsing
// each font once.
func fontsOf(res Value) map[string]*Font {
	fonts := make(map[string]*Font)
	fontDict := res.Key("Font")
	for _, name := range fontDict.Keys() {
		f := Font{V: fontDict.Key(name)}
		fonts[name] = &f
	}
	return fonts
}

// glyphAdvances returns the code length and width (in glyph space, 1/1000 of
// the font size) of each character code in raw. Simple fonts use one byte
// per code and /Widths; composite fonts with an Identity CMap use two bytes
// and the descendant font's /W array (or /DW).
func (f *Font) glyphAdvances(raw string) (codes []int, widths []float64) {
	if f == nil || f.V.IsNull() {
		for i := 0; i < len(raw); i++ {
			codes = append(codes, int(raw[i]))
			widths = append(widths, defaultGlyphWidth)
		}
		return codes, widths
	}
	if f.V.Key("Subtype").Name() == "Type0" {
		f.loadCIDWidths()
		if f.cid.twoByte {
			for i := 0; i+1 < len(raw); i += 2 {
				c := int(raw[i])<<8 | int(raw[i+1])
				w, ok := f.cid.w[c]
				if !ok {
					w = f.cid.dw
				}
				codes = append(codes, c)
				widths = append(widths, w)
			}
			return codes, widths
		}
	}
	first, last := f.FirstChar(), f.LastChar()
	ws := f.V.Key("Widths")
	for i := 0; i < len(raw); i++ {
		c := int(raw[i])
		w := defaultGlyphWidth
		if ws.Kind() == Array && c >= first && c <= last {
			if v := ws.Index(c - first).Float64(); v > 0 {
				w = v
			}
		}
		codes = append(codes, c)
		widths = append(widths, w)
	}
	return codes, widths
}

// defaultGlyphWidth stands in when a font has no metrics (e.g. the standard
// 14 fonts without /Widths): roughly an average Latin glyph.
const defaultGlyphWidth float64 = 500

// cidWidths caches the metrics of a composite font.
type cidWidths struct {
	loaded  bool
	twoByte bool
	dw      float64
	w       map[int]float64
}

// maxCIDWidths bounds the /W entries read, against hostile ranges.
const maxCIDWidths = 1 << 16

func (f *Font) loadCIDWidths() {
	if f.cid.loaded {
		return
	}
	f.cid.loaded = true
	enc := f.V.Key("Encoding").Name()
	f.cid.twoByte = enc == "Identity-H" || enc == "Identity-V"
	desc := f.V.Key("DescendantFonts").Index(0)
	f.cid.dw = 1000
	if dw := desc.Key("DW"); dw.Kind() == Integer || dw.Kind() == Real {
		f.cid.dw = dw.Float64()
	}
	f.cid.w = map[int]float64{}
	w := desc.Key("W")
	for i := 0; i < w.Len() && len(f.cid.w) < maxCIDWidths; {
		first := int(w.Index(i).Int64())
		next := w.Index(i + 1)
		if next.Kind() == Array { // c [w1 w2 ...]
			for j := 0; j < next.Len() && len(f.cid.w) < maxCIDWidths; j++ {
				f.cid.w[first+j] = next.Index(j).Float64()
			}
			i += 2
			continue
		}
		last := int(next.Int64()) // cfirst clast w
		width := w.Index(i + 2).Float64()
		for c := first; c <= last && len(f.cid.w) < maxCIDWidths; c++ {
			f.cid.w[c] = width
		}
		i += 3
	}
}
