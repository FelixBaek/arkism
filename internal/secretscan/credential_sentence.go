package secretscan

import (
	"regexp"
	"strings"
)

// GivesCredential reports a text that seems to give a password, PIN, key or token away, also one without a
// digit ("와이파이 비밀번호는 푸른하늘바다 이다"). It is for a text nobody reviews before it is used, so it is
// stricter than StatedCredential: a sentence that names a credential passes only when every word after the name
// says where it is kept or how it is handled ("비밀번호는 1Password에 있다", "토큰은 90일마다 바꾼다",
// "never commit API keys"). Anything else counts as given.
// shortcut: word lists, not a parser; a harmless sentence with an unknown word costs a person one click.
func GivesCredential(s string) bool {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "암호화 키", "비밀키"), "암호화", "보호") // 암호 alone is a password
	s = shortCount.ReplaceAllString(strings.NewReplacer("1Password", "Vault", "1password", "vault").Replace(s), "$1")
	s = noCredential.ReplaceAllString(s, " ")
	if StatedCredential(s) {
		return true
	}
	named, changed := false, false
	for _, sentence := range sentenceEnd.Split(s, -1) {
		names := credentialName.FindAllStringIndex(sentence, -1)
		if len(names) == 0 && named && (looseValue.MatchString(sentence) || changed && newValue.MatchString(sentence)) {
			return true
		}
		for i, at := range names {
			end := len(sentence)
			if i+1 < len(names) {
				end = names[i+1][0]
			}
			if !onlyHandled(sentence[:at[0]], sentence[at[1]:end], i+1 < len(names)) {
				return true
			}
		}
		named = named || len(names) > 0
		changed = changed || len(names) > 0 && changedWord.MatchString(sentence)
	}
	return false
}

// NamesCredential reports a text that names a password, PIN, key or token at all.
func NamesCredential(s string) bool { return credentialName.MatchString(s) }

