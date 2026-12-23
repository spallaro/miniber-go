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

func tokenize(source string) ([]*token, error) {
	text := utf16.Encode([]rune(source))
	var tokens []*token
	pos, line, lineStart, lastTokenLine := 0, 1, 0, 0
	at := func(index int) uint16 {
		if index < len(text) {
			return text[index]
		}
		return 0xffff // no character
	}
	newLine := func(index int) {
		line++
		lineStart = index + 1
	}
	fail := func(message string, errorLine, errorColumn int) error {
		return &SchemaError{Message: message, Line: errorLine, Column: errorColumn}
	}
	for pos < len(text) {
		c := text[pos]
		// White space.
		if c == '\n' {
			newLine(pos)
			pos++
			continue
		}
		if isSpaceUnit(c) {
			pos++
			continue
		}
		// Comments: "--" up to the next "--" or the end of the line (12.6.3), "/* */" one inside
		// the other (12.6.4).
		if c == '-' && at(pos+1) == '-' {
			pos += 2
			for pos < len(text) && text[pos] != '\n' {
				if text[pos] == '-' && at(pos+1) == '-' {
					pos += 2
					break
				}
				pos++
			}
			continue
		}
		if c == '/' && at(pos+1) == '*' {
			depth := 0
			startLine, startColumn := line, pos-lineStart+1
			for {
				if pos+1 >= len(text) {
					return nil, fail("Comment not closed.", startLine, startColumn)
				}
				if text[pos] == '/' && text[pos+1] == '*' {
					depth++
					pos += 2
				} else if text[pos] == '*' && text[pos+1] == '/' {
					depth--
					pos += 2
				} else {
					if text[pos] == '\n' {
						newLine(pos)
					}
					pos++
				}
				if depth <= 0 {
					break
				}
			}
			continue
		}
		tokenLine, tokenColumn := line, pos-lineStart+1
		first := tokenLine != lastTokenLine
		lastTokenLine = tokenLine
		add := func(kind tokenKind, value string) {
			tokens = append(tokens, &token{kind, value, tokenLine, tokenColumn, first})
		}
		// Identifiers and references: a letter, then letters, digits and single hyphens, not
		// ending with a hyphen.
		if isLetterUnit(c) {
			start := pos
			pos++
			for pos < len(text) {
				d := text[pos]
				if isLetterOrDigitUnit(d) {
					pos++
				} else if d == '-' && pos+1 < len(text) && text[pos+1] != '-' && isLetterOrDigitUnit(text[pos+1]) {
					pos++
				} else {
					break
				}
			}
			add(tokenIdentifier, textOf(text[start:pos]))
			continue
		}
		if isDigitUnit(c) {
			start := pos
			for pos < len(text) && isDigitUnit(text[pos]) {
				pos++
			}
			if pos-start > maxNumberDigits {
				// Reading a number takes a time that grows with the square of its digits.
				return nil, fail(fmt.Sprintf("A number of more than %d digits is not supported.", maxNumberDigits), tokenLine, tokenColumn)
			}
			add(tokenNumber, textOf(text[start:pos]))
			continue
		}
		// "...", with "" for a quote; may be of more lines (12.14).
		if c == '"' {
			pos++
			var value []uint16
			for {
				if pos >= len(text) {
					return nil, fail("String not closed.", tokenLine, tokenColumn)
				}
				if text[pos] == '"' {
					if at(pos+1) == '"' {
						value = append(value, '"')
						pos += 2
						continue
					}
					pos++
					break
				}
				if text[pos] == '\n' {
					newLine(pos)
				}
				value = append(value, text[pos])
				pos++
			}
			add(tokenCString, textOf(value))
			continue
		}
		// 'bits'B and 'hex'H (12.10, 12.12), white space allowed inside.
		if c == '\'' {
			pos++
			var digits []uint16
			for pos < len(text) && text[pos] != '\'' {
				if text[pos] == '\n' {
					newLine(pos)
				}
				if !isSpaceUnit(text[pos]) {
					digits = append(digits, text[pos])
				}
				pos++
			}
			if pos+1 >= len(text) {
				return nil, fail("Binary or hexadecimal string not closed.", tokenLine, tokenColumn)
			}
			pos++
			suffix := text[pos]
			pos++
			binary, hexadecimal := true, true
			for _, d := range digits {
				binary = binary && (d == '0' || d == '1')
				hexadecimal = hexadecimal && isHexUnit(d)
			}
			switch {
			case suffix == 'B' && binary:
				add(tokenBString, textOf(digits))
			case suffix == 'H' && hexadecimal:
				add(tokenHString, strings.ToUpper(textOf(digits)))
			default:
				return nil, fail("Invalid binary or hexadecimal string.", tokenLine, tokenColumn)
			}
			continue
		}
		var symbol []uint16
		for _, s := range multiCharSymbols {
			if pos+len(s) <= len(text) && textOf(text[pos:pos+len(s)]) == textOf(s) {
				symbol = s
				break
			}
		}
		if symbol == nil {
			if c > 0x7f || !strings.ContainsRune("{}()[],;.|^<>@!:-*&=/", rune(c)) {
				return nil, fail("Unexpected character '"+textOf(text[pos:pos+1])+"'.", tokenLine, tokenColumn)
			}
			symbol = text[pos : pos+1]
		}
		pos += len(symbol)
		add(tokenSymbol, textOf(symbol))
	}
	tokens = append(tokens, &token{tokenEndOfText, "", line, pos - lineStart + 1, true})
	return tokens, nil
}
