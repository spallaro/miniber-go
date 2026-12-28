package miniber

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// ---------------------------------------------------------------
// Readers of the contents of universal types (X.690 8.2 to 8.26).
// ---------------------------------------------------------------

// ReadBoolean reads a BOOLEAN (8.2): any octet that is not zero is true.
func (n *Node) ReadBoolean() (bool, error) {
	c, err := n.primitiveContents("BOOLEAN")
	if err != nil {
		return false, err
	}
	if len(c) != 1 {
		return false, n.errorf("BOOLEAN must have 1 content octet, found %d", len(c))
	}
	return c[0] != 0, nil
}

// ReadInteger reads an INTEGER (8.3), of any size.
func (n *Node) ReadInteger() (*big.Int, error) {
	c, err := n.primitiveContents("INTEGER")
	if err != nil {
		return nil, err
	}
	if len(c) == 0 {
		return nil, n.errorf("INTEGER must have at least 1 content octet")
	}
	value := new(big.Int).SetBytes(c)
	if c[0]&0x80 != 0 {
		value.Sub(value, new(big.Int).Lsh(big.NewInt(1), uint(8*len(c))))
	}
	return value, nil
}

// ReadInt32 reads an INTEGER (8.3) that must fit 32 bits with a sign.
func (n *Node) ReadInt32() (int32, error) {
	value, err := n.ReadInt64()
	if err != nil {
		return 0, err
	}
	if value < math.MinInt32 || value > math.MaxInt32 {
		return 0, n.errorf("INTEGER %d doesn't fit an Int32", value)
	}
	return int32(value), nil
}

// ReadInt64 reads an INTEGER (8.3) that must fit 64 bits with a sign.
func (n *Node) ReadInt64() (int64, error) {
	c, err := n.primitiveContents("INTEGER")
	if err != nil {
		return 0, err
	}
	if len(c) == 0 {
		return 0, n.errorf("INTEGER must have at least 1 content octet")
	}
	// Without the redundant sign octets BER allows.
	start := 0
	for start < len(c)-1 &&
		((c[start] == 0x00 && c[start+1]&0x80 == 0) || (c[start] == 0xff && c[start+1]&0x80 != 0)) {
		start++
	}
	// Checked before the value is made: a huge INTEGER is never converted nor formatted.
	if len(c)-start > 8 {
		return 0, n.errorf("INTEGER of %d octets doesn't fit an Int64", len(c)-start)
	}
	value := int64(int8(c[start]))
	for _, octet := range c[start+1:] {
		value = value<<8 | int64(octet)
	}
	return value, nil
}

// ReadEnumerated reads an ENUMERATED (8.4), encoded as an INTEGER.
func (n *Node) ReadEnumerated() (int, error) {
	value, err := n.ReadInt32()
	return int(value), err
}

// ReadNull reads a NULL (8.8): there must be no contents.
func (n *Node) ReadNull() error {
	c, err := n.primitiveContents("NULL")
	if err != nil {
		return err
	}
	if len(c) != 0 {
		return n.errorf("NULL must have no contents, found %d octets", len(c))
	}
	return nil
}

// ReadBitString reads a BIT STRING (8.6), primitive or constructed (the segments of BER).
func (n *Node) ReadBitString() (BitString, error) {
	if err := n.unusable(); err != nil {
		return BitString{}, err
	}
	if !n.constructed {
		c, err := n.primitiveContents("BIT STRING")
		if err != nil {
			return BitString{}, err
		}
		return bitStringSegment(c, n)
	}
	// 8.6.4: constructed form, segments that are primitive BIT STRINGs; only the last one may
	// have unused bits.
	segments, err := n.primitiveSegments(TypeBitString, TypeBitString, false)
	if err != nil {
		return BitString{}, err
	}
	var octets []byte
	unusedBits := 0
	for i, segment := range segments {
		bits, err := bitStringSegment(segment.contents, segment)
		if err != nil {
			return BitString{}, err
		}
		if bits.UnusedBits != 0 && i != len(segments)-1 {
			return BitString{}, segment.errorf("only the last segment of a constructed BIT STRING can have unused bits")
		}
		octets = append(octets, bits.Bytes...)
		unusedBits = bits.UnusedBits
	}
	if octets == nil {
		octets = []byte{}
	}
	return BitString{Bytes: octets, UnusedBits: unusedBits}, nil
}

