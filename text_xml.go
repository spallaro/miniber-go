package miniber

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf16"
)

// XML for the basic XML Encoding Rules (X.693, BASIC-XER).

// ---------------------------------------------------------------
// A reader of XML: elements and text. No DTD, no entities but the five of XML and the character
// references: the text is not trusted. Attributes, comments and processing instructions are
// skipped; an XML declaration is allowed only at the very start. Lines and positions count UTF-16
// units, as in the other MiniBer libraries.
// ---------------------------------------------------------------

// xmlChild is an element or a piece of text inside an element.
type xmlChild struct {
	element *xmlElement
	text    string
}

type xmlElement struct {
	// The name, without the prefix of a namespace.
	name     string
	line     int
	position int
	children []xmlChild
}

func (e *xmlElement) hasElements() bool {
	for _, c := range e.children {
		if c.element != nil {
			return true
		}
	}
	return false
}

func (e *xmlElement) elements() []*xmlElement {
	var elements []*xmlElement
	for _, c := range e.children {
		if c.element != nil {
			elements = append(elements, c.element)
		}
	}
	return elements
}

// value gives the text in the element and in the elements inside it.
func (e *xmlElement) value() string {
	var text strings.Builder
	pending := []xmlChild{{element: e}}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if next.element == nil {
			text.WriteString(next.text)
			continue
		}
		for i := len(next.element.children) - 1; i >= 0; i-- {
			pending = append(pending, next.element.children[i])
		}
	}
	return text.String()
}

func isNameStart(code uint16) bool {
	return code >= 0x41 && code <= 0x5a || code >= 0x61 && code <= 0x7a || code == 0x5f || code == 0x3a || code >= 0x80
}

func isNameChar(code uint16) bool {
	return isNameStart(code) || code >= 0x30 && code <= 0x39 || code == 0x2d || code == 0x2e
}

func isXMLSpace(code uint16) bool {
	return code == 0x20 || code == 0x09 || code == 0x0a || code == 0x0d
}

type xmlReader struct {
	xml        []uint16
	pos        int
	lineStarts []int
	// The first element, and the elements not closed yet, the innermost last.
	root *xmlElement
	open []xmlOpened
	// The elements read so far.
	elements int
	// The text read and not yet given to the innermost element.
	text []uint16
}

// xmlOpened is an element whose end tag was not read yet, with its name as written.
type xmlOpened struct {
	element   *xmlElement
	qualified string
}

func parseXML(text string) *xmlElement {
	r := &xmlReader{xml: unitsOf(text), lineStarts: []int{0}}
	for i, c := range r.xml {
		if c == 0x0a || c == 0x0d && r.unit(i+1) != 0x0a {
			r.lineStarts = append(r.lineStarts, i+1)
		}
	}
	return r.parse()
}

// unit gives the unit at an index; 0 past the end.
func (r *xmlReader) unit(index int) uint16 {
	if index < len(r.xml) {
		return r.xml[index]
	}
	return 0
}

func (r *xmlReader) error(message string, at int) *ParseError {
	line, position := r.where(at)
	return &ParseError{msg: fmt.Sprintf("Invalid XML: %s (line %d, position %d).", message, line, position)}
}

