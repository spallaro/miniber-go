package miniber

import (
	"math/big"
	"strconv"
	"strings"
)

// How a value of an ASN.1 type is given as a Go value: what Codec gives and takes, and what the
// generated Go types describe. One place, so that the two can't disagree.

type shapeKind int

const (
	shapeNode shapeKind = iota // ANY, open types, types of modules not given
	shapeBoolean
	shapeInt64
	shapeBigInt
	shapeReal
	shapeText
	shapeOID
	shapeBytes
	shapeBits
	shapeTime
	shapeNull
	shapeOctetText // OCTET STRING implicitly tagged as a string type (1988 modules)
	shapeEnum
	shapeList
	shapeStruct
	shapeChoice
)

type shape struct {
	kind shapeKind
	// The type behind the references: for enum, bits, list, struct and choice.
	typ *Type
	// For octetText: the universal type of the string.
	universal UniversalType
}

// decodedKind is how the value in a component is given decoded, when its type is found only when
// decoding.
type decodedKind int

const (
	decodedNone  decodedKind = iota
	decodedAny               // the type depends on the data: the element
	decodedList              // a list of such values
	decodedTyped             // the type the schema says the string contains
)

// member is a component of a SEQUENCE or SET, or an alternative of a CHOICE.
type member struct {
	// The ASN.1 name; "" for the component without a name of a 1988 module.
	name string
	// The name of the field.
	key          string
	typ          *Type
	optional     bool
	hasDefault   bool
	decodedKey   string
	decodedKind  decodedKind
	decodedType  *Type
	defaultValue *Value
}

const (
	unknownExtensionsKey  = "UnknownExtensions"
	unknownAlternativeKey = "UnknownAlternative"
)

// The words of the tag of a field that is not a component.
const (
	tagDecoded    = "decoded"
	tagExtensions = "extensions"
	tagUnknown    = "unknown"
	tagUnnamed    = "unnamed"
)

var (
	minInt64 = big.NewInt(-1 << 63)
	maxInt64 = new(big.Int).SetUint64(1<<63 - 1)
)

func isStringUniversal(t UniversalType) bool {
	switch t {
	case TypeUTF8String, TypeNumericString, TypePrintableString, TypeT61String, TypeVideotexString,
		TypeIA5String, TypeGraphicString, TypeVisibleString, TypeGeneralString, TypeUniversalString,
		TypeBMPString:
		return true
	}
	return false
}

// shapedType follows the references from a position to the type that is not one (nil if it is
// not there), and gives what is met on the way: whether a range says that an INTEGER fits an
// int64, and the universal string type of an implicit tag.
func shapedType(position *Type) (t *Type, fits bool, implicitString UniversalType) {
	t = position
	rangeSeen := false
	implicitString = NoUniversalType
	for guard := 0; ; guard++ {
		if t == nil || guard > 1000 {
			return nil, false, NoUniversalType
		}
		// An INTEGER is an int64 when a range says that it fits one: the first range found, from
		// the position in.
		if !rangeSeen && t.hasValueRange {
			rangeSeen = true
			fits = rangeFitsInt64(t)
		}
		if t.Tag != nil && t.Tag.Class == ClassUniversal && t.TagMode == ImplicitMode && isStringUniversal(UniversalType(t.Tag.Number)) {
			implicitString = UniversalType(t.Tag.Number)
		}
		if t.Kind != KindReference {
			return t, fits, implicitString
		}
		t = t.Target
	}
}

// rangeFitsInt64 reports whether the value range of a type has both bounds, within an int64.
func rangeFitsInt64(t *Type) bool {
	return t.rangeMinimum != nil && t.rangeMaximum != nil &&
		t.rangeMinimum.Cmp(minInt64) >= 0 && t.rangeMaximum.Cmp(maxInt64) <= 0
}

// shapeOf gives the shape of the values at a position: a type, a component, an item of a
// SEQUENCE OF. With allInt64, every INTEGER is an int64, whatever its range.
func shapeOf(position *Type, allInt64 bool) shape {
	t, fits, implicitString := shapedType(position)
	if t == nil {
		return shape{} // a type of a module that was not given
	}
	switch t.Kind {
	case KindBoolean:
		return shape{kind: shapeBoolean}
	case KindInteger:
		if fits || allInt64 {
			return shape{kind: shapeInt64, typ: t}
		}
		return shape{kind: shapeBigInt, typ: t}
	case KindNull:
		return shape{kind: shapeNull}
	case KindReal:
		return shape{kind: shapeReal}
	case KindOctetString:
		if implicitString != NoUniversalType {
			return shape{kind: shapeOctetText, universal: implicitString}
		}
		return shape{kind: shapeBytes}
	case KindBitString:
		return shape{kind: shapeBits, typ: t}
	case KindObjectIdentifier, KindRelativeOID:
		return shape{kind: shapeOID}
	case KindCharacterString:
		return shape{kind: shapeText}
	case KindTime:
		if t.UniversalType == TypeUTCTime || t.UniversalType == TypeGeneralizedTime {
			return shape{kind: shapeTime}
		}
		return shape{kind: shapeText} // DATE, TIME-OF-DAY...: as written
	case KindEnumerated:
		return shape{kind: shapeEnum, typ: t}
	case KindSequence, KindSet:
		return shape{kind: shapeStruct, typ: t}
	case KindChoice:
		return shape{kind: shapeChoice, typ: t}
	case KindSequenceOf, KindSetOf:
		return shape{kind: shapeList, typ: t}
	}
	return shape{} // ANY, open types, EXTERNAL, EMBEDDED PDV, CHARACTER STRING
}

