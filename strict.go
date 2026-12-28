package miniber

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Checks of the DER (X.690 10 and 11) and CER (X.690 9 and 11) restrictions, used by RequireDER
// and RequireCER.
//
// The BER rules that the lenient decoder doesn't enforce (short form for small tag numbers, form
// of the universal types, BOOLEAN/INTEGER/NULL lengths) are checked here as well, since DER and
// CER data must first of all be valid BER.

// rulesFromOptions gives the rules the options require; false for lenient decoding.
func rulesFromOptions(options DecodeOptions) (EncodingRules, bool, error) {
	der := options&RequireDER != 0
	cer := options&RequireCER != 0
	switch {
	case der && cer:
		return BER, false, valueErrorf("RequireDER and RequireCER can't be used together.")
	case der:
		return DER, true, nil
	case cer:
		return CER, true, nil
	}
	return BER, false, nil
}

func fail(node *Node, rules EncodingRules, format string, args ...any) error {
	return parseErrorf("Not valid %s: %s (offset %d).", strings.ToUpper(rules.String()), fmt.Sprintf(format, args...), node.offset)
}

// checkHeader checks identifier and length octets.
func checkHeader(node *Node, rules EncodingRules) error {
	if node.idCount > 1 {
		if node.tagNumber < 0b00011111 {
			return fail(node, rules, "tag numbers below 31 must use a single identifier octet (8.1.2.2)")
		}
		if node.header[1] == 0x80 {
			return fail(node, rules, "the tag number has a leading 0x80 octet (8.1.2.4.2 c)")
		}
	}
	if node.indefinite {
		if rules == DER {
			return fail(node, rules, "lengths must use the definite form (10.1)")
		}
		return nil
	}
	if rules == CER && node.constructed {
		return fail(node, rules, "constructed encodings must use the indefinite length form (9.1)")
	}
	if length := node.LengthOctets(); len(length) > 1 && (node.length < 0x80 || length[1] == 0) {
		clause := "9.1"
		if rules == DER {
			clause = "10.1"
		}
		return fail(node, rules, "the length must use the minimum number of octets (%s)", clause)
	}
	return nil
}