func bitStringSegment(c []byte, node *Node) (BitString, error) {
	if len(c) == 0 {
		return BitString{}, node.errorf("BIT STRING must have at least the unused bits octet")
	}
	unusedBits := int(c[0])
	if unusedBits > 7 || (len(c) == 1 && unusedBits != 0) {
		return BitString{}, node.errorf("invalid BIT STRING unused bits: %d", unusedBits)
	}
	return BitString{Bytes: c[1:len(c):len(c)], UnusedBits: unusedBits}, nil
}

// ReadOctetString reads an OCTET STRING (8.7), primitive or constructed (the segments of BER,
// one after the other).
func (n *Node) ReadOctetString() ([]byte, error) {
	if err := n.unusable(); err != nil {
		return nil, err
	}
	universal, known := n.effectiveType()
	return n.segmentedContents(universal, known)
}

// ReadObjectIdentifier reads an OBJECT IDENTIFIER (8.19), in dotted notation (e.g.
// "1.2.840.113549").
func (n *Node) ReadObjectIdentifier() (string, error) {
	return n.readOID(false)
}

// ReadRelativeOID reads a RELATIVE-OID (8.20), in dotted notation (e.g. "8571.3.2").
func (n *Node) ReadRelativeOID() (string, error) {
	return n.readOID(true)
}

func (n *Node) readOID(relative bool) (string, error) {
	typeName := "OBJECT IDENTIFIER"
	if relative {
		typeName = "RELATIVE-OID"
	}
	c, err := n.primitiveContents(typeName)
	if err != nil {
		return "", err
	}
	if len(c) == 0 {
		return "", n.errorf("%s must have at least 1 content octet", typeName)
	}
	text := make([]byte, 0, len(c)*4)
	first := true
	for i := 0; i < len(c); {
		start := i
		i, err = n.subidentifierEnd(c, start, typeName)
		if err != nil {
			return "", err
		}
		if !first {
			text = append(text, '.')
		}
		// Up to 9 octets (63 bits) fit 64 bits; longer ones (e.g. 128-bit UUID arcs) don't.
		if i-start <= 9 {
			text = appendArcText(text, c[start:i], first && !relative)
		} else {
			text = appendLongArcText(text, c[start:i], first && !relative)
		}
		first = false
	}
	return string(text), nil
}

// subidentifierEnd gives the index after the subidentifier that starts at start, once checked.
func (n *Node) subidentifierEnd(c []byte, start int, typeName string) (int, error) {
	// 8.19.2: subidentifier, base 128, bit 8 set on all but the last octet, no leading 0x80.
	if c[start] == 0x80 {
		return 0, n.errorf("%s subidentifier with a leading 0x80 octet", typeName)
	}
	// The end of the subidentifier is found first, so its size is checked before it is read.
	i := start
	for i < len(c) && c[i]&0x80 != 0 {
		i++
	}
	if i >= len(c) {
		return 0, n.errorf("%s ends inside a subidentifier", typeName)
	}
	i++
	octets := i - start
	if octets > MaxOIDSubidentifierOctets {
		return 0, n.errorf("%s subidentifier of %d octets is too long (maximum %d)", typeName, octets, MaxOIDSubidentifierOctets)
	}
	return i, nil
}

// appendArcText appends the text of a subidentifier of up to 9 octets; firstTwoArcs says it holds two arcs.
func appendArcText(text, octets []byte, firstTwoArcs bool) []byte {
	var value uint64
	for _, octet := range octets {
		value = value<<7 | uint64(octet&0x7f)
	}
	if firstTwoArcs {
		// 8.19.4: the first subidentifier holds the first two arcs.
		arc := min(value/40, 2)
		text = append(text, '0'+byte(arc), '.')
		value -= arc * 40
	}
	return strconv.AppendUint(text, value, 10)
}

// appendLongArcText appends the text of a subidentifier of more than 9 octets, as appendArcText does.
func appendLongArcText(text, octets []byte, firstTwoArcs bool) []byte {
	value := new(big.Int)
	for _, octet := range octets {
		value.Lsh(value, 7).Or(value, big.NewInt(int64(octet&0x7f)))
	}
	if firstTwoArcs {
		text = append(text, '2', '.')
		value.Sub(value, big.NewInt(80))
	}
	return value.Append(text, 10)
}

