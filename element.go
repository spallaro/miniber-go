package miniber

import (
	"encoding/hex"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// Element is a value decoded with a type of a schema: its name, its type, and the value, the
// fields, the items or the alternative it holds.
//
// An Element is read-only. The methods can be called on a nil Element: there is nothing in it.
type Element struct {
	name       string
	typ        *Type
	definition *Type
	node       *Node

	isDefault         bool
	value             any
	namedValue        string
	namedBits         []string
	fields            []*Element
	items             []*Element
	choice            string
	hasChoice         bool // false for an alternative the type doesn't know
	chosen            *Element
	definedValue      *Element
	unknownExtensions []*Node

	// The type of the contents constraint, when it depends on another component of the SEQUENCE.
	containedType *Type
	// UTCTime and GeneralizedTime, as written.
	timeText string
	// True for the element of a value given by the caller (ElementOf, the methods of a Codec that
	// take a value): what can't be written of it is an error of the value, not of data.
	given bool
	// The nesting level of the node the value is in (the node of the element, inside its explicit
	// tags): 1 for the outermost of the data.
	depth int
}

func newElement(name string, typ, definition *Type, node *Node) *Element {
	return &Element{name: name, typ: typ, definition: definition, node: node}
}

// Name is the name of the component, of the alternative or of the type.
func (e *Element) Name() string {
	if e == nil {
		return ""
	}
	return e.name
}

// Type is the type written at the position of the value: it can be a reference.
func (e *Element) Type() *Type {
	if e == nil {
		return nil
	}
	return e.typ
}

// Definition is the type behind the references; nil if it comes from a module that was not given.
func (e *Element) Definition() *Type {
	if e == nil {
		return nil
	}
	return e.definition
}

// Node is the node the value was decoded from; nil for a DEFAULT value, and for a value that was
// not decoded.
func (e *Element) Node() *Node {
	if e == nil {
		return nil
	}
	return e.node
}

// IsDefault reports that the component was absent, and the value is its DEFAULT.
func (e *Element) IsDefault() bool { return e != nil && e.isDefault }

// Value is the value of a simple type: a bool, a *big.Int (INTEGER and ENUMERATED), a string
// (character strings, OBJECT IDENTIFIER, the date and time types of X.680 38), a []byte (OCTET
// STRING), a BitString, a time.Time (UTCTime and GeneralizedTime), a *Node (REAL, ANY, open types
// and anything not interpreted), or nil.
func (e *Element) Value() any {
	if e == nil {
		return nil
	}
	return e.value
}

// NamedValue is the name the type gives to the number of an INTEGER or ENUMERATED; empty if it
// gives none.
func (e *Element) NamedValue() string {
	if e == nil {
		return ""
	}
	return e.namedValue
}

// NamedBits are the names of the bits that are set, among those the type names.
func (e *Element) NamedBits() []string {
	if e == nil {
		return nil
	}
	return e.namedBits
}

// Fields are the components of a SEQUENCE or SET, in the order of the type; an absent component
// with a DEFAULT is there, with IsDefault.
func (e *Element) Fields() []*Element {
	if e == nil {
		return nil
	}
	return e.fields
}

// Items are the values of a SEQUENCE OF or SET OF.
func (e *Element) Items() []*Element {
	if e == nil {
		return nil
	}
	return e.items
}

// Choice is the name of the alternative of a CHOICE.
func (e *Element) Choice() string {
	if e == nil {
		return ""
	}
	return e.choice
}

// Chosen is the value of the alternative of a CHOICE.
func (e *Element) Chosen() *Element {
	if e == nil {
		return nil
	}
	return e.chosen
}

// DefinedValue is the value inside: of an open type or ANY DEFINED BY whose type was found, of an
// OCTET STRING or BIT STRING with a contents constraint.
func (e *Element) DefinedValue() *Element {
	if e == nil {
		return nil
	}
	return e.definedValue
}

// UnknownExtensions are the nodes of an extensible SEQUENCE, SET or CHOICE that the type doesn't
// know.
func (e *Element) UnknownExtensions() []*Node {
	if e == nil {
		return nil
	}
	return e.unknownExtensions
}

// Kind is the kind of the type behind the references; KindOpenType if it is not known.
func (e *Element) Kind() TypeKind {
	if e == nil || e.definition == nil {
		return KindOpenType
	}
	return e.definition.Kind
}

// Field gives the component with that name, of a SEQUENCE or SET or of the one chosen in a CHOICE;
// nil if there is none.
func (e *Element) Field(name string) *Element {
	target := e
	if e.Kind() == KindChoice {
		target = e.Chosen()
	}
	for _, f := range target.Fields() {
		if f.name == name {
			return f
		}
	}
	return nil
}

// Get follows a path of names separated by dots, through components and alternatives; nil if a
// name is not there.
func (e *Element) Get(path string) *Element {
	current := e
	for _, part := range strings.Split(path, ".") {
		if current == nil {
			return nil
		}
		if current.Kind() == KindChoice && current.hasChoice && current.choice == part {
			current = current.chosen
			continue
		}
		current = current.Field(part)
	}
	return current
}

// Boolean gives the value of a BOOLEAN.
func (e *Element) Boolean() (bool, error) {
	read := e.read()
	if value, ok := read.Value().(bool); ok && read.Kind() == KindBoolean {
		return value, nil
	}
	return false, e.notA("BOOLEAN")
}

// Integer gives the value of an INTEGER or ENUMERATED.
func (e *Element) Integer() (*big.Int, error) {
	if value, ok := e.read().Value().(*big.Int); ok {
		return new(big.Int).Set(value), nil
	}
	return nil, e.notA("INTEGER or ENUMERATED")
}

// Int64 gives the value of an INTEGER or ENUMERATED that fits 64 bits.
func (e *Element) Int64() (int64, error) {
	value, err := e.Integer()
	if err != nil {
		return 0, err
	}
	if !value.IsInt64() {
		if node := e.read().node; node != nil {
			return 0, parseErrorf("%s: the value doesn't fit 64 bits (offset %d).", e.name, node.offset)
		}
		return 0, parseErrorf("%s: the value doesn't fit 64 bits.", e.name)
	}
	return value.Int64(), nil
}

// Text gives the value of a character string, or a time as it is written.
func (e *Element) Text() (string, error) {
	read := e.read()
	switch value := read.Value().(type) {
	case string:
		return value, nil
	case time.Time:
		return read.timeText, nil
	}
	return "", e.notA("character string")
}

// Bytes gives the value of an OCTET STRING.
func (e *Element) Bytes() ([]byte, error) {
	if value, ok := e.read().Value().([]byte); ok {
		return value, nil
	}
	return nil, e.notA("OCTET STRING")
}

// Real gives the value of a REAL.
func (e *Element) Real() (float64, error) {
	read := e.read()
	if node, ok := read.Value().(*Node); ok && read.Kind() == KindReal {
		return node.ReadReal()
	}
	return 0, e.notA("REAL")
}

// Bits gives the value of a BIT STRING.
func (e *Element) Bits() (BitString, error) {
	if value, ok := e.read().Value().(BitString); ok {
		return value, nil
	}
	return BitString{}, e.notA("BIT STRING")
}

// ObjectIdentifier gives the value of an OBJECT IDENTIFIER or RELATIVE-OID, in dotted form.
func (e *Element) ObjectIdentifier() (string, error) {
	read := e.read()
	if value, ok := read.Value().(string); ok && (read.Kind() == KindObjectIdentifier || read.Kind() == KindRelativeOID) {
		return value, nil
	}
	return "", e.notA("OBJECT IDENTIFIER")
}

// Time gives the value of a UTCTime, GeneralizedTime, DATE or DATE-TIME.
func (e *Element) Time() (time.Time, error) {
	read := e.read()
	if value, ok := read.Value().(time.Time); ok {
		return value, nil
	}
	for _, form := range []struct {
		universal UniversalType
		digits    int
	}{{TypeDate, 8}, {TypeDateTime, 14}} {
		if value, ok, err := read.dateDigits(form.universal, form.digits); ok || err != nil {
			return value, err
		}
	}
	return time.Time{}, e.notA("UTCTime, GeneralizedTime, DATE or DATE-TIME")
}

// TimeOfDay gives the value of a TIME-OF-DAY, as the time from midnight.
func (e *Element) TimeOfDay() (time.Duration, error) {
	value, ok, err := e.read().dateDigits(TypeTimeOfDay, 6)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, e.notA("TIME-OF-DAY")
	}
	return time.Duration(value.Hour())*time.Hour + time.Duration(value.Minute())*time.Minute +
		time.Duration(value.Second())*time.Second, nil
}

