package store

import (
	"fmt"
	"strings"
)

type Expression struct {
	op          byte
	term        string
	left, right *Expression
}

type token struct {
	op   byte
	term string
}

func isOperator(ch byte) bool { return ch == '&' || ch == '|' || ch == '(' || ch == ')' }

func ParseBooleanExpression(text string) (*Expression, error) {
	var tokens []token
	for i := 0; i < len(text); {
		if isOperator(text[i]) {
			tokens = append(tokens, token{op: text[i]})
			i++
			continue
		}
		var term strings.Builder
		for i < len(text) && !isOperator(text[i]) {
			if text[i] == '\\' && i+1 < len(text) {
				i++
			}
			term.WriteByte(text[i])
			i++
		}
		word := strings.TrimSpace(term.String())
		if word == "" {
			return nil, fmt.Errorf("invalid grep expression near character %d", utf16Len(text[:i]))
		}
		tokens = append(tokens, token{term: strings.ToLower(word)})
	}
	if len(tokens) == 0 {
		return nil, nil
	}
	p := parser{tokens: tokens}
	ast, err := p.parse('|')
	if err != nil {
		return nil, err
	}
	if len(p.tokens) != 0 {
		return nil, unexpected(p.tokens[0])
	}
	return ast, nil
}

type parser struct{ tokens []token }

func (p *parser) parse(op byte) (*Expression, error) {
	operand := p.factor
	if op == '|' {
		operand = func() (*Expression, error) { return p.parse('&') }
	}
	left, err := operand()
	if err != nil {
		return nil, err
	}
	for len(p.tokens) > 0 && p.tokens[0].op == op {
		p.tokens = p.tokens[1:]
		right, err := operand()
		if err != nil {
			return nil, err
		}
		left = &Expression{op: op, left: left, right: right}
	}
	return left, nil
}

func unexpected(t token) error {
	kind := "term"
	if t.op != 0 {
		kind = string(t.op)
	}
	return fmt.Errorf("invalid grep expression near %q", kind)
}

func (p *parser) factor() (*Expression, error) {
	if len(p.tokens) == 0 {
		return nil, fmt.Errorf("invalid grep expression: unexpected end")
	}
	t := p.tokens[0]
	p.tokens = p.tokens[1:]
	switch t.op {
	case 0:
		return &Expression{term: t.term}, nil
	case '(':
		node, err := p.parse('|')
		if err != nil {
			return nil, err
		}
		if len(p.tokens) == 0 || p.tokens[0].op != ')' {
			return nil, fmt.Errorf("invalid grep expression: missing )")
		}
		p.tokens = p.tokens[1:]
		return node, nil
	default:
		return nil, unexpected(t)
	}
}

func MatchesExpression(e *Expression, value string) bool {
	return e == nil || e.match(strings.ToLower(value))
}

func (e *Expression) match(lower string) bool {
	switch e.op {
	case '|':
		return e.left.match(lower) || e.right.match(lower)
	case '&':
		return e.left.match(lower) && e.right.match(lower)
	default:
		return strings.Contains(lower, e.term)
	}
}

type GrepResult struct {
	Total, Returned int
	Truncated       bool
	Rendered, Words string
}

func BoardGrep(dir, words, typesText string, limit int) (GrepResult, error) {
	ast, err := ParseBooleanExpression(words)
	if err != nil {
		return GrepResult{}, err
	}
	types := make(map[string]bool)
	for _, raw := range strings.Split(typesText, "|") {
		if t := strings.ToUpper(strings.TrimSpace(raw)); t != "" {
			types[t] = true
		}
	}
	if ast == nil && len(types) == 0 {
		return GrepResult{}, fmt.Errorf("provide words and/or types")
	}
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return GrepResult{}, err
	}
	if limit == 0 {
		limit = 500
	}
	limit = min(max(1, limit), 500)
	var newest []Note
	result := GrepResult{Words: words}
	for i := len(entries) - 1; i >= 0; i-- {
		n := entries[i]
		if (len(types) == 0 || types[n.Type]) && MatchesExpression(ast, n.Text) {
			result.Total++
			if len(newest) < limit {
				newest = append(newest, n)
			}
		}
	}
	result.Returned = len(newest)
	result.Truncated = result.Total > result.Returned
	if len(newest) != 0 {
		result.Rendered = RenderBoardEntries(newest, false)
	}
	return result, nil
}

type UnfoldResult struct {
	Results []Note
	Unknown []string
	Dropped int
}

func UnfoldNotes(dir string, labels []string) (UnfoldResult, error) {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return UnfoldResult{}, err
	}
	byLabel := make(map[string]Note, len(entries))
	for _, entry := range entries {
		byLabel[entry.Label] = entry
	}
	count := min(100, len(labels))
	result := UnfoldResult{Dropped: len(labels) - count}
	for _, raw := range labels[:count] {
		label := strings.ToUpper(strings.TrimSpace(raw))
		if label == "" {
			continue
		}
		if n, ok := byLabel[label]; ok {
			result.Results = append(result.Results, n)
		} else {
			result.Unknown = append(result.Unknown, label)
		}
	}
	return result, nil
}
