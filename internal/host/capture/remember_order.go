package capture

import (
	"regexp"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// A message orders the agent to remember something ("이거 까먹지 말고 기억해", "arkism에 저장해 줘", "please
// remember that …") when a sentence the user typed says so. The server saves what such a message says at
// once, without a review (userOrder), so the patterns name whole orders, and what is not surely an order is
// none: a refusal, a statement of fact, words in quotation marks and pasted text. cueRE has the bare words
// too, which only make a message worth reading.

// The patterns see one sentence at a time, with its end mark.
var (
	orderRE = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`기억\s?(?:좀 |꼭 |잘 )?해\s?(?:주세요|주십시오|주라|주면 (?:돼|좋겠)|두세요|두자|놓으|놔라|둬라)(?:$|[^?\p{L}])`,
		`기억\s?(?:좀 |꼭 |잘 )?해\s?(?:줘|둬|놔)(?:요|라)?(?:$|[^?\p{L}])`,
		`기억하(?:세요|십시오|시오|자|렴|도록 (?:해(?:라|요)?|하세요|하자)|고 있어\s?(?:줘|야|라))(?:$|[^?\p{L}])`,
		// 까먹지 마: a bare "잊지 말고 저장해" is a task, so 말고 needs what is to be kept before the verb.
		`(?:까먹|잊어\s?버리|잊어\s?먹|잊)지\s?(?:마(?:라|세요|요)?|말아\s?(?:줘|주세요|요)?|말\s?것)(?:$|[^?\p{L}])`,
		`(?:까먹|잊어\s?버리|잊어\s?먹|잊)지\s?말고\s+(?:(?:꼭|잘|이거|이걸|이것도?|이 내용)\s*)+(?:저장|기록|적어|넣어|남겨)`,
		// arkism에 넣어 줘, 메모리에 저장해, 기억으로 남겨 둬: straight into it, not "메모리 누수 고치고 README에 추가해".
		// Another thing to be added there may be a task ("arkism에 버튼 추가해").
		`(?:arkism|아키즘|아르키즘)\s?(?:에다가?|에|으로|로)\s*` + this + `(?:저장|기록|등록|추가|보관|넣어|남겨)` + ends,
		`(?:arkism|아키즘|아르키즘)\s?(?:에다가?|에|으로|로)\s+(?:[^\s.?!]*[^\s.?!에로고]\s+){1,5}(?:저장|기록|보관|남겨)` + ends,
		imperative + `(?:don['’]?t|do not|never)\s+(?:ever\s+)?forget\s+(?:this|that|these|it|my|our|what)\b`,
		imperative + `keep\s+(?:this|that|these|it)\s+in\s+mind\b`,
		imperative + `(?:save|store|write|record|(?:add|put|commit)\s+(?:this|that|these|those|it|my|our|the|what))\s[^.?!\n]{0,60}\b(?:to|in|into)\s+(?:(?:your|my|the)\s+)?arkism\b`,
		imperative + englishSave + `[^.?!\n]{0,60}\b(?:to|in|into)\s+(?:your|(?:your\s+|my\s+|the\s+)?long[- ]term)\s+memor(?:y|ies)\b`,
		imperative + englishSave + `(?:(?:this|that|these|those|it|my|our|the following)\b[^.?!\n]{0,60}\s)?(?:to|in|into)\s+(?:my\s+|the\s+)?memor(?:y|ies)\b`,
	}, "|"))
	// plainOrderRE: words that are an order unless the sentence states a fact ("나는 그날을 기억해").
	plainOrderRE = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`기억\s?(?:좀 |꼭 |잘 )?해(?:라|요)?\s*(?:$|[.!~,:;…)<\[])`,
		`(?:이거|이것|이건|이걸|이 내용\S?|꼭)\s+(?:\S+\s+)?기억\s?해\s?야\s?(?:해|돼|된다|합니다)`,
		`(?:메모리|기억)\s?(?:에다가?|에|으로|로|을|를)\s*` + this + `(?:저장|기록|등록|추가|보관|넣어|남겨)` + ends,
		`^\s*(?:(?:이거|이것|이건|이걸|이 내용|꼭|잘|다음|아래)\s*)*기억\s?해\s[^?]*$`,
		imperative + `remember\b[^?]*$`,
	}, "|"))
	factRE = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`(?:아직도|여전히|지금도|생생\p{L}*|또렷\p{L}*|선명\p{L}*|어렴풋\p{L}*|희미\p{L}*|똑똑히)\s.*기억`,
		`(?:어제|저번|지난번|그때|예전|옛날).*기억\s?해`, // a question without its mark
		`(?:내가|제가|네가|니가|우리가|걔가)\s+(?:다\s+|잘\s+|꼭\s+)*기억`,
		`^\S+(?:은|는)\s.*[^\s것실점말용](?:을|를)\s+(?:꼭\s+|잘\s+|다\s+)*기억`, `^\S+[이가]\s+\S+[을를]\s+기억`,
		`(?:나를|저를|우리를|너를)\s+기억\s?해`, `^(?:응|어|네|예|그래|음)[,\s]+(?:다\s|잘\s)?기억\s?해`,
		`(?:캐시|세션|버퍼|변수|객체|배열|데이터|이미지|파일|상태|결과|응답|인덱스|값)\S?\s+(?:\S+\s+)?메모리`, // the computer's memory
		`기억\s?해\s?(?:둔|둘|뒀|두었|두면|두고|놓은|낸|낼|냈|내|줬|줘서|줄|준|주는|주던)`,
		`\b(?:I|we|he|she|they|people|users?)(?:['’]\w+)?\s+(?:[^,.;!]*\band\s+)?(?:(?:will|would|can|could|should|must|do|always|also|still|just)\s+)*remember\b`,
		`\bremember\s+(?:when|how|nothing|me|the (?:time|day|days|old))\b`,
	}, "|"))
	// speakerRE: who remembers; unless the words before 기억해 are a sentence of their own ("나는 채식해 기억해").
	speakerRE  = regexp.MustCompile(`(?:^|[\s,])(?:나는|난|나도|저는|전|저도|우리는|우린|우리도|너는|넌|걔는|걔가|그는|그가|그녀는|그녀가|다들|모두가|사람들은)\s+(?:.*\s)?기억`)
	finishedRE = regexp.MustCompile(`(?:[야다해요돼어아지음함임죠]|[,:;])\s*(?:(?:이거|이것|이건|이걸|이 내용|꼭|잘|좀)\s*)*기억`)
	// refusalRE: a message that forbids it anywhere orders nothing.
	refusalRE = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`기억\S?\s?하지(?:는|도)?\s?(?:마|말|않)`, `기억\s?해\s?(?:두|놓|주)지(?:는|도)?\s?(?:마|말|않)`,
		`기억\s?안\s?(?:해|하)`, `기억(?:하면|해선|해서는|해두면|해 두면)\s?안`, `(?:기억|저장|기록)\S{0,3}\s?필요\S?\s?없`,
		`(?:arkism|아키즘|아르키즘|메모리|기억|이거|이것|이건|이걸|이 내용|이 말|방금)\S{0,3}\s[^.?!\n]{0,30}(?:저장|기록|등록|추가|보관|넣|남기|올리|적)\S{0,2}(?:지(?:는|도)?\s?(?:마|말|않)|면\s?안|\s안\s?(?:해|하))`,
		`(?:잊어\s?(?:줘|주세요|버려)|까먹어\s?(?:줘|버려|도))`,
		refuses + `(?:remember|memori[sz]e)`, refuses + `(?:sav|stor|add|put|writ|record|commit|keep)\w*\s[^.?!\n]{0,60}\b(?:memor(?:y|ies)|arkism|mind)\b`,
		`\b(?:not\s+(?:to|in|into)|out\s+of)\s+(?:your\s+|my\s+|the\s+)?(?:memory|arkism)\b`, `(?:^|[.!;,]\s+|\bplease\s+)forget\s+(?:this|that|it|about)\b`,
	}, "|"))
	// noRefusalRE: words that only look like a refusal: "don't forget", "I don't remember", and what is to
	// be remembered itself ("remember that you never save …", "저장하지 말라고 기억해", "기억해: …").
	noRefusalRE = regexp.MustCompile(`(?i)\b(?:don['’]?t|do not|never)\s+(?:ever\s+)?forget\b(?:\s+to\b)?|\b(?:I|we)\s+(?:don['’]?t|do not|never)\s+remember\b|지\s?(?:말|마)라[고는]|(기억\s?해(?:\s?(?:줘|둬|주세요))?\s?:|\bremember(?:\s+(?:that|to|never|not)\b|:))[^.?!\n]*`)
)

