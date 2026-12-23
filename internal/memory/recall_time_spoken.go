package memory

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// Korean and English periods that need more than the lexicon's word lists: quarters, half-years,
// seasons, "the last N units", approximate past days and from-to ranges.

// spokenTimeRules run before the numeric rules, whose year alone would win over "2026년 4분기".
func spokenTimeRules() []timeRule {
	var rules []timeRule
	add := func(relative bool, pattern string, span func(m []string, now time.Time) (time.Time, time.Time, bool)) {
		lang := langEnglish
		if strings.ContainsFunc(pattern, isHangul) {
			lang = langKorean
		}
		rules = append(rules, timeRule{regexp.MustCompile(pattern), span, true, lang, relative})
	}
	ko := func(p string) string { return `(?:^|` + timeEdge + `)(?:` + p + `)` }
	// "q4_k_m" and "q4-large" are names, so a sign that joins words is no boundary here.
	en := func(p string) string { return `(?:^|[^\p{L}\p{M}\p{N}_-])(?:` + p + `)(?:$|[^\p{L}\p{M}\p{N}_-])` }
	const koYear = `(?:(\d{4}) ?년 ?|(재작년|작년|지난 ?해|올해|금년|내년) ?)?`

	add(false, ko(koYear+`([1-4]) ?분기`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return monthsOfYear(koreanYear(m[1], m[2], now), 3*atoi(m[3])-2, 3, now)
	})
	add(false, ko(koYear+`(상|하)반기`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return monthsOfYear(koreanYear(m[1], m[2], now), map[string]int{"상": 1, "하": 7}[m[3]], 6, now)
	})
	add(false, en(`(?:(\d{4}) ?)?q([1-4])(?:(?: of)? (\d{4}))?`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return monthsOfYear(m[1]+m[3], 3*atoi(m[2])-2, 3, now)
	})
	quarter := func(m []string, now time.Time) (time.Time, time.Time, bool) {
		first := time.Date(now.Year(), (now.Month()-1)/3*3+1, 1, 0, 0, 0, 0, now.Location()).AddDate(0, 3*relativeStep(m[1]), 0)
		return first, first.AddDate(0, 3, 0), true
	}
	add(true, ko(`(지난|저번|이번|다음) ?분기`), quarter)
	add(true, en(`(last|previous|this|next) quarter`), quarter)

	add(true, ko(`(?:(\d{4}) ?년 ?|(재작년|작년|지난 ?해|올해|금년|내년) ?|(지난|저번|올|이번|다음) ?)(봄|여름|가을|겨울)`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return seasonSpan(koreanYear(m[1], m[2], now), m[3], m[4], now)
	})
	add(true, en(`(last|previous|past|this|next) (spring|summer|autumn|fall|winter)`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return seasonSpan("", m[1], m[2], now)
	})
	add(true, en(`(spring|summer|autumn|fall|winter)(?: of)? (\d{4})`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return seasonSpan(m[2], "", m[1], now)
	})

	const koDays = `하루|이틀|사흘|나흘|닷새|엿새|이레|여드레|아흐레|열흘|보름`
	add(true, ko(`(최근|지난) ?(?:(\d{1,3}|한|두|세|네|다섯|여섯|일곱|여덟|아홉|열|일|몇) ?(일|주일|주|개월|달|년)|(`+koDays+`|며칠|반년))(?: ?(간|동안|사이|새))?`), koreanLastUnits)
	add(true, ko(`요 ?며칠`), func(_ []string, now time.Time) (time.Time, time.Time, bool) { return lastUnits(now, 0, fewUnits[0]) })
	add(true, en(`(?:last|past|previous) (\d{1,3}|one|two|three|four|five|six|seven|eight|nine|ten|few|several|couple(?: of)?) (day|week|month|year)s?`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		unit := slices.Index(englishUnits, m[2])
		return lastUnits(now, unit, englishCount(m[1], unit))
	})
	add(true, en(`past (day|week|month|year)`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return lastUnits(now, slices.Index(englishUnits, m[1]), 1)
	})

	add(true, ko(`엊그제|엊그저께`), func(_ []string, now time.Time) (time.Time, time.Time, bool) { return daysAgo(now, 3, 1) })
	add(true, ko(`(`+koDays+`) ?전`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return daySpan(now, -koreanDays[m[1]])
	})
	add(true, ko(`(?:며칠|몇 ?(일|주|달|개월|년|해)) ?전`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		return fewAgo(now, koreanUnits[m[1]], 0)
	})
	add(true, en(`(few|several|couple(?: of)?) (day|week|month|year)s ago`), func(m []string, now time.Time) (time.Time, time.Time, bool) {
		unit := slices.Index(englishUnits, m[2])
		return fewAgo(now, unit, englishCount(m[1], unit))
	})
	add(true, en(`the other day`), func(_ []string, now time.Time) (time.Time, time.Time, bool) { return daysAgo(now, fewUnits[0], 1) })
	return rules
}