// checkContents checks the contents of a complete node (its inner nodes already checked). data is
// the decoded data, baseOffset the offset of data[0] on the original data.
func checkContents(node *Node, rules EncodingRules, data []byte, baseOffset int) error {
	if node.class != ClassUniversal {
		// Without the schema, the type of a tagged node is unknown.
		return nil
	}
	universal := UniversalType(node.tagNumber)
	switch universal {
	case TypeBoolean:
		if err := mustBePrimitive(node, rules, "8.2.1"); err != nil {
			return err
		}
		if node.length != 1 {
			return fail(node, rules, "BOOLEAN must have one contents octet (8.2.1)")
		}
		if b := node.contents[0]; b != 0x00 && b != 0xff {
			return fail(node, rules, "BOOLEAN TRUE must be 0xFF, found 0x%02X (11.1)", b)
		}
	case TypeInteger, TypeEnumerated:
		if err := mustBePrimitive(node, rules, "8.3.1"); err != nil {
			return err
		}
		return checkInteger(node, rules)
	case TypeNull:
		if err := mustBePrimitive(node, rules, "8.8.1"); err != nil {
			return err
		}
		if node.length != 0 {
			return fail(node, rules, "NULL must have no contents (8.8.2)")
		}
	case TypeObjectIdentifier:
		if err := mustBePrimitive(node, rules, "8.19.1"); err != nil {
			return err
		}
		// No empty, truncated or 0x80-padded subidentifiers (8.19.2).
		_, err := node.ReadObjectIdentifier()
		return err
	case TypeRelativeOID:
		if err := mustBePrimitive(node, rules, "8.20.1"); err != nil {
			return err
		}
		_, err := node.ReadRelativeOID()
		return err
	case TypeReal:
		if err := mustBePrimitive(node, rules, "8.5.1"); err != nil {
			return err
		}
		return checkReal(node, rules)
	case TypeEndOfContents:
		// The reader takes the end-of-contents of indefinite lengths: any other is out of place.
		return fail(node, rules, "end-of-contents octets out of an indefinite-length encoding (8.1.5)")
	case TypeSequence:
		return mustBeConstructed(node, rules, "8.9.1")
	case TypeSet:
		if err := mustBeConstructed(node, rules, "8.11.1"); err != nil {
			return err
		}
		return checkSetOrder(node, rules, data, baseOffset)
	case TypeUTCTime:
		if err := checkString(node, rules, universal); err != nil {
			return err
		}
		return checkUTCTime(node, rules)
	case TypeGeneralizedTime:
		if err := checkString(node, rules, universal); err != nil {
			return err
		}
		return checkGeneralizedTime(node, rules)
	case TypeExternal:
		return mustBeConstructed(node, rules, "8.18.1")
	case TypeEmbeddedPDV:
		return mustBeConstructed(node, rules, "8.17.1")
	case TypeCharacterString:
		return mustBeConstructed(node, rules, "8.24.1")
	case TypeTime, TypeDate, TypeTimeOfDay, TypeDateTime, TypeDuration:
		if err := mustBePrimitive(node, rules, "8.26"); err != nil {
			return err
		}
		return checkTimeText(node, rules, universal, node.contents)
	case TypeOIDIRI, TypeRelativeOIDIRI:
		clause, text := "8.21", "8.21.1"
		if universal == TypeRelativeOIDIRI {
			clause, text = "8.22", "8.22.1"
		}
		if err := mustBePrimitive(node, rules, text); err != nil {
			return err
		}
		// UTF-8 text (8.21, 8.22). The value itself is not read.
		if !utf8.Valid(node.contents) {
			return fail(node, rules, "the contents are not a valid %s (X.690 %s)", universal, clause)
		}
	default:
		if !universal.IsString() {
			return notAssigned(node, rules)
		}
		if err := checkString(node, rules, universal); err != nil {
			return err
		}
		return checkCharacters(node, rules, universal)
	}
	return nil
}

func notAssigned(node *Node, rules EncodingRules) error {
	return fail(node, rules, "universal tag number %d is not assigned (X.680, table 1)", node.tagNumber)
}

// checkTimeText checks X.690 8.26: TIME, DATE, TIME-OF-DAY, DATE-TIME and DURATION are the
// characters of their value notation, which are visible ones and never none. The value itself is
// not read.
func checkTimeText(node *Node, rules EncodingRules, universal UniversalType, contents []byte) error {
	valid := len(contents) > 0
	for _, b := range contents {
		valid = valid && b >= 0x21 && b <= 0x7e
	}
	if !valid {
		return fail(node, rules, "the contents are not a valid %s (X.690 8.26)", universal)
	}
	return nil
}

// checkWithoutContents checks, with NoData, what identifier and length octets say by themselves,
// as when the contents are there: the form of the universal types, the lengths that are fixed or
// can't be zero, end-of-contents octets out of place. open counts the indefinite lengths that
// wait for their end-of-contents octets.
func checkWithoutContents(node *Node, rules EncodingRules, open *int) error {
	if node.indefinite && node.constructed {
		*open++
	}
	if node.class != ClassUniversal {
		return nil
	}
	universal := UniversalType(node.tagNumber)
	switch universal {
	case TypeBoolean, TypeInteger, TypeEnumerated, TypeNull, TypeTime, TypeDate, TypeTimeOfDay,
		TypeDateTime, TypeDuration:
		return checkLengthAlone(node, rules, universal)
	case TypeObjectIdentifier, TypeRelativeOID:
		return checkOIDLength(node, rules, universal)
	case TypeReal:
		return mustBePrimitive(node, rules, "8.5.1")
	case TypeEndOfContents:
		// The two octets 00 00 that end an indefinite length; anything else is out of place.
		if node.constructed || node.indefinite || node.length != 0 || len(node.header) != 2 || *open == 0 {
			return fail(node, rules, "end-of-contents octets out of an indefinite-length encoding (8.1.5)")
		}
		*open--
	case TypeSequence:
		return mustBeConstructed(node, rules, "8.9.1")
	case TypeSet:
		return mustBeConstructed(node, rules, "8.11.1")
	case TypeExternal:
		return mustBeConstructed(node, rules, "8.18.1")
	case TypeEmbeddedPDV:
		return mustBeConstructed(node, rules, "8.17.1")
	case TypeCharacterString:
		return mustBeConstructed(node, rules, "8.24.1")
	case TypeOIDIRI:
		return mustBePrimitive(node, rules, "8.21.1")
	case TypeRelativeOIDIRI:
		return mustBePrimitive(node, rules, "8.22.1")
	default:
		return checkStringWithoutContents(node, rules, universal)
	}
	return nil
}

