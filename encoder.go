package miniber

import (
	"sort"
)

// The size of the segments of a string in CER (X.690 9.2).
const cerSegmentSize = 1000

// Encode encodes nodes one after the other (e.g. the result of Decode) with BER, DER or CER
// (X.690).
//
// The encoder applies the structural rules of each rule set: length form, primitive or
// constructed strings, string segmentation, order of SET and SET OF components. It doesn't
// rewrite the contents of primitive nodes (e.g. a BOOLEAN 0x01 or a non-minimal INTEGER decoded
// from BER stay as they are): the functions that build nodes always produce canonical contents.
// Constructed nodes are encoded from their nodes; when they have none, their contents are written
// as they are. Rules that depend on the type (SET sorting, string forms) apply to universal nodes
// and to nodes built with Implicit; a decoded implicitly tagged node keeps its form, as its type
// is unknown. Nodes decoded with NoData are written as tag and declared length only.
//
// A node that could not be built gives its error; so does a tree deeper than MaxEncodingDepth.
func Encode(rules EncodingRules, nodes ...*Node) ([]byte, error) {
	e := encoder{rules: rules, out: make([]byte, 0, 256)}
	for _, node := range nodes {
		if err := e.write(node, 1); err != nil {
			return nil, err
		}
	}
	return e.out, nil
}

type encoder struct {
	rules EncodingRules
	out   []byte
}

func (e *encoder) write(node *Node, depth int) error {
	if node == nil {
		return valueErrorf("A node collection contains a nil node.")
	}
	if node.err != nil {
		return node.err
	}
	if depth > MaxEncodingDepth {
		return valueErrorf("Maximum encoding depth (%d) exceeded: the tree is too deep.", MaxEncodingDepth)
	}
	if node.noData {
		// NoData: only tag and length were in the data, so only those are written.
		e.writeIdentifier(node, node.constructed)
		if node.indefinite {
			e.out = append(e.out, 0x80)
		} else {
			e.writeHeaderLength(node, node.length)
		}
		return nil
	}
	if e.rules != BER && isUniversalString(node) {
		return e.writeCanonicalString(node)
	}
	if !node.constructed {
		e.writeHeader(node, false, len(node.contents))
		e.out = append(e.out, node.contents...)
		return nil
	}
	if e.rules == CER || (e.rules == BER && node.indefinite) {
		e.writeIdentifier(node, true)
		e.out = append(e.out, 0x80)
		if err := e.writeConstructedContents(node, depth, true); err != nil {
			return err
		}
		e.out = append(e.out, 0x00, 0x00)
		return nil
	}
	// The contents go straight into the output; the header, whose length octets depend on them,
	// is put in front afterwards. No buffer per node: the cost of a level is one move of its
	// contents, not a chain of copies.
	start := len(e.out)
	if err := e.writeConstructedContents(node, depth, false); err != nil {
		return err
	}
	var buffer [16]byte
	header := encoder{rules: e.rules, out: buffer[:0]}
	header.writeHeader(node, true, len(e.out)-start)
	size := len(header.out)
	e.out = append(e.out, header.out...)
	copy(e.out[start+size:], e.out[start:len(e.out)-size])
	copy(e.out[start:], header.out)
	return nil
}

// constructedContents gives the contents octets of a constructed node: the inner nodes encoded
// (SET components sorted for DER and CER), or the contents as they are if there are no inner
// nodes.
func constructedContents(node *Node, rules EncodingRules, depth int) ([]byte, error) {
	e := encoder{rules: rules, out: make([]byte, 0, 64)}
	if err := e.writeConstructedContents(node, depth, false); err != nil {
		return nil, err
	}
	return e.out, nil
}

// refuseEndOfContents refuses a node written as 00 00 inside an indefinite length: it would be
// read as the end of the contents (8.1.5).
func (e *encoder) refuseEndOfContents(start int) error {
	if len(e.out)-start >= 2 && e.out[start] == 0x00 && e.out[start+1] == 0x00 {
		return parseErrorf("A [UNIVERSAL 0] node without contents can't be written inside an indefinite length: its octets are the end-of-contents octets (8.1.5).")
	}
	return nil
}

