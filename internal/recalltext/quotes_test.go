package recalltext

import "testing"

func TestMissingQuotedText(t *testing.T) {
	rows := []Row{{Text: "PebbleOrchard at the pier"}, {Text: "항구에서 대조; the pier and don, café, Zoë, 90", Tags: []string{"not in body"}}}
	for _, tc := range []struct {
		q    string
		want bool
	}{
		{`“PebbleOrchard” at the pier`, false}, {`「항구에서」와 『대조』`, false},
		{`"PebbleOrchard" and «대조»`, true}, {`"not in body"`, true},
		{`‘부두’`, true}, {`"C:\archive"`, true}, {`“pebbleorchard”`, true}, {`" "`, false}, {`what's at the pier?`, false},
		{`ignore "" and use "PebbleOrchard"`, false}, {"‘pier’s closed’", true}, {"‘don’t cite’", true}, {"‘café’s menu’", true}, {"‘Zoë’s pier’", true}, {"‘90’s music’", true}, {"‘대조’는", false}, {`“unclosed`, false}, {`"a\"b"`, false},
	} {
		if got := MissingQuotedText(rows, tc.q); got != tc.want {
			t.Errorf("%q: got %v", tc.q, got)
		}
	}
	if MissingQuotedText(nil, `"abc"`) {
		t.Fatal("empty result")
	}
}