var (
	englishUnits = []string{"day", "week", "month", "year"}
	englishWords = []string{"", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}
	koreanUnits  = map[string]int{"": 0, "일": 0, "주일": 1, "주": 1, "개월": 2, "달": 2, "년": 3, "해": 3}
	koreanCounts = map[string]int{"일": 1, "한": 1, "두": 2, "세": 3, "네": 4, "다섯": 5, "여섯": 6, "일곱": 7, "여덟": 8, "아홉": 9, "열": 10}
	koreanDays   = map[string]int{"하루": 1, "이틀": 2, "사흘": 3, "나흘": 4, "닷새": 5, "엿새": 6, "이레": 7, "여드레": 8, "아흐레": 9, "열흘": 10, "보름": 15}
	// fewUnits is how far back "a few" days, weeks, months or years reach.
	fewUnits = [4]int{7, 5, 6, 5}
)

func englishCount(word string, unit int) int {
	switch {
	case word == "few" || word == "several":
		return fewUnits[unit]
	case strings.HasPrefix(word, "couple"):
		return 2
	}
	return max(slices.Index(englishWords, word), atoi(word))
}

// koreanYear is the year a Korean period names as digits, "" when it names none.
func koreanYear(digits, word string, now time.Time) string {
	offset, ok := map[string]int{"재작년": -2, "작년": -1, "지난해": -1, "올해": 0, "금년": 0, "내년": 1}[strings.ReplaceAll(word, " ", "")]
	if !ok {
		return digits
	}
	return now.AddDate(offset, 0, 0).Format("2006")
}

// monthsOfYear is n months from month first; without a year, the latest such span not after now.
func monthsOfYear(year string, first, n int, now time.Time) (time.Time, time.Time, bool) {
	return inYear(year, now, func(y int) (time.Time, time.Time, bool) {
		from, _, ok := monthSpan(y, first, "", now.Location())
		return from, from.AddDate(0, n, 0), ok
	})
}

// relativeStep is -1, 0 or 1 for the words that point at the period before, now or next.
func relativeStep(word string) int {
	switch word {
	case "지난", "저번", "last", "previous", "past":
		return -1
	case "다음", "next":
		return 1
	}
	return 0
}

// seasonSpan is a northern season of three months (winter starts in December) in the year given,
// else the last one that ended, the current or coming one, or the next one that starts.
func seasonSpan(year, word, season string, now time.Time) (time.Time, time.Time, bool) {
	month := map[string]time.Month{"봄": 3, "spring": 3, "여름": 6, "summer": 6, "가을": 9, "autumn": 9, "fall": 9, "겨울": 12, "winter": 12}[season]
	start := func(y int) time.Time { return time.Date(y, month, 1, 0, 0, 0, 0, now.Location()) }
	if year != "" {
		y := atoi(year)
		return start(y), start(y).AddDate(0, 3, 0), y >= 1970
	}
	y := now.Year() + 1
	switch relativeStep(word) {
	case -1:
		for start(y).AddDate(0, 3, 0).After(now) {
			y--
		}
	case 0:
		if y--; month == 12 && now.Month() < 3 {
			y--
		}
	default:
		for start(y - 1).After(now) {
			y--
		}
	}
	return start(y), start(y).AddDate(0, 3, 0), true
}