// ReadString reads a character string, as the universal tag of the node says. For a string under
// another tag, use ReadStringAs.
func (n *Node) ReadString() (string, error) {
	if err := n.unusable(); err != nil {
		return "", err
	}
	if n.class != ClassUniversal {
		return "", n.errorf("%s is not a universal string type: use ReadStringAs", n.Tag())
	}
	return n.ReadStringAs(UniversalType(n.tagNumber))
}

// ReadStringAs reads a character string of the given universal string type, whatever the tag of
// the node: for the strings that are implicitly tagged.
//
// One-octet types (IA5String, PrintableString, VisibleString, NumericString, T61String,
// VideotexString, GraphicString, GeneralString, ObjectDescriptor, UTCTime, GeneralizedTime) are
// read octet by octet as ISO 8859-1; this is exact for the types based on ASCII and an
// approximation for T61String and VideotexString.
func (n *Node) ReadStringAs(stringType UniversalType) (string, error) {
	if err := n.unusable(); err != nil {
		return "", err
	}
	c, err := n.segmentedContents(stringType, true)
	if err != nil {
		return "", err
	}
	switch stringType {
	case TypeUTF8String:
		if !utf8.Valid(c) {
			return "", n.invalidString(stringType)
		}
		return string(c), nil
	case TypeBMPString:
		return n.readBMPString(c)
	case TypeUniversalString:
		return n.readUniversalString(c)
	case TypeNumericString, TypePrintableString, TypeIA5String, TypeVisibleString, TypeT61String,
		TypeVideotexString, TypeGraphicString, TypeGeneralString, TypeObjectDescriptor, TypeUTCTime,
		TypeGeneralizedTime:
		return latin1(c), nil
	}
	return "", n.errorf("%s is not a character string type", stringType)
}

// readBMPString reads the contents of a BMPString.
func (n *Node) readBMPString(c []byte) (string, error) {
	if len(c)%2 != 0 {
		return "", n.errorf("BMPString length must be a multiple of 2")
	}
	// UTF-16, big-endian: a surrogate without its pair is not text.
	units := make([]uint16, len(c)/2)
	for i := range units {
		units[i] = uint16(c[i*2])<<8 | uint16(c[i*2+1])
	}
	if !surrogatesArePaired(units) {
		return "", n.invalidString(TypeBMPString)
	}
	return string(utf16.Decode(units)), nil
}

// surrogatesArePaired reports whether every surrogate of the UTF-16 units is one of a pair.
func surrogatesArePaired(units []uint16) bool {
	for i := 0; i < len(units); i++ {
		unit := units[i]
		if unit >= 0xd800 && unit <= 0xdbff {
			if i+1 >= len(units) || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
				return false
			}
			i++
		} else if unit >= 0xdc00 && unit <= 0xdfff {
			return false
		}
	}
	return true
}

// readUniversalString reads the contents of a UniversalString.
func (n *Node) readUniversalString(c []byte) (string, error) {
	if len(c)%4 != 0 {
		return "", n.errorf("UniversalString length must be a multiple of 4")
	}
	// UTF-32, big-endian: only the characters of Unicode, and no surrogates.
	var text strings.Builder
	text.Grow(len(c) / 4)
	for i := 0; i < len(c); i += 4 {
		point := uint32(c[i])<<24 | uint32(c[i+1])<<16 | uint32(c[i+2])<<8 | uint32(c[i+3])
		if point > 0x10ffff || (point >= 0xd800 && point <= 0xdfff) {
			return "", n.invalidString(TypeUniversalString)
		}
		text.WriteRune(rune(point))
	}
	return text.String(), nil
}

func (n *Node) invalidString(stringType UniversalType) error {
	return parseErrorf("Invalid %s contents (offset %d).", stringType, n.offset)
}

// latin1 reads ISO 8859-1: every octet is the character with that code.
func latin1(c []byte) string {
	ascii := true
	for _, octet := range c {
		if octet >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return string(c)
	}
	var text strings.Builder
	text.Grow(len(c) + len(c)/2)
	for _, octet := range c {
		text.WriteRune(rune(octet))
	}
	return text.String()
}

// unusable gives the error of a node that has nothing to read: one that could not be built, or no
// node at all (what looking for a node gives when there is none).
func (n *Node) unusable() error {
	if n == nil {
		return errNoNode
	}
	return n.err
}

// primitiveContents gives the contents of a type that must be primitive.
func (n *Node) primitiveContents(typeName string) ([]byte, error) {
	if err := n.unusable(); err != nil {
		return nil, err
	}
	if n.constructed {
		return nil, n.errorf("%s must use the primitive encoding", typeName)
	}
	return n.contents, nil
}