// checkLengthAlone checks, with NoData, the form and the length of the primitive types whose
// length is fixed or can't be zero.
func checkLengthAlone(node *Node, rules EncodingRules, universal UniversalType) error {
	switch universal {
	case TypeBoolean:
		if err := mustBePrimitive(node, rules, "8.2.1"); err != nil {
			return err
		}
		if node.length != 1 {
			return fail(node, rules, "BOOLEAN must have one contents octet (8.2.1)")
		}
	case TypeInteger, TypeEnumerated:
		if err := mustBePrimitive(node, rules, "8.3.1"); err != nil {
			return err
		}
		if node.length == 0 {
			return fail(node, rules, "INTEGER must have at least one contents octet (8.3.1)")
		}
	case TypeNull:
		if err := mustBePrimitive(node, rules, "8.8.1"); err != nil {
			return err
		}
		if node.length != 0 {
			return fail(node, rules, "NULL must have no contents (8.8.2)")
		}
	default:
		// The time types.
		if err := mustBePrimitive(node, rules, "8.26"); err != nil {
			return err
		}
		if node.length == 0 {
			return checkTimeText(node, rules, universal, nil)
		}
	}
	return nil
}

// checkOIDLength checks, with NoData, the form and the length of an OBJECT IDENTIFIER or a
// RELATIVE-OID.
func checkOIDLength(node *Node, rules EncodingRules, universal UniversalType) error {
	clause, name := "8.19.1", "OBJECT IDENTIFIER"
	if universal == TypeRelativeOID {
		clause, name = "8.20.1", "RELATIVE-OID"
	}
	if err := mustBePrimitive(node, rules, clause); err != nil {
		return err
	}
	if node.length == 0 {
		// The error of a value without contents.
		return node.errorf("%s must have at least 1 content octet", name)
	}
	return nil
}

// checkStringWithoutContents checks, with NoData, the form and the length of a string; a
// universal type that is not one is not assigned.
func checkStringWithoutContents(node *Node, rules EncodingRules, universal UniversalType) error {
	if !universal.IsString() {
		return notAssigned(node, rules)
	}
	if node.constructed {
		if rules == DER {
			return fail(node, rules, "strings must use the primitive form (10.2)")
		}
		return nil // CER: the segments are not there to be counted
	}
	if rules == CER && node.length > cerSegmentSize {
		return fail(node, rules, "strings longer than 1000 octets must be constructed (9.2)")
	}
	if universal == TypeBitString && node.length == 0 {
		return fail(node, rules, "BIT STRING must have the unused bits octet (8.6.2)")
	}
	return nil
}

