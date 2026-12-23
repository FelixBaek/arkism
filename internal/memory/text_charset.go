package memory

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/korean"
	textunicode "golang.org/x/text/encoding/unicode"
)

// errUnsupportedEncoding: the bytes are not text in a character set that is declared or can be told.
var errUnsupportedEncoding = fmt.Errorf("%w: unsupported_encoding", ErrInvalid)

const utf8BOM = "\uFEFF"

// charsetDecl is a page's own charset, from its <meta> or XML declaration.
var charsetDecl = regexp.MustCompile(`(?i)<(?:meta\s[^>]*charset|\?xml\s[^>]*encoding)\s*=\s*["']?\s*([a-z0-9_:.-]+)`)

// decodeText reads a text file or page as UTF-8 without its byte order mark. Bytes that are UTF-8
// are taken as such whatever is declared; else the declared charset counts (the caller's, then the
// page's own), and last a guess. Text that stays unreadable is refused, never stored garbled.
func decodeText(raw []byte, declared string) (string, error) {
	if bytes.HasPrefix(raw, []byte("\xff\xfe")) || bytes.HasPrefix(raw, []byte("\xfe\xff")) {
		if text, broken := decodeWith(textunicode.UTF16(textunicode.LittleEndian, textunicode.ExpectBOM), raw); broken == 0 {
			return text, nil
		}
		return "", errUnsupportedEncoding
	}
	raw = bytes.TrimPrefix(raw, []byte(utf8BOM))
	if m := charsetDecl.FindSubmatch(raw[:min(len(raw), 1024)]); declared == "" && m != nil {
		declared = string(m[1])
	}
	enc, err := htmlindex.Get(declared)
	if utf8.Valid(raw) && !bytes.ContainsRune(raw, 0) && (err != nil || !bytes.ContainsRune(raw, '\x1b')) { // ISO-2022 text is ASCII with escapes
		return string(raw), nil
	}
	if err == nil {
		if text, broken := decodeWith(enc, raw); broken*50 <= utf8.RuneCountInString(text) {
			return text, nil // a page may hold the odd broken character
		}
	}
	return guessText(raw)
}

// guessText reads bytes that name no usable charset: Korean CP949, which older Korean programs write
// without saying so, or UTF-8 with the odd broken character.
func guessText(raw []byte) (string, error) {
	if text, broken := decodeWith(korean.EUCKR, raw); broken == 0 && mostlyHangul(text) {
		return text, nil
	}
	if text, broken := decodeWith(textunicode.UTF8, raw); broken*50 <= utf8.RuneCountInString(text)-asciiCount(text) {
		return text, nil
	}
	return "", errUnsupportedEncoding
}

// decodeWith is raw in enc without the characters that did not decode, and how many those were.
// Bytes with a NUL are not text: all of them count as broken.
func decodeWith(enc encoding.Encoding, raw []byte) (string, int) {
	out, err := enc.NewDecoder().Bytes(raw)
	if err != nil || bytes.ContainsRune(out, 0) {
		return "", len(raw)
	}
	text := string(out)
	return strings.ReplaceAll(text, string(utf8.RuneError), ""), strings.Count(text, string(utf8.RuneError))
}

func asciiCount(text string) int {
	n := 0
	for i := range len(text) {
		if text[i] < utf8.RuneSelf {
			n++
		}
	}
	return n
}

// mostlyHangul tells Korean from another language's bytes read as CP949, which give a mix of Hangul,
// Hanja and symbols.
func mostlyHangul(text string) bool {
	hangul, other := 0, 0
	for _, r := range text {
		switch {
		case r >= 0xAC00 && r <= 0xD7A3:
			hangul++
		case r >= utf8.RuneSelf && unicode.IsLetter(r):
			other++
		}
	}
	return hangul > 0 && hangul >= 9*other
}
