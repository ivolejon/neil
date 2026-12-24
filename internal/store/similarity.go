package store

import (
	"sort"
	"strings"
	"unicode"
)

// Normalization drops low-signal words so different spellings of the same
// work area compare equal, while keeping scope words (tests, docs, examples)
// because those often describe intentionally separate parallel tasks.
var taskStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "but": true,
	"for": true, "to": true, "of": true, "in": true, "on": true, "at": true,
	"by": true, "with": true, "from": true, "into": true, "as": true,
	"is": true, "are": true, "be": true, "been": true, "being": true,
	"this": true, "that": true, "these": true, "those": true, "it": true,
	"its": true, "when": true, "while": true, "where": true, "after": true,
	"before": true, "about": true, "via": true, "please": true,
	"claim": true, "task": true, "area": true, "work": true, "item": true,
}

var taskLeadingVerbs = map[string]bool{
	"add": true, "implement": true, "create": true, "make": true, "write": true,
	"fix": true, "update": true, "improve": true, "refactor": true, "ensure": true,
	"introduce": true, "provide": true, "build": true, "remove": true, "delete": true,
	"handle": true, "check": true, "verify": true, "document": true, "review": true,
	"inspect": true,
}

var taskScopeQualifiers = map[string]bool{
	"test": true, "doc": true, "documentation": true, "example": true,
	"benchmark": true, "fixture": true, "sample": true,
}

func singularTaskToken(token string) string {
	if len(token) <= 3 {
		return token
	}
	if strings.HasSuffix(token, "ies") {
		return token[:len(token)-3] + "y"
	}
	if strings.HasSuffix(token, "ss") || strings.HasSuffix(token, "us") || strings.HasSuffix(token, "is") || strings.HasSuffix(token, "ous") {
		return token
	}
	if strings.HasSuffix(token, "s") {
		return token[:len(token)-1]
	}
	return token
}

func rawTaskTokens(text string) []string {
	var tokens []string
	var b strings.Builder
	var prev rune
	flush := func() {
		if b.Len() == 0 {
			return
		}
		tokens = append(tokens, b.String())
		b.Reset()
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
				flush()
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			flush()
		}
		prev = r
	}
	flush()
	return tokens
}

func canonicalTaskTokens(text string) []string {
	raw := rawTaskTokens(text)
	significant := make([]string, 0, len(raw))
	for _, token := range raw {
		token = singularTaskToken(token)
		if taskStopwords[token] {
			continue
		}
		significant = append(significant, token)
	}
	for len(significant) > 0 && taskLeadingVerbs[significant[0]] {
		significant = significant[1:]
	}
	if len(significant) == 0 {
		// Preserve a comparison key for texts made only of stopwords.
		for _, token := range raw {
			significant = append(significant, singularTaskToken(token))
		}
	}
	seen := make(map[string]bool, len(significant))
	unique := significant[:0]
	for _, token := range significant {
		if seen[token] {
			continue
		}
		seen[token] = true
		unique = append(unique, token)
	}
	return unique
}

// NormalizeTaskText returns the canonical token sequence used to compare
// claims and recruitment tasks. It is lowercase, punctuation-insensitive and
// independent of boilerplate phrasing such as a leading "CLAIM" marker.
func NormalizeTaskText(text string) string {
	return strings.Join(canonicalTaskTokens(text), " ")
}

func taskTokenSet(text string) map[string]bool {
	set := make(map[string]bool)
	for _, token := range canonicalTaskTokens(text) {
		set[token] = true
	}
	return set
}

// TaskSimilarity scores two task texts by Jaccard similarity over normalized
// significant tokens. It is 1 for identical normalized token sets and 0 when
// there is no useful overlap.
func TaskSimilarity(a, b string) float64 {
	setA, setB := taskTokenSet(a), taskTokenSet(b)
	if len(setA) == 0 && len(setB) == 0 {
		if NormalizeTaskText(a) == NormalizeTaskText(b) {
			return 1
		}
		return 0
	}
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}
	shared := 0
	for token := range setA {
		if setB[token] {
			shared++
		}
	}
	union := len(setA) + len(setB) - shared
	if union == 0 {
		return 0
	}
	return float64(shared) / float64(union)
}

func onlyScopeDifference(a, b map[string]bool) bool {
	different := false
	for token := range a {
		if b[token] {
			continue
		}
		if !taskScopeQualifiers[token] {
			return false
		}
		different = true
	}
	for token := range b {
		if a[token] {
			continue
		}
		if !taskScopeQualifiers[token] {
			return false
		}
		different = true
	}
	return different
}

// IsDuplicateTask reports whether two claim/recruitment texts describe the
// same work area closely enough to stop duplicate ownership. It requires at
// least two shared significant tokens unless the normalized tasks are equal,
// and it deliberately keeps distinct scope tasks (for example a feature and
// its regression test) separate.
func IsDuplicateTask(a, b string) bool {
	setA, setB := taskTokenSet(a), taskTokenSet(b)
	if len(setA) == 0 || len(setB) == 0 {
		normA, normB := NormalizeTaskText(a), NormalizeTaskText(b)
		return normA != "" && normA == normB
	}
	shared := 0
	for token := range setA {
		if setB[token] {
			shared++
		}
	}
	if shared == len(setA) && shared == len(setB) {
		return true
	}
	if len(setA) < 2 || len(setB) < 2 || shared < 2 {
		return false
	}
	if onlyScopeDifference(setA, setB) {
		return false
	}
	union := len(setA) + len(setB) - shared
	jaccard := float64(shared) / float64(union)
	smaller := len(setA)
	if len(setB) < smaller {
		smaller = len(setB)
	}
	containment := float64(shared) / float64(smaller)
	return jaccard >= 0.75 || (containment >= 0.8 && union-shared <= 1)
}

func sortedTokens(tokens []string) []string {
	out := append([]string(nil), tokens...)
	sort.Strings(out)
	return out
}