// checkReal checks X.690 11.3: a binary REAL uses base 2, no scaling factor, an odd mantissa and
// the exponent in the fewest octets; a decimal one is written in one way alone (11.3.2).
func checkReal(node *Node, rules EncodingRules) error {
	c := node.contents
	if len(c) == 0 {
		return nil // zero
	}
	first := c[0]
	if first&0x80 == 0 {
		return checkDecimalOrSpecialReal(node, rules)
	}
	if first&0x30 != 0 {
		return fail(node, rules, "a binary REAL must use base 2 (11.3.1)")
	}
	if first&0x0c != 0 {
		return fail(node, rules, "a binary REAL must not use a scaling factor (11.3.1)")
	}
	// The octets are all there.
	if _, err := node.ReadReal(); err != nil {
		return err
	}
	format := int(first & 0x03)
	exponentStart, exponentLength := 1, format+1
	if format == 3 {
		exponentStart, exponentLength = 2, int(c[1])
	}
	// 8.5.7.4: one, two or three exponent octets have their own formats; the fourth only for more.
	minimalFormat := format != 3 || exponentLength > 3
	minimalExponent := exponentLength == 1 ||
		!((c[exponentStart] == 0x00 && c[exponentStart+1]&0x80 == 0) ||
			(c[exponentStart] == 0xff && c[exponentStart+1]&0x80 != 0))
	if !minimalFormat || !minimalExponent {
		return fail(node, rules, "the exponent of a REAL must use the minimum number of octets (11.3.1)")
	}
	if c[exponentStart+exponentLength] == 0x00 || c[len(c)-1]&0x01 == 0 {
		return fail(node, rules, "the mantissa of a REAL must be odd, without leading zero octets (11.3.1)")
	}
	return nil
}

// checkDecimalOrSpecialReal checks a REAL that is not binary: a decimal one (11.3.2) or a special value.
func checkDecimalOrSpecialReal(node *Node, rules EncodingRules) error {
	c := node.contents
	first := c[0]
	if first&0x40 == 0 && first != 0x03 {
		return fail(node, rules, "a decimal REAL must use the NR3 form (11.3.2)")
	}
	if first&0x40 == 0 && !isCanonicalDecimal(c) {
		return fail(node, rules, `a decimal REAL must be written as mantissa, ".E" and exponent, with no digit, sign or space that can be left out (11.3.2)`)
	}
	// Special values are one octet, checked when the value is read.
	_, err := node.ReadReal()
	return err
}

// isCanonicalDecimal reports X.690 11.3.2: after the first octet, [-] digits ".E" exponent. The
// mantissa has no leading zeros and doesn't end with 0 (zero is a REAL without contents); the
// exponent is "+0", or [-] digits without leading zeros.
func isCanonicalDecimal(c []byte) bool {
	isDigit := func(index int) bool { return index < len(c) && c[index] >= '0' && c[index] <= '9' }
	pos := 1
	if pos < len(c) && c[pos] == '-' {
		pos++
	}
	mantissa := pos
	for isDigit(pos) {
		pos++
	}
	if pos == mantissa || c[mantissa] == '0' || c[pos-1] == '0' {
		return false
	}
	if pos+1 >= len(c) || c[pos] != '.' || c[pos+1] != 'E' {
		return false
	}
	pos += 2
	if len(c)-pos == 2 && c[pos] == '+' && c[pos+1] == '0' {
		return true
	}
	if pos < len(c) && c[pos] == '-' {
		pos++
	}
	exponent := pos
	for isDigit(pos) {
		pos++
	}
	return pos == len(c) && pos > exponent && c[exponent] != '0'
}

func checkInteger(node *Node, rules EncodingRules) error {
	c := node.contents
	if len(c) == 0 {
		return fail(node, rules, "INTEGER must have at least one contents octet (8.3.1)")
	}
	if len(c) > 1 && ((c[0] == 0x00 && c[1]&0x80 == 0) || (c[0] == 0xff && c[1]&0x80 != 0)) {
		return fail(node, rules, "INTEGER must use the minimum number of octets (8.3.2)")
	}
	return nil
}

// checkString checks strings: primitive in DER; in CER primitive up to 1000 octets, otherwise in
// segments of 1000 octets.
func checkString(node *Node, rules EncodingRules, universal UniversalType) error {
	bitString := universal == TypeBitString
	if !node.constructed {
		if rules == CER && node.length > cerSegmentSize {
			return fail(node, rules, "strings longer than 1000 octets must be constructed (9.2)")
		}
		if bitString {
			return checkUnusedBits(node, rules, node.contents)
		}
		return nil
	}
	if rules == DER {
		return fail(node, rules, "strings must use the primitive form (10.2)")
	}
	inner, err := node.readLazy()
	if err != nil {
		return err
	}
	count := inner.Len()
	total, err := checkSegments(inner, rules, universal)
	if err != nil {
		return err
	}
	if total <= cerSegmentSize {
		return fail(node, rules, "strings of up to 1000 octets must be primitive (9.2)")
	}
	emptyLength := 0
	if bitString {
		emptyLength = 1
	}
	if last := inner.items[count-1]; last.length == emptyLength {
		// The same value without this segment is the one way to write it.
		return fail(last, rules, "the last segment must not be empty (9.2)")
	}
	return nil
}