func (r *xmlReader) where(offset int) (line, position int) {
	low, high := 0, len(r.lineStarts)-1
	for low < high {
		middle := (low + high + 1) >> 1
		if r.lineStarts[middle] <= offset {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return low + 1, offset - r.lineStarts[low] + 1
}

func (r *xmlReader) skipSpace() {
	for r.pos < len(r.xml) && isXMLSpace(r.xml[r.pos]) {
		r.pos++
	}
}

func (r *xmlReader) startsWith(word string) bool { return unitsStartWith(r.xml, r.pos, word) }

// indexOf gives where a word is, from an index on; -1 if it is not there.
func (r *xmlReader) indexOf(word string, from int) int {
	for i := from; i+len(word) <= len(r.xml); i++ {
		if unitsStartWith(r.xml, i, word) {
			return i
		}
	}
	return -1
}

func (r *xmlReader) skipTo(end, what string) []uint16 {
	at := r.indexOf(end, r.pos)
	if at < 0 {
		panic(r.error(what+" not closed", r.pos))
	}
	text := r.xml[r.pos:at]
	r.pos = at + len(end)
	return text
}

// misc passes over comments, processing instructions and white space, outside the root element.
func (r *xmlReader) misc() {
	for {
		r.skipSpace()
		switch {
		case r.startsWith("<!--"):
			r.pos += 4
			r.skipTo("-->", "comment")
		case r.startsWith("<?"):
			r.instruction()
		default:
			return
		}
	}
}

// instruction passes over a processing instruction. One named "xml" is the XML declaration, which
// can only be what the text starts with (XML 2.8); the name in other letter cases is not allowed
// at all (XML 2.6).
func (r *xmlReader) instruction() {
	at := r.pos
	r.pos += 2
	end := r.pos
	for end < len(r.xml) && end <= r.pos+3 && isNameChar(r.xml[end]) {
		end++
	}
	if end == r.pos+3 && strings.EqualFold(stringOfUnits(r.xml[r.pos:end]), "xml") && (at != 0 || !r.startsWith("xml")) {
		panic(r.error("an XML declaration is only allowed at the start of the text", at))
	}
	if end == r.pos+3 && r.startsWith("xml") {
		r.pos = end
		r.declaration()
		return
	}
	r.skipTo("?>", "processing instruction")
}

// The parts of an XML declaration, in the order they are written in.
const xmlVersion, xmlStandalone = 0, 2

var xmlDeclarationNames = [...]string{"version", "encoding", "standalone"}

// declaration reads the XML declaration, after its name (XML 2.8): the version, which is 1.0;
// then the encoding, whatever it is, as the text is characters already; then standalone, yes or
// no. Each is written once, in this order, with white space before it.
func (r *xmlReader) declaration() {
	next := xmlVersion
	for {
		spaceAt := r.pos
		r.skipSpace()
		if r.startsWith("?>") {
			if next == xmlVersion {
				panic(r.error("the XML declaration has no version", r.pos))
			}
			r.pos += 2
			return
		}
		if r.pos >= len(r.xml) {
			panic(r.error("XML declaration not closed", r.pos))
		}
		if r.pos == spaceAt {
			panic(r.error("white space expected in the XML declaration", r.pos))
		}
		found := r.declarationName(next)
		r.declarationValue(found)
		next = found + 1
	}
}

// declarationName reads the name of a part of the XML declaration, one of those from next on, and
// gives which it is.
func (r *xmlReader) declarationName(next int) int {
	found := -1
	for i := next; i < len(xmlDeclarationNames); i++ {
		if r.startsWith(xmlDeclarationNames[i]) && !isNameChar(r.unit(r.pos+len(xmlDeclarationNames[i]))) {
			found = i
			break
		}
	}
	if found < 0 || next == xmlVersion && found != xmlVersion {
		panic(r.error(expectedInDeclaration(next)+" expected in the XML declaration", r.pos))
	}
	r.pos += len(xmlDeclarationNames[found])
	return found
}

// expectedInDeclaration says what can be written in the XML declaration from a part on.
func expectedInDeclaration(next int) string {
	switch {
	case next == xmlVersion:
		return xmlDeclarationNames[xmlVersion]
	case next == xmlStandalone:
		return `standalone or "?>"`
	case next > xmlStandalone:
		return `"?>"`
	}
	return `encoding, standalone or "?>"`
}

// declarationValue reads "=" and the value in quotes of a part of the XML declaration.
func (r *xmlReader) declarationValue(found int) {
	r.skipSpace()
	if r.unit(r.pos) != '=' {
		panic(r.error(`"=" expected in the XML declaration`, r.pos))
	}
	r.pos++
	r.skipSpace()
	quote := r.unit(r.pos)
	if r.pos >= len(r.xml) || quote != '"' && quote != '\'' {
		panic(r.error("a value in quotes expected in the XML declaration", r.pos))
	}
	start := r.pos + 1
	closing := start
	for closing < len(r.xml) && r.xml[closing] != quote {
		closing++
	}
	if closing >= len(r.xml) {
		panic(r.error("a value of the XML declaration is not closed", r.pos))
	}
	value := stringOfUnits(r.xml[start:closing])
	switch {
	case found == xmlVersion && value != "1.0":
		panic(r.error("the version of XML must be 1.0", start))
	case found == xmlStandalone && value != "yes" && value != "no":
		panic(r.error("standalone must be yes or no", start))
	}
	r.pos = closing + 1
}

func (r *xmlReader) name() string {
	start := r.pos
	if r.pos >= len(r.xml) || !isNameStart(r.xml[r.pos]) {
		panic(r.error("a name expected", r.pos))
	}
	for r.pos < len(r.xml) && isNameChar(r.xml[r.pos]) {
		r.pos++
	}
	return stringOfUnits(r.xml[start:r.pos])
}

func (r *xmlReader) parse() *xmlElement {
	xml := r.xml
	r.misc()
	if r.startsWith("<!DOCTYPE") {
		panic(r.error("a DTD is not allowed", r.pos))
	}
	if r.pos+1 >= len(xml) || xml[r.pos] != '<' || !isNameStart(xml[r.pos+1]) {
		panic(r.error("an element expected", r.pos))
	}
	for {
		if r.pos >= len(xml) {
			panic(r.error(fmt.Sprintf("element <%s> not closed", unquoted(r.open[len(r.open)-1].qualified)), r.pos))
		}
		switch {
		case xml[r.pos] != '<':
			r.charData()
		case r.startsWith("<!--"):
			r.pos += 4
			r.skipTo("-->", "comment")
		case r.startsWith("<![CDATA["):
			r.cdata()
		case r.startsWith("<?"):
			r.instruction()
		case r.startsWith("</"):
			r.endTag()
		default:
			r.startTag()
		}
		if len(r.open) == 0 {
			break
		}
	}
	r.misc()
	if r.pos < len(xml) {
		panic(r.error("text after the element", r.pos))
	}
	return r.root
}

// flushText gives the text read so far to the innermost element.
func (r *xmlReader) flushText() {
	if len(r.text) > 0 {
		top := r.open[len(r.open)-1].element
		top.children = append(top.children, xmlChild{text: stringOfUnits(r.text)})
		r.text = r.text[:0]
	}
}

// charData reads the text of an element, up to the next "<" or to the end.
func (r *xmlReader) charData() {
	for r.pos < len(r.xml) && r.xml[r.pos] != '<' {
		c := r.xml[r.pos]
		switch {
		case c == '&':
			r.text = append(r.text, r.reference()...)
		case c == 0x0d:
			// XML 2.11: a line break is one line feed.
			r.text = append(r.text, '\n')
			r.pos++
			if r.unit(r.pos) == 0x0a {
				r.pos++
			}
		case c < 0x20 && c != 0x09 && c != 0x0a || c == 0xfffe || c == 0xffff:
			panic(r.error("character not allowed", r.pos))
		case c == ']' && r.startsWith("]]>"):
			// XML 2.4: the end of a CDATA section is not text.
			panic(r.error(`"]]>" is not allowed in text`, r.pos))
		default:
			r.text = append(r.text, c)
			r.pos++
		}
	}
}

// cdata reads a CDATA section: text as it is, but for its line breaks.
func (r *xmlReader) cdata() {
	r.pos += 9
	section := r.skipTo("]]>", "CDATA section")
	for i := 0; i < len(section); i++ {
		if section[i] != 0x0d {
			r.text = append(r.text, section[i])
			continue
		}
		r.text = append(r.text, '\n')
		if i+1 < len(section) && section[i+1] == 0x0a {
			i++
		}
	}
}

// endTag reads an end tag, which closes the innermost element.
func (r *xmlReader) endTag() {
	at := r.pos
	r.pos += 2
	qualified := r.name()
	r.skipSpace()
	if r.unit(r.pos) != '>' {
		panic(r.error(`">" expected`, r.pos))
	}
	r.pos++
	top := r.open[len(r.open)-1]
	if qualified != top.qualified {
		panic(r.error(fmt.Sprintf("</%s> expected, found </%s>", unquoted(top.qualified), unquoted(qualified)), at))
	}
	r.flushText()
	r.open = r.open[:len(r.open)-1]
}

// startTag reads a start tag or the tag of an empty element: a new element in the innermost one.
func (r *xmlReader) startTag() {
	r.pos++
	// The limits, as the text is read: an element takes many times the memory of its
	// text. The values nest for 64 levels (the check is where they are read, and says
	// where); the last can hold an empty element, as <true/>. Nothing is read beyond.
	if len(r.open) > maxTextDepth {
		panic(r.error(fmt.Sprintf("more than %d levels of nesting", maxTextDepth), r.pos))
	}
	if r.elements++; r.elements > maxTextValues {
		panic(r.error(fmt.Sprintf("more than %d elements", maxTextValues), r.pos))
	}
	line, position := r.where(r.pos)
	qualified := r.name()
	element := &xmlElement{name: qualified[strings.LastIndexByte(qualified, ':')+1:], line: line, position: position}
	empty := r.attributes()
	if r.root == nil {
		r.root = element
	} else {
		r.flushText()
		top := r.open[len(r.open)-1].element
		top.children = append(top.children, xmlChild{element: element})
	}
	if !empty {
		r.open = append(r.open, xmlOpened{element, qualified})
	}
}

// attributes passes over the attributes of a start tag, up to its end. True if the tag is of an
// empty element.
func (r *xmlReader) attributes() bool {
	for {
		before := r.pos
		r.skipSpace()
		if r.startsWith("/>") {
			r.pos += 2
			return true
		}
		if r.unit(r.pos) == '>' && r.pos < len(r.xml) {
			r.pos++
			return false
		}
		if r.pos == before {
			panic(r.error(`white space, ">" or "/>" expected`, r.pos))
		}
		r.name()
		r.skipSpace()
		if r.unit(r.pos) != '=' {
			panic(r.error(`"=" expected`, r.pos))
		}
		r.pos++
		r.skipSpace()
		r.attributeValue()
	}
}

// attributeValue passes over the value of an attribute, in its quotes.
func (r *xmlReader) attributeValue() {
	quote := r.unit(r.pos)
	if quote != '"' && quote != '\'' {
		panic(r.error("a quoted value expected", r.pos))
	}
	end := -1
	for i := r.pos + 1; i < len(r.xml); i++ {
		if r.xml[i] == quote {
			end = i
			break
		}
	}
	if end < 0 {
		panic(r.error("attribute value not closed", r.pos))
	}
	for _, c := range r.xml[r.pos+1 : end] {
		if c == '<' {
			panic(r.error("attribute value not closed", r.pos))
		}
	}
	r.pos = end + 1
}

// reference reads "&name;", "&#n;" or "&#xn;".
func (r *xmlReader) reference() []uint16 {
	end := r.indexOf(";", r.pos)
	name := ""
	if end >= 0 && end-r.pos <= 12 {
		name = stringOfUnits(r.xml[r.pos+1 : end])
	}
	code := referenceCode(name)
	if code < 0 {
		panic(r.error("reference not allowed", r.pos))
	}
	r.pos = end + 1
	return utf16.Encode([]rune{rune(code)})
}

// referenceCode gives the character a reference with that name stands for; -1 if there is none.
func referenceCode(name string) int {
	switch name {
	case "amp":
		return '&'
	case "lt":
		return '<'
	case "gt":
		return '>'
	case "quot":
		return '"'
	case "apos":
		return '\''
	}
	return characterReferenceCode(name)
}

// characterReferenceCode gives the character of "#n" or "#xn"; -1 if it is not one XML allows.
func characterReferenceCode(name string) int {
	hex := strings.HasPrefix(name, "#x")
	digits := ""
	numberBase := 10
	if hex {
		digits = name[2:]
		numberBase = 16
	} else if strings.HasPrefix(name, "#") {
		digits = name[1:]
	}
	if len(digits) == 0 {
		return -1
	}
	code := 0
	for i := 0; i < len(digits) && code >= 0; i++ {
		digit, ok := tryNumber(digits[i:i+1], numberBase)
		if !ok || code > maxCodePoint {
			// Beyond the last character already: more digits would only go around the int.
			code = -1
		} else {
			code = code*numberBase + digit
		}
	}
	if !isXMLCharacter(code) {
		return -1
	}
	return code
}

// maxCodePoint is the last code of a character.
const maxCodePoint = 0x10ffff

// isXMLCharacter reports a code XML allows as a character (XML 2.2).
func isXMLCharacter(code int) bool {
	return code == 0x09 || code == 0x0a || code == 0x0d || code >= 0x20 && code <= 0xd7ff ||
		code >= 0xe000 && code <= 0xfffd || code >= 0x10000 && code <= 0x10ffff
}

// ---------------------------------------------------------------
// Names.
// ---------------------------------------------------------------

// xmlNameOfNamed gives the element name of a component: its name. The one component of a type
// that has none (1988) can't be an element without a name: it is named after its type, as a value
// that stands alone.
func xmlNameOfNamed(name string, t *Type) string {
	if name != "" {
		return name
	}
	return xmlNameOf(t)
}

// xmlNameOf gives the element name of a type (X.693 8.1 and X.680 table 5): the name of the type
// it is or refers to, or the name of the built-in type, with an underscore for the space.
func xmlNameOf(given *Type) string {
	if given.Name != "" {
		return given.Name
	}
	if given.Kind == KindReference && given.ReferenceName != "" && given.Target != nil && given.Target.Name != "" {
		return given.Target.Name
	}
	t := given
	if given.Kind == KindReference {
		if resolved := given.Resolve(); resolved != nil {
			t = resolved
		}
	}
	switch t.Kind {
	case KindBoolean:
		return "BOOLEAN"
	case KindInteger:
		return "INTEGER"
	case KindEnumerated:
		return "ENUMERATED"
	case KindReal:
		return "REAL"
	case KindNull:
		return "NULL"
	case KindBitString:
		return "BIT_STRING"
	case KindOctetString:
		return "OCTET_STRING"
	case KindObjectIdentifier:
		return "OBJECT_IDENTIFIER"
	case KindRelativeOID:
		return "RELATIVE_OID"
	case KindSequence:
		return "SEQUENCE"
	case KindSet:
		return "SET"
	case KindSequenceOf:
		return "SEQUENCE_OF"
	case KindSetOf:
		return "SET_OF"
	case KindChoice:
		return "CHOICE"
	case KindCharacterString, KindTime:
		switch t.UniversalType {
		case TypeUTF8String:
			return "UTF8String"
		case TypeBMPString:
			return "BMPString"
		case TypeUTCTime:
			return "UTCTime"
		case TypeDate:
			return "DATE"
		case TypeTimeOfDay:
			return "TIME_OF_DAY"
		case TypeDateTime:
			return "DATE_TIME"
		case TypeDuration:
			return "DURATION"
		case TypeTime:
			return "TIME"
		case NoUniversalType:
			return "STRING"
		}
		return t.UniversalType.String()
	case KindAny:
		return "ANY"
	}
	return "OPEN_TYPE"
}

// itemIsItsOwnElement: X.693 8.3.2, in a SEQUENCE OF or SET OF, a BOOLEAN, an ENUMERATED, a NULL
// and a CHOICE have no element of their own: their value already is one (true, an item, NULL, the
// alternative).
func itemIsItsOwnElement(itemType *Type) bool {
	resolved := itemType.Resolve()
	if resolved == nil {
		return false
	}
	switch resolved.Kind {
	case KindBoolean, KindEnumerated, KindNull, KindChoice:
		return true
	}
	return false
}

// ---------------------------------------------------------------
// Writer.
// ---------------------------------------------------------------

// notInXML is the error of a character XML has no way to write.
type notInXML rune

func (c notInXML) Error() string {
	return fmt.Sprintf("Character U+%04X can't be written in XML.", rune(c))
}

func xmlText(text string) string {
	var out strings.Builder
	for _, c := range text {
		switch c {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '\r':
			// Kept as it is by a reader only if written this way.
			out.WriteString("&#13;")
		default:
			if c < 0x20 && c != '\t' && c != '\n' || c == 0xfffe || c == 0xffff {
				panic(textFailure{notInXML(c)})
			}
			out.WriteRune(c)
		}
	}
	return out.String()
}

func xmlIndent(indented bool, level int) string {
	if !indented {
		return ""
	}
	return "\n" + strings.Repeat(" ", level*2)
}

// writeXMLElement writes <name>value</name>, or <name/> for a value without contents.
func writeXMLElement(name string, e *Element, indented bool, level int) string {
	contents, nested := writeXMLValue(e, indented, level+1)
	if contents == "" {
		return "<" + name + "/>"
	}
	end := ""
	if nested {
		end = xmlIndent(indented, level)
	}
	return "<" + name + ">" + contents + end + "</" + name + ">"
}

// writeXMLValue gives the contents of an element, and whether they are elements on lines of their
// own.
func writeXMLValue(e *Element, indented bool, level int) (string, bool) {
	kind := e.Kind()
	switch kind {
	case KindSequence, KindSet:
		return writeXMLFields(e, indented, level)
	case KindSequenceOf, KindSetOf:
		return writeXMLItems(e, indented, level), len(e.items) > 0
	case KindBoolean:
		if read(e.Boolean()) {
			return "<true/>", false
		}
		return "<false/>", false
	case KindInteger, KindEnumerated:
		// A named number or an item, as an empty element (X.680 19.9); any other value as a number.
		if e.namedValue != "" {
			return "<" + e.namedValue + "/>", false
		}
		return read(e.integerText()), false
	case KindNull:
		return "", false
	case KindReal:
		return xmlRealText(read(e.Real())), false
	case KindBitString:
		return read(e.Bits()).String(), false
	case KindObjectIdentifier, KindRelativeOID:
		return read(e.ObjectIdentifier()), false
	case KindCharacterString, KindTime:
		return xmlText(read(e.Text())), false
	}
	return writeXMLOther(e, kind, indented, level)
}

// writeXMLFields gives the components of a SEQUENCE or SET, each an element on its own line.
func writeXMLFields(e *Element, indented bool, level int) (string, bool) {
	var out strings.Builder
	written := false
	for _, field := range e.fields {
		if field.isDefault {
			continue
		}
		out.WriteString(xmlIndent(indented, level))
		out.WriteString(writeXMLElement(xmlNameOfNamed(field.name, field.typ), field, indented, level))
		written = true
	}
	return out.String(), written
}

// writeXMLItems gives the items of a SEQUENCE OF or SET OF.
func writeXMLItems(e *Element, indented bool, level int) string {
	list := e.definition
	own, itemName := false, ""
	if list != nil {
		own, itemName = itemIsItsOwnElement(list.ElementType), list.ElementName
	}
	var out strings.Builder
	for _, item := range e.items {
		// The alternative of a CHOICE starts its own line.
		if !(own && item.Kind() == KindChoice) {
			out.WriteString(xmlIndent(indented, level))
		}
		switch {
		case own && item.Kind() == KindNull:
			out.WriteString("<NULL/>") // alone, a NULL has no contents to stand for it
		case own:
			contents, _ := writeXMLValue(item, indented, level)
			out.WriteString(contents)
		case itemName != "":
			out.WriteString(writeXMLElement(itemName, item, indented, level))
		default:
			out.WriteString(writeXMLElement(xmlNameOf(item.typ), item, indented, level))
		}
	}
	return out.String()
}

// xmlRealText gives a REAL as XML writes it: an empty element for the special values.
func xmlRealText(number float64) string {
	switch {
	case math.IsNaN(number):
		return "<NOT-A-NUMBER/>"
	case math.IsInf(number, 1):
		return "<PLUS-INFINITY/>"
	case math.IsInf(number, -1):
		return "<MINUS-INFINITY/>"
	case number == 0 && math.Signbit(number):
		return "-0"
	}
	return realText(number)
}

// writeXMLOther gives the contents of a CHOICE, an OCTET STRING, an ANY or an open type.
func writeXMLOther(e *Element, kind TypeKind, indented bool, level int) (string, bool) {
	if kind == KindChoice && e.hasChoice && e.chosen != nil {
		return xmlIndent(indented, level) + writeXMLElement(xmlNameOfNamed(e.choice, e.chosen.typ), e.chosen, indented, level), true
	}
	if kind == KindOctetString && e.definedValue == nil {
		return compactHex(read(e.Bytes())), false
	}
	if (kind == KindOctetString || kind == KindAny || kind == KindOpenType) && e.definedValue != nil {
		// OCTET STRING (CONTAINING Type), and an ANY or open type whose type was found: the value,
		// as an element.
		inner := e.definedValue
		return xmlIndent(indented, level) + writeXMLElement(xmlNameOf(inner.typ), inner, indented, level), true
	}
	// No type to write it with: the BER encoding of the value, as hexadecimal digits.
	return berOf(untypedNode(e)), false
}

// ---------------------------------------------------------------
// From XML to the values Encode takes.
// ---------------------------------------------------------------

func xmlError(at *xmlElement, path, message string) *ParseError {
	return &ParseError{msg: fmt.Sprintf("%s: %s (line %d, position %d).", path, message, at.line, at.position)}
}

// isTextSpace reports what the other MiniBer libraries take for white space.
func isTextSpace(c rune) bool {
	return (c >= 0x09 && c <= 0x0d) || c == 0x20 || c == 0x85 || c == 0xa0 || c == 0x1680 ||
		(c >= 0x2000 && c <= 0x200a) || c == 0x2028 || c == 0x2029 || c == 0x202f || c == 0x205f || c == 0x3000
}

func trimText(text string) string { return strings.TrimFunc(text, isTextSpace) }

// xmlTextOf gives the text of an element that holds no elements, without the white space around
// it.
func xmlTextOf(element *xmlElement, path, what string) string {
	if element.hasElements() {
		panic(xmlError(element, path, what+" expected, found elements"))
	}
	return trimText(element.value())
}

// onlyChild gives the single element inside an element, or nil if it holds only text.
func onlyChild(element *xmlElement, path string) *xmlElement {
	var only *xmlElement
	for _, child := range element.elements() {
		if only != nil {
			panic(xmlError(child, path, "one element expected, found more"))
		}
		only = child
	}
	if only != nil {
		for _, c := range element.children {
			if c.element == nil && trimText(c.text) != "" {
				panic(xmlError(element, path, "an element or text expected, found both"))
			}
		}
	}
	return only
}

// nameOrText gives the name of the single element inside, or the text without the white space
// around it.
func nameOrText(element *xmlElement, path string) string {
	if only := onlyChild(element, path); only != nil {
		return only.name
	}
	return trimText(element.value())
}

func xmlHex(element *xmlElement, path string) []byte {
	var hex []rune
	for _, c := range xmlTextOf(element, path, "hexadecimal digits") {
		if !isTextSpace(c) {
			hex = append(hex, c)
		}
	}
	if len(hex)%2 != 0 {
		panic(xmlError(element, path, "an even number of hexadecimal digits expected"))
	}
	octets := make([]byte, len(hex)/2)
	for i := range octets {
		octet := 0
		for k := 0; k < 2; k++ {
			digit := xmlHexDigit(hex[i*2+k])
			if digit < 0 {
				panic(xmlError(element, path, "hexadecimal digits expected"))
			}
			octet = octet*16 + digit
		}
		octets[i] = byte(octet)
	}
	return octets
}

// xmlHexDigit gives the value of a hexadecimal digit; -1 if it is not one.
func xmlHexDigit(c rune) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func digitsFrom(text string, start int) int {
	pos := start
	for pos < len(text) && text[pos] >= '0' && text[pos] <= '9' {
		pos++
	}
	return pos
}

func hasSign(text string) bool { return strings.HasPrefix(text, "-") || strings.HasPrefix(text, "+") }

func xmlInteger(element *xmlElement, text, path string) *big.Int {
	// At most 4096 digits: parsing is not linear.
	start := 0
	if hasSign(text) {
		start = 1
	}
	if text == "" || len(text) > 4096 || start == len(text) || digitsFrom(text, start) != len(text) {
		panic(xmlError(element, path, "an integer expected"))
	}
	value, ok := new(big.Int).SetString(text, 10)
	if !ok {
		panic(xmlError(element, path, "an integer expected"))
	}
	return value
}

// xmlNumber reads a number as .NET reads one: a sign, digits with a point, an exponent. False if
// it is not one.
func xmlNumber(text string) (float64, bool) {
	switch text {
	case "Infinity", "+Infinity":
		return math.Inf(1), true
	case "-Infinity":
		return math.Inf(-1), true
	}
	pos := 0
	if hasSign(text) {
		pos = 1
	}
	whole := digitsFrom(text, pos)
	digits := whole - pos
	pos = whole
	if pos < len(text) && text[pos] == '.' {
		fraction := digitsFrom(text, pos+1)
		digits += fraction - pos - 1
		pos = fraction
	}
	if digits == 0 {
		return 0, false
	}
	pos, ok := skipExponent(text, pos)
	if !ok || pos != len(text) {
		return 0, false
	}
	value, _ := strconv.ParseFloat(text, 64) // out of range is an infinity, as elsewhere
	return value, true
}

// skipExponent gives where the exponent written at a position ends, the position itself if there
// is none. False for an exponent without digits.
func skipExponent(text string, pos int) (int, bool) {
	if pos >= len(text) || text[pos] != 'e' && text[pos] != 'E' {
		return pos, true
	}
	pos++
	if pos < len(text) && (text[pos] == '-' || text[pos] == '+') {
		pos++
	}
	exponent := digitsFrom(text, pos)
	return exponent, exponent != pos
}

type xmlToValues struct {
	schema *Schema
	// The SEQUENCE and SET values being read, the innermost last, each with the components read
	// so far.
	reading []buildFrame
}

// read gives the value Encode takes for the type, from the contents of its element.
func (x *xmlToValues) read(element *xmlElement, position *Type, path string, depth int) any {
	if depth > maxTextDepth {
		panic(xmlError(element, path, fmt.Sprintf("more than %d levels of nesting", maxTextDepth)))
	}
	t := resolveForText(position, path)
	kind := KindOpenType
	if t != nil {
		kind = t.Kind
	}
	switch kind {
	case KindSequence, KindSet:
		return x.fields(element, t, path, depth)
	case KindSequenceOf, KindSetOf:
		return x.items(element, t.ElementType, path, depth)
	case KindChoice:
		chosen := onlyChild(element, path)
		if chosen == nil {
			panic(xmlError(element, path, "the element of an alternative expected"))
		}
		return x.item(chosen, t, path, depth)
	case KindBoolean:
		return xmlBoolean(element, path)
	case KindInteger:
		// A number, or the name of a named number as an empty element.
		if named := onlyChild(element, path); named != nil {
			return named.name
		}
		return xmlInteger(element, trimText(element.value()), path)
	case KindEnumerated:
		return xmlEnumerated(element, path)
	case KindNull:
		return xmlNull(element, path)
	case KindReal:
		return xmlReal(element, path)
	case KindBitString:
		return xmlBits(element, path)
	case KindOctetString:
		return x.octets(element, position, path, depth)
	case KindObjectIdentifier, KindRelativeOID, KindTime:
		return xmlTextOf(element, path, "text")
	case KindCharacterString:
		// Every character counts, white space included.
		if element.hasElements() {
			panic(xmlError(element, path, "text expected, found elements"))
		}
		return element.value()
	}
	// ANY, open types, types of modules not given: the BER encoding, as hexadecimal digits.
	return xmlHex(element, path)
}

// items reads the items of a SEQUENCE OF or SET OF, the elements inside its element.
func (x *xmlToValues) items(element *xmlElement, itemType *Type, path string, depth int) []any {
	own := itemIsItsOwnElement(itemType)
	items := []any{}
	for _, child := range element.elements() {
		itemPath := fmt.Sprintf("%s[%d]", path, len(items))
		if own {
			items = append(items, x.item(child, itemType, itemPath, depth+1))
		} else {
			items = append(items, x.read(child, itemType, itemPath, depth+1))
		}
	}
	return items
}

// xmlBoolean reads a BOOLEAN: <true/> and <false/>; the text "true" and "false" of later editions
// is read too.
func xmlBoolean(element *xmlElement, path string) bool {
	switch nameOrText(element, path) {
	case "true", "1":
		return true
	case "false", "0":
		return false
	}
	panic(xmlError(element, path, "<true/> or <false/> expected"))
}

// xmlEnumerated reads an ENUMERATED: the item as an empty element, or as text; a number for an
// item of a later version.
func xmlEnumerated(element *xmlElement, path string) any {
	item := nameOrText(element, path)
	if item != "" && (item[0] >= '0' && item[0] <= '9' || item[0] == '-') {
		return xmlInteger(element, item, path)
	}
	return item
}

// xmlNull reads a NULL: empty; <NULL/> inside it is read too.
func xmlNull(element *xmlElement, path string) any {
	if trimText(element.value()) != "" {
		panic(xmlError(element, path, "an empty element expected"))
	}
	for _, c := range element.elements() {
		if c.name != "NULL" {
			panic(xmlError(element, path, "an empty element expected"))
		}
	}
	return nil
}

// xmlReal reads a REAL: a number, or one of the special values as an empty element or as text.
func xmlReal(element *xmlElement, path string) float64 {
	text := nameOrText(element, path)
	switch text {
	case "PLUS-INFINITY", "INF":
		return math.Inf(1)
	case "MINUS-INFINITY", "-INF":
		return math.Inf(-1)
	case "NOT-A-NUMBER", "NaN":
		return math.NaN()
	case "-0":
		return math.Copysign(0, -1)
	}
	if len(utf16.Encode([]rune(text))) <= 400 {
		if number, ok := xmlNumber(text); ok {
			return number
		}
	}
	panic(xmlError(element, path, "a number expected"))
}

// xmlBits reads a BIT STRING: the names of the bits that are set, as empty elements, or binary
// digits.
func xmlBits(element *xmlElement, path string) any {
	if element.hasElements() {
		// Named bits, as empty elements: the bits that are set.
		names := []string{}
		for _, c := range element.elements() {
			names = append(names, c.name)
		}
		return names
	}
	var bits []bool
	for _, c := range element.value() {
		if isTextSpace(c) {
			continue
		}
		if c != '0' && c != '1' {
			panic(xmlError(element, path, "binary digits expected"))
		}
		bits = append(bits, c == '1')
	}
	octets := make([]byte, (len(bits)+7)>>3)
	for i, set := range bits {
		if set {
			octets[i>>3] |= 0x80 >> (i % 8)
		}
	}
	return BitString{octets, len(octets)*8 - len(bits)}
}

// octets reads an OCTET STRING: hexadecimal digits, or the value its contents constraint says, as
// an element.
func (x *xmlToValues) octets(element *xmlElement, position *Type, path string, depth int) any {
	if element.hasElements() {
		if inside := plainContained(position); inside != nil {
			// OCTET STRING (CONTAINING Type): the value in it, as an element.
			return x.ofFound(element, inside, position, path, depth, true)
		}
	}
	return xmlHex(element, path)
}

// xmlLater is a component whose type is said by another component: it is read after the others.
type xmlLater struct {
	component *Component
	child     *xmlElement
}

// xmlComponent gives the component an element is of; nil for a component of a later version of an
// extensible type, which there is nothing to read with.
func xmlComponent(t *Type, child *xmlElement, path string) *Component {
	for _, c := range t.Components {
		if xmlNameOfNamed(c.Name, c.Type) == child.name {
			return c
		}
	}
	if t.IsExtensible {
		return nil
	}
	panic(xmlError(child, path, fmt.Sprintf("<%s> is not a component of %v", unquoted(child.name), t)))
}

func (x *xmlToValues) fields(element *xmlElement, t *Type, path string, depth int) map[string]any {
	fields := map[string]any{}
	x.reading = append(x.reading, buildFrame{t, fields})
	defer func() { x.reading = x.reading[:len(x.reading)-1] }()
	var fromTable []xmlLater
	for _, child := range element.elements() {
		component := xmlComponent(t, child, path)
		if component == nil {
			continue
		}
		name := child.name
		_, repeated := fields[component.Name]
		for _, one := range fromTable {
			repeated = repeated || one.component == component
		}
		if repeated {
			panic(xmlError(child, path, "<"+name+"> is repeated"))
		}
		if open, _ := tableOfComponent(component.Type); open != nil {
			// Its type is said by another component: read after the others.
			fromTable = append(fromTable, xmlLater{component, child})
			continue
		}
		fields[component.Name] = x.read(child, component.Type, path+"."+name, depth+1)
	}
	for _, one := range fromTable {
		x.fromTable(fields, one, path, depth)
	}
	return fields
}

// fromTable reads a component whose type is found in an object set, by the components read.
func (x *xmlToValues) fromTable(fields map[string]any, one xmlLater, path string, depth int) {
	open, shape := tableOfComponent(one.component.Type)
	found, _ := typeFromTable(open, func(reference *atReference) identified { return identifyIn(x.reading, reference) })
	childPath := path + "." + one.component.Name
	if shape == tableItems && found != nil {
		elementType := one.component.Type.Resolve().ElementType
		items := []any{}
		for i, item := range one.child.elements() {
			items = append(items, x.ofFound(item, found, elementType, fmt.Sprintf("%s[%d]", childPath, i), depth+2, false))
		}
		fields[one.component.Name] = items
		return
	}
	if shape == tableItems {
		found = nil
	}
	fields[one.component.Name] = x.ofFound(one.child, found, one.component.Type, childPath, depth+1, shape == tableContents)
}

// ofFound reads a value whose type was found: the element inside, read with that type. Without a
// type, or with digits in place of an element, the hexadecimal digits of an encoding, as the
// position says.
func (x *xmlToValues) ofFound(element *xmlElement, found, position *Type, path string, depth int, contents bool) any {
	var inner *xmlElement
	if found != nil && element.hasElements() {
		inner = onlyChild(element, path)
	}
	if found == nil || inner == nil {
		if found != nil && contents {
			return xmlHex(element, path)
		}
		return x.read(element, position, path, depth)
	}
	node := nodeFromText(x.schema, found, x.read(inner, found, path, depth+1), path, "XML")
	if contents {
		return derFromText(node, "XML")
	}
	return node
}

// item reads a value that is its own element: an item of a SEQUENCE OF BOOLEAN, ENUMERATED, NULL
// or CHOICE, and the alternative of a CHOICE.
func (x *xmlToValues) item(element *xmlElement, itemType *Type, path string, depth int) any {
	t := itemType.Resolve()
	name := element.name
	kind := KindOpenType
	if t != nil {
		kind = t.Kind
	}
	switch kind {
	case KindBoolean:
		switch name {
		case "true":
			return true
		case "false":
			return false
		}
		panic(xmlError(element, path, "<true/> or <false/> expected"))
	case KindEnumerated:
		return name
	case KindNull:
		if name != "NULL" {
			panic(xmlError(element, path, "<NULL/> expected"))
		}
		return nil
	case KindChoice:
		for _, c := range t.Components {
			if xmlNameOfNamed(c.Name, c.Type) == name {
				return &Choice{c.Name, x.read(element, c.Type, path+"."+c.Name, depth+1)}
			}
		}
		panic(xmlError(element, path, fmt.Sprintf("<%s> is not an alternative of %v", unquoted(name), t)))
	}
	return x.read(element, itemType, path, depth)
}

// ---------------------------------------------------------------
// What Schema offers.
// ---------------------------------------------------------------

// ToXML writes an element as XML, with the basic XML Encoding Rules (X.693); indented, on several
// lines. Components that have their DEFAULT value are not written.
//
// A character string can hold characters XML has no way to write (U+0001, say): the error is a
// *ParseError for a decoded element, whose string is data, and a *ValueError for the element of a
// value that was given (ElementOf). An INTEGER of more than 4096 characters is not written: a
// *ParseError.
func (s *Schema) ToXML(element *Element, indented bool) (text string, err error) {
	if element == nil || element.typ == nil {
		return "", valueErrorf("There is no element to write.")
	}
	if err := writing(func() { text = writeXMLElement(xmlNameOf(element.typ), element, indented, 0) }); err != nil {
		if character, ok := err.(notInXML); ok {
			if element.given {
				return "", &ValueError{msg: character.Error()}
			}
			return "", &ParseError{msg: character.Error(), cause: character}
		}
		return "", notWritten(element, err)
	}
	return text, nil
}

// FromXML reads a value of a type from its XML: the error is a *ParseError for a text that is not
// valid XML or not a value of the type. Of the options, CheckConstraints is the one that counts.
func (d SchemaDecoder) FromXML(xml string, t *Type) (*Element, error) {
	if d.Schema == nil || t == nil {
		return nil, valueErrorf("The schema and the type must be given.")
	}
	var value any
	if failure := catchParse(func() {
		root := parseXML(xml)
		name := xmlNameOf(t)
		if root.name != name {
			panic(xmlError(root, name, fmt.Sprintf("element <%s> expected, found <%s>", name, unquoted(root.name))))
		}
		value = (&xmlToValues{schema: d.Schema}).read(root, t, name, 1)
	}); failure != nil {
		return nil, failure
	}
	return elementFromText(d.Schema, t, value, d.Options, "XML")
}

// FromXML reads a value of the type with that name from its XML.
func (s *Schema) FromXML(xml, typeName string, options DecodeOptions) (*Element, error) {
	t, err := s.Type(typeName)
	if err != nil {
		return nil, err
	}
	return SchemaDecoder{Schema: s, Options: options}.FromXML(xml, t)
}
