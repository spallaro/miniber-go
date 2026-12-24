package miniber

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync/atomic"
)

// Node is a value of the data: tag, length and contents, and the nodes inside it if it is
// constructed.
//
// Nodes come from the decoder and from the functions that build them (NewNode, NewSequence...),
// and don't change afterwards: what they say about themselves is always consistent. The octets
// they give (Contents, IdentifierOctets, LengthOctets) are those the node holds: they are not to
// be changed.
//
// The readers (ReadInteger, ReadString...) don't check the tag of the node, so they work on
// implicitly tagged values too; contents that are not valid give a *ParseError. They accept a nil
// node, for which they give an error: the node a search didn't find can be read without a check
// of its own. The other methods accept a nil node too: it has no tag, no contents and no nodes,
// and what is built from it is a node that holds the error.
//
// The functions that build nodes always return a node, so that they can be written one inside the
// other. A value that can't be a node gives a node that holds the error: Err tells it, every node
// built with that node holds it too, and encoding returns it.
type Node struct {
	// Identifier and length octets, one after the other: for a decoded node, where they are in
	// the decoded data.
	header []byte
	// Contents octets: for a decoded node, where they are in the decoded data.
	contents []byte
	inner    *Nodes
	// For a node decoded with Lazy whose inner nodes have not been read yet: what reads them (the
	// same for all the nodes of a decoding that are at the same depth). It is set to nil after
	// inner is, so that a goroutine that finds nil finds the inner nodes.
	lazy atomic.Pointer[lazyLevel]
	err  error

	offset    int
	length    int
	tagNumber int32
	idCount   int32
	class     Class

	constructed bool
	indefinite  bool
	noData      bool
	setOf       bool
	decoded     bool
	// The universal type an implicitly tagged node was made from; -1 if there is none.
	implicitBase int8
}

// TagNumber is the tag number (X.690 8.1.2).
func (n *Node) TagNumber() int {
	if n == nil {
		return 0
	}
	return int(n.tagNumber)
}

// Class is the class of the tag (X.690 8.1.2).
func (n *Node) Class() Class {
	if n == nil {
		return ClassUniversal
	}
	return n.class
}

// Tag is the tag of the node: class and number.
func (n *Node) Tag() Tag {
	if n == nil {
		return Tag{}
	}
	return Tag{n.class, int(n.tagNumber)}
}

// ContentType says whether the encoding is primitive or constructed (X.690 8.1.2).
func (n *Node) ContentType() ContentType {
	if n != nil && n.constructed {
		return Constructed
	}
	return Primitive
}

// IsConstructed reports whether the encoding is constructed.
func (n *Node) IsConstructed() bool { return n != nil && n.constructed }

// Nodes gives the inner nodes: nil for a primitive node, and for a constructed node without
// contents. All the methods of *Nodes accept nil, so n.Nodes().At(0) is nil when there is none.
//
// A node decoded with Lazy reads its inner nodes the first time they are asked for. If they are
// not valid Nodes gives nil: ReadNodes tells the error.
func (n *Node) Nodes() *Nodes {
	if n == nil {
		return nil
	}
	nodes, _ := n.ReadNodes()
	return nodes
}

// ReadNodes gives the inner nodes, as Nodes does, and the error of reading them: a node decoded
// with Lazy reads its inner nodes the first time they are asked for, and that is when contents
// that are not valid give the error that decoding the data without the option gives. Nothing is
// kept of contents that are not valid: asking again gives the error again.
func (n *Node) ReadNodes() (*Nodes, error) {
	if n == nil {
		return nil, nil
	}
	level := n.lazy.Load()
	if level == nil {
		return n.inner, nil
	}
	// The nodes of a decoding are read by one reader, one goroutine at a time: every goroutine
	// is given the same inner nodes.
	level.r.mu.Lock()
	defer level.r.mu.Unlock()
	return n.readLazy()
}

// readLazy is ReadNodes for the reader itself, which has the lock already or is decoding nodes
// that nothing else has yet.
func (n *Node) readLazy() (*Nodes, error) {
	level := n.lazy.Load()
	if level == nil {
		return n.inner, nil
	}
	read, err := level.readInner(n)
	if err != nil {
		return nil, err
	}
	n.inner = read
	n.lazy.Store(nil)
	return read, nil
}

// Offset is the position of the node (its first identifier octet) in the decoded data.
func (n *Node) Offset() int {
	if n == nil {
		return 0
	}
	return n.offset
}

// Length is the length of the contents (X.690 8.1.3).
func (n *Node) Length() int {
	if n == nil {
		return 0
	}
	return n.length
}

// IndefiniteLength reports whether the length was encoded in the indefinite form (first length
// octet 0x80, X.690 8.1.3.6). Length is then the length of the contents, without the
// end-of-contents octets.
func (n *Node) IndefiniteLength() bool { return n != nil && n.indefinite }

