package miniber

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf16"
)

const invalidNumber = "invalid number"

// JSON for the JSON Encoding Rules (X.697): a reader and a writer of their own, as in the other
// MiniBer libraries, so that numbers of any size and the positions of the errors are the same.
// Positions count UTF-16 units, as theirs do.

type jsonKind int

const (
	jsonNull jsonKind = iota
	jsonTrue
	jsonFalse
	jsonNumber
	jsonString
	jsonArray
	jsonObject
)

type jsonMember struct {
	name  string
	value *jsonValue
}

type jsonValue struct {
	kind jsonKind
	// The text of a string, or a number as written.
	text    string
	items   []*jsonValue
	members []jsonMember
	// Where the value starts in the text, for error messages.
	position int
}

func (v *jsonValue) describe() string {
	switch v.kind {
	case jsonNull:
		return "null"
	case jsonTrue, jsonFalse:
		return "a boolean"
	case jsonNumber:
		return "a number"
	case jsonString:
		return "a string"
	case jsonArray:
		return "an array"
	}
	return "an object"
}

func (v *jsonValue) member(name string) *jsonValue {
	for _, m := range v.members {
		if m.name == name {
			return m.value
		}
	}
	return nil
}

// Levels of nesting read in JSON and in XML.
const maxTextDepth = 64

// maxTextValues is the number of values a JSON text can hold, the arrays and objects and what is
// in them, and of elements an XML text can: each one takes many times the memory of its text.
const maxTextValues = 1000000

// unquoted gives the text between the quotes forMessage puts around it.
func unquoted(text string) string {
	result := forMessage([]byte(text))
	result = strings.TrimPrefix(result, `"`)
	return strings.TrimSuffix(result, `"`)
}

