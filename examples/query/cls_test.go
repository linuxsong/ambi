package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

var kindNames = map[TokenKind]string{
	TokenKeyword: "kw", TokenFunction: "fn", TokenString: "str", TokenNumber: "num",
	TokenVariable: "var", TokenProperty: "prop", TokenOperator: "op", TokenBracket: "br",
	TokenPunctuation: "punct",
}

// describe renders the tokens of q as "kind:text" words.
func describe(q string) string {
	var out []string
	for _, t := range Tokens(q) {
		out = append(out, kindNames[t.Kind]+":"+q[t.Start:t.End])
	}
	return strings.Join(out, " ")
}

func TestTokens(t *testing.T) {
	for _, c := range []struct{ q, want string }{
		{`level:error AND path:"/v1/orders" | SELECT status, count(*) AS cnt GROUP BY status ORDER BY cnt DESC LIMIT 10`,
			`prop:level punct:: kw:AND prop:path punct:: str:"/v1/orders" punct:| kw:SELECT var:status punct:, ` +
				`fn:count br:( op:* br:) kw:AS var:cnt kw:GROUP kw:BY var:status kw:ORDER kw:BY var:cnt kw:DESC kw:LIMIT num:10`},
		// Comparisons, lower-case keywords, numbers only as whole words.
		{`status>=500 and latency_ms > 1.5 or not host:web1 AND took:200ms`,
			`prop:status op:>= num:500 kw:and prop:latency_ms op:> num:1.5 kw:or kw:not prop:host punct:: kw:AND prop:took punct::`},
		// Parentheses, wildcards (plain) and ranges in the search part.
		{`(level:error OR level:warn) AND NOT msg:*timeout* AND status:[200 TO 299]`,
			`br:( prop:level punct:: kw:OR prop:level punct:: br:) kw:AND kw:NOT prop:msg punct:: ` +
				`kw:AND prop:status punct:: br:[ num:200 kw:TO num:299 br:]`},
		// Built-in columns, nested calls, SQL strings with doubled quotes,
		// dashboard variables, compare(...)[1] and || on the SQL side.
		{`* | SELECT histogram(cast(__TIMESTAMP__ AS timestamp), interval 1 minute) AS t WHERE msg = 'it''s' AND n != ${limit} OR compare(x, 86400)[1] > 0 OR a || b`,
			`punct:| kw:SELECT fn:histogram br:( fn:cast br:( fn:__TIMESTAMP__ kw:AS var:timestamp br:) punct:, ` +
				`kw:interval num:1 kw:minute br:) kw:AS var:t kw:WHERE var:msg op:= str:'it''s' kw:AND var:n op:!= var:${limit} ` +
				`kw:OR fn:compare br:( var:x punct:, num:86400 br:) var:[1] op:> num:0 kw:OR var:a op:| op:| var:b`},
		// Chinese and emoji: strings keep them, other non-ASCII text stays plain.
		{`msg:"订单超时 ⏱" AND 用户:张三 | SELECT '😀' AS e`,
			`prop:msg punct:: str:"订单超时 ⏱" kw:AND punct:: punct:| kw:SELECT str:'😀' kw:AS var:e`},
		// A | inside quotes is not the pipe; an unclosed string ends with its line.
		{"msg:\"a | b\" | SELECT 1", `prop:msg punct:: str:"a | b" punct:| kw:SELECT num:1`},
		{"msg:\"oops | x\nlevel:error | SELECT 1", "prop:msg punct:: str:\"oops | x prop:level punct:: punct:| kw:SELECT num:1"},
		{`msg:"say \"hi\"" | SELECT 1`, `prop:msg punct:: str:"say \"hi\"" punct:| kw:SELECT num:1`},
		{"", ""},
	} {
		if got := describe(c.q); got != c.want {
			t.Errorf("Tokens(%q)\n got: %s\nwant: %s", c.q, got, c.want)
		}
		checkTokens(t, c.q)
	}
}

// checkTokens verifies that tokens are sorted, non-overlapping, non-empty
// ranges on character boundaries (ui.Editor drops decorations splitting a
// character) with a kind that has a color.
func checkTokens(t *testing.T, q string) {
	t.Helper()
	prev := 0
	for _, tk := range Tokens(q) {
		if tk.Start < prev || tk.End <= tk.Start || tk.End > len(q) || tk.Kind == 0 || tk.Kind >= tokenKinds ||
			!utf8.RuneStart(q[tk.Start]) || tk.End < len(q) && !utf8.RuneStart(q[tk.End]) {
			t.Fatalf("Tokens(%q): bad token %+v after offset %d", q, tk, prev)
		}
		prev = tk.End
	}
}

func FuzzTokens(f *testing.F) {
	for _, s := range []string{
		`level:error AND path:"/v1/orders" | SELECT status, count(*) AS cnt`,
		`msg:"订单超时 ⏱`, `'😀''`, "a\\\n\"b", `${x`, `${}`, `| SELECT compare(x)[1`, `1.2.3 1. .5`, "用户:张三|é",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		if utf8.ValidString(q) { // editor text is always valid UTF-8
			checkTokens(t, q)
		}
	})
}

func TestPipe(t *testing.T) {
	for q, want := range map[string]int{
		`a | b`: 2, `msg:"a|b" | c`: 10, `msg:'|'`: -1, `x`: -1, `"unclosed |` + "\n|": 12,
	} {
		if got := pipe(q); got != want {
			t.Errorf("pipe(%q) = %d, want %d", q, got, want)
		}
	}
}
