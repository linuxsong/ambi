package main

import (
	"strings"

	"github.com/linuxsong/ambi/ui"
)

// A CLS query is "search | SQL": a Lucene-like search (key:value,
// key>=3, AND / OR / NOT, quotes, parentheses, * wildcards), optionally
// followed, after the first | outside quotes, by an SQL statement.

var searchKeywords = wordSet("and", "or", "not", "in", "to")

var sqlKeywords = wordSet(
	"select", "from", "where", "group", "by", "order", "having", "limit", "offset", "as", "on",
	"join", "inner", "outer", "left", "right", "cross", "full", "union", "all", "distinct",
	"case", "when", "then", "else", "end", "and", "or", "not", "in", "between", "like", "is",
	"null", "true", "false", "exists", "asc", "desc", "over",
	"interval", "second", "minute", "hour", "day", "month", "year")

var sqlBuiltins = wordSet(
	"count", "sum", "avg", "min", "max", "histogram", "compare", "round", "cast", "date_format",
	"date_trunc", "now", "coalesce", "concat", "substr", "length", "replace", "trim", "lower",
	"upper", "abs", "ceil", "floor", "log", "log2", "log10", "if", "nullif",
	"approx_distinct", "approx_percentile")

func wordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// TokenKind classifies a highlighted range of a query.
type TokenKind uint8

// Token kinds. The zero kind is plain text.
const (
	TokenKeyword TokenKind = iota + 1
	TokenFunction
	TokenString
	TokenNumber
	TokenVariable
	TokenProperty
	TokenOperator
	TokenBracket
	TokenPunctuation
	tokenKinds // one more than the last kind
)

// Token is a highlighted range [Start, End) of a query, in bytes.
type Token struct {
	Start, End int
	Kind       TokenKind
}

// syntaxColors is a color scheme: the text color of each token kind.
type syntaxColors [tokenKinds]ui.Color

var lightSyntax = syntaxColors{
	TokenKeyword:     ui.RGB(0xcf222e),
	TokenFunction:    ui.RGB(0x8250df),
	TokenString:      ui.RGB(0x0a3069),
	TokenNumber:      ui.RGB(0x0550ae),
	TokenVariable:    ui.RGB(0x953800),
	TokenProperty:    ui.RGB(0x116329),
	TokenOperator:    ui.RGB(0xcf222e),
	TokenBracket:     ui.RGB(0x6b7585),
	TokenPunctuation: ui.RGB(0x6b7585),
}

var darkSyntax = syntaxColors{
	TokenKeyword:     ui.RGB(0xff7b72),
	TokenFunction:    ui.RGB(0xd2a8ff),
	TokenString:      ui.RGB(0xa5d6ff),
	TokenNumber:      ui.RGB(0x79c0ff),
	TokenVariable:    ui.RGB(0xffa657),
	TokenProperty:    ui.RGB(0x7ee787),
	TokenOperator:    ui.RGB(0xff7b72),
	TokenBracket:     ui.RGB(0x9aa3b2),
	TokenPunctuation: ui.RGB(0x9aa3b2),
}

// decorations colors the tokens of q (the ui.Editor Decorations function).
func (c *syntaxColors) decorations(q string) []ui.Decoration {
	toks := Tokens(q)
	ds := make([]ui.Decoration, len(toks))
	for i, t := range toks {
		ds[i] = ui.Decorate(t.Start, t.End).TextColor(c[t.Kind])
	}
	return ds
}