func (e *encoder) writeConstructedContents(node *Node, depth int, indefinite bool) error {
	children, err := node.ReadNodes()
	if err != nil {
		return err
	}
	if children == nil {
		e.out = append(e.out, node.contents...)
		return nil
	}
	universal, known := node.effectiveType()
	if e.rules == BER || !known || universal != TypeSet {
		for _, child := range children.items {
			childStart := len(e.out)
			if err := e.write(child, depth+1); err != nil {
				return err
			}
			if indefinite {
				if err := e.refuseEndOfContents(childStart); err != nil {
					return err
				}
			}
		}
		return nil
	}
	// A SET: the encodings of its components are needed one by one, to put them in order.
	start := len(e.out)
	encodings := make([][]byte, 0, len(children.items))
	for _, child := range children.items {
		childStart := len(e.out)
		if err := e.write(child, depth+1); err != nil {
			return err
		}
		if indefinite {
			if err := e.refuseEndOfContents(childStart); err != nil {
				return err
			}
		}
		encodings = append(encodings, append([]byte(nil), e.out[childStart:]...))
	}
	e.out = e.out[:start]
	for _, encoding := range sortSet(node, children.items, encodings) {
		e.out = append(e.out, encoding...)
	}
	return nil
}

// writeCanonicalString writes a string as DER and CER want it: primitive (CER: in segments of
// 1000 octets when longer).
func (e *encoder) writeCanonicalString(node *Node) error {
	universal, _ := node.effectiveType()
	bitString := universal == TypeBitString
	var data []byte
	unusedBits := 0
	switch {
	case bitString:
		bits, err := node.ReadBitString()
		if err != nil {
			return err
		}
		data, unusedBits = bits.Bytes, bits.UnusedBits
	case node.constructed:
		octets, err := node.ReadOctetString()
		if err != nil {
			return err
		}
		data = octets
	default:
		data = node.contents
	}
	// Contents octets as a primitive string: a BIT STRING has the unused bits octet first.
	primitiveLength := len(data)
	if bitString {
		primitiveLength++
	}
	if e.rules == DER || primitiveLength <= cerSegmentSize {
		e.writeHeader(node, false, primitiveLength)
		if bitString {
			e.out = append(e.out, byte(unusedBits))
		}
		e.out = append(e.out, data...)
		return nil
	}
	// CER 9.2: constructed, indefinite length, segments of 1000 contents octets (for BIT STRING,
	// 999 data octets plus the unused bits octet). Segments are BIT STRINGs for a BIT STRING and
	// OCTET STRINGs for everything else, also under an implicit tag: character strings are
	// encoded as OCTET STRINGs (X.690 8.6.4, 8.7.3, 8.23.6).
	segmentType, chunk, extra := TypeOctetString, cerSegmentSize, 0
	if bitString {
		segmentType, chunk, extra = TypeBitString, cerSegmentSize-1, 1
	}
	e.writeIdentifier(node, true)
	e.out = append(e.out, 0x80)
	for offset := 0; offset < len(data); offset += chunk {
		size := min(chunk, len(data)-offset)
		last := offset+size >= len(data)
		e.out = append(e.out, byte(segmentType))
		e.out = appendLength(e.out, size+extra)
		if bitString {
			if last {
				e.out = append(e.out, byte(unusedBits))
			} else {
				e.out = append(e.out, 0)
			}
		}
		e.out = append(e.out, data[offset:offset+size]...)
	}
	e.out = append(e.out, 0x00, 0x00)
	return nil
}

func (e *encoder) writeHeader(node *Node, constructed bool, contentsLength int) {
	e.writeIdentifier(node, constructed)
	e.writeHeaderLength(node, contentsLength)
}

func (e *encoder) writeHeaderLength(node *Node, contentsLength int) {
	// BER keeps the original length octets when they still give the right length (e.g. those
	// that are not the shortest).
	if e.rules == BER && !node.indefinite {
		if original := node.LengthOctets(); definiteLengthValue(original) == contentsLength {
			e.out = append(e.out, original...)
			return
		}
	}
	e.out = appendLength(e.out, contentsLength)
}

func (e *encoder) writeIdentifier(node *Node, constructed bool) {
	// BER keeps the original identifier octets when they still match (e.g. a tag number that is
	// not in the shortest form).
	if e.rules == BER {
		if original := node.IdentifierOctets(); identifierMatches(original, node.class, int(node.tagNumber), constructed) {
			e.out = append(e.out, original...)
			return
		}
	}
	e.out = appendIdentifier(e.out, node.class, int(node.tagNumber), constructed)
}

