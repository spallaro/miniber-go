package miniber

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Splits ASN.1 text into tokens (X.680 12), passing over comments and white space.

type tokenKind int

const (
	// Type reference, value reference, keyword ("SEQUENCE", "id-pkix", "UTF8String").
	tokenIdentifier tokenKind = iota
	// A whole number that is not negative.
	tokenNumber
	// Character string: "...".
	tokenCString
	// Binary string: '0101'B (the text has the digits only).
	tokenBString
	// Hexadecimal string: '0AFF'H (the text has the digits only).
	tokenHString
	// Symbols: ::= ... .. [[ ]] and single characters.
	tokenSymbol
	tokenEndOfText
)

// maxNumberDigits is the number of digits a number can have in a module.
const maxNumberDigits = 4096

// Characters are taken one UTF-16 unit at a time, as the other MiniBer libraries take them: lines
// and columns are then the same everywhere.

func isLetterUnit(ch uint16) bool { return unicode.IsLetter(rune(ch)) }
func isUpperUnit(ch uint16) bool  { return unicode.Is(unicode.Lu, rune(ch)) }
func isLowerUnit(ch uint16) bool  { return unicode.Is(unicode.Ll, rune(ch)) }

// The digits of ASN.1 are 0 to 9 (X.680 12.8): not the digits of other scripts.
func isDigitUnit(ch uint16) bool { return ch >= '0' && ch <= '9' }

func isLetterOrDigitUnit(ch uint16) bool {
	return isLetterUnit(ch) || isDigitUnit(ch)
}

// isSpaceUnit reports what the other MiniBer libraries take for white space.
func isSpaceUnit(c uint16) bool {
	return (c >= 0x09 && c <= 0x0d) || c == 0x20 || c == 0x85 || c == 0xa0 || c == 0x1680 ||
		(c >= 0x2000 && c <= 0x200a) || c == 0x2028 || c == 0x2029 || c == 0x202f || c == 0x205f || c == 0x3000
}

func isHexUnit(c uint16) bool {
	return (c >= '0' && c <= '9') || (c >= 'A' && c <= 'F') || (c >= 'a' && c <= 'f')
}

// firstUnit gives the first UTF-16 unit of a text; 0 for no text.
func firstUnit(text string) uint16 {
	for _, r := range text {
		if r > 0xffff {
			high, _ := utf16.EncodeRune(r)
			return uint16(high)
		}
		return uint16(r)
	}
	return 0
}

type token struct {
	kind   tokenKind
	text   string
	line   int
	column int
	// True if no other token is before it on its line.
	firstOnLine bool
}

func (t *token) is(symbolOrWord string) bool {
	return (t.kind == tokenSymbol || t.kind == tokenIdentifier) && t.text == symbolOrWord
}

// Type references start with an upper-case letter (X.680 12.2).
func (t *token) isTypeReference() bool {
	return t.kind == tokenIdentifier && isUpperUnit(firstUnit(t.text))
}

// Identifiers and value references start with a lower-case letter (X.680 12.3, 12.4).
func (t *token) isValueReference() bool {
	return t.kind == tokenIdentifier && isLowerUnit(firstUnit(t.text))
}

func (t *token) String() string {
	switch t.kind {
	case tokenEndOfText:
		return "end of text"
	case tokenBString:
		return "'" + t.text + "'B"
	case tokenHString:
		return "'" + t.text + "'H"
	}
	return `"` + t.text + `"`
}

var multiCharSymbols = [][]uint16{
	utf16.Encode([]rune("::=")), utf16.Encode([]rune("...")), utf16.Encode([]rune("..")),
	utf16.Encode([]rune("[[")), utf16.Encode([]rune("]]")),
}

func textOf(units []uint16) string {
	return string(utf16.Decode(units))
}

// lexer holds the state of tokenize: the text, where it is in it, and the tokens found.
type lexer struct {
	text   []uint16
	tokens []*token
	pos    int
	line   int
	// Index of the first unit of the current line.
	lineStart     int
	lastTokenLine int
	// Position of the token being read, and whether it is the first one on its line.
	tokenLine   int
	tokenColumn int
	first       bool
}

