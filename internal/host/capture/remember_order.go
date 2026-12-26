package capture

import (
	"regexp"
	"slices"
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
		`기억하(?:세요|십시오|시오|자|렴|도록\s?(?:해(?:라|요)?|하세요|하자)|고 있어\s?(?:줘|야|라))(?:$|[^?\p{L}])`,
		// 까먹지 마: a bare "잊지 말고 저장해" is a task, so 말고 needs what is to be kept before the verb.
		`(?:까먹|잊어\s?버리|잊어\s?먹|잊)지\s?(?:마(?:라|세요|요)?|말아\s?(?:줘|주세요|요)?|말\s?것)(?:$|[^?\p{L}])`,
		`(?:까먹|잊어\s?버리|잊어\s?먹|잊)지\s?말고\s+(?:(?:꼭|잘|이거|이걸|이것도?|이 내용)\s*)+(?:저장|기록|적어|넣어|남겨)`,
		startOr + `(?:까먹|잊어\s?버리|잊어\s?먹|잊)(?:으)?면\s?안\s?(?:돼|되|된다|됩니다)`,
		// 이거 저장해놔: the whole sentence, and "to keep"; a bare "저장해 줘" or "파일 저장해놔" is a task.
		`^[^\p{L}]*(?:그리고\s+)?(?:이거|이걸|이것도?|이 내용[은을도]?)\s*(?:좀 |꼭 |잘 )?(?:저장|기록)\s?해\s?(?:놔(?:라|요)?|놓아|둬(?:라|요)?|두세요|놓으세요|두자)[\s.!~]*$`,
		startOr + `외워\s?(?:둬|줘|놔|두세요|주세요|두자)(?:$|[^?\p{L}])`,
		// Asked as a question or a wish: "기억해 줄래?", "기억해 줬으면 좋겠어", "can you remember this?".
		`기억\s?(?:좀 |꼭 |잘 )?해\s?(?:줄래|주실래|주시겠|줄\s?수\s?있[어을나니]|줬으면|주셨으면|뒀으면)`,
		`\b(?:can|could|will|would)\s+you\s+(?:please\s+)?remember\s+(?:(?:this|these)\s*(?:$|[?.!,])|that\s+(?:I|my|we|our|the|this)\b)`,
		// arkism에 넣어 줘, 메모리에 저장해, 기억으로 남겨 둬: straight into it, not "메모리 누수 고치고 README에 추가해".
		// Another thing to be added there may be a task ("arkism에 버튼 추가해").
		`(?:arkism|아키즘|아르키즘)\s?(?:에다가?|에|으로|로)\s*` + this + `(?:저장|기록|등록|추가|보관|넣어|남겨|적어|기억\s?시켜)` + ends,
		`(?:arkism|아키즘|아르키즘)\s?(?:에다가?|에|으로|로)\s+(?:[^\s.?!]*[^\s.?!에로고]\s+){1,5}(?:저장|기록|보관|남겨)` + ends,
		imperative + `(?:don['’]?t|do not|never)\s+(?:ever\s+)?forget\s+(?:this|that|these|it|my|our|what|I|I['’]m|we|we['’]re)\b`,
		imperative + `memori[sz]e\s+(?:this|that|these|it|my|our|the following)\b`,
		imperative + `keep\s+(?:(?:this|that|these|it)\s+)?in\s+mind\b`,
		imperative + `(?:save|store|write|record|(?:add|put|commit)\s+(?:this|that|these|those|it|my|our|the|what))\s[^.?!\n]{0,60}\b(?:to|in|into)\s+(?:(?:your|my|the)\s+)?arkism\b`,
		imperative + englishSave + `[^.?!\n]{0,60}\b(?:to|in|into)\s+(?:your|(?:your\s+|my\s+|the\s+)?long[- ]term)\s+memor(?:y|ies)\b`,
		imperative + englishSave + `(?:(?:this|that|these|those|it|my|our|the following)\b[^.?!\n]{0,60}\s)?(?:to|in|into)\s+(?:my\s+|the\s+)?memor(?:y|ies)\b`,
	}, "|"))
	// plainOrderRE: words that are an order unless the sentence states a fact ("나는 그날을 기억해").
	plainOrderRE = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`기억\s?(?:좀 |꼭 |잘 )?해(?:라|요)?\s*(?:$|[.!~,:;…)<\[])`,
		`(?:이거|이것|이건|이걸|이 내용\S?|꼭)\s+(?:\S+\s+)?기억\s?해\s?야\s?(?:해|돼|된다|합니다)`, `^[^\p{L}]*기억\s?해\s?야\s?(?:해|돼|된다|합니다)`,
		`(?:메모리|기억)\s?(?:에다가?|에|으로|로|을|를)\s*` + this + `(?:저장|기록|등록|추가|보관|넣어|남겨)` + ends,
		`^\s*(?:(?:이거|이것|이건|이걸|이 내용|꼭|잘|다음|아래)\s*)*기억\s?해\s[^?]*$`,
		imperative + `remember\b[^?]*$`,
	}, "|"))
	factRE = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`(?:아직도|여전히|지금도|생생\p{L}*|또렷\p{L}*|선명\p{L}*|어렴풋\p{L}*|희미\p{L}*|똑똑히)\s.*기억`,
		`(?:내가|제가|네가|니가|우리가|걔가)\s+(?:다\s+|잘\s+|꼭\s+)*기억`,
		`^\S+(?:은|는)\s.*[^\s것실점말용](?:을|를)\s+(?:꼭\s+|잘\s+|다\s+)*기억`, `^\S+[이가]\s+\S+[을를]\s+기억`,
		`(?:나를|저를|우리를|너를)\s+기억\s?해`, `^(?:응|어|네|예|그래|음|ㅇㅇ|ㅇㅋ)[,\s]+(?:다\s|잘\s)?기억\s?해`,
		`(?:캐시|세션|버퍼|변수|객체|배열|데이터|이미지|파일|상태|결과|응답|인덱스|값)\S?\s+(?:\S+\s+)?메모리`, // the computer's memory
		`기억\s?해\s?(?:둔|둘|뒀|두었|두면|두고|놓은|낸|낼|냈|내|줬|줘서|줄|준|주는|주던)`,
		`\b(?:I|we|he|she|they|people|users?)(?:['’]\w+)?\s+(?:[^,.;!]*\band\s+)?(?:(?:will|would|can|could|should|must|do|always|also|still|just)\s+)*remember\b`,
		`\bremember\s+(?:when|nothing|me|how\s+(?:we|you|he|she|they|it|things)|the\s+(?:old\s+)?(?:times?|days?)\s+(?:when|we|you|I|he|she|they|it)|the\s+(?:old|good)\s+(?:times?|days?))\b`,
	}, "|"))
	recalledRE = regexp.MustCompile(`(?:어제|저번|지난번|그때|예전|옛날).*기억\s?해`) // a question without its mark, unless finishedRE
	// speakerRE: who remembers; unless the words before 기억해 are a sentence of their own ("나는 채식해 기억해").
	speakerRE  = regexp.MustCompile(`(?:^|[\s,])(?:나는|난|나도|저는|전|저도|우리는|우린|우리도|너는|넌|걔는|걔가|그는|그가|그녀는|그녀가|다들|모두가|사람들은)\s+(?:.*\s)?기억`)
	finishedRE = regexp.MustCompile(`(?:너는|넌)\s+(?:(?:이거|이것|이건|이걸|이 내용|꼭|잘)\s+)+기억|(?:[야다해요돼어아지음함임죠]|니까|[,:;])\s*(?:(?:이거|이것|이건|이걸|이 내용|꼭|잘|좀)\s*)*기억`)
	// toldFactRE: "나는 커피를 안 마신다는 걸 기억해" tells a fact of the speaker, unless somebody else does it ("네가 웃는 걸").
	toldFactRE = regexp.MustCompile(`(?:^|[\s,])(?:나는|난|저는|전)\s+(.*는)\s?(?:걸|거|것을?|점을?)\s+(?:(?:꼭|잘|좀)\s+)*기억`)
	subjectRE  = regexp.MustCompile(`[가-힣](?:이|가)\s`)
	// chatterRE: what may hang on an order without changing it ("기억해줘ㅋㅋ", "기억해 알겠지?", "…, got it?").
	chatterRE = regexp.MustCompile(`(?i)[ㅋㅎㅠㅜ]+|[,\s]+(?:알겠지|알았지|알겠어|알았어|오케이|ok(?:ay)?|got\s+it|제발|부탁해)\s*[?!.~]*\s*$`)
	// refusalRE: a message that forbids to remember what it says orders nothing.
	refusalRE = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`기억\S?\s?하지(?:는|도)?\s?(?:마|말|않)`, `기억\s?해\s?(?:두|놓|주)지(?:는|도)?\s?(?:마|말|않)`,
		`기억\s?안\s?(?:해|하)`, `기억(?:하면|해선|해서는|해두면|해 두면)\s?안`, `(?:기억|저장|기록)\S{0,3}\s?필요\S?\s?없`,
		deictic + `\s+(?:(?:` + store + `|` + emphasis + `|` + deictic + `)\s+)*` + savesNot,
		`(?:^|[!?,;~]\s*|[야다요]\s+)(?:` + emphasis + `\s+)*` + store + `\s+(?:` + emphasis + `\s+)*` + savesNot,
		`^[^\p{L}]*아니(?:다|야|요)?[,\s]+[^.?!\n]{0,30}(?:` + savesNot + `|잊어\s?(?:줘|주세요|버려))`,
		`(?:^[^\p{L}]*|` + deictic + `\s+)(?:(?:그냥|다|전부|모두)\s+)*잊어\s?(?:줘|주세요|버려)`, `까먹어\s?(?:줘|버려|도)`,
		refusing + `(?:remember|memori[sz]e)`,
		refusing + saving + `(?:any\s+of\s+)?(?:this|that|these|those|it|them|anything)\b(?:[^.?!\n]{0,60}` + memory + `|\s*(?:$|[.!,;]|anywhere))`,
		`\b(?:don['’]?t|do not)\s+(?:\w+\s+){0,2}` + saving + `my\b[^.?!\n]{0,60}` + memory, refusing + saving + `(?:to|in|into)\s[^.?!\n]{0,20}` + memory,
		`\bnot\s+(?:to|in|into)\s+(?:your\s+|my\s+|the\s+)?` + memory, `\bkeep\s+(?:this|that|these|those|it|my)\b[^.?!\n]{0,40}\bout\s+of\s[^.?!\n]{0,10}` + memory,
		`(?:^|[.!;,]\s+|\bplease\s+)forget\s+(?:about\s+)?(?:this|that|it)\b`,
	}, "|"))
	// "remember not to save this" is a refusal, "remember not to push on Friday" is not (noRefusalRE).
	rememberNotRE = regexp.MustCompile(`(?i)\bremember\s+(?:not|never)\s+to\s+(?:save|store|record|keep|remember)\s+(?:this|that|it)\b`)
	// takeBackRE: a sentence that is nothing but "아니다 하지 마", "취소" or "never mind".
	takeBackRE = regexp.MustCompile(`(?i)^[^\p{L}]*(?:(?:아니(?:다|야|요)?|no|wait|actually)[,.\s]+)*(?:그냥\s+|방금\s?(?:거|그거|건)\s+)?(?:하지\s?마\S{0,2}|취소\S{0,4}|됐어\S?|관둬|never\s?mind|scratch\s+that|cancel\s+that)[^\p{L}]*$`)
	leadInRE   = regexp.MustCompile(`(?i)^[^\p{L}]*(?:아니(?:다|야|요)?|no|wait|actually|잠깐만?)[^\p{L}]*$`)
	// ruleOfMemoryRE: "never store passwords in memory" is a rule about the memory. An order after it covers it
	// and what follows, not what stands before ("내 연봉은 7천이야. 연봉은 arkism에 저장하지 마. …"); one before it is off.
	ruleOfMemoryRE = regexp.MustCompile(`(?i)` + store + `\s+[^.?!\n]{0,30}` + savesNot + `|` + refusing + saving + `[^.?!\n]{0,60}` + memory)
	// dropsRE: something is not to be kept, but it is no word about the memory ("옛날 주소는 잊어줘", "연봉은 저장하지 마").
	dropsRE = regexp.MustCompile(`(?i)잊어\s?(?:줘|주세요|버려)|[^\s에로]\s+(?:저장|기록)하지\s?(?:마|말)|\bforget\s+about\b`)
	// noRefusalRE: words that only look like a refusal: "don't forget", "I don't remember", and what is to
	// be remembered itself ("remember that you never save …", "저장하지 말라고 기억해", "기억해: …").
	noRefusalRE = regexp.MustCompile(`(?i)\b(?:don['’]?t|do not|never)\s+(?:ever\s+)?forget\b(?:\s+to\b)?|\b(?:I|we)\s+(?:don['’]?t|do not|never)\s+remember\b|,?\s+and\s+remember\b|지\s?(?:말|마)라[고는]|(기억\s?해(?:\s?(?:줘|둬|주세요))?\s?:|\bremember(?:\s+(?:that|to|never|not)\b|:))[^.?!\n]*`)
)

