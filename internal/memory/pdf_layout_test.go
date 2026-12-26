//go:build linux || windows

package memory

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

// layoutPDF is a one-page PDF drawing content with the fonts a browser embeds: /L holds Latin
// letters and digits half as wide as their size, /K Hangul as wide as its size. $text$ in content
// is written as the hex string those fonts use.
func layoutPDF(content string) []byte {
	parts := strings.Split(content, "$")
	for i := 1; i < len(parts); i += 2 {
		hex := ""
		for _, u := range utf16.Encode([]rune(parts[i])) {
			hex += fmt.Sprintf("%04X", u)
		}
		parts[i] = "<" + hex + ">"
	}
	cmap := func(lo, hi string) string {
		return stream("", "1 begincodespacerange <0000> <FFFF> endcodespacerange 1 beginbfrange <"+lo+"> <"+hi+"> <"+lo+"> endbfrange")
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	for i, o := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /L 5 0 R /K 6 0 R >> >> >>",
		stream("", strings.Join(parts, "")),
		"<< /Type /Font /Subtype /Type0 /DescendantFonts [<< /W [32 [250] 33 126 500] >>] /ToUnicode 7 0 R >>",
		"<< /Type /Font /Subtype /Type0 /DescendantFonts [<< /DW 1000 >>] /ToUnicode 8 0 R >>",
		cmap("0020", "007E"), cmap("AC00", "D7A3"),
	} {
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	return []byte(b.String())
}

func TestPDFLinesFollowThePen(t *testing.T) {
	for name, c := range map[string][2]string{
		"one text object per font run": {`1 0 0 -1 0 792 cm
			BT /K 16 Tf 1 0 0 -1 8 88 Tm $계약$ Tj ET BT /L 16 Tf 1 0 0 -1 8 88 Tm 32 0 Td $ $ Tj ET BT /K 16 Tf 1 0 0 -1 8 88 Tm 36 0 Td $기간은$ Tj ET
			BT /L 16 Tf 1 0 0 -1 8 88 Tm 84 0 Td $ $ Tj ET BT /L 16 Tf 1 0 0 -1 96 88 Tm $2027$ Tj ET BT /K 16 Tf 1 0 0 -1 96 88 Tm 32 0 Td $년이다$ Tj ET`, "계약 기간은 2027년이다"},
		"table cells of one row": {`BT /K 16 Tf 1 0 0 1 20 700 Tm $커피$ Tj ET BT /L 16 Tf 1 0 0 1 108 700 Tm $4,500$ Tj ET BT /K 16 Tf 1 0 0 1 20 676 Tm $라떼$ Tj ET`, "커피 4,500\n라떼"},
		"paragraphs":             {`BT /K 16 Tf 1 0 0 1 8 700 Tm $첫줄$ Tj 0 -20 Td $둘째줄$ Tj 0 -40 Td $새문단$ Tj ET`, "첫줄\n둘째줄\n\n새문단"},
		"lines placed by the page matrix": {`q 1 0 0 1 8 700 cm BT /K 16 Tf 1 0 0 1 0 0 Tm $첫줄$ Tj ET Q
			q 1 0 0 1 40 700 cm BT /K 16 Tf 1 0 0 1 0 0 Tm $이다$ Tj ET Q q 1 0 0 1 8 680 cm BT /K 16 Tf 1 0 0 1 0 0 Tm $둘째줄$ Tj ET Q`, "첫줄이다\n둘째줄"},
		"words without a space character":  {`BT /L 10 Tf 8 700 Td [$is$ -278 $ver$ 20 $sion$] TJ 50 0 Td $two$ Tj 15 3 Td /L 6 Tf $1$ Tj ET`, "is version two1"},
		"wide letters and stretched words": {`BT /L 10 Tf 2 Tc 50 Tz 8 700 Td $ab$ Tj 1 0 0 1 15 700 Tm $cd$ Tj 0 Tc 100 Tz 12 TL T* $e$ Tj ET`, "abcd\ne"},
	} {
		pages, err := pdfPagesText(layoutPDF(c[0]))
		if err != nil || len(pages) != 1 || pages[0] != c[1] {
			t.Errorf("%s: read %q %v, want %q", name, pages, err, c[1])
		}
	}
}

// A sentence of a Korean PDF becomes a candidate even when its line ends inside a word.
func TestFileMemoriesKeepsAQuoteAcrossPDFLines(t *testing.T) {
	const said = "휴가는 사흘 전에 신청한다"
	f, _ := wikiFixture(t, `{"claims":[{"content":"`+said+`","kind":"procedural","semantic_kind":"fact","evidence_kind":"user_statement","occurred_from":"","occurred_to":"","evidence_quote":"`+said+`","confidence":0.9}]}`)
	raw := layoutPDF(`BT /K 16 Tf 1 0 0 1 8 700 Tm $휴가는$ Tj ET BT /L 16 Tf 1 0 0 1 8 700 Tm 48 0 Td $ $ Tj ET BT /K 16 Tf 1 0 0 1 8 700 Tm 52 0 Td $사흘$ Tj 36 0 Td $전에$ Tj 36 0 Td $신청한$ Tj ET
		BT /K 16 Tf 1 0 0 1 8 680 Tm $다$ Tj ET`)
	out, err := f.svc.ExtractFileMemories(testCtx, f.human, FileMemoriesInput{Scope: scopeA, Filename: "휴가.pdf", MIME: "application/pdf", ContentBase64: base64.StdEncoding.EncodeToString(raw)})
	if err != nil || out.CandidatesCreated != 1 || len(out.Skipped) != 0 {
		t.Fatalf("read %+v %v", out, err)
	}
}