// unitsOf gives a text as UTF-16 units, and stringOfUnits the text of units.
func unitsOf(text string) []uint16        { return utf16.Encode([]rune(text)) }
func stringOfUnits(units []uint16) string { return string(utf16.Decode(units)) }
func unitsStartWith(units []uint16, pos int, word string) bool {
	if pos < 0 || pos+len(word) > len(units) {
		return false
	}
	for i := 0; i < len(word); i++ {
		if units[pos+i] != uint16(word[i]) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------
// Reader.
// ---------------------------------------------------------------

func jsonError(message string, position int) *ParseError {
	return &ParseError{msg: fmt.Sprintf("Invalid JSON: %s (position %d).", message, position)}
}

// tryNumber gives the number written with digits alone (no sign, no spaces), in base 10 or 16;
// false if it is not one.
func tryNumber(text string, numberBase int) (int, bool) {
	if len(text) == 0 || len(text) > 7 {
		return 0, false
	}
	value := 0
	for i := 0; i < len(text); i++ {
		c := text[i]
		digit := 16
		switch {
		case c >= '0' && c <= '9':
			digit = int(c - '0')
		case c >= 'a' && c <= 'f':
			digit = int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			digit = int(c-'A') + 10
		}
		if digit >= numberBase {
			return 0, false
		}
		value = value*numberBase + digit
	}
	return value, true
}

type jsonReader struct {
	json []uint16
	pos  int
	// The values read so far.
	count int
}

func parseJSON(text string) *jsonValue {
	r := &jsonReader{json: unitsOf(text)}
	value := r.read(1)
	r.skipWhiteSpace()
	if r.pos != len(r.json) {
		panic(jsonError("text after the value", r.pos))
	}
	return value
}

func (r *jsonReader) skipWhiteSpace() {
	for r.pos < len(r.json) {
		c := r.json[r.pos]
		if c != 0x20 && c != 0x09 && c != 0x0d && c != 0x0a {
			break
		}
		r.pos++
	}
}

func (r *jsonReader) at(ch byte) bool { return r.pos < len(r.json) && r.json[r.pos] == uint16(ch) }

func (r *jsonReader) isDigit() bool {
	return r.pos < len(r.json) && r.json[r.pos] >= '0' && r.json[r.pos] <= '9'
}

func (r *jsonReader) read(depth int) *jsonValue {
	if depth > maxTextDepth {
		panic(jsonError(fmt.Sprintf("more than %d levels of nesting", maxTextDepth), r.pos))
	}
	r.skipWhiteSpace()
	if r.count++; r.count > maxTextValues {
		panic(jsonError(fmt.Sprintf("more than %d values", maxTextValues), r.pos))
	}
	if r.pos >= len(r.json) {
		panic(jsonError("the text ends before a value", r.pos))
	}
	value := &jsonValue{position: r.pos}
	c := r.json[r.pos]
	switch c {
	case '{':
		r.readObject(value, depth)
		return value
	case '[':
		r.readArray(value, depth)
		return value
	case '"':
		value.kind = jsonString
		value.text = r.readString()
		return value
	}
	switch {
	case r.word("true"):
		value.kind = jsonTrue
	case r.word("false"):
		value.kind = jsonFalse
	case r.word("null"):
		value.kind = jsonNull
	case c == '-' || (c >= '0' && c <= '9'):
		value.kind = jsonNumber
		value.text = r.readNumber()
	default:
		panic(jsonError("a value expected", r.pos))
	}
	return value
}

// readObject reads an object, from its "{", into a value.
func (r *jsonReader) readObject(value *jsonValue, depth int) {
	value.kind = jsonObject
	r.pos++
	r.skipWhiteSpace()
	if r.at('}') {
		r.pos++
		return
	}
	names := map[string]bool{}
	for {
		r.readMember(value, names, depth)
		r.skipWhiteSpace()
		if r.at(',') {
			r.pos++
			continue
		}
		if r.at('}') {
			r.pos++
			return
		}
		panic(jsonError(`"," or "}" expected`, r.pos))
	}
}

// readMember reads a member of an object, its name and its value; names are those read so far.
func (r *jsonReader) readMember(value *jsonValue, names map[string]bool, depth int) {
	r.skipWhiteSpace()
	if !r.at('"') {
		panic(jsonError("a member name expected", r.pos))
	}
	namePosition := r.pos
	name := r.readString()
	if names[name] {
		panic(jsonError(fmt.Sprintf(`member "%s" is repeated`, unquoted(name)), namePosition))
	}
	names[name] = true
	r.skipWhiteSpace()
	if !r.at(':') {
		panic(jsonError(`":" expected`, r.pos))
	}
	r.pos++
	value.members = append(value.members, jsonMember{name, r.read(depth + 1)})
}

// readArray reads an array, from its "[", into a value.
func (r *jsonReader) readArray(value *jsonValue, depth int) {
	value.kind = jsonArray
	r.pos++
	r.skipWhiteSpace()
	if r.at(']') {
		r.pos++
		return
	}
	for {
		value.items = append(value.items, r.read(depth+1))
		r.skipWhiteSpace()
		if r.at(',') {
			r.pos++
			continue
		}
		if r.at(']') {
			r.pos++
			return
		}
		panic(jsonError(`"," or "]" expected`, r.pos))
	}
}

func (r *jsonReader) word(word string) bool {
	if !unitsStartWith(r.json, r.pos, word) {
		return false
	}
	r.pos += len(word)
	return true
}

// readNumber: RFC 8259 6, [-] int [frac] [exp], without leading zeros.
func (r *jsonReader) readNumber() string {
	start := r.pos
	if r.at('-') {
		r.pos++
	}
	digits := r.pos
	r.skipDigits()
	if r.pos == digits || (r.json[digits] == '0' && r.pos-digits > 1) {
		panic(jsonError(invalidNumber, start))
	}
	if r.at('.') {
		r.pos++
		if !r.skipDigits() {
			panic(jsonError(invalidNumber, start))
		}
	}
	if r.at('e') || r.at('E') {
		r.skipExponent(start)
	}
	return stringOfUnits(r.json[start:r.pos])
}

// skipDigits passes over digits, and says whether there was one.
func (r *jsonReader) skipDigits() bool {
	first := r.pos
	for r.isDigit() {
		r.pos++
	}
	return r.pos > first
}

// skipExponent passes over the exponent of the number that starts at start, from its letter.
func (r *jsonReader) skipExponent(start int) {
	r.pos++
	if r.at('+') || r.at('-') {
		r.pos++
	}
	if !r.skipDigits() {
		panic(jsonError(invalidNumber, start))
	}
}

func (r *jsonReader) readString() string {
	start := r.pos
	r.pos++
	var text []uint16
	for {
		if r.pos >= len(r.json) {
			panic(jsonError("string not closed", start))
		}
		c := r.json[r.pos]
		r.pos++
		if c == '"' {
			return stringOfUnits(text)
		}
		if c < 0x20 {
			panic(jsonError("control character in a string", r.pos-1))
		}
		if c != '\\' {
			text = append(text, c)
			continue
		}
		if r.pos >= len(r.json) {
			panic(jsonError("string not closed", start))
		}
		text = append(text, r.readEscape())
	}
}

// readEscape reads what follows the backslash of an escape, and gives the unit it stands for.
func (r *jsonReader) readEscape() uint16 {
	escape := r.json[r.pos]
	r.pos++
	switch escape {
	case '"', '\\', '/':
		return escape
	case 'b':
		return '\b'
	case 'f':
		return '\f'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'u':
		unit, ok := 0, false
		if r.pos+4 <= len(r.json) {
			unit, ok = tryNumber(asciiOfUnits(r.json[r.pos:r.pos+4]), 16)
		}
		if !ok {
			panic(jsonError(`invalid \u escape`, r.pos-2))
		}
		r.pos += 4
		return uint16(unit)
	}
	panic(jsonError("invalid escape", r.pos-2))
}

// asciiOfUnits gives units as a text of one byte each; a unit that is not ASCII is "?".
func asciiOfUnits(units []uint16) string {
	text := make([]byte, len(units))
	for i, unit := range units {
		if unit < 0x80 {
			text[i] = byte(unit)
		} else {
			text[i] = '?'
		}
	}
	return string(text)
}

// ---------------------------------------------------------------
// Writer.
// ---------------------------------------------------------------

type jsonWriter struct {
	out      strings.Builder
	indented bool
	level    int
}

func (w *jsonWriter) raw(text string) { w.out.WriteString(text) }

func (w *jsonWriter) string(text string) {
	w.out.WriteByte('"')
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '"':
			w.out.WriteString(`\"`)
		case c == '\\':
			w.out.WriteString(`\\`)
		case c == '\n':
			w.out.WriteString(`\n`)
		case c == '\r':
			w.out.WriteString(`\r`)
		case c == '\t':
			w.out.WriteString(`\t`)
		case c < 0x20:
			fmt.Fprintf(&w.out, `\u%04X`, c)
		default:
			w.out.WriteByte(c)
		}
	}
	w.out.WriteByte('"')
}