const (
	startOr  = `(?:^[^\p{L}]*|(?:이거|이것|이건|이걸|이 내용\p{L}?|꼭|잘|절대로?)\s+)`
	deictic  = `(?:이거|이것|이건|이걸|그거|그것|그건|그걸|방금(?:\s?(?:그거|거|건|말한\s?거|말한\s?건))?|이\s?(?:내용|말|정보|얘기|이야기|대화|번호|건))\S{0,2}`
	store    = `(?:arkism|아키즘|아르키즘|메모리|기억|어디)(?:에|로|으로)\S{0,2}`
	emphasis = `(?:절대로?|굳이|따로|그냥|제발|앞으로는?|다시는?)`
	savesNot = `(?:저장|기록|등록|추가|보관|넣|남기|올리|적)\S{0,2}(?:지(?:는|도)?\s?(?:마|말|않)|면\s?안|\s안\s?(?:해|하))`
	saving   = `(?:sav|stor|add|put|writ|record|commit|keep)\w*\s+`
	memory   = `\b(?:memor(?:y|ies)|arkism|mind)\b`

	this        = `(?:(?:꼭|잘|좀|이거|이걸|이것도?|이 내용\p{L}?|이 말\p{L}?)\s*)*`
	ends        = `\s?(?:해)?\s?(?:(?:줘|둬|놔|놓아|주세요|두세요|라)(?:$|[^?\p{L}])|$|[.!~])`
	imperative  = `(?:^\W*|[,;:]\s*|\b(?:please|pls|and|also|always|then|now|so|but|ok|okay|hey|just|can you|could you|will you|you to|forget to|sure to|you must|you should|you need to)\s+)`
	englishSave = `(?:save|store|add|put|write|record|commit)\s+`
	refusing    = `\b(?:don['’]?t|do not|not|never|no need to|needn['’]?t|shouldn['’]?t|mustn['’]?t|without)\s+(?:\w+\s+){0,3}`
)