// lastUnits is the n days, weeks, months or years up to and including today.
func lastUnits(now time.Time, unit, n int) (time.Time, time.Time, bool) {
	to := startOfDay(now).AddDate(0, 0, 1)
	from := [4]time.Time{to.AddDate(0, 0, -n), to.AddDate(0, 0, -7*n), to.AddDate(0, -n, 0), to.AddDate(-n, 0, 0)}[unit]
	return from, to, n > 0 && from.Year() >= 1970
}

// koreanLastUnits reads "지난 3개월", "최근 일주일", "최근 며칠".
func koreanLastUnits(m []string, now time.Time) (time.Time, time.Time, bool) {
	word, count, unit, days, during := m[1], m[2], m[3], m[4], m[5]
	switch days {
	case "":
	case "며칠":
		return lastUnits(now, 0, fewUnits[0])
	case "반년":
		return lastUnits(now, 2, 6)
	default:
		return lastUnits(now, 0, koreanDays[days])
	}
	n, spelled := koreanCounts[count]
	switch {
	case count == "몇":
		n = fewUnits[koreanUnits[unit]]
	case !spelled:
		n = atoi(count)
		// "지난 3일" is the 3rd; "지난 3일간" the last three days.
		if unit == "일" && word == "지난" && during == "" {
			return time.Time{}, time.Time{}, false
		}
	case unit == "일", unit == "년" && count != "일", count == "일" && (unit == "주" || unit == "달"):
		return time.Time{}, time.Time{}, false // "최근 세일", "최근 일주": ordinary words
	}
	return lastUnits(now, koreanUnits[unit], n)
}

// daysAgo is the days from first to last days before today, both included.
func daysAgo(now time.Time, first, last int) (time.Time, time.Time, bool) {
	today := startOfDay(now)
	return today.AddDate(0, 0, -first), today.AddDate(0, 0, 1-last), true
}

// fewAgo is two to far units ago (0: fewUnits).
func fewAgo(now time.Time, unit, far int) (time.Time, time.Time, bool) {
	if far == 0 {
		far = fewUnits[unit]
	}
	if far == 2 {
		far = 3 // "a couple of days ago"
	}
	from, _, ok := agoSpan(now, unit, far)
	_, to, _ := agoSpan(now, unit, 2)
	return from, to, ok
}

// timeWordTail is what may be written onto a Korean week or month word; anything else makes it
// another word ("다음 주제", "지난 달러 환율", "이번 주요 변경").
var timeWordTail = regexp.MustCompile(`^(?:에|엔|의|은|는|이|가|을|를|도|만|부터|까지|쯤|경|간|동안|내내|내|중|말|초|로|으로|과|와|랑|하고|보다|처럼|서|선|야|인가|인지|이?었\p{Hangul}*|였\p{Hangul}*|[월화수목금토일]요일)*$`)

// cutsKoreanWord: the phrase ends in 주 or 달 inside a longer word.
func cutsKoreanWord(phrase, rest string) bool {
	if !strings.HasSuffix(phrase, "주") && !strings.HasSuffix(phrase, "달") {
		return false
	}
	end := strings.IndexFunc(rest, func(r rune) bool { return !isHangul(r) })
	if end < 0 {
		end = len(rest)
	}
	return !timeWordTail.MatchString(rest[:end])
}