func (w *jsonWriter) open(bracket string) {
	w.out.WriteString(bracket)
	w.level++
}

// next comes before each member or item: the separator, and the line break when indented.
func (w *jsonWriter) next(first bool) {
	if !first {
		w.out.WriteByte(',')
	}
	w.newLine()
}

func (w *jsonWriter) name(name string) {
	w.string(name)
	if w.indented {
		w.out.WriteString(": ")
	} else {
		w.out.WriteByte(':')
	}
}

func (w *jsonWriter) close(bracket string, empty bool) {
	w.level--
	if !empty {
		w.newLine()
	}
	w.out.WriteString(bracket)
}

func (w *jsonWriter) newLine() {
	if w.indented {
		w.out.WriteByte('\n')
		w.out.WriteString(strings.Repeat(" ", w.level*2))
	}
}

// realText writes a REAL as .NET writes a double: the shortest digits that give the number back,
// with an exponent ("1E+20", "1E-05") from 17 digits before the point and from 4 zeros after it.
func realText(value float64) string {
	if value == 0 {
		return "0"
	}
	scientific := strconv.FormatFloat(value, 'e', -1, 64)
	at := strings.IndexByte(scientific, 'e')
	exponent, _ := strconv.Atoi(scientific[at+1:])
	negative := strings.HasPrefix(scientific, "-")
	digits := strings.Replace(strings.TrimPrefix(scientific[:at], "-"), ".", "", 1)
	var text string
	switch {
	case exponent >= 17 || exponent < -4:
		size := exponent
		sign := "E+"
		if exponent < 0 {
			size, sign = -exponent, "E-"
		}
		text = digits[:1]
		if len(digits) > 1 {
			text += "." + digits[1:]
		}
		text += sign
		if size < 10 {
			text += "0"
		}
		text += strconv.Itoa(size)
	case exponent < 0:
		text = "0." + strings.Repeat("0", -exponent-1) + digits
	case len(digits) <= exponent+1:
		text = digits + strings.Repeat("0", exponent+1-len(digits))
	default:
		text = digits[:exponent+1] + "." + digits[exponent+1:]
	}
	if negative {
		return "-" + text
	}
	return text
}