// Text of somebody else in a message: a code block, what stands from a mail header, a chat line or a dividing
// line on, and what the user wants to have answered or summed up.
var (
	pasteStartRE = regexp.MustCompile(`(?i)^\s*(?:-+\s*(?:original|forwarded|원본|전달)|(?:from|to|cc|subject|sent|date|보낸\s?사람|받는\s?사람|보낸\s?날짜|발신|수신|참조)\s*:|on\s.{5,120}\swrote:|(?:dear|hi|hello)\s+(?:team|all|everyone|folks)\b|dear\s` +
		`|\[[^\]]{1,30}\]\s*(?:\[|\S{1,20}:\s)|(?-i:\[?(?:WARN|WARNING|INFO|ERROR|DEBUG|TRACE|FATAL)\]?[:\s])|\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2})`)
	// maybeStartRE starts one only when what follows is written to somebody (politeRE): "제목: …", "김철수 오후 3:21".
	maybeStartRE = regexp.MustCompile(`(?i)^\s*(?:제목\s*:|\S{1,12}\s+(?:(?:오전|오후)\s?\d{1,2}:\d{2}|\d{1,2}:\d{2}\s?(?:am|pm))\s*$)`)
	politeRE     = regexp.MustCompile(`(?i)니다|주세요|주십시오|하세요|\b(?:please|pls)\b`)
	dividerRE    = regexp.MustCompile(`^\s*[-_=*]{3,}`)
	agentRE      = regexp.MustCompile(`(?i)^\s*(?:(?:dear|hi|hello|hey|안녕)[,\s]+)?(?:claude|클로드|codex|코덱스|gemini|제미나이|chatgpt|gpt|arkism|아키즘|assistant)(?:야|님)?(?:\s*안녕(?:하세요)?)?\s*[,.!]\s*`)
	firstRE      = regexp.MustCompile(`(?i)\b(?:I|my|we|our)\b|[가-힣]`)
	greetingRE   = regexp.MustCompile(`(?i)\S\s+(?:안녕하세요|안녕하십니까|(?:hi|hello|dear)\s+(?:team|all|everyone|folks)\b)`)
	signedRE     = regexp.MustCompile(`(?im)^(?:.{1,20}\s(?:드림|올림)|(?:(?:best|kind|warm)\s+)?regards,?.{0,30}|sincerely,?.{0,30})\s*$`)
	textWorkRE   = regexp.MustCompile(`(?i)(?:메일|편지|회의록|공지|(?:이|아래|다음|위|받은|붙인)\s?(?:글|문서|메시지|문장|내용|기사|대화|채팅|카톡|텍스트|문자)).{0,30}(?:답장|답변|회신|요약|번역|정리|검토|분석|고쳐|다듬|교정|읽어|설명|봐)|(?:번역|요약|교정|답장|답변|무슨 뜻)[^.!?:：]{0,10}[:：?.!]?\s*$|(?:번역|요약|교정)해\s?(?:줘|주세요)?\s*[:：]|` +
		`\b(?:summari[sz]e|translate|reply|respond|answer|review|rewrite|proofread|explain|analy[sz]e|edit|shorten|read|check)\b.{0,40}(?:\b(?:e-?mail|letter|message|article|text|document|post|thread|transcript|chat|conversation|paragraph)\b|\b(?:this|following|below)\s*:)|\b(?:translate|summari[sz]e|proofread|rephrase)\b[^.?!:]{0,40}(?::|$)|\bwhat (?:does|do) (?:this|that|it|these) mean\b`)
	// askedAboutRE: the lines after it are what somebody else wrote.
	askedAboutRE = regexp.MustCompile(`(?i)(?:^|\s)[^\s내제네]\S*(?:이|가|께서)\s+(?:이렇게|이런\s\S+|다음과\s?같이)\s.{0,20}(?:보냈|보내왔|왔|썼|적었|말했|답했|물었|남겼)|(?:이거|이건|이게|이\s?말)\s.{0,15}(?:어때|뭐야|맞아|어떻게\s생각\S*)\s*\?*\s*$|\bwhat\s+(?:do|did|would)\s+you\s+(?:think|make|say)\b.{0,20}\b(?:this|it|that)\s*\?*\s*$`)
	// A line that only looks like such work tells how to do it every time: "앞으로 메일 답장은 …", "회의록 정리할 때 …".
	everyTimeRE = regexp.MustCompile(`(?i)앞으로|항상|매번|때마다|\b(?:always|when(?:ever)?\s+(?:you|I)|every\s+time|from\s+now\s+on|like\s+this)\b`)
	givenTextRE = regexp.MustCompile(`(?:^|\s)(?:이|아래|다음|위|받은|붙인)\s?(?:메일|편지|회의록|공지|글|문서|메시지|문장|내용|기사|대화|채팅|카톡|텍스트|문자)`)
	workRE      = regexp.MustCompile(`(?:답장|답변|회신|요약|번역|정리|검토|분석|고쳐|다듬|교정|읽어|설명|봐)(.*)`)
	requestRE   = regexp.MustCompile(`^\s?(?:을|를|만)?\s?(?:좀\s)?(?:해|써|줘|어\s?줘|부탁|보내|하고|하면|한\s?다음|드려|달라|어떻게|뭐라|필요|알려|[:：?.!]|$)`)
	colonRE     = regexp.MustCompile(`[:：](?:\s|$)`)
	quotationRE = regexp.MustCompile("\"[^\"]*\"|“[^”]*”|‘[^’]*’|「[^」]*」|『[^』]*』|`[^`]*`|\\B'[^'\n]+'|(?:^|\\s)[\"“]\\S[^\"”]*$")
	sentenceRE  = regexp.MustCompile(`[^\n]*?(?:[.!?。…]+(?:\s|$)|\n|$)`)
	// bareWordRE: the words of an order that says nothing itself ("이거 까먹지 말고 기억해", "remember all of that"), so
	// it means the text beside it; labelRE names such a text ("우리 팀 규칙 기억해줘"). pointsRE says where it stands.
	bareWordRE = regexp.MustCompile(`(?i)^(?:기억\S*|까먹\S*|잊\S*|말고|마라?|안|돼|된다|저장\S*|기록\S*|보관\S*|추가\S*|등록\S*|넣어\S*|남겨\S*|적어\S*|외워\S*|해\S{0,3}|줘\S*|둬\S*|놔\S*|두\S{0,3}|주세요|주라|줄|수|있\S{0,2}|좋겠\S*|꼭|잘|좀|절대로?|다|전부|모두|싹|이|그|이거\S*|이것\S*|이건|이걸|그거\S*|그것\S*|위에?|위의|아래의?|다음의?|내용\S*|말\S?|거|것들?|걸|메일\S?|글\S?|문서\S?|메시지\S?|너[는도]?|넌|arkism\S*|아키즘\S*|아르키즘\S*|메모리\S*|구체적으로|자세히|그리고|그럼|응|〃|` +
		`please|pls|can|could|will|would|you|ok|okay|and|now|so|also|remember|memori[sz]e|save|store|add|put|write|record|keep|commit|don['’]?t|do|not|never|ever|forget|this|that|these|those|it|them|all|of|everything|the|following|below|above|to|in|into|your|my|long-term|long|term|memory|mind|e?-?mail|message|text)$`)
	labelRE    = regexp.MustCompile(`(?i)(?:규칙|정보|목록|내용|사항|설정|일정|명령|주소|rules?|facts?|lists?|notes?|details?|settings|info|commands?|preferences)(?:들|은|는|이야|야|이다|입니다|이에요)?$`)
	announceRE = regexp.MustCompile(`(?i)이거\S{0,2}\s*[.!]*$|[:：]\s*$|^\s*(?:봐봐|고마워|감사\S*|안녕\S*|thanks?|thank you|hi|hello|ok(?:ay)?)[^\p{L}]*$`)
	pointsRE   = regexp.MustCompile(`(?i)다음|아래|(?:^|\s)위|[:：]\s*$|\b(?:following|below|above)\b`)
)