// at gives the unit at index, or 0xffff for no character.
func (x *lexer) at(index int) uint16 {
	if index < len(x.text) {
		return x.text[index]
	}
	return 0xffff // no character
}

// newLine notes that a new line starts after index.
func (x *lexer) newLine(index int) {
	x.line++
	x.lineStart = index + 1
}

// add appends a token at the position of the token being read.
func (x *lexer) add(kind tokenKind, value string) {
	x.tokens = append(x.tokens, &token{kind, value, x.tokenLine, x.tokenColumn, x.first})
}

// failToken gives an error at the position of the token being read.
func (x *lexer) failToken(message string) error {
	return &SchemaError{Message: message, Line: x.tokenLine, Column: x.tokenColumn}
}

func tokenize(source string) ([]*token, error) {
	x := &lexer{text: utf16.Encode([]rune(source)), line: 1}
	for x.pos < len(x.text) {
		skipped, err := x.skipBlank()
		if err != nil {
			return nil, err
		}
		if skipped {
			continue
		}
		if err := x.readToken(); err != nil {
			return nil, err
		}
	}
	x.tokens = append(x.tokens, &token{tokenEndOfText, "", x.line, x.pos - x.lineStart + 1, true})
	return x.tokens, nil
}

// skipBlank passes over one white space character or one comment, and reports whether it did.
func (x *lexer) skipBlank() (bool, error) {
	c := x.text[x.pos]
	// White space.
	if c == '\n' {
		x.newLine(x.pos)
		x.pos++
		return true, nil
	}
	if isSpaceUnit(c) {
		x.pos++
		return true, nil
	}
	// Comments: "--" up to the next "--" or the end of the line (12.6.3), "/* */" one inside
	// the other (12.6.4).
	if c == '-' && x.at(x.pos+1) == '-' {
		x.skipLineComment()
		return true, nil
	}
	if c == '/' && x.at(x.pos+1) == '*' {
		return true, x.skipBlockComment()
	}
	return false, nil
}

// skipLineComment passes over a "--" comment, up to the next "--" or the end of the line.
func (x *lexer) skipLineComment() {
	x.pos += 2
	for x.pos < len(x.text) && x.text[x.pos] != '\n' {
		if x.text[x.pos] == '-' && x.at(x.pos+1) == '-' {
			x.pos += 2
			break
		}
		x.pos++
	}
}

// skipBlockComment passes over a "/* */" comment and the ones inside it.
func (x *lexer) skipBlockComment() error {
	depth := 0
	startLine, startColumn := x.line, x.pos-x.lineStart+1
	for {
		if x.pos+1 >= len(x.text) {
			return &SchemaError{Message: "Comment not closed.", Line: startLine, Column: startColumn}
		}
		switch {
		case x.text[x.pos] == '/' && x.text[x.pos+1] == '*':
			depth++
			x.pos += 2
		case x.text[x.pos] == '*' && x.text[x.pos+1] == '/':
			depth--
			x.pos += 2
		default:
			if x.text[x.pos] == '\n' {
				x.newLine(x.pos)
			}
			x.pos++
		}
		if depth <= 0 {
			return nil
		}
	}
}

// readToken reads the token that starts at the current position.
func (x *lexer) readToken() error {
	c := x.text[x.pos]
	x.tokenLine, x.tokenColumn = x.line, x.pos-x.lineStart+1
	x.first = x.tokenLine != x.lastTokenLine
	x.lastTokenLine = x.tokenLine
	switch {
	case isLetterUnit(c):
		x.readIdentifier()
		return nil
	case isDigitUnit(c):
		return x.readNumber()
	case c == '"':
		return x.readCString()
	case c == '\'':
		return x.readQuotedDigits()
	}
	return x.readSymbol(c)
}