// untypedNode gives the node of a value the schema has no type for: of an ANY, of an unknown
// alternative.
func untypedNode(e *Element) *Node {
	if e.Kind() == KindChoice {
		if e.chosen != nil {
			if node, ok := e.chosen.value.(*Node); ok {
				return node
			}
		}
		return nil
	}
	if node, ok := e.value.(*Node); ok {
		return node
	}
	return e.node
}

// fixedBitSize gives the number of bits of a BIT STRING whose size a constraint fixes,
// "(SIZE (n))", written at the position or at a type it refers to: such a value is a plain string
// of digits in JER.
func fixedBitSize(t *Type) (int, bool) {
	for guard := 0; t != nil && guard < 1000; guard++ {
		text := strings.ReplaceAll(t.Constraint, " ", "")
		if strings.HasPrefix(text, "(SIZE(") && strings.HasSuffix(text, "))") && len(text) >= 8 {
			if size, ok := tryNumber(text[6:len(text)-2], 10); ok {
				return size, true
			}
		}
		if t.Kind != KindReference {
			break
		}
		t = t.Target
	}
	return 0, false
}

// textFailure is what stops the writing of a value that can't be written.
type textFailure struct{ err error }

// read gives a value read from an element, or stops the writing with the error.
func read[V any](value V, err error) V {
	if err != nil {
		panic(textFailure{err})
	}
	return value
}

// writing runs a writer, and gives the error it stopped with.
func writing(run func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			failure, ok := r.(textFailure)
			if !ok {
				panic(r)
			}
			err = failure.err
		}
	}()
	run()
	return nil
}

// berOf gives the BER encoding of a node as hexadecimal digits; nothing for no node.
func berOf(node *Node) string {
	if node == nil {
		return ""
	}
	return compactHex(read(Encode(BER, node)))
}

func writeJSON(w *jsonWriter, e *Element) {
	switch e.Kind() {
	case KindSequence, KindSet:
		w.fields(e)
	case KindSequenceOf, KindSetOf:
		w.open("[")
		for i, item := range e.items {
			w.next(i == 0)
			writeJSON(w, item)
		}
		w.close("]", len(e.items) == 0)
	case KindBoolean:
		if read(e.Boolean()) {
			w.raw("true")
		} else {
			w.raw("false")
		}
	case KindInteger:
		w.raw(read(e.integerText()))
	case KindEnumerated:
		// The name of the item; an item of a later version has none: its number.
		if e.namedValue != "" {
			w.string(e.namedValue)
		} else {
			w.raw(read(e.integerText()))
		}
	case KindNull:
		w.raw("null")
	case KindReal:
		w.real(read(e.Real()))
	case KindBitString:
		w.bits(e)
	case KindObjectIdentifier, KindRelativeOID:
		w.string(read(e.ObjectIdentifier()))
	case KindCharacterString, KindTime:
		w.string(read(e.Text()))
	default:
		w.other(e)
	}
}

// fields writes a SEQUENCE or SET: an object with a member for each component.
func (w *jsonWriter) fields(e *Element) {
	w.open("{")
	first := true
	for _, field := range e.fields {
		if field.isDefault {
			continue
		}
		w.next(first)
		first = false
		w.name(field.name)
		writeJSON(w, field)
	}
	w.close("}", first)
}

// real writes a REAL: a number, or a string for the special values.
func (w *jsonWriter) real(number float64) {
	switch {
	case math.IsNaN(number):
		w.string("NaN")
	case math.IsInf(number, 1):
		w.string("INF")
	case math.IsInf(number, -1):
		w.string("-INF")
	case number == 0 && math.Signbit(number):
		w.string("-0")
	default:
		w.raw(realText(number))
	}
}