// IdentifierOctets gives the identifier octets (X.690 8.1.2), as they were in the data.
func (n *Node) IdentifierOctets() []byte {
	if n == nil {
		return nil
	}
	return n.header[:n.idCount:n.idCount]
}

// LengthOctets gives the length octets (X.690 8.1.3), as they were in the data.
func (n *Node) LengthOctets() []byte {
	if n == nil {
		return nil
	}
	return n.header[n.idCount:]
}

// Contents gives the contents octets (X.690 8.1.4). For a decoded node they are a part of the
// decoded data, not a copy.
func (n *Node) Contents() []byte {
	if n == nil {
		return nil
	}
	return n.contents
}

// Err is the error of a node that could not be built; nil for every other node, and for no node.
func (n *Node) Err() error {
	if n == nil {
		return nil
	}
	return n.err
}

// String describes the node: 0x10 (30): Class=Universal, ContentType=Constructed, Length=3.
func (n *Node) String() string {
	if n == nil {
		return "no node"
	}
	return fmt.Sprintf("0x%02X (%s): Class=%s, ContentType=%s, Length=%d",
		n.tagNumber, hexOf(n.IdentifierOctets()), n.class, n.ContentType(), n.length)
}

// TryParseSubNodes tries to read the contents as nodes: some types carry a whole encoding in a
// primitive value, e.g. the OCTET STRING of an X.509 extension. The node itself is not changed.
// It gives the nodes found in the contents; false if the contents are not valid nodes (or the
// options are not valid). The limits are the default ones: Decoder.DecodeContents reads the
// contents with limits of its own, and gives the error.
func (n *Node) TryParseSubNodes(options DecodeOptions) (*Nodes, bool) {
	nodes, err := Decoder{Options: options}.DecodeContents(n)
	if err != nil {
		return nil, false
	}
	return nodes, true
}

// Encode encodes the node with the given rules.
func (n *Node) Encode(rules EncodingRules) ([]byte, error) {
	return Encode(rules, n)
}

// effectiveType is the universal type whose encoding rules apply to this node: its own tag if
// universal, otherwise the type it was implicitly tagged from (if known).
func (n *Node) effectiveType() (UniversalType, bool) {
	if n.class == ClassUniversal {
		return UniversalType(n.tagNumber), true
	}
	if n.implicitBase >= 0 {
		return UniversalType(n.implicitBase), true
	}
	return 0, false
}

// errorf is a *ParseError of this node: the message with a capital letter, and the offset.
func (n *Node) errorf(format string, args ...any) error {
	return n.wrapf(nil, format, args...)
}

func (n *Node) wrapf(cause error, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if msg != "" && msg[0] >= 'a' && msg[0] <= 'z' {
		msg = string(msg[0]-('a'-'A')) + msg[1:]
	}
	return &ParseError{msg: fmt.Sprintf("%s (offset %d).", msg, n.offset), cause: cause}
}

// isParseError reports whether the error is one of data that is not valid.
func isParseError(err error) bool {
	var parse *ParseError
	return errors.As(err, &parse)
}

// hexOf gives octets as "30 0A".
func hexOf(octets []byte) string {
	var text strings.Builder
	for i, b := range octets {
		if i > 0 {
			text.WriteByte(' ')
		}
		fmt.Fprintf(&text, "%02X", b)
	}
	return text.String()
}

// maxQuoted is the number of characters of a text of the data, or of a value, that a message
// quotes: who writes the data doesn't choose the size of the errors.
const maxQuoted = 64

// shortText gives a text for a message: its first characters, and "..." if there are more. The
// characters are counted as UTF-16 units, as the other MiniBer libraries count them: one that
// takes two units is not cut in half.
func shortText(text string) string {
	if len(text) <= maxQuoted {
		return text
	}
	units := 0
	for i, r := range text {
		size := 1
		if r > 0xffff {
			size = 2
		}
		if units+size > maxQuoted {
			return text[:i] + "..."
		}
		units += size
	}
	return text
}

// shortNumber gives a number for a message: its first digits, and "..." if there are more. A
// number of thousands of bits is told by its size: writing its digits takes time that is not
// linear.
func shortNumber(number *big.Int) string {
	if number.BitLen() > 4096 {
		return fmt.Sprintf("an INTEGER of %d octets", number.BitLen()/8+1)
	}
	return shortText(number.String())
}

// forMessage gives a text of the data for a message: its first characters, those that are not
// printable replaced.
func forMessage(text []byte) string {
	const limit = 40
	var ret strings.Builder
	ret.WriteByte('"')
	for i := 0; i < len(text) && i < limit; i++ {
		if c := text[i]; c >= 0x20 && c <= 0x7e && c != '"' {
			ret.WriteByte(c)
		} else {
			ret.WriteByte('?')
		}
	}
	ret.WriteByte('"')
	if len(text) > limit {
		fmt.Fprintf(&ret, "... (%d characters)", len(text))
	}
	return ret.String()
}