// segmentedContents gives the contents of a string type: primitive, or constructed with primitive
// segments (8.7.3, 8.23.6).
func (n *Node) segmentedContents(stringType UniversalType, known bool) ([]byte, error) {
	if err := n.unusable(); err != nil {
		return nil, err
	}
	if !n.constructed {
		return n.contents, nil
	}
	segments, err := n.primitiveSegments(TypeOctetString, stringType, known)
	if err != nil {
		return nil, err
	}
	octets := []byte{}
	for _, segment := range segments {
		octets = append(octets, segment.contents...)
	}
	return octets, nil
}

// primitiveSegments gives the primitive segments of a constructed string, in order (segments can
// be one inside the other in BER).
//
// X.690 8.6.4, 8.7.3: the segments of a BIT STRING are BIT STRINGs, those of an OCTET STRING are
// OCTET STRINGs; character strings are encoded as OCTET STRINGs (8.23.6). Segments with the tag
// of the character string type itself are accepted too: some encoders write them. Anything else
// is not a segment.
func (n *Node) primitiveSegments(segmentType, stringType UniversalType, known bool) ([]*Node, error) {
	segmentTag := UniversalTag(segmentType)
	own := segmentTag
	named := segmentType
	if known {
		named = stringType
		if stringType != TypeBitString && stringType.IsString() {
			own = UniversalTag(stringType)
		}
	}
	inner, err := n.ReadNodes()
	if err != nil {
		return nil, err
	}
	var segments []*Node
	err = inner.walk(true, func(node *Node) (bool, error) {
		if tag := node.Tag(); tag != segmentTag && tag != own {
			return false, node.errorf("%s can't be a segment of a constructed %s", tag, named)
		}
		if !node.constructed {
			segments = append(segments, node)
		}
		return true, nil
	})
	return segments, err
}

// ---------------------------------------------------------------
// REAL values (X.690 8.5).
// ---------------------------------------------------------------

// ReadReal reads a REAL: the binary encodings in base 2, 8 and 16, the decimal ones (ISO 6093
// NR1, NR2 and NR3) and the special values (infinities, NaN, minus zero). Values with more
// precision or range than a float64 are rounded, to zero or to infinity at the extremes.
func (n *Node) ReadReal() (float64, error) {
	c, err := n.primitiveContents("REAL")
	if err != nil {
		return 0, err
	}
	if len(c) == 0 {
		return 0, nil // 8.5.2: plus zero
	}
	first := c[0]
	if first&0x80 != 0 {
		return n.binaryReal(c)
	}
	if first&0x40 != 0 {
		// 8.5.9: special values, in one octet.
		if len(c) != 1 {
			return 0, n.errorf("a special REAL value must have 1 content octet")
		}
		switch first {
		case 0x40:
			return math.Inf(1), nil
		case 0x41:
			return math.Inf(-1), nil
		case 0x42:
			return math.NaN(), nil
		case 0x43:
			return math.Copysign(0, -1), nil
		}
		return 0, n.errorf("invalid special REAL value 0x%02X", first)
	}
	// 8.5.8: decimal, a character string after the first octet (1, 2 or 3: the ISO 6093 form).
	if first < 1 || first > 3 {
		return 0, n.errorf("invalid decimal REAL form 0x%02X", first)
	}
	// ISO 6093 allows a comma as the decimal mark, and leading spaces. Nothing else is a number
	// here: no space after it, no name of an infinity.
	text := c[1:]
	for len(text) > 0 && text[0] == ' ' {
		text = text[1:]
	}
	if len(text) <= 400 {
		if value, ok := parseDecimal(strings.ReplaceAll(string(text), ",", ".")); ok {
			return value, nil
		}
	}
	return 0, n.errorf("invalid decimal REAL value")
}

// binaryReal reads the binary form (8.5.7): sign, base, scaling factor and exponent format in the
// first octet; then the exponent (two's complement) and the mantissa N (without a sign):
// S × N × 2^F × B^E.
func (n *Node) binaryReal(c []byte) (float64, error) {
	first := c[0]
	negative := first&0x40 != 0
	baseBits := realBaseBits(first)
	if baseBits == 0 {
		return 0, n.errorf("reserved REAL base")
	}
	scale := int64(first>>2) & 0x03
	exponent, pos, err := n.realExponent(c)
	if err != nil {
		return 0, err
	}
	mantissa, dropped := realMantissa(c[pos:])
	if mantissa == 0 {
		if negative {
			return math.Copysign(0, -1), nil
		}
		return 0, nil
	}
	value := scaleByPowerOfTwo(float64(mantissa), exponent*baseBits+scale+dropped)
	if negative {
		value = -value
	}
	return value, nil
}