var (
	sentenceEnd    = regexp.MustCompile(`[.!?。]+(?:\s+|$)|[;\n]+`)
	credentialName = regexp.MustCompile(`(?i)\b(?:pass(?:word|code|phrase|wd|key)s?|pwd?|pin\s*(?:code|number)s?|(?-i:PINs?)|(?:my|the|your|our|card|phone|door)\s+pin` +
		`|(?:api|access|secret|private|ssh|encryption|licen[cs]e|signing|master|recovery|security)[\s_-]*keys?|(?:(?:access|refresh|auth|bearer|bot)[\s_-]*)?tokens?|secrets?|credentials?|otp|cv[cv]` +
		`|(?:recovery|backup|security|2fa|door)[\s_-]*codes?)\b` +
		`|비밀\s?번호|비번|패스\s?워드|패스\s?코드|암호|핀\s*(?:번호|코드|넘버)|(?:인증|복구|백업|보안|현관|출입|도어락)\s*(?:번호|코드|토큰|키)|(?:API|SSH|액세스|비밀|개인|라이선스|마스터|서명)\s*키|시크릿|토큰|자격\s*증명`)
	// noCredential are words that only sound like one: how much text a model reads, design tokens, a secret ingredient.
	noCredential = regexp.MustCompile(`(?i)\bdesign\s+tokens?\b|디자인\s*토큰|시크릿\s*(?:모드|창|탭)|암호학|\btokens?\s+efficiency\b|\bbilled\s+per\s+token\b` +
		`|\bsecret\s+(?:ingredients?|sauces?|recipes?|weapons?|santa)\b|\bsecrets?\s+(?:to|of|for)\s+(?:a\s+)?(?:good|great|better|perfect|happy|long|success|happiness)\b` +
		`|토큰\s*(?:을|를|이)?\s*(?:너무\s*|더\s*)?(?:많이|적게|덜|조금)|토큰\s*(?:낭비|소모|소비)` +
		`|\d[\d,.]*\s*k?\s*tokens?\b|\b(?:save|fewer|less|many|waste|max)\s+tokens\b|\btokens?\s+(?:limits?|budget|usage|counts?|costs?|window)\b` +
		`|토큰\s*(?:을|를)?\s*(?:약\s*)?(?:\d[\d,.]*\s*(?:개|k|만|천)|(?:아끼|아껴|절약|한도|사용량|예산|비용|수)[가-힣]*)`)
	// shortCount is a number that counts something ("90일마다", "12 characters") and is no part of a password.
	shortCount = regexp.MustCompile(`(?i)\b\d{1,3}\s*(일|주|개월|달|년|시간|자(?:리)?|글자|days?\b|weeks?\b|months?\b|years?\b|hours?\b|minutes?\b|characters?\b|chars\b|digits?\b)`)
	// anyValue is a word with digits as a password or PIN has them, not a name such as S3 or v2.
	anyValue = regexp.MustCompile(`(?i)\d\d|(?:^|\s)\d|[a-z가-힣]{3}\d`)
	// aboutName: the word after the name says that the sentence is about a program, a page or a rule.
	aboutName = regexp.MustCompile(`(?i)^\s*(?:(?:관리자|관리\s?앱|관리\s?프로그램|매니저|재설정|찾기|정책|규칙)(?:[^가-힣]|은|는|이|가|을|를|로|의|도|$)|managers?\b|polic(?:y|ies)\b|reset\s+(?:pages?|forms?|links?|flows?|e?-?mails?)\b|(?:pages?|forms?)\b|code\s+reviews?\b)`)
	// changedWord, newValue: after "the password changed" the next sentence may give the new one.
	changedWord = regexp.MustCompile(`(?i)바꿨|바꾸었|바뀌|바뀐|변경|교체|\b(?:changed|updated|renewed|reset|new)\b`)
	newValue    = regexp.MustCompile(`(?i)^\s*\S+\s*\S*\s*$|(?:이다|이야|입니다|예요|이에요)\s*$|(?:으로|로)\s*(?:했|바꿨|정했|해)|라고|\b(?:is|to)\s+\S+\s*$`)
	// valueFirst: what stands before the name says what it is ("sunshine is the wifi password").
	valueFirst = regexp.MustCompile(`(?i)\b(?:is|was)\s+(?:(?:the|my|our|your|a)\s+)?(?:\w+\s+){0,3}$`)
	// looseValue is a sentence after one that names a credential which may hold its value ("비밀번호가 바뀌었다. 이제 …").
	looseValue = regexp.MustCompile(`(?i)^\s*(?:이제|지금은|새로운?\s|새\s|바뀐|그건|그것은|값은|now\b|it['’]?s\b|it\s+is\b|the\s+new\b)|^\s*\S*\d|[a-z]\d|\d[a-z]`)

	particle = `(?:들)?(?:은|는|이|가|을|를|도|만|의|와|과|나|이나|랑|에는|까지)?`
	// koreanVerb is a word that says how a credential is kept or handled; koreanWord may stand beside one.
	koreanVerb = regexp.MustCompile(`^(?:(?:보관|저장|관리|교체|갱신|변경|만료|폐기|발급|재발급|회전|공유|사용|요청|입력|출력|커밋|노출|요구|확인|보호|해시|로그인|검증|검사|인증|전달|처리|생성|삭제|추가|조회|유출)(?:` + particle + `|(?:하|한|해|했|합|할|된|되|돼|됐|됩|될|중)[가-힣]{0,5})` +
		`|있(?:다|어|어요|음|습니다|고|는|으며)|없이|두(?:고|었다|지|자)|둔다|둬|뒀다|넣(?:고|는다|어|지|었다)|넣어(?:둔다|둬|둔)|넘긴다|잊(?:지|어버리지)|물어보지|들어|적(?:지|어|혀|는다|힌|고|었다)|바꾼다|바꿔|바꿔야|바꿨(?:다|어|고|습니다)|바꾸(?:고|지|자|기|는)|말하지|알려주지|쓰(?:지|고|는)|쓴다|써|올리지|남기지|묻(?:지|는다|고)|물어(?:본다|봐|보고)?|보내지|가져(?:와|온다|오고))$`)
	koreanWord = regexp.MustCompile(`^(?:\.env\S*|` + particle + `|\S+(?:에|에서|에만|에도|에는|에다|에다가|에게)|\S*(?:마다|매일|매주|매월|매달|매년|정기적으로|주기적으로|자주)` +
		`|\d*(?:일|주|개월|달|년|자|글자|자리|회|번)(?:에|씩)?|이상|이하|한|및|또는|그리고` +
		`|(?:팀|회사|사내|집|우리|내|제|각자|모두|전부|다|대신|패스키|지문|파일|폴더|금고|환경|뒤|후|전|동안|항상|늘|꼭|반드시|절대|절대로|공용|개인|서버|운영|개발|로컬|별도로|따로|직접|같은|이미|미리|먼저|다시|안|못|길이|정책|규칙|값|채팅|코드|로그)` + particle +
		`|한다|하지|하고|해|해야|합니다|하는|하자|된다|돼|되지|말고|말|마|말자|말아야|않는다|않기|않고|않는|필요(?:하다|하면|할)?|때|것)$`)
	// byStore: "1Password로 관리한다", but not "푸른하늘로 공유한다".
	byStore   = regexp.MustCompile(`(?i)^(?:vault|bitwarden|비트워든|last\s?pass|keepass\w*|doppler|keychain|키체인|볼트|금고|환경\s?변수|변수|메일|문자|슬랙|slack|위키|노션|notion|앱|\.env)(?:으로|로)만?$`)
	storeVerb = regexp.MustCompile(`관리|공유|보관|전달|넘긴`)
	hangul    = regexp.MustCompile(`[가-힣]`)

	englishHandles = regexp.MustCompile(`(?i)\b(?:never|not|don['’]?t|avoid|without|ask|rotate|renew|store|keep|put|save|use|read|get|load|commit|print|log|share|send|paste|changed?|encrypt|hash|check|reset|revoke|mask|redact|hide|remove|delete)\b`)
	forbids        = regexp.MustCompile(`(?i)\b(?:never|not|don['’]?t|avoid)\b`)
	englishBe      = regexp.MustCompile(`(?i)^(?:is|are|was|were|be|it['’]?s|live|lives|stay|stays|belong|belongs|go|goes|must|should|may|can|cannot|can['’]?t|expires?|rotates?|comes?)$`)
	englishStates  = regexp.MustCompile(`(?i)^(?:kept|stored|saved|managed|rotated|changed|shared|handled|held|logged|printed|committed|sent|be|required|needed|encrypted|hashed|hidden|generated|reset|renewed|issued|found|listed|loaded|read)$`)
	englishPlace   = regexp.MustCompile(`(?i)^(?:in|on|at|inside|under|with|from|every|after|by|as|to|and|or|but|for|between|automatically|monthly|weekly|yearly|regularly)$`)
	englishAdverb  = regexp.MustCompile(`(?i)^(?:never|not|only|always|also|now|usually|already|currently)$`)
	englishCalled  = regexp.MustCompile(`(?i)\b(?:as|called|spelled)\s+(\S+)`)
	englishAfter   = regexp.MustCompile(`(?i)^(?:in|into|from|with|at|on|for|of|via|through|inside|every|monthly|weekly|daily|yearly|regularly|before|after|when|if|unless|and|or|not|instead|out|anywhere|manager|managers|policy|policies|rotation|vault|field|fields|rules?|length|validation|checks?|generation|handling|storage|leaks?)$`)
	setTo          = regexp.MustCompile(`(?i)\b(?:changed|set|reset|renewed|rotated)\s+to\b`)
	mixedToken     = regexp.MustCompile(`(?i)[a-z]\d|\d[a-z]`)
)