const longPaste = 12 // lines; in a longer message only the first and the last line are surely typed

// message is what a user's message says of an order to remember.
type message struct {
	typed   string   // the part the user surely wrote themselves
	loose   string   // the middle of a long message: a list the user wrote, or a paste
	orders  []string // the sentences that order it, as the patterns see them
	covered string   // the part of typed an order covers
}

func readMessage(text string) message {
	var m message
	m.typed, m.loose = typedText(text)
	m.orders, m.covered = orderSentences(m.typed)
	return m
}

// typedText is the part of a message the user surely wrote themselves, and what they may have written.
func typedText(text string) (string, string) {
	text = agentRE.ReplaceAllString(text, "")
	var typed []string
	fenced, lines := false, strings.Split(text, "\n")
	for i, line := range lines {
		mark := strings.TrimSpace(line)
		if strings.HasPrefix(mark, "```") || strings.HasPrefix(mark, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || mark == "" || strings.HasPrefix(mark, ">") {
			continue
		}
		if dividerRE.MatchString(line) {
			if last := lastOrder(lines[i+1:]); last != "" {
				typed = append(typed, last)
			}
			break
		}
		if pasteStartRE.MatchString(line) || maybeStartRE.MatchString(line) && politeRE.MatchString(strings.Join(lines[i+1:], "\n")) {
			break
		}
		typed = append(typed, line)
	}
	for i, line := range typed {
		if work, ends := textWork(line); work != "" {
			if !ends && pastedAbove(strings.Join(typed[:i], "\n")) {
				typed = typed[i:i]
			}
			typed = append(typed[:min(i, len(typed))], work)
			break
		}
	}
	var loose []string
	if len(typed) > longPaste {
		loose = typed[1 : len(typed)-1]
		typed = []string{typed[0], typed[len(typed)-1]}
	}
	if len(typed) > 1 && signedRE.MatchString(strings.Join(typed, "\n")) {
		typed = typed[:1]
	}
	out := strings.Join(typed, "\n")
	if at := greetingRE.FindStringIndex(out); at != nil {
		out = out[:at[0]+1]
	}
	return out, strings.Join(loose, "\n")
}

// lastOrder is the last line after a dividing line when it is only the user's order for what stands above
// ("---\n이거 기억해줘"), not the end of a mail ("꼭 기억해 주세요").
func lastOrder(lines []string) string {
	last := ""
	for _, line := range lines {
		if pasteStartRE.MatchString(line) {
			return ""
		}
		if strings.TrimSpace(line) != "" {
			last = line
		}
	}
	if politeRE.MatchString(last) || !isOrder(last) || !bareOrder(last) {
		return ""
	}
	return last
}

// textWork is the part of line the user typed when it asks for work on somebody's text, "" when it does not;
// ends reports that the text begins in this line, after a colon.
func textWork(line string) (work string, ends bool) {
	if askedAboutRE.MatchString(line) {
		return line, false
	}
	at := textWorkRE.FindStringIndex(line)
	if at == nil {
		return "", false
	}
	end := len(line)
	for _, colon := range colonRE.FindAllStringIndex(line, -1) {
		if colon[0] >= at[0] {
			end = colon[1]
			break
		}
	}
	everyTime := everyTimeRE.MatchString(line[:at[1]])
	if noun := workRE.FindStringSubmatch(line[at[0]:]); noun != nil && !givenTextRE.MatchString(line[:at[1]]) && !requestRE.MatchString(noun[1]) {
		everyTime = true
	}
	if everyTime && !politeRE.MatchString(line[end:]) {
		return "", false
	}
	if end > at[1] && everyTimeRE.MatchString(line[at[1]:end]) { // "이 문서 정리해줘. 앞으로 문서는 이렇게 써: …"
		end = len(line)
	}
	return line[:end], end < len(line) || colonRE.MatchString(line[at[0]:])
}

// pastedAbove reports whether the lines above a request about a text may be that text: written to somebody, or
// English that says nothing of the user.
func pastedAbove(text string) bool {
	return politeRE.MatchString(text) || !firstRE.MatchString(text)
}

// orderSentences are the sentences of a typed text that order the agent to remember something, and the part of it
// they cover; none when the text refuses it or takes the order back.
func orderSentences(typed string) (orders []string, covered string) {
	from := 0
	masked := quotationRE.ReplaceAllStringFunc(typed, func(q string) string { // of the same length
		if len(q) < len(" 〃 ") {
			return strings.Repeat(" ", len(q))
		}
		return " 〃" + strings.Repeat(" ", len(q)-len(" 〃"))
	})
	for _, at := range sentenceRE.FindAllStringIndex(masked, -1) {
		sentence := strings.TrimSpace(masked[at[0]:at[1]])
		if refuses(sentence) || len(orders) > 0 && takeBackRE.MatchString(sentence) {
			return nil, ""
		}
		plain := noRefusalRE.ReplaceAllString(sentence, " $1 ")
		if rule := ruleOfMemoryRE.FindStringIndex(plain); rule != nil {
			if len(orders) > 0 {
				return nil, ""
			}
			from, sentence = at[0], strings.TrimSpace(plain[rule[0]:]) // an order before it in the sentence is off too
		} else if len(orders) == 0 && dropsRE.MatchString(plain) {
			from = at[0]
		}
		if isOrder(sentence) {
			orders = append(orders, sentence)
		}
	}
	return orders, typed[from:]
}

func refuses(sentence string) bool {
	return rememberNotRE.MatchString(sentence) || refusalRE.MatchString(noRefusalRE.ReplaceAllString(sentence, " $1 "))
}

func isOrder(sentence string) bool {
	sentence = strings.TrimSpace(chatterRE.ReplaceAllString(sentence, " "))
	if orderRE.MatchString(sentence) {
		return true
	}
	finished := finishedRE.MatchString(sentence)
	if fact := toldFactRE.FindStringSubmatch(sentence); fact != nil && !subjectRE.MatchString(fact[1]) {
		finished = true
	}
	return plainOrderRE.MatchString(sentence) && !factRE.MatchString(sentence) && (finished || !recalledRE.MatchString(sentence) && !speakerRE.MatchString(sentence))
}

// bareOrder reports an order that says nothing to remember itself, so it means the text beside it.
func bareOrder(sentence string) bool {
	var said []string
	for _, w := range strings.Fields(chatterRE.ReplaceAllString(sentence, " ")) {
		if w = strings.Trim(w, ".,!?~:;…()"); w != "" && !bareWordRE.MatchString(w) {
			said = append(said, w)
		}
	}
	return len(said) == 0 || len(said) <= 4 && labelRE.MatchString(said[len(said)-1])
}

// onlyOrders reports whether a typed text holds nothing to remember but orders for the text beside it.
func onlyOrders(typed string) bool {
	for _, sentence := range sentenceRE.FindAllString(quotationRE.ReplaceAllString(typed, " 〃 "), -1) {
		sentence = strings.TrimSpace(sentence)
		if sentence != "" && !(isOrder(sentence) && bareOrder(sentence)) && !announceRE.MatchString(sentence) && !labelRE.MatchString(strings.TrimRight(sentence, ".! ")) {
			return false
		}
	}
	return true
}

func rememberOrder(text string) bool { return len(readMessage(text).orders) > 0 }

// takesBack reports a message that begins with a refusal ("아니다, 방금 그거 기억하지 마"): it means what was said before it.
func takesBack(text string) bool {
	typed, _ := typedText(text)
	for _, sentence := range sentenceRE.FindAllString(typed, -1) {
		if sentence = strings.TrimSpace(sentence); sentence != "" && !leadInRE.MatchString(sentence) {
			return refuses(sentence) || takeBackRE.MatchString(sentence)
		}
	}
	return false
}

// standingOrders reports for each message of a batch whether it orders to remember something and no later one
// takes that back. A paste or a refusal of its own words in one says nothing about another.
func standingOrders(texts []string) []bool {
	out := make([]bool, len(texts))
	for i, text := range texts {
		out[i] = rememberOrder(text)
		if takesBack(text) {
			clear(out[:i])
		}
	}
	return out
}

func userTexts(users []any) []string {
	texts := make([]string, len(users))
	for i, u := range users {
		texts[i] = str(autosaveGet(u, "text"))
	}
	return texts
}

// orderedClaims splits claims into what the user ordered to be remembered and the rest: a claim in
// the user's own words from a message without such an order must not be saved on the strength of
// another message. Everything else keeps the order's event; only the user's own words are saved by it.
func orderedClaims(claims, users []any) (ordered, rest []any) {
	var ordering []any
	for i, standing := range standingOrders(userTexts(users)) {
		if standing {
			ordering = append(ordering, users[i])
		}
	}
	for _, c := range claims {
		claim, _ := c.(map[string]any)
		if claim["basis"] == "explicit_user" && !quotedFromOrder(str(claim["evidence_span"]), ordering) {
			rest = append(rest, c)
			continue
		}
		ordered = append(ordered, c)
	}
	return ordered, rest
}

// quotedFromOrder reports whether one of the ordering messages holds the quote as something its order covers.
func quotedFromOrder(quote string, ordering []any) bool {
	matches, err := claimQuoteMatches(quote, ordering)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(matches, func(u map[string]any) bool { return readMessage(str(u["text"])).covers(quote) })
}

// covers reports whether the order means the quote: what the user typed beside it, or else a text it stands for.
// That may be pasted only when the order says nothing itself and nothing else to remember is typed ("이거 기억해"),
// or when it says where the text stands ("다음 메일 기억해줘:").
func (m message) covers(quote string) bool {
	if typedQuote(quote, m.covered) || onlyOrders(m.typed) {
		return true
	}
	for _, order := range m.orders {
		if bareOrder(order) && (pointsRE.MatchString(order) || strings.Contains(order, "〃") && strings.Contains(m.covered, quote)) {
			return true
		}
	}
	return strings.Contains(m.loose, quote) && slices.ContainsFunc(strings.Split(m.typed, "\n"), func(line string) bool {
		return rememberOrder(line) && onlyOrders(line)
	})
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
	all := userTexts(users)
	for i, standing := range standingOrders(all) {
		if !standing {
			texts = append(texts, all[i])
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
