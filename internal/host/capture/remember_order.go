package capture

import (
	"regexp"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// rememberRE matches a message that orders the agent to remember something ("이거 까먹지 말고 기억해",
// "arkism에 저장해 줘", "please remember that …"), not one that only uses the word ("기억해?", "I remember
// that"). The server saves what such a message says at once, without a review (userOrder), so the
// pattern names whole orders; cueRE has the bare words too, which only make a message worth reading.
var rememberRE = regexp.MustCompile(`(?im)` + strings.Join([]string{
	// 기억해 as an ending, before the content, or with a helper verb; never with a question mark.
	`기억\s?해\s*(?:$|[.!~,:;…)"'”’<\[])`,
	`^\s*(?:(?:이거|이것|이건|이걸|이 내용|꼭|잘|다음|아래)\s*)*기억\s?해\s[^?\n]*$`,
	`기억\s?(?:좀 |꼭 |잘 )?해\s?(?:주세요|주십시오|주라|주면 (?:돼|좋겠)|두세요|두자|놓으|놔라|둬라|라|요|야\s?(?:해|돼|된다|합니다))(?:$|[^?\p{L}])`,
	`기억\s?(?:좀 |꼭 |잘 )?해\s?(?:줘|둬|놔)(?:요|라)?(?:$|[^?\p{L}])`,
	`기억하(?:도록|세요|십시오|시오|자|렴|고 있어\s?(?:줘|야|라))(?:$|[^?\p{L}]| 해)`,
	// 까먹지 마: a bare "잊지 말고 테스트 돌려" is a task, so 말고 needs a word for keeping after it.
	`(?:까먹|잊어\s?버리|잊어\s?먹|잊)지\s?(?:마(?:$|라|세요|요|[^\p{L}])|말아|말\s?것|말고[^.?!\n]{0,30}(?:기억|저장|기록|적어|넣어|남겨))`,
	// arkism에 넣어 줘, 메모리에 저장해, 기억으로 남겨 둬.
	`(?:arkism|아키즘|아르키즘|메모리|기억)\s?(?:에다가?|에|으로|로|을|를)?\s[^.?!\n]{0,30}(?:저장|기록|등록|추가|보관|넣어|남겨)\s?(?:해)?\s?(?:줘|둬|놔|놓아|주세요|두세요|라|$|[.!~])`,
	`(?:^|[.!;,]\s+|\b(?:please|pls|and|also|always|can you|could you|you to|you must|you should)\s+)remember\b[^?\n]*$`,
	`\b(?:don['’]?t|do not|never)\s+(?:ever\s+)?forget\s+(?:this|that|these|it|my|our|what)\b`,
	`\bkeep\s+(?:this|that|these|it)\s+in\s+mind\b`,
	`\b(?:save|store|add|put|write|record|commit)\s+[^.?!\n]{0,60}\b(?:to|in|into)\s+(?:your\s+|my\s+|the\s+|long[- ]term\s+)*(?:memory|memories|arkism)\b`,
}, "|"))

// orderedClaims splits claims into what the user ordered to be remembered and the rest: a claim in
// the user's own words from a message without such an order must not be saved on the strength of
// another message. Everything else keeps the order's event; only the user's own words are saved by it.
func orderedClaims(claims, users []any) (ordered, rest []any) {
	for _, c := range claims {
		claim, _ := c.(map[string]any)
		if claim["basis"] == "explicit_user" && !quotedFromOrder(str(claim["evidence_span"]), users) {
			rest = append(rest, c)
			continue
		}
		ordered = append(ordered, c)
	}
	return ordered, rest
}

// quotedFromOrder reports whether one of the user's messages holds both the quote and an order to remember.
func quotedFromOrder(quote string, users []any) bool {
	matches, err := claimQuoteMatches(quote, users)
	if err != nil {
		return false
	}
	for _, m := range matches {
		if rememberRE.MatchString(str(m["text"])) {
			return true
		}
	}
	return false
}

// splitOrder puts the claims of a prepared request that stand under the order first and notes in it
// where the others begin and which event they get: one request carries one event.
func splitOrder(prepared map[string]any, users []any) {
	if prepared["event_type"] != "explicit_remember" {
		return
	}
	ordered, rest := orderedClaims(anyList(prepared["claims"]), users)
	if len(rest) == 0 {
		return
	}
	var texts []string
	for _, u := range users {
		if text := str(autosaveGet(u, "text")); !rememberRE.MatchString(text) {
			texts = append(texts, text)
		}
	}
	prepared["claims"], prepared["unordered_from"] = append(ordered, rest...), len(ordered)
	prepared["unordered_event_type"] = captureEventType(strings.Join(texts, "\n"))
}

// sendPrepared delivers a prepared request's claims, those the order does not cover in a request of their own.
func sendPrepared(prepared map[string]any, eventID, sid, origin string, started float64, gen host.Obj) ([]any, error) {
	claims := anyList(prepared["claims"])
	send := func(eventType any, id string, part []any) ([]any, error) {
		if len(part) == 0 {
			return nil, nil
		}
		return sendCapture(str(eventType), id, sid, prepared["occurred_at"], part, origin, started, gen)
	}
	from := int64(len(claims))
	if at, split := host.Int(prepared["unordered_from"]); split && at >= 0 && at < from {
		from = at
	}
	items, err := send(prepared["event_type"], eventID, claims[:from])
	if err != nil || len(items) != int(from) {
		return items, err
	}
	rest, err := send(prepared["unordered_event_type"], eventID+":other", claims[from:])
	return append(items, rest...), err
}