// sortSet puts the components of a SET in tag order and those of a SET OF in the order of their
// encodings (X.690 10.3 and 11.6).
func sortSet(set *Node, children []*Node, encodings [][]byte) [][]byte {
	// A decoded node doesn't say whether it is a SET or a SET OF. If its components already are in
	// the order of their encodings, it is a valid SET OF (11.6): sorting it by tag would change
	// data that was right, e.g. a SET OF CHOICE, and break a signature over it.
	if set.decoded && !set.setOf {
		inEncodingOrder := true
		for i := 1; i < len(encodings) && inEncodingOrder; i++ {
			inEncodingOrder = compareEncodings(encodings[i-1], encodings[i]) <= 0
		}
		if inEncodingOrder {
			return encodings
		}
	}
	indexes := make([]int, len(encodings))
	for i := range indexes {
		indexes[i] = i
	}
	// Equal elements keep their order.
	sort.SliceStable(indexes, func(i, j int) bool {
		a, b := indexes[i], indexes[j]
		c := 0
		if !set.setOf {
			c = compareTags(children[a].Tag(), children[b].Tag())
		}
		if c == 0 {
			c = compareEncodings(encodings[a], encodings[b])
		}
		return c < 0
	})
	sorted := make([][]byte, len(encodings))
	for i, index := range indexes {
		sorted[i] = encodings[index]
	}
	return sorted
}

// compareEncodings compares octets as if the shorter ones were followed by zeros (X.690 11.6).
func compareEncodings(a, b []byte) int {
	common := min(len(a), len(b))
	for i := 0; i < common; i++ {
		if a[i] != b[i] {
			return int(a[i]) - int(b[i])
		}
	}
	longer, sign := a, 1
	if len(b) > len(a) {
		longer, sign = b, -1
	}
	for _, octet := range longer[common:] {
		if octet != 0 {
			return sign
		}
	}
	return 0
}

func isUniversalString(node *Node) bool {
	universal, known := node.effectiveType()
	return known && universal.IsString()
}

// ---------------------------------------------------------------
// Identifier and length octets (X.690 8.1.2 and 8.1.3).
// ---------------------------------------------------------------

// appendIdentifier appends the identifier octets of a tag, in the shortest form (8.1.2).
func appendIdentifier(out []byte, class Class, tagNumber int, constructed bool) []byte {
	first := byte(class) << 6
	if constructed {
		first |= 0b00100000
	}
	if tagNumber < 0b00011111 {
		return append(out, first|byte(tagNumber))
	}
	// 8.1.2.4: 0x1F, then the number in base 128, bit 8 set on all but the last octet.
	groups := 1
	for n := tagNumber >> 7; n > 0; n >>= 7 {
		groups++
	}
	out = append(out, first|0b00011111)
	for i := groups - 1; i >= 0; i-- {
		octet := byte(tagNumber>>(7*i)) & 0x7f
		if i > 0 {
			octet |= 0x80
		}
		out = append(out, octet)
	}
	return out
}

// appendLength appends definite length octets, in the shortest form (8.1.3.4 and 8.1.3.5).
func appendLength(out []byte, length int) []byte {
	if length < 0x80 {
		return append(out, byte(length))
	}
	count := 0
	for n := length; n > 0; n >>= 8 {
		count++
	}
	out = append(out, 0x80|byte(count))
	for i := count - 1; i >= 0; i-- {
		out = append(out, byte(length>>(8*i)))
	}
	return out
}

// definiteLengthValue gives the value of definite length octets, or -1 if they are not a valid
// definite length.
func definiteLengthValue(octets []byte) int {
	if len(octets) == 0 {
		return -1
	}
	first := octets[0]
	if first < 0x80 {
		if len(octets) == 1 {
			return int(first)
		}
		return -1
	}
	if first == 0x80 || first == 0xff || len(octets) != 1+int(first&0x7f) {
		return -1
	}
	var value int64
	for _, octet := range octets[1:] {
		value = value*256 + int64(octet)
		if value > 0x7fffffff {
			return -1
		}
	}
	return int(value)
}

// identifierMatches reports whether the identifier octets encode the given class, number and form.
func identifierMatches(octets []byte, class Class, tagNumber int, constructed bool) bool {
	if len(octets) == 0 {
		return false
	}
	first := octets[0]
	if Class(first>>6) != class || (first&0b00100000 != 0) != constructed {
		return false
	}
	if first&0b00011111 != 0b00011111 {
		return len(octets) == 1 && int(first&0b00011111) == tagNumber
	}
	var number int64
	for i, octet := range octets[1:] {
		number = number*128 + int64(octet&0x7f)
		if number > 0x7fffffff {
			return false
		}
		last := octet&0x80 == 0
		if last != (i == len(octets)-2) {
			return false
		}
	}
	return len(octets) > 1 && int(number) == tagNumber
}