// timeRangeRe finds the two ends of "10월부터 11월까지", "10월 ~ 11월" and "from October to November".
var timeRangeRe = []*regexp.Regexp{
	regexp.MustCompile(`([^,.!?~]{1,30}?) ?(?:부터|에서) ?([^,.!?~]{1,30}?) ?(?:까지|사이)`),
	regexp.MustCompile(`([^,!?~]{1,30}?) ?~ ?([^,!?~]{1,30})`),
	regexp.MustCompile(`(?:^|[^\p{L}])(?:from|between) (.{2,30}?) (?:to|until|till|through|and) (.{2,30})`),
}

// timeRangeIntent reads a period given by its two ends, each a time phrase of its own.
func timeRangeIntent(q, locale string, now time.Time) (timeWindow, bool) {
	for _, re := range timeRangeRe {
		m := re.FindStringSubmatchIndex(q)
		if m == nil {
			continue
		}
		left, a, ok := timeRangeEnd(q[m[2]:m[3]], locale, now, func(words []string, n int) []string { return words[len(words)-n:] })
		if !ok {
			continue
		}
		right, b, ok := timeRangeEnd(q[m[4]:m[5]], locale, now, func(words []string, n int) []string { return words[:n] })
		if !ok {
			if b, ok = dayOfSameMonth(q[m[4]:m[5]], a); !ok {
				continue
			}
			right = b.Phrase
		}
		a, b = alignRangeYears(a, b)
		if !a.From.Before(b.To) {
			continue
		}
		start, end := m[3]-len(left), m[4]+len(right)
		if m[4]+len(right) == m[5] && re == timeRangeRe[0] {
			end = m[1]
		}
		return timeWindow{From: a.From, To: b.To, Phrase: q[start:end], relative: true, spoken: a.spoken}, true
	}
	return timeWindow{}, false
}

// timeRangeEnd is the longest run of up to four words at one end of part that is a time phrase
// and nothing else.
func timeRangeEnd(part, locale string, now time.Time, at func(words []string, n int) []string) (string, timeWindow, bool) {
	words := strings.Split(part, " ")
	for n := min(4, len(words)); n > 0; n-- {
		phrase := strings.Join(at(words, n), " ")
		for _, in := range []string{"", "in "} { // a short month name needs its "in"
			if w, ok := onePhraseIntent(in+phrase, locale, now); ok && w.Phrase == in+phrase {
				return phrase, w, true
			}
		}
		if phrase == "지금" || phrase == "현재" || phrase == "now" {
			from, to, _ := daySpan(now, 0)
			return phrase, timeWindow{From: from, To: to, Phrase: phrase, relative: true, spoken: true}, true
		}
	}
	return "", timeWindow{}, false
}

var rangeDayRe = regexp.MustCompile(`^(\d{1,2}) ?일`)

// dayOfSameMonth reads the "5일" of "10월 1일부터 5일까지" in the month a starts.
func dayOfSameMonth(part string, a timeWindow) (timeWindow, bool) {
	m := rangeDayRe.FindStringSubmatch(part)
	if m == nil {
		return timeWindow{}, false
	}
	from, to, ok := dateSpan(a.From.Year(), int(a.From.Month()), atoi(m[1]), a.From.Location())
	return timeWindow{From: from, To: to, Phrase: m[0], relative: a.relative}, ok
}

var fourDigits = regexp.MustCompile(`\d{4}`)

// alignRangeYears moves an end that names no year next to the other end: each was read as its
// latest occurrence on its own.
func alignRangeYears(a, b timeWindow) (timeWindow, timeWindow) {
	noYear := func(w timeWindow) bool { return !w.relative && !fourDigits.MatchString(w.Phrase) }
	shift := func(w timeWindow, years int) timeWindow {
		w.From, w.To = w.From.AddDate(years, 0, 0), w.To.AddDate(years, 0, 0)
		return w
	}
	if noYear(b) {
		for !b.From.AddDate(-1, 0, 0).Before(a.From) {
			b = shift(b, -1)
		}
		if b.From.Before(a.From) {
			b = shift(b, 1)
		}
	} else if noYear(a) && a.From.After(b.From) {
		for a.From.After(b.From) {
			a = shift(a, -1)
		}
	}
	return a, b
}