// goName gives a name of Go for an ASN.1 name: "tbsCertificate" is "TbsCertificate", "id-shop" is
// "IdShop", "ship-to" is "ShipTo".
func goName(name string) string {
	var text strings.Builder
	upper := true
	for _, c := range name {
		if isGoNameCharacter(c) {
			if upper && c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			text.WriteRune(c)
			upper = false
		} else {
			upper = true // "-" and anything else start a new word
		}
	}
	result := text.String()
	if result == "" {
		return "Unnamed"
	}
	if c := result[0]; c >= '0' && c <= '9' || c == '_' {
		return "X" + result
	}
	return result
}

// isGoNameCharacter reports whether a character of an ASN.1 name is kept in a name of Go.
func isGoNameCharacter(c rune) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
}

// uniqueName gives a name not among the used ones, adding 2, 3... if needed, and takes it.
func uniqueName(name string, used map[string]bool) string {
	candidate := name
	for i := 2; used[candidate]; i++ {
		candidate = name + strconv.Itoa(i)
	}
	used[candidate] = true
	return candidate
}

// membersOf gives the components of a SEQUENCE or SET, or the alternatives of a CHOICE, with the
// names of their fields; skipped counts those left out, which have no name to tell them by.
func membersOf(t *Type) (members []member, skipped int) {
	if t.Kind == KindChoice {
		return alternativesOf(t)
	}
	used := map[string]bool{unknownExtensionsKey: true}
	unnamedSeen := false
	for _, c := range t.Components {
		// 1988 syntax: a component without a name. One per type can be told apart (its name is
		// ""): it takes the name of its type.
		baseName := c.Name
		if c.Name == "" {
			if unnamedSeen {
				skipped++
				continue
			}
			unnamedSeen = true
			baseName = unnamedBaseName(c)
		}
		m := member{
			name: c.Name, key: uniqueName(goName(baseName), used), typ: c.Type,
			optional:   c.IsOptional || c.IsExtensionAddition || c.DefaultValue != nil,
			hasDefault: c.DefaultValue != nil, defaultValue: c.DefaultValue,
		}
		if c.Name != "" {
			m.noteDecoded(used)
		}
		members = append(members, m)
	}
	return members, skipped
}

// noteDecoded gives the member one more field, if its value has a type found when decoding.
func (m *member) noteDecoded(used map[string]bool) {
	m.decodedKind, m.decodedType = decodedOf(m.typ)
	if m.decodedKind != decodedNone {
		m.decodedKey = uniqueName(m.key+"Decoded", used)
	}
}

// alternativesOf gives the alternatives of a CHOICE with the names of their fields; skipped
// counts those without a name.
func alternativesOf(t *Type) (members []member, skipped int) {
	used := map[string]bool{unknownAlternativeKey: true}
	for _, c := range t.Components {
		if c.Name == "" {
			skipped++
			continue
		}
		members = append(members, member{name: c.Name, key: uniqueName(goName(c.Name), used), typ: c.Type})
	}
	return members, skipped
}

// unnamedBaseName gives the name a component without one takes: that of its type.
func unnamedBaseName(c *Component) string {
	if c.Type.ReferenceName != "" {
		return c.Type.ReferenceName
	}
	return "value"
}

// decodedOf: a component whose value has a type found when decoding gets one more field, with the
// value decoded: of that type when the schema says it (OCTET STRING (CONTAINING Type)), an
// element when it depends on the data (a type found in an object set).
func decodedOf(position *Type) (decodedKind, *Type) {
	definition := position.Resolve()
	if definition == nil {
		return decodedNone, nil
	}
	kind := definition.Kind
	var contained *Type
	if kind == KindOctetString || kind == KindBitString {
		contained = containedOf(position)
	}
	if kind == KindOpenType && tableOf(position) != nil {
		return decodedAny, nil
	}
	if (kind == KindSequenceOf || kind == KindSetOf) && tableOf(definition.ElementType) != nil {
		return decodedList, nil
	}
	if contained == nil {
		return decodedNone, nil
	}
	if tableOf(contained) != nil {
		return decodedAny, nil
	}
	if inside := contained.Resolve(); inside != nil && inside.Kind != KindOpenType && inside.Kind != KindAny {
		return decodedTyped, contained
	}
	return decodedNone, nil
}
