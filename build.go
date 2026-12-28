package miniber

import (
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

// Messages of the tag numbers that are refused.
const (
	tagNumberNegative = "Tag number can't be negative."
	tagNumberTooLarge = "Tag number too large."
)

// ---------------------------------------------------------------
// The functions that build nodes: nodes with canonical (DER) contents, ready for the encoder.
//
// A built node looks like a node decoded from DER: IdentifierOctets, LengthOctets, Length and
// Contents are set (for constructed nodes, Contents is the DER encoding of the inner nodes, made
// when the node is built).
//
// They always return a node. A value that can't be a node gives a node that holds the error (see
// Node.Err), and so does a node built with it.
// ---------------------------------------------------------------

// invalidNode is the node of a value that can't be a node.
func invalidNode(err error) *Node {
	return &Node{err: err, implicitBase: -1}
}

// NewNode builds a primitive node with the given tag and contents. The contents are copied.
func NewNode(tag Tag, contents []byte) *Node {
	if tag.Number < 0 {
		return invalidNode(valueErrorf(tagNumberNegative))
	}
	if tag.Number > NoNodeLimit {
		return invalidNode(valueErrorf(tagNumberTooLarge))
	}
	// A copy: the node must not change when the caller's slice does.
	copied := append([]byte{}, contents...)
	header := appendIdentifier(make([]byte, 0, 4), tag.Class, tag.Number, false)
	idCount := len(header)
	return &Node{
		header:       appendLength(header, len(copied)),
		contents:     copied,
		length:       len(copied),
		tagNumber:    int32(tag.Number),
		idCount:      int32(idCount),
		class:        tag.Class,
		implicitBase: -1,
	}
}

// NewConstructed builds a constructed node with the given tag and inner nodes.
func NewConstructed(tag Tag, nodes ...*Node) *Node {
	return newConstructed(tag, nodes, false)
}

func newConstructed(tag Tag, nodes []*Node, setOf bool) *Node {
	if tag.Number < 0 {
		return invalidNode(valueErrorf(tagNumberNegative))
	}
	if tag.Number > NoNodeLimit {
		return invalidNode(valueErrorf(tagNumberTooLarge))
	}
	for _, child := range nodes {
		if child == nil {
			return invalidNode(valueErrorf("Inner nodes can't be nil."))
		}
		if child.err != nil {
			return invalidNode(child.err)
		}
	}
	node := &Node{
		inner:        &Nodes{items: append([]*Node{}, nodes...)},
		tagNumber:    int32(tag.Number),
		class:        tag.Class,
		constructed:  true,
		setOf:        setOf,
		implicitBase: -1,
	}
	// The DER contents as they are now (SET components already in order).
	contents, err := constructedContents(node, DER, 1)
	if err != nil {
		return invalidNode(err)
	}
	header := appendIdentifier(make([]byte, 0, 4), tag.Class, tag.Number, true)
	node.idCount = int32(len(header))
	node.header = appendLength(header, len(contents))
	node.contents = contents
	node.length = len(contents)
	return node
}

// NewSequence builds a SEQUENCE (and a SEQUENCE OF) of the given nodes, in the given order.
func NewSequence(nodes ...*Node) *Node {
	return newConstructed(TagSequence, nodes, false)
}

// NewSet builds a SET of the given nodes: DER and CER encode them in tag order.
func NewSet(nodes ...*Node) *Node {
	return newConstructed(TagSet, nodes, false)
}

// NewSetOf builds a SET OF the given nodes: DER and CER encode them in the order of their
// encodings.
func NewSetOf(nodes ...*Node) *Node {
	return newConstructed(TagSet, nodes, true)
}

// Implicit gives a copy of this node with its tag replaced ([n] IMPLICIT): same contents, same
// form. The copy shares contents and nodes with this node.
func (n *Node) Implicit(tag Tag) *Node {
	if err := n.unusable(); err != nil {
		return invalidNode(err)
	}
	if tag.Number < 0 {
		return invalidNode(valueErrorf(tagNumberNegative))
	}
	if tag.Number > NoNodeLimit {
		return invalidNode(valueErrorf(tagNumberTooLarge))
	}
	inner, err := n.ReadNodes()
	if err != nil {
		return invalidNode(err)
	}
	header := appendIdentifier(make([]byte, 0, len(n.header)), tag.Class, tag.Number, n.constructed)
	idCount := len(header)
	node := &Node{
		header:       append(header, n.LengthOctets()...),
		contents:     n.contents,
		inner:        inner,
		length:       n.length,
		tagNumber:    int32(tag.Number),
		idCount:      int32(idCount),
		class:        tag.Class,
		constructed:  n.constructed,
		indefinite:   n.indefinite,
		setOf:        n.setOf,
		implicitBase: -1,
	}
	if universal, known := n.effectiveType(); known && universal >= 0 && universal <= math.MaxInt8 {
		node.implicitBase = int8(universal)
	}
	return node
}

// Explicit gives a constructed node with the given tag, with this node inside ([n] EXPLICIT).
func (n *Node) Explicit(tag Tag) *Node {
	return newConstructed(tag, []*Node{n}, false)
}

// WithContents gives a primitive node with the same tag and the given contents.
func (n *Node) WithContents(contents []byte) *Node {
	if err := n.unusable(); err != nil {
		return invalidNode(err)
	}
	node := NewNode(n.Tag(), contents)
	node.implicitBase = n.implicitBase
	return node
}

// WithNodes gives a constructed node with the same tag and the given inner nodes: the way to
// replace, add or remove a node inside a tree. Length and contents are those of the new inner
// nodes.
func (n *Node) WithNodes(nodes ...*Node) *Node {
	if err := n.unusable(); err != nil {
		return invalidNode(err)
	}
	node := newConstructed(n.Tag(), nodes, n.setOf)
	node.implicitBase = n.implicitBase
	return node
}

// NewBoolean builds a BOOLEAN: TRUE is 0xFF, FALSE is 0x00 (X.690 11.1).
func NewBoolean(value bool) *Node {
	if value {
		return NewNode(TagBoolean, []byte{0xff})
	}
	return NewNode(TagBoolean, []byte{0x00})
}

// NewInteger builds an INTEGER of any size, in the fewest octets (X.690 8.3).
func NewInteger(value *big.Int) *Node {
	if value == nil {
		return invalidNode(valueErrorf("An INTEGER value can't be nil."))
	}
	return NewNode(TagInteger, integerContents(value))
}

// NewInt builds an INTEGER, in the fewest octets (X.690 8.3).
func NewInt(value int64) *Node {
	return NewNode(TagInteger, integerContents(big.NewInt(value)))
}

// NewEnumerated builds an ENUMERATED (X.690 8.4): a whole number of 32 bits.
func NewEnumerated(value int) *Node {
	if value < math.MinInt32 || value > math.MaxInt32 {
		return invalidNode(valueErrorf("An ENUMERATED value must be a whole number of 32 bits."))
	}
	return NewNode(TagEnumerated, integerContents(big.NewInt(int64(value))))
}

// NewNull builds a NULL.
func NewNull() *Node {
	return NewNode(TagNull, nil)
}

// NewBitString builds a BIT STRING. Unused bits are written as zeros (X.690 11.2.1).
func NewBitString(value BitString) *Node {
	if !value.valid() {
		return invalidNode(valueErrorf("unusedBits must be 0 to 7, and 0 for no bytes."))
	}
	contents := make([]byte, len(value.Bytes)+1)
	contents[0] = byte(value.UnusedBits)
	copy(contents[1:], value.Bytes)
	if value.UnusedBits > 0 {
		contents[len(contents)-1] &= 0xff << value.UnusedBits
	}
	return NewNode(TagBitString, contents)
}

// NewBits builds a BIT STRING of the given octets, the last unusedBits bits of which are not part
// of the string.
func NewBits(octets []byte, unusedBits int) *Node {
	return NewBitString(BitString{Bytes: octets, UnusedBits: unusedBits})
}

// NewOctetString builds an OCTET STRING.
func NewOctetString(value []byte) *Node {
	return NewNode(TagOctetString, value)
}

// NewObjectIdentifier builds an OBJECT IDENTIFIER, from dotted notation (e.g. "1.2.840.113549").
func NewObjectIdentifier(value string) *Node {
	contents, err := oidContents(value, false)
	if err != nil {
		return invalidNode(err)
	}
	return NewNode(TagObjectIdentifier, contents)
}

// NewRelativeOID builds a RELATIVE-OID, from dotted notation (e.g. "8571.3.2").
func NewRelativeOID(value string) *Node {
	contents, err := oidContents(value, true)
	if err != nil {
		return invalidNode(err)
	}
	return NewNode(UniversalTag(TypeRelativeOID), contents)
}

// NewUTF8String builds a UTF8String.
func NewUTF8String(value string) *Node {
	return NewString(TypeUTF8String, value)
}

// NewPrintableString builds a PrintableString (A-Z a-z 0-9 space ' ( ) + , - . / : = ?).
func NewPrintableString(value string) *Node {
	return NewString(TypePrintableString, value)
}

// NewIA5String builds an IA5String (ASCII).
func NewIA5String(value string) *Node {
	return NewString(TypeIA5String, value)
}

// NewString builds a character string of the given universal type. The one-octet types are
// written as ISO 8859-1, like ReadString reads them; NumericString, PrintableString, IA5String
// and VisibleString are checked against their character sets.
func NewString(stringType UniversalType, value string) *Node {
	contents, err := stringContents(stringType, value)
	if err != nil {
		return invalidNode(err)
	}
	return NewNode(UniversalTag(stringType), contents)
}

// NewUTCTime builds a UTCTime, in the DER form YYMMDDhhmmssZ (in UTC, without what is beyond the
// second). Years 1950 to 2049 only.
func NewUTCTime(value time.Time) *Node {
	utc := value.UTC()
	if utc.Year() < 1950 || utc.Year() > 2049 {
		return invalidNode(valueErrorf("UTCTime covers years 1950 to 2049: use GeneralizedTime."))
	}
	return NewString(TypeUTCTime, fmt.Sprintf("%02d%sZ", utc.Year()%100, monthToSecond(utc)))
}

// NewGeneralizedTime builds a GeneralizedTime, in the DER form YYYYMMDDhhmmss[.f]Z (in UTC, the
// fraction to the tenth of a microsecond and without zeros at its end, X.690 11.7). Years 1 to
// 9999 only.
func NewGeneralizedTime(value time.Time) *Node {
	utc := value.UTC()
	if utc.Year() < 1 || utc.Year() > 9999 {
		return invalidNode(valueErrorf("The time must be in the years 1 to 9999."))
	}
	text := fmt.Sprintf("%04d%s", utc.Year(), monthToSecond(utc))
	if fraction := utc.Nanosecond() / 100; fraction != 0 {
		text += "." + strings.TrimRight(fmt.Sprintf("%07d", fraction), "0")
	}
	return NewString(TypeGeneralizedTime, text+"Z")
}

func monthToSecond(utc time.Time) string {
	return fmt.Sprintf("%02d%02d%02d%02d%02d", int(utc.Month()), utc.Day(), utc.Hour(), utc.Minute(), utc.Second())
}

// NewReal builds a REAL, in the form DER and CER require (X.690 11.3): base 2, with an odd
// mantissa and the exponent in the fewest octets; zero has no contents, infinities, NaN and minus
// zero have their special octet.
func NewReal(value float64) *Node {
	tag := UniversalTag(TypeReal)
	switch {
	case math.IsNaN(value):
		return NewNode(tag, []byte{0x42})
	case math.IsInf(value, 1):
		return NewNode(tag, []byte{0x40})
	case math.IsInf(value, -1):
		return NewNode(tag, []byte{0x41})
	}
	bits := math.Float64bits(value)
	negative := bits>>63 != 0
	if value == 0 {
		if negative {
			return NewNode(tag, []byte{0x43})
		}
		return NewNode(tag, nil)
	}
	// IEEE 754: 1 sign bit, 11 exponent bits, 52 fraction bits.
	biased := int64(bits>>52) & 0x7ff
	mantissa := bits & 0xfffffffffffff
	var exponent int64
	if biased == 0 {
		exponent = -1074 // subnormal
	} else {
		mantissa |= 1 << 52
		exponent = biased - 1075
	}
	// 11.3.1: the mantissa is odd.
	for mantissa&1 == 0 {
		mantissa >>= 1
		exponent++
	}
	exponentOctets := integerContents(big.NewInt(exponent)) // two's complement, the fewest: 1 or 2 octets
	first := byte(0x80) | byte(len(exponentOctets)-1)
	if negative {
		first |= 0x40
	}
	contents := append([]byte{first}, exponentOctets...)
	mantissaOctets := 0
	for m := mantissa; m != 0; m >>= 8 {
		mantissaOctets++
	}
	for i := mantissaOctets - 1; i >= 0; i-- {
		contents = append(contents, byte(mantissa>>(8*i)))
	}
	return NewNode(tag, contents)
}

// ---------------------------------------------------------------
// Contents.
// ---------------------------------------------------------------

// integerContents gives the contents of an INTEGER: big-endian two's complement, in the fewest
// octets.
func integerContents(value *big.Int) []byte {
	if value.Sign() >= 0 {
		octets := value.Bytes()
		if len(octets) == 0 || octets[0]&0x80 != 0 {
			octets = append([]byte{0x00}, octets...)
		}
		return octets
	}
	// -(value + 1) has the bits of the value, turned over: its length says how many octets.
	turned := new(big.Int).Not(value)
	count := turned.BitLen()/8 + 1
	modulus := new(big.Int).Lsh(big.NewInt(1), uint(8*count))
	return modulus.Add(modulus, value).FillBytes(make([]byte, count))
}

// maxOIDArcDigits is the number of digits of the largest number that MaxOIDSubidentifierOctets
// octets hold (2^448 - 1).
const maxOIDArcDigits = 135

func oidContents(value string, relative bool) ([]byte, error) {
	typeName := "OBJECT IDENTIFIER"
	if relative {
		typeName = "RELATIVE-OID"
	}
	invalid := func() error { return valueErrorf("Invalid %s %q.", typeName, shortText(value)) }
	var arcs []*big.Int
	for _, part := range strings.Split(value, ".") {
		if !isArcText(part) {
			return nil, invalid()
		}
		// An arc of more digits than 64 octets can hold (2^448 - 1 has 135) is too large, whatever
		// it is: refused before it is read, which takes a time that is not linear.
		if len(part) > maxOIDArcDigits {
			return nil, valueErrorf("%s arc too large (maximum %d octets).", typeName, MaxOIDSubidentifierOctets)
		}
		arc, _ := new(big.Int).SetString(part, 10)
		arcs = append(arcs, arc)
	}
	subidentifiers := arcs
	if !relative {
		// X.660: first arc 0, 1 or 2; under 0 and 1, the second arc is at most 39.
		if !areFirstArcs(arcs) {
			return nil, invalid()
		}
		first := new(big.Int).Mul(arcs[0], big.NewInt(40))
		subidentifiers = append([]*big.Int{first.Add(first, arcs[1])}, arcs[2:]...)
	}
	var contents []byte
	for _, sub := range subidentifiers {
		groups := max((sub.BitLen()+6)/7, 1)
		if groups > MaxOIDSubidentifierOctets {
			return nil, valueErrorf("%s arc too large (maximum %d octets).", typeName, MaxOIDSubidentifierOctets)
		}
		contents = appendSubidentifier(contents, sub, groups)
	}
	return contents, nil
}

// isArcText reports whether the text is an arc as it is written: digits, with no zero before
// them.
func isArcText(part string) bool {
	if part == "" || (len(part) > 1 && part[0] == '0') {
		return false
	}
	for i := 0; i < len(part); i++ {
		if part[i] < '0' || part[i] > '9' {
			return false
		}
	}
	return true
}

// areFirstArcs reports whether the arcs start as an OBJECT IDENTIFIER does (X.660): first arc 0,
// 1 or 2; under 0 and 1, the second arc is at most 39.
func areFirstArcs(arcs []*big.Int) bool {
	if len(arcs) < 2 || arcs[0].Cmp(big.NewInt(2)) > 0 {
		return false
	}
	return arcs[0].Cmp(big.NewInt(2)) >= 0 || arcs[1].Cmp(big.NewInt(39)) <= 0
}

// appendSubidentifier appends a subidentifier in groups of seven bits, the last one without the
// high bit.
func appendSubidentifier(contents []byte, sub *big.Int, groups int) []byte {
	for i := groups - 1; i >= 0; i-- {
		var group byte
		for bit := 6; bit >= 0; bit-- {
			group = group<<1 | byte(sub.Bit(i*7+bit))
		}
		if i > 0 {
			group |= 0x80
		}
		contents = append(contents, group)
	}
	return contents
}

func stringContents(stringType UniversalType, value string) ([]byte, error) {
	if !stringType.IsString() || stringType == TypeBitString || stringType == TypeOctetString {
		return nil, valueErrorf("%s is not a character string type.", stringType)
	}
	if !utf8.ValidString(value) {
		return nil, valueErrorf("%s can't hold text that is not valid UTF-8.", stringType)
	}
	switch stringType {
	case TypeUTF8String:
		return []byte(value), nil
	case TypeBMPString:
		return bmpContents(value)
	case TypeUniversalString:
		contents := make([]byte, 0, len(value)*4)
		for _, character := range value {
			contents = append(contents, 0, byte(character>>16), byte(character>>8), byte(character))
		}
		return contents, nil
	case TypeNumericString:
		return oneOctet(stringType, value, func(ch rune) bool { return (ch >= '0' && ch <= '9') || ch == ' ' })
	case TypePrintableString:
		return oneOctet(stringType, value, isPrintable)
	case TypeIA5String:
		return oneOctet(stringType, value, func(ch rune) bool { return ch <= 0x7f })
	case TypeVisibleString, TypeUTCTime, TypeGeneralizedTime:
		return oneOctet(stringType, value, func(ch rune) bool { return ch >= 0x20 && ch <= 0x7e })
	}
	// T61String, VideotexString, GraphicString, GeneralString, ObjectDescriptor.
	return oneOctet(stringType, value, func(ch rune) bool { return ch <= 0xff })
}

// bmpContents gives the contents of a BMPString, which is UCS-2: no characters outside the Basic
// Multilingual Plane.
func bmpContents(value string) ([]byte, error) {
	contents := make([]byte, 0, len(value)*2)
	for _, character := range value {
		if character > 0xffff {
			return nil, valueErrorf("BMPString can't hold characters outside the Basic Multilingual Plane.")
		}
		contents = append(contents, byte(character>>8), byte(character))
	}
	return contents, nil
}

// isPrintable reports whether a character is one of PrintableString.
func isPrintable(ch rune) bool {
	return (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') ||
		(ch < 0x80 && strings.ContainsRune(" '()+,-./:=?", ch))
}

func oneOctet(stringType UniversalType, value string, allowed func(rune) bool) ([]byte, error) {
	contents := make([]byte, 0, len(value))
	for _, ch := range value {
		if !allowed(ch) {
			return nil, valueErrorf("Character '%c' (U+%04X) is not allowed in %s.", ch, ch, stringType)
		}
		contents = append(contents, byte(ch))
	}
	return contents, nil
}