// readIdentifier reads an identifier or reference: a letter, then letters, digits and single
// hyphens, not ending with a hyphen.
func (x *lexer) readIdentifier() {
	start := x.pos
	x.pos++
	for x.pos < len(x.text) && x.inIdentifier(x.pos) {
		x.pos++
	}
	x.add(tokenIdentifier, textOf(x.text[start:x.pos]))
}

// inIdentifier reports whether the unit at index goes on an identifier that started before it.
func (x *lexer) inIdentifier(index int) bool {
	d := x.text[index]
	if isLetterOrDigitUnit(d) {
		return true
	}
	return d == '-' && index+1 < len(x.text) && x.text[index+1] != '-' && isLetterOrDigitUnit(x.text[index+1])
}

// readNumber reads a number.
func (x *lexer) readNumber() error {
	start := x.pos
	for x.pos < len(x.text) && isDigitUnit(x.text[x.pos]) {
		x.pos++
	}
	if x.pos-start > maxNumberDigits {
		// Reading a number takes a time that grows with the square of its digits.
		return x.failToken(fmt.Sprintf("A number of more than %d digits is not supported.", maxNumberDigits))
	}
	x.add(tokenNumber, textOf(x.text[start:x.pos]))
	return nil
}

// readCString reads "...", with "" for a quote; it may be of more lines (12.14).
func (x *lexer) readCString() error {
	x.pos++
	var value []uint16
	for {
		if x.pos >= len(x.text) {
			return x.failToken("String not closed.")
		}
		if x.text[x.pos] == '"' {
			if x.at(x.pos+1) == '"' {
				value = append(value, '"')
				x.pos += 2
				continue
			}
			x.pos++
			break
		}
		if x.text[x.pos] == '\n' {
			x.newLine(x.pos)
		}
		value = append(value, x.text[x.pos])
		x.pos++
	}
	x.add(tokenCString, textOf(value))
	return nil
}

// readUpToQuote gives what is before the next "'", or the end of the text, without white space.
func (x *lexer) readUpToQuote() []uint16 {
	var digits []uint16
	for x.pos < len(x.text) && x.text[x.pos] != '\'' {
		if x.text[x.pos] == '\n' {
			x.newLine(x.pos)
		}
		if !isSpaceUnit(x.text[x.pos]) {
			digits = append(digits, x.text[x.pos])
		}
		x.pos++
	}
	return digits
}

// readQuotedDigits reads 'bits'B and 'hex'H (12.10, 12.12), white space allowed inside.
func (x *lexer) readQuotedDigits() error {
	x.pos++
	digits := x.readUpToQuote()
	if x.pos+1 >= len(x.text) {
		return x.failToken("Binary or hexadecimal string not closed.")
	}
	x.pos++
	suffix := x.text[x.pos]
	x.pos++
	binary, hexadecimal := true, true
	for _, d := range digits {
		binary = binary && (d == '0' || d == '1')
		hexadecimal = hexadecimal && isHexUnit(d)
	}
	switch {
	case suffix == 'B' && binary:
		x.add(tokenBString, textOf(digits))
	case suffix == 'H' && hexadecimal:
		x.add(tokenHString, strings.ToUpper(textOf(digits)))
	default:
		return x.failToken("Invalid binary or hexadecimal string.")
	}
	return nil
}

// readSymbol reads a symbol of more characters, or the single character c.
func (x *lexer) readSymbol(c uint16) error {
	var symbol []uint16
	for _, s := range multiCharSymbols {
		if x.pos+len(s) <= len(x.text) && textOf(x.text[x.pos:x.pos+len(s)]) == textOf(s) {
			symbol = s
			break
		}
	}
	if symbol == nil {
		if c > 0x7f || !strings.ContainsRune("{}()[],;.|^<>@!:-*&=/", rune(c)) {
			return x.failToken("Unexpected character '" + textOf(x.text[x.pos:x.pos+1]) + "'.")
		}
		symbol = x.text[x.pos : x.pos+1]
	}
	x.pos += len(symbol)
	x.add(tokenSymbol, textOf(symbol))
	return nil
}
