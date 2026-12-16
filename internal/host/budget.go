package host

import (
	"strings"

	"github.com/FelixBaek/arkism/internal/prices"
)

// Hook injection budgets are counted in estimated tokens. EstimateTokens is a cheap,
// dependency-free guess, not a tokenizer: about one token per Hangul, CJK or other
// non-ASCII character and about four ASCII characters per token. A real encoding
// (cl100k_base, o200k_base) can differ from it in either direction, so the budget
// bounds the hook text approximately; the character ceiling stays exact.

// EstimateTokens is the estimated token count of s (see the note above).
func EstimateTokens(s string) int { return int(prices.EstimateTokens(s)) }

// Budget bounds one injected hook section. Tokens is the limit in estimated tokens.
// Chars is a character ceiling as well: hosts cap hook output by characters
// (AssembleParts), so a token budget alone could still overflow there. NoChars is
// a ceiling that never binds.
type Budget struct{ Tokens, Chars int }

// NoChars is a character ceiling that never binds.
const NoChars = 1 << 30

// TokenBudget is a budget of tokens with no character ceiling of its own.
func TokenBudget(tokens int) Budget { return Budget{Tokens: tokens, Chars: NoChars} }

// Empty reports a budget with no room left in either unit.
func (b Budget) Empty() bool { return b.Tokens <= 0 || b.Chars <= 0 }

// Share is num/den of b, used to split one hook budget between its sections.
func (b Budget) Share(num, den int) Budget {
	return Budget{Tokens: b.Tokens * num / den, Chars: b.Chars * num / den}
}

// Min is the tighter of b and o in each unit.
func (b Budget) Min(o Budget) Budget {
	return Budget{Tokens: min(b.Tokens, o.Tokens), Chars: min(b.Chars, o.Chars)}
}

// textTokens is EstimateTokens plus one token per newline, which EstimateTokens leaves out.
func textTokens(s string) int { return EstimateTokens(s) + strings.Count(s, "\n") }

// lineCost is what one line (or block of lines) and its newline separator take from a budget.
func lineCost(line string) (tokens, chars int) { return textTokens(line) + 1, Len(line) + 1 }

// Fits reports whether line and its separator fit in b.
func (b Budget) Fits(line string) bool {
	tokens, chars := lineCost(line)
	return tokens <= b.Tokens && chars <= b.Chars
}

// Spend is b less line and its separator. It does not check that the line fits.
func (b Budget) Spend(lines ...string) Budget {
	for _, line := range lines {
		tokens, chars := lineCost(line)
		b.Tokens, b.Chars = b.Tokens-tokens, b.Chars-chars
	}
	return b
}

// Take spends line when it fits and reports whether it did.
func (b *Budget) Take(line string) bool {
	if !b.Fits(line) {
		return false
	}
	*b = b.Spend(line)
	return true
}

// FillItem is one injected item: its full line and a shorter summary line that
// stands in for it (ending in "…" and the id, so recall can bring back the rest).
type FillItem struct{ Full, Summary string }

// Fill takes items in priority order within room. Each item goes in whole: its full
// line when that fits, else its summary line. The first item that fits neither way
// stops the fill, so a lower-priority item never takes the place of a higher one and
// no line is cut part way. It returns the kept lines and the room left.
func Fill(items []FillItem, room Budget) ([]string, Budget) {
	var kept []string
	for _, it := range items {
		switch {
		case room.Take(it.Full):
			kept = append(kept, it.Full)
		case it.Summary != "" && it.Summary != it.Full && room.Take(it.Summary):
			kept = append(kept, it.Summary)
		default:
			return kept, room
		}
	}
	return kept, room
}

// HeadWithin is the longest leading part of s whose estimated tokens and characters
// fit in b (both counted without a separator).
func HeadWithin(s string, b Budget) string {
	r := []rune(s)
	lo, hi := 0, len(r)
	for lo < hi { // largest n with r[:n] fitting; a longer prefix never costs less
		mid := (lo + hi + 1) / 2
		if fitsBare(string(r[:mid]), b) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(r[:lo])
}

func fitsBare(s string, b Budget) bool {
	return textTokens(s) <= b.Tokens && Len(s) <= b.Chars
}