// dateDigits reads a DATE, TIME-OF-DAY or DATE-TIME: ok is false if the element is not one.
func (e *Element) dateDigits(universal UniversalType, digits int) (time.Time, bool, error) {
	text, isText := e.Value().(string)
	if e.Kind() != KindTime || e.definition.UniversalType != universal || !isText {
		return time.Time{}, false, nil
	}
	compact := strings.NewReplacer("-", "", ":", "", "T", "").Replace(text)
	if len(compact) == digits && allDigits([]byte(compact)) {
		part := func(start, length int) int {
			n := 0
			for _, c := range compact[start : start+length] {
				n = n*10 + int(c-'0')
			}
			return n
		}
		var value time.Time
		valid := false
		switch digits {
		case 6:
			value, valid = buildTime(timeParts{year: 1, month: 1, day: 1, hour: part(0, 2), minute: part(2, 2), second: part(4, 2)})
		case 8:
			value, valid = buildTime(timeParts{year: part(0, 4), month: part(4, 2), day: part(6, 2)})
		default:
			value, valid = buildTime(timeParts{year: part(0, 4), month: part(4, 2), day: part(6, 2),
				hour: part(8, 2), minute: part(10, 2), second: part(12, 2)})
		}
		if valid {
			return value, true, nil
		}
	}
	// The text came from the data.
	if e.node != nil {
		return time.Time{}, false, parseErrorf("%s: invalid %v value %s (offset %d).",
			e.name, e.definition, forMessage([]byte(text)), e.node.offset)
	}
	return time.Time{}, false, parseErrorf("%s: invalid %v value %s.", e.name, e.definition, forMessage([]byte(text)))
}