// Tokens splits a CLS query into highlighted tokens, sorted and not
// overlapping. Like welog's CodeMirror mode it is a single pass over the
// text: no parser, unknown characters stay plain.
func Tokens(q string) []Token {
	var toks []Token
	add := func(start, end int, kind TokenKind) {
		toks = append(toks, Token{Start: start, End: end, Kind: kind})
	}
	sql := false
	for i := 0; i < len(q); {
		c := q[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '|' && !sql:
			add(i, i+1, TokenPunctuation)
			sql = true
			i++
		case c == '$' && i+1 < len(q) && q[i+1] == '{' && variableEnd(q, i) > 0:
			j := variableEnd(q, i)
			add(i, j, TokenVariable)
			i = j
		case c == '"' || c == '\'':
			j := stringEnd(q, i)
			add(i, j, TokenString)
			i = j
		case isDigit(c) && numberEnd(q, i) > 0:
			j := numberEnd(q, i)
			add(i, j, TokenNumber)
			i = j
		case c == '(' || c == ')' || !sql && strings.IndexByte("[]{}", c) >= 0:
			add(i, i+1, TokenBracket)
			i++
		case c == ',' || c == ';' || c == ':':
			add(i, i+1, TokenPunctuation)
			i++
		case strings.IndexByte("<>!=", c) >= 0:
			j := i
			for j < len(q) && strings.IndexByte("<>!=", q[j]) >= 0 {
				j++
			}
			add(i, j, TokenOperator)
			i = j
		case sql && (c == '*' || c == '|'):
			add(i, i+1, TokenOperator)
			i++
		case sql && c == '[': // compare(...)[1]
			j := i + 1
			if k := strings.IndexByte(q[j:], ']'); k >= 0 {
				j += k + 1
			}
			add(i, j, TokenVariable)
			i = j
		case isIdent(c):
			j := i
			for j < len(q) && isIdent(q[j]) {
				j++
			}
			if kind := wordKind(q, i, j, sql); kind != 0 {
				add(i, j, kind)
			}
			i = j
		default: // wildcards, non-ASCII text and other characters stay plain
			i++
		}
	}
	return toks
}

// wordKind classifies the word q[i:j].
func wordKind(q string, i, j int, sql bool) TokenKind {
	w := strings.ToLower(q[i:j])
	if sql {
		switch {
		case sqlKeywords[w]:
			return TokenKeyword
		case sqlBuiltins[w], len(w) > 4 && strings.HasPrefix(w, "__") && strings.HasSuffix(w, "__"):
			return TokenFunction // __TIMESTAMP__ and other built-in columns too
		}
		return TokenVariable
	}
	if searchKeywords[w] {
		return TokenKeyword
	}
	for j < len(q) && (q[j] == ' ' || q[j] == '\t') {
		j++
	}
	if j < len(q) && strings.IndexByte(":<>=!", q[j]) >= 0 {
		return TokenProperty // the field of key:value or key>3
	}
	return 0
}

// stringEnd returns the end of the string quoted by q[i]: after the closing
// quote, or the end of the line when there is none. A backslash escapes
// the next character and a doubled quote stands for a quote.
func stringEnd(q string, i int) int {
	quote := q[i]
	for j := i + 1; j < len(q); j++ {
		switch q[j] {
		case '\\':
			if j+1 < len(q) && q[j+1] != '\n' {
				j++
			}
		case '\n':
			return j
		case quote:
			if j+1 < len(q) && q[j+1] == quote {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(q)
}

// numberEnd returns the end of the number at i, or -1 when the digits are
// part of a longer word (200ms, 1.2.3).
func numberEnd(q string, i int) int {
	j := digitsEnd(q, i)
	if j+1 < len(q) && q[j] == '.' && isDigit(q[j+1]) {
		j = digitsEnd(q, j+1)
	}
	if j < len(q) && strings.IndexByte(" \t\r\n,;()]}<>!=|", q[j]) < 0 {
		return -1
	}
	return j
}

func digitsEnd(q string, i int) int {
	for i < len(q) && isDigit(q[i]) {
		i++
	}
	return i
}

// variableEnd returns the end of the dashboard variable ${name} at i, or -1.
func variableEnd(q string, i int) int {
	j := i + 2
	for j < len(q) && (isDigit(q[j]) || 'a' <= q[j]|0x20 && q[j]|0x20 <= 'z') {
		j++
	}
	if j == i+2 || j == len(q) || q[j] != '}' {
		return -1
	}
	return j + 1
}

// pipe returns the offset of the | that starts the SQL part, or -1.
func pipe(q string) int {
	for i := 0; i < len(q); i++ {
		switch q[i] {
		case '"', '\'':
			i = stringEnd(q, i) - 1
		case '|':
			return i
		}
	}
	return -1
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// isIdent reports whether c can be part of a word (ASCII only, as in
// welog: field names and SQL identifiers are ASCII).
func isIdent(c byte) bool {
	return isDigit(c) || 'a' <= c|0x20 && c|0x20 <= 'z' || c == '_' || c == '.' || c == '$'
}