// checkSegments checks the segments of a constructed string in CER, and gives the octets of the
// string they make (with the unused bits octet, for a BIT STRING).
func checkSegments(inner *Nodes, rules EncodingRules, universal UniversalType) (int, error) {
	// CER 9.2: primitive segments, 1000 octets each but the last. They are BIT STRINGs for a
	// BIT STRING and OCTET STRINGs for the other types (8.6.4, 8.7.3, 8.23.6).
	bitString := universal == TypeBitString
	segmentType := TypeOctetString
	total := 0
	if bitString {
		segmentType = TypeBitString
		total = 1
	}
	count := inner.Len()
	for i := 0; i < count; i++ {
		segment := inner.items[i]
		last := i == count-1
		if segment.constructed || segment.class != ClassUniversal || UniversalType(segment.tagNumber) != segmentType {
			return 0, fail(segment, rules, "segments of a constructed %s must be primitive %s (9.2)", universal, segmentType)
		}
		if !last && segment.length != cerSegmentSize {
			return 0, fail(segment, rules, "every segment but the last must have 1000 contents octets, found %d (9.2)", segment.length)
		}
		if !bitString {
			total += segment.length
			continue
		}
		if err := checkBitSegment(segment, rules, last); err != nil {
			return 0, err
		}
		total += len(segment.contents) - 1
	}
	return total, nil
}

// checkBitSegment checks the unused bits of a segment of a constructed BIT STRING in CER.
func checkBitSegment(segment *Node, rules EncodingRules, last bool) error {
	c := segment.contents
	if len(c) == 0 || (!last && c[0] != 0) {
		return fail(segment, rules, "only the last BIT STRING segment can have unused bits (8.6.4)")
	}
	if last {
		return checkUnusedBits(segment, rules, c)
	}
	return nil
}

// checkCharacters checks the characters of the string types with a fixed character set (X.680
// 41, X.690 8.23). Not a rule of DER or CER alone, but data asked to be strictly valid must not
// carry characters its type can't hold. The other string types (T61String, GeneralString...)
// depend on escape sequences and are not checked.
func checkCharacters(node *Node, rules EncodingRules, universal UniversalType) error {
	var allowed func(ch rune) bool
	switch universal {
	case TypeUTF8String, TypeUniversalString:
		// The reader refuses encodings that are not valid.
	case TypeBMPString:
		// A character outside the Basic Multilingual Plane is written as two surrogates.
		allowed = func(ch rune) bool { return ch <= 0xffff }
	case TypeNumericString:
		allowed = func(ch rune) bool { return (ch >= '0' && ch <= '9') || ch == ' ' }
	case TypePrintableString:
		allowed = isPrintable
	case TypeIA5String:
		allowed = func(ch rune) bool { return ch <= 0x7f }
	case TypeVisibleString:
		allowed = func(ch rune) bool { return ch >= 0x20 && ch <= 0x7e }
	default:
		return nil
	}
	text, err := node.ReadStringAs(universal)
	if err != nil {
		if isParseError(err) {
			return fail(node, rules, "the contents are not a valid %s (X.690 8.23)", universal)
		}
		return err
	}
	if allowed == nil {
		return nil
	}
	for _, ch := range text {
		if !allowed(ch) {
			if ch > 0xffff {
				// The first of the two surrogates the character is written as.
				ch = 0xd800 + (ch-0x10000)>>10
			}
			return fail(node, rules, "character 0x%02X is not allowed in %s (X.680 41)", ch, universal)
		}
	}
	return nil
}