// read gives the element that holds the value: the one chosen, for a CHOICE.
func (e *Element) read() *Element {
	if e.Kind() == KindChoice && e.chosen != nil {
		return e.chosen.read()
	}
	return e
}

func (e *Element) notA(what string) error {
	if e == nil {
		return valueErrorf("There is no element to read.")
	}
	described := "of an unknown type"
	if definition := e.read().definition; definition != nil {
		described = definition.String()
	}
	return valueErrorf("%s is %s, not %s.", e.name, described, what)
}

// String gives the value in the value notation of ASN.1.
func (e *Element) String() string {
	if e == nil {
		return ""
	}
	var sb strings.Builder
	e.write(&sb, 0)
	return sb.String()
}

func (e *Element) write(sb *strings.Builder, indent int) {
	switch e.Kind() {
	case KindSequence, KindSet:
		e.writeFields(sb, indent)
	case KindSequenceOf, KindSetOf:
		e.writeItems(sb, indent)
	case KindChoice:
		if !e.hasChoice {
			sb.WriteString("?")
		} else {
			sb.WriteString(e.choice)
		}
		sb.WriteString(" : ")
		if e.chosen != nil {
			e.chosen.write(sb, indent)
		}
	default:
		sb.WriteString(e.valueText())
		if e.definedValue != nil {
			sb.WriteString(" -- ")
			e.definedValue.write(sb, indent)
		}
	}
}

// writeFields writes the components of a SEQUENCE or a SET, one on each line.
func (e *Element) writeFields(sb *strings.Builder, indent int) {
	sb.WriteString("{")
	for i, field := range e.fields {
		if i == 0 {
			sb.WriteString("\n")
		} else {
			sb.WriteString(",\n")
		}
		sb.WriteString(strings.Repeat(" ", (indent+1)*2))
		sb.WriteString(field.name)
		sb.WriteString(" ")
		field.write(sb, indent+1)
	}
	sb.WriteString("\n")
	sb.WriteString(strings.Repeat(" ", indent*2))
	sb.WriteString("}")
}

// writeItems writes the items of a SEQUENCE OF or a SET OF, on one line.
func (e *Element) writeItems(sb *strings.Builder, indent int) {
	sb.WriteString("{")
	for i, item := range e.items {
		if i == 0 {
			sb.WriteString(" ")
		} else {
			sb.WriteString(", ")
		}
		item.write(sb, indent)
	}
	sb.WriteString(" }")
}

// maxIntegerDigits is the number of characters an INTEGER can have as JSON or XML, written or
// read: its digits, and the minus sign of a negative one.
const maxIntegerDigits = 4096

// No number of more octets is that short (256^1701 > 10^4096).
const maxIntegerTextOctets = 1702

// integerText gives the INTEGER or ENUMERATED as decimal digits, for JSON and XML. Writing the
// digits of a number takes a time that grows with the square of its length: a number that the
// readers would not take back is an error of the data, found before writing it.
func (e *Element) integerText() (string, error) {
	value, err := e.Integer()
	if err != nil {
		return "", err
	}
	if len(integerContents(value)) <= maxIntegerTextOctets {
		if text := value.String(); len(text) <= maxIntegerDigits {
			return text, nil
		}
	}
	return "", parseErrorf("%s: the integer is too long to be written as text (more than %d characters).", e.name, maxIntegerDigits)
}

func (e *Element) valueText() string {
	switch value := e.value.(type) {
	case nil:
		if e.Kind() == KindNull {
			return "NULL"
		}
		if e.isDefault {
			return "(default)"
		}
		return "-"
	case bool:
		if value {
			return "TRUE"
		}
		return "FALSE"
	case *big.Int:
		// Writing a number in decimal takes time quadratic in its size, and the size comes from
		// the data: beyond 64 octets, only the size is written.
		if size := len(integerContents(value)); size > 64 {
			return "<INTEGER, " + itoa(size) + " bytes>"
		}
		if e.namedValue != "" {
			return e.namedValue + "(" + value.String() + ")"
		}
		return value.String()
	case string:
		if e.Kind() == KindObjectIdentifier || e.Kind() == KindRelativeOID {
			return value
		}
		return `"` + value + `"`
	case []byte:
		return "'" + compactHex(value) + "'H"
	case BitString:
		return "'" + value.String() + "'B"
	case time.Time:
		return `"` + e.timeText + `"`
	case *Node:
		return "<" + value.Tag().String() + ", " + itoa(value.Length()) + " bytes>"
	}
	return "-"
}

func itoa(n int) string { return strconv.Itoa(n) }

// compactHex gives octets as "300A".
func compactHex(octets []byte) string { return strings.ToUpper(hex.EncodeToString(octets)) }

// Choice is the value of a CHOICE to encode: the name of the alternative, and its value.
type Choice struct {
	Alternative string
	Value       any
}