// bits writes a BIT STRING: hexadecimal digits when its size is fixed, or else an object with
// the digits and the number of bits.
func (w *jsonWriter) bits(e *Element) {
	bits := read(e.Bits())
	if size, fixed := fixedBitSize(e.typ); fixed && size == bits.Len() {
		w.string(compactHex(bits.Bytes))
		return
	}
	w.open("{")
	w.next(true)
	w.name("value")
	w.string(compactHex(bits.Bytes))
	w.next(false)
	w.name("length")
	w.raw(strconv.Itoa(bits.Len()))
	w.close("}", false)
}

// other writes a CHOICE, an OCTET STRING, an ANY or an open type.
func (w *jsonWriter) other(e *Element) {
	kind := e.Kind()
	switch {
	case kind == KindChoice && e.hasChoice && e.chosen != nil:
		w.open("{")
		w.next(true)
		w.name(e.choice)
		writeJSON(w, e.chosen)
		w.close("}", false)
	case kind == KindOctetString && e.definedValue == nil:
		w.string(compactHex(read(e.Bytes())))
	case (kind == KindOctetString || kind == KindAny || kind == KindOpenType) && e.definedValue != nil:
		// OCTET STRING (CONTAINING Type), and an ANY or open type whose type was found: the value
		// (X.697 24.2).
		writeJSON(w, e.definedValue)
	default:
		// No type to write it with: the BER encoding of the value, as hexadecimal digits.
		w.string(berOf(untypedNode(e)))
	}
}

// ---------------------------------------------------------------
// From JSON to the values Encode takes.
// ---------------------------------------------------------------

func jsonExpected(path, expected string, found *jsonValue) *ParseError {
	return &ParseError{msg: fmt.Sprintf("%s: %s expected, found %s (position %d).", path, expected, found.describe(), found.position)}
}

func jsonBytes(hex, path string, at *jsonValue) []byte {
	if len(hex)%2 != 0 {
		panic(&ParseError{msg: fmt.Sprintf("%s: an even number of hexadecimal digits expected (position %d).", path, at.position)})
	}
	octets := make([]byte, len(hex)/2)
	for i := range octets {
		octet, ok := tryNumber(hex[i*2:i*2+2], 16)
		if !ok {
			panic(&ParseError{msg: fmt.Sprintf("%s: hexadecimal digits expected (position %d).", path, at.position)})
		}
		octets[i] = byte(octet)
	}
	return octets
}

func jsonInteger(json *jsonValue, path string) *big.Int {
	// An integer: no fraction, no exponent. At most 4096 digits: parsing is not linear.
	text := json.text
	if json.kind != jsonNumber || strings.ContainsAny(text, ".eE") || len(text) > 4096 {
		panic(jsonExpected(path, "an integer", json))
	}
	value, ok := new(big.Int).SetString(text, 10)
	if !ok {
		panic(jsonExpected(path, "an integer", json))
	}
	return value
}

func jsonBits(octets []byte, length int, path string, at *jsonValue) BitString {
	unused := len(octets)*8 - length
	if length < 0 || unused < 0 || unused > 7 {
		panic(&ParseError{msg: fmt.Sprintf("%s: %d bits don't match %d octets (position %d).", path, length, len(octets), at.position)})
	}
	return BitString{octets, unused}
}

// jsonIsString reports a type whose values can be a JSON string: then a string is the value, and
// can't be told from the hexadecimal digits of an encoding.
func jsonIsString(t *Type) bool {
	resolved := t.Resolve()
	if resolved == nil {
		return true
	}
	switch resolved.Kind {
	case KindSequence, KindSet, KindSequenceOf, KindSetOf, KindChoice, KindBoolean, KindInteger, KindNull:
		return false
	}
	return true
}

// nodeFromText builds the node of a value read from a text: one that is not a value of the type
// is an error of the data.
func nodeFromText(schema *Schema, t *Type, value any, path, format string) *Node {
	node, err := newValueBuilder(schema).buildNode(t, value, path)
	if err != nil {
		panic(textValueError(err, format))
	}
	return node
}

// textValueError gives the error of a value read from a text that is not one of its type.
func textValueError(err error, format string) *ParseError {
	var parse *ParseError
	if errors.As(err, &parse) {
		return parse
	}
	return &ParseError{msg: fmt.Sprintf("Invalid %s value: %s", format, err.Error()), cause: err}
}