const (
	this        = `(?:(?:꼭|잘|좀|이거|이걸|이것도?|이 내용\p{L}?|이 말\p{L}?)\s*)*`
	ends        = `\s?(?:해)?\s?(?:(?:줘|둬|놔|놓아|주세요|두세요|라)(?:$|[^?\p{L}])|$|[.!~])`
	imperative  = `(?:^\W*|[,;:]\s*|\b(?:please|pls|and|also|always|then|now|so|but|ok|okay|hey|just|can you|could you|will you|you to|forget to|sure to|you must|you should|you need to)\s+)`
	englishSave = `(?:save|store|add|put|write|record|commit)\s+`
	refuses     = `\b(?:don['’]?t|do not|not|never|no need to|needn['’]?t|shouldn['’]?t|mustn['’]?t|without)\s+(?:\w+\s+){0,3}`
)

// Text of somebody else in a message: a code block, what stands from a mail header or a dividing line on,
// and what the user wants to have answered or summed up.
var (
	pasteStartRE = regexp.MustCompile(`(?i)^\s*(?:[-_=*]{3,}|-+\s*(?:original|forwarded|원본|전달)|(?:from|to|cc|subject|sent|date|보낸\s?사람|받는\s?사람|보낸\s?날짜|발신|수신|참조|제목)\s*:|on\s.{5,120}\swrote:|(?:dear|hi|hello)\s+(?:team|all|everyone|folks)\b|dear\s)`)
	greetingRE   = regexp.MustCompile(`(?i)\S\s+(?:안녕하세요|안녕하십니까|(?:hi|hello|dear)\s+(?:team|all|everyone|folks)\b)`)
	signedRE     = regexp.MustCompile(`(?im)^(?:.{1,20}\s(?:드림|올림)|(?:(?:best|kind|warm)\s+)?regards,?.{0,30}|sincerely,?.{0,30})\s*$`)
	textWorkRE   = regexp.MustCompile(`(?i)(?:메일|편지|회의록|공지|(?:이|아래|다음|위|받은|붙인)\s?(?:글|문서|메시지|문장|내용|기사|대화|채팅|카톡|텍스트|문자)).{0,30}(?:답장|답변|회신|요약|번역|정리|검토|분석|고쳐|다듬|교정|읽어|설명|봐)|(?:번역|요약|교정|답장|답변|무슨 뜻)[^.!?:：]{0,10}[:：?.!]?\s*$|(?:번역|요약|교정)해\s?(?:줘|주세요)?\s*[:：]|` +
		`\b(?:summari[sz]e|translate|reply|respond|answer|review|rewrite|proofread|explain|analy[sz]e|edit|shorten|read|check)\b.{0,40}(?:\b(?:e-?mail|letter|message|article|text|document|post|thread|transcript|chat|conversation|paragraph)\b|\b(?:this|following|below)\s*:)|\b(?:translate|summari[sz]e|proofread|rephrase)\b[^.?!:]{0,40}(?::|$)|\bwhat (?:does|do) (?:this|that|it|these) mean\b`)
	colonRE     = regexp.MustCompile(`[:：](?:\s|$)`)
	quotationRE = regexp.MustCompile("\"[^\"]*\"|“[^”]*”|‘[^’]*’|「[^」]*」|『[^』]*』|`[^`]*`|\\B'[^'\n]+'|(?:^|\\s)[\"“]\\S[^\"”]*$")
	sentenceRE  = regexp.MustCompile(`[^\n]*?(?:[.!?。…]+(?:\s|$)|\n|$)`)
	pointsRE    = regexp.MustCompile(`(?i)이거|이것|이건|이걸|(?:^|\s)이\s|다음|아래|위\s|〃|[:：]\s*$|\b(?:this|these|following|below|above|it)\b`)
)