// checkUnusedBits checks 11.2.1: the unused bits of a BIT STRING are zero.
func checkUnusedBits(node *Node, rules EncodingRules, contents []byte) error {
	if len(contents) == 0 {
		return fail(node, rules, "BIT STRING must have the unused bits octet (8.6.2)")
	}
	unused := contents[0]
	if unused > 7 || (len(contents) == 1 && unused != 0) {
		return fail(node, rules, "invalid number of unused bits: %d (8.6.2)", unused)
	}
	if unused > 0 && contents[len(contents)-1]&(1<<unused-1) != 0 {
		return fail(node, rules, "the unused bits of a BIT STRING must be zero (11.2.1)")
	}
	return nil
}

// checkUTCTime checks 11.8: YYMMDDHHMMSSZ.
func checkUTCTime(node *Node, rules EncodingRules) error {
	text, err := node.segmentedContents(TypeUTCTime, true)
	if err != nil {
		return err
	}
	if len(text) != 13 || text[12] != 'Z' || !allDigits(text[:12]) {
		return fail(node, rules, "UTCTime must be YYMMDDHHMMSSZ, found %s (11.8)", forMessage(text))
	}
	// The date itself must be valid.
	_, err = node.ReadUTCTime()
	return err
}

// checkGeneralizedTime checks 11.7: YYYYMMDDHHMMSS[.f]Z, the fraction with a '.' and without
// zeros at its end.
func checkGeneralizedTime(node *Node, rules EncodingRules) error {
	text, err := node.segmentedContents(TypeGeneralizedTime, true)
	if err != nil {
		return err
	}
	valid := len(text) >= 15 && text[len(text)-1] == 'Z' && allDigits(text[:14])
	if valid && len(text) > 15 {
		// ".digits" before the Z, at least one digit, the last one not zero.
		valid = text[14] == '.' && len(text) > 16 && allDigits(text[15:len(text)-1]) && text[len(text)-2] != '0'
	}
	if !valid {
		return fail(node, rules, "GeneralizedTime must be YYYYMMDDHHMMSS[.f]Z without trailing zeros, found %s (11.7)", forMessage(text))
	}
	// The date itself must be valid.
	_, err = node.ReadGeneralizedTime()
	return err
}

// checkSetOrder checks 10.3 and 11.6: SET components in tag order, or SET OF components in the
// order of their encodings. Without the schema SET and SET OF look the same, so either order is
// accepted.
func checkSetOrder(node *Node, rules EncodingRules, data []byte, baseOffset int) error {
	inner, err := node.readLazy()
	if err != nil {
		return err
	}
	if inner.Len() < 2 {
		return nil
	}
	children := inner.items
	// The octets of a decoded node, as found in the data.
	raw := func(child *Node) []byte {
		start := child.offset - baseOffset
		length := len(child.header) + child.length
		if child.indefinite {
			length += 2
		}
		return data[start : start+length]
	}
	byTag, byEncoding := true, true
	for i := 1; i < len(children) && (byTag || byEncoding); i++ {
		tagOrder := compareTags(children[i-1].Tag(), children[i].Tag())
		encodingOrder := compareEncodings(raw(children[i-1]), raw(children[i]))
		if tagOrder > 0 || (tagOrder == 0 && encodingOrder > 0) {
			byTag = false
		}
		if encodingOrder > 0 {
			byEncoding = false
		}
	}
	if !byTag && !byEncoding {
		return fail(node, rules, "SET components must be in tag order, SET OF components in encoding order (10.3, 11.6)")
	}
	return nil
}

func mustBePrimitive(node *Node, rules EncodingRules, clause string) error {
	if node.constructed {
		return fail(node, rules, "%s must use the primitive form (%s)", UniversalType(node.tagNumber), clause)
	}
	return nil
}

func mustBeConstructed(node *Node, rules EncodingRules, clause string) error {
	if !node.constructed {
		return fail(node, rules, "%s must use the constructed form (%s)", UniversalType(node.tagNumber), clause)
	}
	return nil
}

func allDigits(text []byte) bool {
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