// derFromText gives the DER encoding of a node built from a text.
func derFromText(node *Node, format string) []byte {
	octets, err := Encode(DER, node)
	if err != nil {
		panic(textValueError(err, format))
	}
	return octets
}

func resolveForText(position *Type, path string) *Type {
	t := position
	for guard := 0; t != nil && t.Kind == KindReference; guard++ {
		if guard > 1000 {
			panic(&ParseError{msg: path + ": references loop."})
		}
		t = t.Target
	}
	return t
}

type jsonToValues struct {
	schema *Schema
	// The SEQUENCE and SET values being read, the innermost last, each with the components read
	// so far.
	reading []buildFrame
	// Contents constraints inside contents constraints, the levels being read.
	containedLevels int
}

// read gives the value Encode takes for the type, from its JSON form.
func (j *jsonToValues) read(json *jsonValue, position *Type, path string) any {
	t := resolveForText(position, path)
	kind := KindOpenType
	if t != nil {
		kind = t.Kind
	}
	switch kind {
	case KindSequence, KindSet:
		return j.fields(json, t, path)
	case KindSequenceOf, KindSetOf:
		return j.items(json, t.ElementType, path)
	case KindChoice:
		return j.choice(json, t, path)
	case KindBoolean:
		return jsonBoolean(json, path)
	case KindInteger:
		return jsonInteger(json, path)
	case KindEnumerated:
		return jsonEnumerated(json, path)
	case KindNull:
		if json.kind != jsonNull {
			panic(jsonExpected(path, "null", json))
		}
		return nil
	case KindReal:
		return jsonReal(json, path)
	case KindBitString:
		return jsonBitString(json, position, path)
	case KindOctetString:
		return j.octets(json, position, path)
	case KindObjectIdentifier, KindRelativeOID, KindCharacterString, KindTime:
		if json.kind != jsonString {
			panic(jsonExpected(path, "a string", json))
		}
		return json.text
	}
	// ANY, open types, types of modules not given: the BER encoding, as hexadecimal digits.
	if json.kind != jsonString {
		panic(jsonExpected(path, "the hexadecimal digits of a BER encoding", json))
	}
	return jsonBytes(json.text, path, json)
}

// items reads the items of a SEQUENCE OF or SET OF, from an array.
func (j *jsonToValues) items(json *jsonValue, itemType *Type, path string) []any {
	if json.kind != jsonArray {
		panic(jsonExpected(path, "an array", json))
	}
	items := make([]any, len(json.items))
	for i, item := range json.items {
		items[i] = j.read(item, itemType, fmt.Sprintf("%s[%d]", path, i))
	}
	return items
}

// choice reads a CHOICE, from an object whose one member is the alternative.
func (j *jsonToValues) choice(json *jsonValue, t *Type, path string) *Choice {
	if json.kind != jsonObject || len(json.members) != 1 {
		panic(jsonExpected(path, "an object with one member, the alternative,", json))
	}
	member := json.members[0]
	alternative := componentNamed(t, member.name)
	if alternative == nil {
		panic(&ParseError{msg: fmt.Sprintf("%s: %s is not an alternative of %v (position %d).",
			path, forMessage([]byte(member.name)), t, member.value.position)})
	}
	return &Choice{alternative.Name, j.read(member.value, alternative.Type, path+"."+alternative.Name)}
}

// jsonBoolean reads a BOOLEAN: true or false.
func jsonBoolean(json *jsonValue, path string) bool {
	if json.kind == jsonTrue {
		return true
	}
	if json.kind == jsonFalse {
		return false
	}
	panic(jsonExpected(path, "true or false", json))
}

// jsonEnumerated reads an ENUMERATED: the name of an item; a number for an item of a later
// version.
func jsonEnumerated(json *jsonValue, path string) any {
	if json.kind == jsonString {
		return json.text
	}
	if json.kind == jsonNumber {
		return jsonInteger(json, path)
	}
	panic(jsonExpected(path, "the name of an item", json))
}

