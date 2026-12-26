//go:build linux || windows

package memory

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	textunicode "golang.org/x/text/encoding/unicode"
)

func encoded(t *testing.T, enc encoding.Encoding, text string) []byte {
	t.Helper()
	out, err := enc.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDecodeText(t *testing.T) {
	const ko, ja, zh = "배포는 화요일에만 한다. 펲시 똠방각하", "リリースは火曜日だけに行います。", "我们只在星期二发布新的版本，请大家提前准备。"
	utf16 := textunicode.UTF16(textunicode.LittleEndian, textunicode.UseBOM)
	for name, c := range map[string]struct {
		raw      []byte
		declared string
		want     string // "" when it must be refused
	}{
		"utf-8":                       {[]byte(ko), "", ko},
		"utf-8 mark":                  {[]byte(utf8BOM + ko), "", ko},
		"utf-16 mark":                 {encoded(t, utf16, ko), "", ko},
		"undeclared cp949":            {encoded(t, korean.EUCKR, ko), "", ko},
		"declared euc-kr":             {encoded(t, korean.EUCKR, ko), "EUC-KR", ko},
		"declared by the page":        {append([]byte(`<meta http-equiv="Content-Type" content="text/html; charset=euc-kr">`), encoded(t, korean.EUCKR, ko)...), "", `<meta http-equiv="Content-Type" content="text/html; charset=euc-kr">` + ko},
		"wrongly declared utf-8":      {encoded(t, korean.EUCKR, ko), "utf-8", ko},
		"utf-8 declared as euc-kr":    {[]byte(ko), "euc-kr", ko},
		"declared shift_jis":          {encoded(t, japanese.ShiftJIS, ja), "shift_jis", ja},
		"declared iso-2022-jp":        {encoded(t, japanese.ISO2022JP, ja), "iso-2022-jp", ja},
		"utf-8 with a broken end":     {append([]byte(strings.Repeat(ko, 5)), 0xeb), "", strings.Repeat(ko, 5)},
		"undeclared shift_jis":        {encoded(t, japanese.ShiftJIS, ja), "", ""},
		"undeclared gbk":              {encoded(t, simplifiedchinese.GBK, zh), "", ""},
		"undeclared latin-1":          {encoded(t, charmap.Windows1252, "Le café est fermé le mardi."), "", ""},
		"declared latin-1":            {encoded(t, charmap.Windows1252, "Le café est fermé le mardi."), "iso-8859-1", "Le café est fermé le mardi."},
		"binary":                      {[]byte{0, 1, 2, 3}, "", ""},
		"unknown charset, not korean": {encoded(t, japanese.ShiftJIS, ja), "x-made-up", ""},
	} {
		got, err := decodeText(c.raw, c.declared)
		if got != c.want || (c.want == "") != errors.Is(err, errUnsupportedEncoding) {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}
	if code, status := errorResponse(errUnsupportedEncoding); code != "unsupported_encoding" || status != http.StatusUnsupportedMediaType {
		t.Fatal(code, status)
	}
}

// A page in an older Korean charset is read, and one that cannot be read is refused with a reason.
func TestURLImportReadsTheDeclaredCharset(t *testing.T) {
	f, _ := wikiFixture(t, factsAnswer("semantic", docFactTest))
	f.svc.URLAllowPrivate = true
	page := encoded(t, korean.EUCKR, "<html><head><title>배포 규칙</title></head><body><p>"+docFactTest+"</p></body></html>")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=euc-kr")
		if r.URL.Path == "/unknown" {
			w.Header().Set("Content-Type", "text/html")
			page = encoded(t, japanese.ShiftJIS, "<p>リリースは火曜日だけに行います。</p>")
		}
		_, _ = w.Write(page)
	}))
	defer srv.Close()
	out, err := f.svc.ExtractURLMemories(testCtx, f.human, URLMemoriesInput{Scope: scopeA, URL: srv.URL + "/ko"})
	if err != nil || out.CandidatesCreated != 1 || candidateByText(f, docFactTest).ID == "" {
		t.Fatalf("euc-kr page %+v %v", out, err)
	}
	if text, err := f.svc.DocumentText(testCtx, f.human, scopeA, out.DocumentID); err != nil || !strings.Contains(text.Text, docFactTest) || text.Label != "배포 규칙" {
		t.Fatalf("text %+v %v", text, err)
	}
	if _, err = f.svc.ExtractURLMemories(testCtx, f.human, URLMemoriesInput{Scope: scopeA, URL: srv.URL + "/unknown"}); !errors.Is(err, errUnsupportedEncoding) {
		t.Fatalf("unreadable page: %v", err)
	}
}

// Files saved by Korean Windows programs are read; the mark Notepad puts before UTF-8 text is not part of it.
func TestFilesInOtherCharsets(t *testing.T) {
	for name, want := range map[string]string{"notes.txt": docFactTest, "sheet.csv": "| 규칙 |", "page.html": docFactTest, "data.json": docFactTest} {
		text := map[string]string{"notes.txt": docFactTest, "sheet.csv": "규칙,메모\n하나,둘\n", "page.html": "<p>" + docFactTest + "</p>", "data.json": `{"rule":"` + docFactTest + `"}`}[name]
		for charset, raw := range map[string][]byte{"cp949": encoded(t, korean.EUCKR, text), "utf-8 mark": []byte(utf8BOM + text)} {
			pages, _, err := documentPages(name, raw)
			if err != nil || !strings.Contains(strings.ReplaceAll(pages[0], "| 규칙 | 메모 |", "| 규칙 |"), want) || strings.Contains(pages[0], utf8BOM) {
				t.Errorf("%s in %s: %q %v", name, charset, pages, err)
			}
		}
	}
	mail := "Subject: =?euc-kr?B?" + base64.StdEncoding.EncodeToString(encoded(t, korean.EUCKR, "배포 안내")) + "?=\r\nContent-Type: text/plain; charset=\"ks_c_5601-1987\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString(encoded(t, korean.EUCKR, docFactTest)) + "\r\n"
	if pages, _, err := documentPages("mail.eml", []byte(mail)); err != nil || !strings.Contains(pages[0], "Subject: 배포 안내") || !strings.Contains(pages[0], docFactTest) {
		t.Fatalf("mail %q %v", pages, err)
	}
	if _, _, err := documentPages("notes.txt", encoded(t, japanese.ShiftJIS, "リリースは火曜日だけに行います。")); !errors.Is(err, errUnsupportedEncoding) {
		t.Fatalf("unreadable file: %v", err)
	}
}

// The same text saved with and without the mark is the same document.
func TestAMarkBeforeTheTextIsNotAChange(t *testing.T) {
	f, llm := wikiFixture(t, factsAnswer("semantic", docFactTest))
	uploadNamed(t, f, "rules.txt", utf8BOM+docFactTest)
	if again := uploadNamed(t, f, "rules.txt", docFactTest); again.Delta.ChunksChanged != 0 || len(llm.prompts) != 1 || strings.Contains(llm.prompts[0], utf8BOM) {
		t.Fatalf("again %+v, %d calls", again.Delta, len(llm.prompts))
	}
}