const longPaste = 12 // lines; in a longer message only the first and the last line are surely typed

// typedText is the part of a message the user surely wrote themselves.
func typedText(text string) string {
	var typed []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		mark := strings.TrimSpace(line)
		if strings.HasPrefix(mark, "```") || strings.HasPrefix(mark, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || mark == "" || strings.HasPrefix(mark, ">") {
			continue
		}
		if pasteStartRE.MatchString(line) {
			break
		}
		typed = append(typed, line)
	}
	for _, line := range typed {
		if !textWorkRE.MatchString(line) {
			continue
		}
		if at := colonRE.FindStringIndex(line); at != nil {
			line = line[:at[1]]
		}
		typed = []string{line}
		break
	}
	if len(typed) > longPaste {
		typed = []string{typed[0], typed[len(typed)-1]}
	}
	if len(typed) > 1 && signedRE.MatchString(strings.Join(typed, "\n")) {
		typed = typed[:1]
	}
	out := strings.Join(typed, "\n")
	if at := greetingRE.FindStringIndex(out); at != nil {
		out = out[:at[0]+1]
	}
	return out
}

// orderSentence is the sentence in which the user orders the agent to remember something, "" when none does.
func orderSentence(text string) string {
	typed := quotationRE.ReplaceAllString(typedText(text), " 〃 ")
	if refusalRE.MatchString(noRefusalRE.ReplaceAllString(typed, " $1 ")) {
		return ""
	}
	for _, sentence := range sentenceRE.FindAllString(typed, -1) {
		sentence = strings.TrimSpace(sentence)
		if orderRE.MatchString(sentence) || plainOrderRE.MatchString(sentence) && !factRE.MatchString(sentence) &&
			(!speakerRE.MatchString(sentence) || finishedRE.MatchString(sentence)) {
			return sentence
		}
	}
	return ""
}

func rememberOrder(text string) bool { return orderSentence(text) != "" }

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

// quotedFromOrder reports whether one of the user's messages holds an order to remember and the quote as
// something the user typed. A quote from pasted text counts only when the order points at it ("이거 기억해").
func quotedFromOrder(quote string, users []any) bool {
	matches, err := claimQuoteMatches(quote, users)
	if err != nil {
		return false
	}
	for _, m := range matches {
		order := orderSentence(str(m["text"]))
		if order != "" && (pointsRE.MatchString(order) || typedQuote(quote, typedText(str(m["text"])))) {
			return true
		}
	}
	return false
}

// typedQuote reports whether the quote stands in the typed text and not only inside quotation marks there.
func typedQuote(quote, typed string) bool {
	for _, quotation := range quotationRE.FindAllString(typed, -1) {
		if strings.Contains(quotation, quote) {
			typed = strings.Replace(typed, quotation, " ", 1)
		}
	}
	return strings.Contains(typed, quote)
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
		if text := str(autosaveGet(u, "text")); !rememberOrder(text) {
			texts = append(texts, text)
		}
	}
	prepared["claims"], prepared["unordered_from"] = append(ordered, rest...), len(ordered)
	prepared["unordered_event_type"] = captureEventType(texts...)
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