// jsonReal reads a REAL: a number, or a string for the special values.
func jsonReal(json *jsonValue, path string) float64 {
	if json.kind == jsonNumber {
		value, _ := strconv.ParseFloat(json.text, 64) // out of range is an infinity, as elsewhere
		return value
	}
	if json.kind == jsonString {
		switch json.text {
		case "INF":
			return math.Inf(1)
		case "-INF":
			return math.Inf(-1)
		case "NaN", "NAN":
			return math.NaN()
		case "-0":
			return math.Copysign(0, -1)
		}
	}
	panic(jsonExpected(path, `a number, "INF", "-INF", "NaN" or "-0"`, json))
}

// jsonBitString reads a BIT STRING: hexadecimal digits, or an object with the digits and the
// number of bits.
func jsonBitString(json *jsonValue, position *Type, path string) BitString {
	if json.kind == jsonString {
		// The size is fixed by a constraint; without one, every digit counts.
		octets := jsonBytes(json.text, path, json)
		size, fixed := fixedBitSize(position)
		if !fixed {
			size = len(octets) * 8
		}
		return jsonBits(octets, size, path, json)
	}
	var value, length *jsonValue
	if json.kind == jsonObject {
		value, length = json.member("value"), json.member("length")
	}
	bitLength := jsonBitLength(length)
	if value == nil || value.kind != jsonString || bitLength < 0 || len(json.members) != 2 {
		panic(jsonExpected(path, `hexadecimal digits, or an object with "value" and "length",`, json))
	}
	return jsonBits(jsonBytes(value.text, path, value), bitLength, path, json)
}

// jsonBitLength gives the number of bits the "length" member says; -1 if it is not one.
func jsonBitLength(length *jsonValue) int {
	if length != nil && length.kind == jsonNumber && len(length.text) <= 10 && allDigits([]byte(length.text)) {
		if number, err := strconv.ParseInt(length.text, 10, 64); err == nil && number <= math.MaxInt32 {
			return int(number)
		}
	}
	return -1
}

// octets reads an OCTET STRING: hexadecimal digits, or the value its contents constraint says.
func (j *jsonToValues) octets(json *jsonValue, position *Type, path string) []byte {
	if inside := plainContained(position); j.containedLevels < maxContainedDepth && inside != nil &&
		(json.kind != jsonString || jsonIsString(inside)) {
		// OCTET STRING (CONTAINING Type): the value in it. A type can be the contents of itself:
		// after the levels decoding reads, the value is the octets.
		j.containedLevels++
		defer func() { j.containedLevels-- }()
		return derFromText(nodeFromText(j.schema, inside, j.read(json, inside, path), path, "JSON"), "JSON")
	}
	if json.kind != jsonString {
		panic(jsonExpected(path, "hexadecimal digits", json))
	}
	return jsonBytes(json.text, path, json)
}

// jsonLater is a component whose type is said by another component: it is read after the others.
type jsonLater struct {
	component *Component
	value     *jsonValue
}

func (j *jsonToValues) fields(json *jsonValue, t *Type, path string) map[string]any {
	if json.kind != jsonObject {
		panic(jsonExpected(path, "an object", json))
	}
	fields := map[string]any{}
	j.reading = append(j.reading, buildFrame{t, fields})
	defer func() { j.reading = j.reading[:len(j.reading)-1] }()
	var fromTable []jsonLater
	for _, member := range json.members {
		component := componentNamed(t, member.name)
		if component == nil {
			// A component of a later version of an extensible type: nothing to read it with.
			if t.IsExtensible {
				continue
			}
			panic(&ParseError{msg: fmt.Sprintf("%s: %s is not a component of %v (position %d).",
				path, forMessage([]byte(member.name)), t, member.value.position)})
		}
		if open, _ := tableOfComponent(component.Type); open != nil {
			// Its type is said by another component: read after the others.
			fromTable = append(fromTable, jsonLater{component, member.value})
			continue
		}
		fields[component.Name] = j.read(member.value, component.Type, path+"."+component.Name)
	}
	for _, one := range fromTable {
		j.fromTable(fields, one, path)
	}
	return fields
}