// realBaseBits gives the bits of a digit of the base in the first octet of a binary REAL; 0 for
// the reserved base.
func realBaseBits(first byte) int64 {
	switch (first >> 4) & 0x03 {
	case 0:
		return 1 // base 2
	case 1:
		return 3 // base 8
	case 2:
		return 4 // base 16
	}
	return 0
}

// realExponent reads the exponent of a binary REAL, and gives the index of the mantissa after it.
func (n *Node) realExponent(c []byte) (exponent int64, pos int, err error) {
	pos = 1
	exponentLength := int(c[0]&0x03) + 1
	if exponentLength == 4 {
		if len(c) < 2 {
			return 0, 0, n.errorf("REAL ends before its exponent")
		}
		exponentLength = int(c[1])
		pos = 2
		if exponentLength == 0 {
			return 0, 0, n.errorf("REAL exponent of no octets")
		}
	}
	if len(c) < pos+exponentLength+1 {
		return 0, 0, n.errorf("REAL ends before its mantissa")
	}
	// An exponent beyond these bounds gives zero or infinity whatever the mantissa (which is
	// limited by the size of the data): no need for more than this.
	const limit = int64(1) << 40
	if c[pos]&0x80 != 0 {
		exponent = -1
	}
	for _, octet := range c[pos : pos+exponentLength] {
		exponent = exponent*256 + int64(octet)
		exponent = max(min(exponent, limit), -limit)
	}
	return exponent, pos + exponentLength, nil
}

// realMantissa gives the 64 most significant bits of a mantissa, and the bits dropped after them.
func realMantissa(octets []byte) (mantissa uint64, dropped int64) {
	// The mantissa, big-endian; only its 64 most significant bits matter for a float64.
	start := 0
	for start < len(octets)-1 && octets[start] == 0 {
		start++
	}
	for _, octet := range octets[start:] {
		if mantissa>>56 == 0 {
			mantissa = mantissa<<8 | uint64(octet)
		} else {
			dropped += 8
		}
	}
	return mantissa, dropped
}

func scaleByPowerOfTwo(value float64, power int64) float64 {
	// In steps, so that the value in between doesn't overflow early.
	if power > 4000 {
		return math.Inf(1)
	}
	if power < -4000 {
		return 0
	}
	for power > 500 {
		value *= math.Ldexp(1, 500)
		power -= 500
	}
	for power < -500 {
		value *= math.Ldexp(1, -500)
		power += 500
	}
	return value * math.Ldexp(1, int(power))
}

// parseDecimal reads a decimal number of ISO 6093 (NR1, NR2, NR3): a sign, digits with a point
// somewhere, an exponent.
func parseDecimal(text string) (float64, bool) {
	if !isDecimal(text) {
		return 0, false
	}
	// A value out of range comes back as zero or as an infinity, with an error that says so.
	value, _ := strconv.ParseFloat(text, 64)
	return value, true
}

// isDecimal reports whether the text is a sign, digits with a point somewhere among them, and an
// exponent; the digits are the only part that must be there.
func isDecimal(text string) bool {
	pos := skipSign(text, 0)
	end := skipDigits(text, pos)
	digits := end - pos
	pos = end
	if pos < len(text) && text[pos] == '.' {
		end = skipDigits(text, pos+1)
		digits += end - pos - 1
		pos = end
	}
	if digits == 0 {
		return false
	}
	if pos < len(text) && (text[pos] == 'e' || text[pos] == 'E') {
		pos = skipSign(text, pos+1)
		end = skipDigits(text, pos)
		if end == pos {
			return false
		}
		pos = end
	}
	return pos == len(text)
}

// skipSign gives the index after the sign at pos, or pos when there is none.
func skipSign(text string, pos int) int {
	if pos < len(text) && (text[pos] == '+' || text[pos] == '-') {
		return pos + 1
	}
	return pos
}

// skipDigits gives the index after the decimal digits that start at pos.
func skipDigits(text string, pos int) int {
	for pos < len(text) && text[pos] >= '0' && text[pos] <= '9' {
		pos++
	}
	return pos
}
