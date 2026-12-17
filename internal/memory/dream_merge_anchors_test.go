package memory

import "testing"

// E2E round 3: the merge model joined "Lark replaced Sentry with GlitchTip" with an ownership fact
// about GlitchTip. Distinct names or numbers now refuse a merge; paraphrases, translations and a
// member without anchors still pass.
func TestSameFactAnchors(t *testing.T) {
	group := func(texts ...string) []Record {
		out := []Record{}
		for _, s := range texts {
			out = append(out, Record{Text: s})
		}
		return out
	}
	for _, c := range []struct {
		name  string
		texts []string
		same  bool
	}{
		{"paraphrase", []string{"The staging cluster is rebuilt every Sunday night.", "Every Sunday night the staging cluster gets rebuilt."}, true},
		{"translation without names", []string{"The staging cluster is rebuilt every Sunday night.", "스테이징 클러스터는 매주 일요일 밤에 재구축된다."}, true},
		{"reordered names", []string{"Lark replaced Sentry with GlitchTip for error tracking.", "For error tracking GlitchTip replaced Sentry at Lark."}, true},
		{"possessive", []string{"Lark's API timeout is 30 seconds.", "The API timeout of Lark is 30s."}, true},
		{"translation keeps the number", []string{"The Lark API timeout is 30 seconds.", "Lark API 타임아웃은 30초다."}, true},
		{"replaced vs owned", []string{"Lark replaced Sentry with GlitchTip for error tracking.", "The platform team owns GlitchTip."}, false},
		{"different numbers", []string{"The Lark API timeout is 30 seconds.", "The Lark API timeout is 60 seconds."}, false},
		{"different dates", []string{"The release freeze ends 2026-12-20.", "The release freeze ends 2026-12-27."}, false},
		{"different weekday", []string{"Deploys go out on Tuesday.", "Deploys go out on Thursday."}, false},
		{"opening word is no name", []string{"Replies to the user should be written in Korean", "The user wants every answer in Korean"}, true},
		{"leading zeros", []string{"Port 08080 is the admin port.", "The admin port is 8080."}, true},
	} {
		if got := sameFactAnchors(group(c.texts...)); got != c.same {
			t.Errorf("%s: got %v (anchors of the first: %+v)", c.name, got, factAnchors(c.texts[0]))
		}
	}
}