// fromTable reads a component whose type is found in an object set, by the components read.
func (j *jsonToValues) fromTable(fields map[string]any, one jsonLater, path string) {
	open, shape := tableOfComponent(one.component.Type)
	found, _ := typeFromTable(open, func(reference *atReference) identified { return identifyIn(j.reading, reference) })
	memberPath := path + "." + one.component.Name
	if shape == tableItems && found != nil && one.value.kind == jsonArray {
		elementType := one.component.Type.Resolve().ElementType
		items := make([]any, len(one.value.items))
		for i, item := range one.value.items {
			items[i] = j.ofFound(item, found, elementType, fmt.Sprintf("%s[%d]", memberPath, i), false)
		}
		fields[one.component.Name] = items
		return
	}
	if shape == tableItems {
		found = nil
	}
	fields[one.component.Name] = j.ofFound(one.value, found, one.component.Type, memberPath, shape == tableContents)
}

// ofFound reads a value whose type was found in an object set, with that type. Without one, or
// for a string where the type has none, the hexadecimal digits of an encoding, as the position
// says.
func (j *jsonToValues) ofFound(json *jsonValue, found, position *Type, path string, contents bool) any {
	if found == nil || (json.kind == jsonString && !jsonIsString(found)) {
		return j.read(json, position, path)
	}
	node := nodeFromText(j.schema, found, j.read(json, found, path), path, "JSON")
	if contents {
		return derFromText(node, "JSON")
	}
	return node
}

// ---------------------------------------------------------------
// What Schema offers.
// ---------------------------------------------------------------

// elementFromText gives the value read from a text, as the element of its type.
func elementFromText(schema *Schema, t *Type, value any, options DecodeOptions, format string) (*Element, error) {
	name := t.Name
	if name == "" {
		name = t.String()
	}
	node, err := newValueBuilder(schema).buildNode(t, value, name)
	if err != nil {
		// The values came from the text: one that is not valid is an error of the data.
		return nil, textValueError(err, format)
	}
	return SchemaDecoder{Schema: schema, Options: options & CheckConstraints}.DecodeNode(node, t)
}

// ElementOf gives the element of a value of the type with that name: the value is encoded and
// read back. See SchemaEncoder.ToNode for how the value is given.
func (s *Schema) ElementOf(typeName string, value any) (*Element, error) {
	node, err := s.ToNode(typeName, value)
	if err != nil {
		return nil, err
	}
	element, err := s.DecodeNode(node, typeName, 0)
	if err != nil {
		return nil, err
	}
	element.given = true
	return element, nil
}

// ToJSON writes an element as JSON, with the JSON Encoding Rules (X.697); indented, on several
// lines. Components that have their DEFAULT value are not written.
//
// An INTEGER of more than 4096 characters, which FromJSON would not read, is not written: the
// error is a *ParseError.
func (s *Schema) ToJSON(element *Element, indented bool) (string, error) {
	if element == nil {
		return "", valueErrorf("There is no element to write.")
	}
	w := &jsonWriter{indented: indented}
	if err := writing(func() { writeJSON(w, element) }); err != nil {
		return "", notWritten(element, err)
	}
	return w.out.String(), nil
}

// notWritten gives the error of an element that can't be written as text. The values of a decoded
// element came from the data: one that can't be written is an error of the data.
func notWritten(element *Element, err error) error {
	var value *ValueError
	if !element.given && errors.As(err, &value) && !isParseError(err) {
		return &ParseError{msg: err.Error(), cause: err}
	}
	return err
}

// FromJSON reads a value of a type from its JSON: the error is a *ParseError for a text that is
// not valid JSON or not a value of the type. Of the options, CheckConstraints is the one that
// counts.
func (d SchemaDecoder) FromJSON(json string, t *Type) (element *Element, err error) {
	if d.Schema == nil || t == nil {
		return nil, valueErrorf("The schema and the type must be given.")
	}
	name := t.Name
	if name == "" {
		name = t.String()
	}
	var value any
	if failure := catchParse(func() {
		value = (&jsonToValues{schema: d.Schema}).read(parseJSON(json), t, name)
	}); failure != nil {
		return nil, failure
	}
	return elementFromText(d.Schema, t, value, d.Options, "JSON")
}

// FromJSON reads a value of the type with that name from its JSON.
func (s *Schema) FromJSON(json, typeName string, options DecodeOptions) (*Element, error) {
	t, err := s.Type(typeName)
	if err != nil {
		return nil, err
	}
	return SchemaDecoder{Schema: s, Options: options}.FromJSON(json, t)
}