// onlyHandled reports whether what follows the name of a credential only says where it is kept or how it is
// handled. more: another credential is named right after it ("passwords and API keys").
func onlyHandled(before, after string, more bool) bool {
	if strings.ContainsAny(after, `:="'“”‘’「」`+"`") {
		return false
	}
	if aboutName.MatchString(after) {
		return !anyValue.MatchString(after)
	}
	words := strings.Fields(strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(after))
	if len(words) == 0 { // the name ends the sentence, or is all of it, as in a keyword
		if valueFirst.MatchString(before) {
			return false
		}
		return more || englishHandles.MatchString(before) || len(strings.Fields(before)) <= 2 && !mixedToken.MatchString(before)
	}
	if hangul.MatchString(after) {
		return koreanHandled(words, more)
	}
	return englishHandled(before, words, more)
}

func koreanHandled(words []string, more bool) bool {
	store, verb := storeVerb.MatchString(strings.Join(words, " ")), more
	for _, w := range words {
		w = strings.TrimRight(w, ".!?~")
		switch {
		case anyValue.MatchString(w): // "hunter2202로 공유한다"
			return false
		case koreanVerb.MatchString(w):
			verb = true
		case koreanWord.MatchString(w), store && byStore.MatchString(w):
		default:
			return false
		}
	}
	return verb
}

// englishState reports words after "is" that say where a credential is or what happens to it, not what it is.
func englishState(words []string) bool {
	for len(words) > 0 && englishAdverb.MatchString(words[0]) { // "is always 4821"
		words = words[1:]
	}
	return len(words) == 0 || englishBe.MatchString(words[0]) || englishPlace.MatchString(words[0]) ||
		englishStates.MatchString(words[0]) && (len(words) == 1 || englishPlace.MatchString(words[1])) // not "is hidden sunshine"
}

func englishHandled(before string, words []string, more bool) bool {
	stated := false
	for i, w := range words {
		if !englishBe.MatchString(w) {
			continue
		}
		stated = englishState(words[i+1:])
		if !stated || anyValue.MatchString(strings.Join(words[i:], " ")) {
			return false
		}
	}
	rest := strings.Join(words, " ")
	if stated {
		called := englishCalled.FindStringSubmatch(rest) // "stored as sunshine", but "as a hash"
		return !setTo.MatchString(rest) && (called == nil || called[1] == "a" || called[1] == "an")
	}
	if strings.EqualFold(words[0], "to") && forbids.MatchString(before) { // "never commit secrets to the repo"
		return !mixedToken.MatchString(rest)
	}
	return englishAfter.MatchString(words[0]) && (more || englishHandles.MatchString(before)) && !mixedToken.MatchString(rest) ||
		len(words) == 1 && englishAfter.MatchString(words[0])
}
