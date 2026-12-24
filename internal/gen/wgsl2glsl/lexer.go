package main

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind uint8

const (
	tokEOF tokenKind = iota
	tokIdent
	tokNumber
	tokString
	tokPunct
)

type token struct {
	kind tokenKind
	text string
	pos  sourcePos
}

type lexer struct {
	src  string
	off  int
	line int
	col  int
}

func lex(src string) ([]token, error) {
	l := &lexer{src: src, line: 1, col: 1}
	var out []token
	for {
		if err := l.skipSpaceAndComments(); err != nil {
			return nil, err
		}
		if l.off >= len(l.src) {
			out = append(out, token{kind: tokEOF, pos: l.curPos()})
			return out, nil
		}
		tok, err := l.nextToken()
		if err != nil {
			return nil, err
		}
		out = append(out, tok)
	}
}

func (l *lexer) curPos() sourcePos {
	return sourcePos{line: l.line, col: l.col}
}

func (l *lexer) peekNext() byte {
	idx := l.off + 1
	if idx >= len(l.src) {
		return 0
	}
	return l.src[idx]
}

func (l *lexer) advanceByte() byte {
	b := l.src[l.off]
	l.off++
	if b == '\n' {
		l.line++
		l.col = 1
	} else {
		l.col++
	}
	return b
}

func (l *lexer) skipSpaceAndComments() error {
	for l.off < len(l.src) {
		b := l.src[l.off]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			l.advanceByte()
			continue
		}
		if b == '/' && l.peekNext() == '/' {
			l.advanceByte()
			l.advanceByte()
			for l.off < len(l.src) && l.src[l.off] != '\n' {
				l.advanceByte()
			}
			continue
		}
		if b == '/' && l.peekNext() == '*' {
			if err := l.skipBlockComment(); err != nil {
				return err
			}
			continue
		}
		return nil
	}
	return nil
}

func (l *lexer) skipBlockComment() error {
	start := l.curPos()
	l.advanceByte()
	l.advanceByte()
	depth := 1
	for l.off < len(l.src) && depth > 0 {
		if l.src[l.off] == '/' && l.peekNext() == '*' {
			l.advanceByte()
			l.advanceByte()
			depth++
			continue
		}
		if l.src[l.off] == '*' && l.peekNext() == '/' {
			l.advanceByte()
			l.advanceByte()
			depth--
			continue
		}
		l.advanceByte()
	}
	if depth != 0 {
		return newWGSLError(start, "unterminated block comment")
	}
	return nil
}

func (l *lexer) nextToken() (token, error) {
	pos := l.curPos()
	b := l.src[l.off]
	if isIdentStart(b) {
		return l.scanIdent(pos), nil
	}
	if isDigit(b) || (b == '.' && isDigit(l.peekNext())) {
		return l.scanNumber(pos)
	}
	if b >= utf8.RuneSelf {
		r, _ := utf8.DecodeRuneInString(l.src[l.off:])
		return token{}, newWGSLError(pos, "unsupported non-ASCII character %q", r)
	}
	return l.scanPunct(pos)
}

func (l *lexer) scanIdent(pos sourcePos) token {
	start := l.off
	for l.off < len(l.src) && isIdentPart(l.src[l.off]) {
		l.advanceByte()
	}
	return token{kind: tokIdent, text: l.src[start:l.off], pos: pos}
}

func (l *lexer) scanNumber(pos sourcePos) (token, error) {
	start := l.off
	if l.src[l.off] == '0' && (l.peekNext() == 'x' || l.peekNext() == 'X') {
		return l.scanHexNumber(start, pos)
	}
	for l.off < len(l.src) && isDigit(l.src[l.off]) {
		l.advanceByte()
	}
	if l.off < len(l.src) && l.src[l.off] == '.' {
		l.advanceByte()
		for l.off < len(l.src) && isDigit(l.src[l.off]) {
			l.advanceByte()
		}
	}
	if l.off < len(l.src) && (l.src[l.off] == 'e' || l.src[l.off] == 'E') {
		if err := l.scanExponent(pos); err != nil {
			return token{}, err
		}
	}
	if l.off < len(l.src) && isNumSuffix(l.src[l.off]) {
		l.advanceByte()
	}
	raw := l.src[start:l.off]
	if l.off < len(l.src) && isIdentPart(l.src[l.off]) {
		return token{}, newWGSLError(pos, "invalid numeric literal suffix near %q", raw)
	}
	return token{kind: tokNumber, text: raw, pos: pos}, nil
}

func (l *lexer) scanHexNumber(start int, pos sourcePos) (token, error) {
	l.advanceByte() // 0
	l.advanceByte() // x
	hasDigits := false
	for l.off < len(l.src) && isHexDigit(l.src[l.off]) {
		hasDigits = true
		l.advanceByte()
	}
	isHexFloat := false
	if l.off < len(l.src) && l.src[l.off] == '.' {
		isHexFloat = true
		l.advanceByte()
		for l.off < len(l.src) && isHexDigit(l.src[l.off]) {
			hasDigits = true
			l.advanceByte()
		}
	}
	if !hasDigits {
		return token{}, newWGSLError(pos, "hex literal missing digits")
	}
	if l.off < len(l.src) && (l.src[l.off] == 'p' || l.src[l.off] == 'P') {
		isHexFloat = true
		if err := l.scanExponent(pos); err != nil {
			return token{}, err
		}
	}
	if l.off < len(l.src) && isNumSuffix(l.src[l.off]) {
		l.advanceByte()
	}
	raw := l.src[start:l.off]
	if l.off < len(l.src) && isIdentPart(l.src[l.off]) {
		return token{}, newWGSLError(pos, "invalid hex literal near %q", raw)
	}
	if isHexFloat && !strings.ContainsAny(raw, "pP") {
		return token{}, newWGSLError(pos, "hex float literal %q missing exponent", raw)
	}
	return token{kind: tokNumber, text: raw, pos: pos}, nil
}

func (l *lexer) scanExponent(pos sourcePos) error {
	l.advanceByte() // e/E/p/P
	if l.off < len(l.src) && (l.src[l.off] == '+' || l.src[l.off] == '-') {
		l.advanceByte()
	}
	digits := 0
	for l.off < len(l.src) && isDigit(l.src[l.off]) {
		digits++
		l.advanceByte()
	}
	if digits == 0 {
		return newWGSLError(pos, "numeric literal exponent missing digits")
	}
	return nil
}

func (l *lexer) scanPunct(pos sourcePos) (token, error) {
	if l.off+1 < len(l.src) {
		two := l.src[l.off : l.off+2]
		switch two {
		case "&&", "||", "==", "!=", "<=", ">=", "+=", "-=", "->":
			l.advanceByte()
			l.advanceByte()
			return token{kind: tokPunct, text: two, pos: pos}, nil
		}
	}
	b := l.advanceByte()
	switch b {
	case '+', '-', '*', '/', '%', '&', '!', '=', '<', '>', '@',
		'(', ')', '{', '}', '[', ']', ',', ';', ':', '.':
		return token{kind: tokPunct, text: string(b), pos: pos}, nil
	default:
		return token{}, newWGSLError(pos, "unsupported token %q", string(b))
	}
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || isDigit(b)
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isHexDigit(b byte) bool {
	return isDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isNumSuffix(b byte) bool {
	return b == 'i' || b == 'u' || b == 'f' || unicode.ToLower(rune(b)) == 'h'
}
