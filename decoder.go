package miniber

import (
	"bytes"
	"sync"
)

// Decode reads the nodes of BER data (which DER and CER data is), with the default limits: a
// nesting depth of DefaultMaxDepth, and any number of nodes.
//
// The data is copied once, so the nodes don't depend on it afterwards (unless NoCopy says not
// to). Data that is not valid gives a *ParseError; data that ends before a node does gives
// ErrUnexpectedEnd, which is one.
func Decode(data []byte, options DecodeOptions) (*Nodes, error) {
	return Decoder{Options: options}.Decode(data)
}

// Decoder decodes data with limits of its own. The zero value decodes as Decode does.
type Decoder struct {
	Options DecodeOptions
	// MaxDepth is the nesting depth accepted; 0 is DefaultMaxDepth.
	MaxDepth int
	// MaxNodes is the number of nodes accepted, at all depths together; 0 is NoNodeLimit.
	MaxNodes int
}

// limits gives the limits of the decoder, with the defaults for those not given.
func (d Decoder) limits() (maxDepth, maxNodes int) {
	maxDepth, maxNodes = d.MaxDepth, d.MaxNodes
	if maxDepth == 0 {
		maxDepth = DefaultMaxDepth
	}
	if maxNodes == 0 {
		maxNodes = NoNodeLimit
	}
	return maxDepth, maxNodes
}

// Decode reads the nodes of the data, as the function Decode does.
func (d Decoder) Decode(data []byte) (*Nodes, error) {
	maxDepth, maxNodes := d.limits()
	return readNodes(data, 0, d.Options, maxDepth, maxNodes)
}

// DecodeContents reads the contents of a node as nodes, with the options and the limits of the
// decoder: some types carry a whole encoding in a primitive value, e.g. the OCTET STRING of an
// X.509 extension. The node itself is not changed.
//
// The limits count from the contents: the nodes they are made of are at depth 1, and none has
// been read. The limits of the decoding the node came from are not known here: give them again.
// Contents that are not valid nodes, or are beyond the limits, give a *ParseError.
func (d Decoder) DecodeContents(node *Node) (*Nodes, error) {
	if err := node.unusable(); err != nil {
		return nil, err
	}
	maxDepth, maxNodes := d.limits()
	// The contents of a decoded node are read where they are, without copying them again; those
	// of a node that was built never change.
	return readNodes(node.contents, node.offset+len(node.header), d.Options|NoCopy, maxDepth, maxNodes)
}

// The reader of TLV nodes (X.690 8.1).
//
// The data is copied once: nested nodes are read on that copy, and the contents of a node are a
// part of it.
type reader struct {
	data []byte
	// With Lazy: what a node at each depth keeps to have its inner nodes read later.
	levels []*lazyLevel
	// With Lazy: held while the inner nodes of a node are read, as the reader is one for all the
	// nodes of a decoding and they can be asked for by several goroutines.
	mu         sync.Mutex
	lazy       bool
	noData     bool
	strict     bool
	rules      EncodingRules
	baseOffset int
	maxDepth   int
	maxNodes   int
	nodeCount  int
	pos        int
	// With NoData and the strict rules: the indefinite lengths met, whose end-of-contents octets
	// are to come.
	openIndefinite int
}

// lazyLevel reads the inner nodes of the nodes at a depth, decoded with Lazy.
type lazyLevel struct {
	r     *reader
	depth int
}

// readNodes reads all the nodes of the data; baseOffset is the offset of data[0] on the original
// data.
func readNodes(data []byte, baseOffset int, options DecodeOptions, maxDepth, maxNodes int) (*Nodes, error) {
	nodeCount := 0
	return readNodesAt(data, baseOffset, options, maxDepth, maxNodes, 1, &nodeCount)
}

// readNodesAt reads all the nodes of data that can be the contents of a node already read: the
// limits are those of the whole. depth is the nesting level of the nodes read: 1, or one more
// than the node they are in. nodeCount is the number of nodes read so far, and is left with those
// read here.
func readNodesAt(data []byte, baseOffset int, options DecodeOptions, maxDepth, maxNodes, depth int, nodeCount *int) (*Nodes, error) {
	if maxDepth < 1 {
		return nil, valueErrorf("Maximum depth must be at least 1.")
	}
	if maxNodes < 1 {
		return nil, valueErrorf("Maximum number of nodes must be at least 1.")
	}
	// Options that can't be together are refused also on empty data.
	rules, strict, err := rulesFromOptions(options)
	if err != nil {
		return nil, err
	}
	nodes := &Nodes{}
	if len(data) == 0 {
		return nodes, nil
	}
	if depth > maxDepth {
		return nil, limitErrorf("Maximum nesting depth (%d) exceeded (offset %d).", maxDepth, baseOffset)
	}
	if options&NoCopy == 0 {
		// One copy of the data, so nodes don't depend on the caller's slice.
		data = bytes.Clone(data)
	}
	r := &reader{
		data:       data,
		baseOffset: baseOffset,
		noData:     options&NoData != 0,
		lazy:       options&Lazy != 0,
		strict:     strict,
		rules:      rules,
		maxDepth:   maxDepth,
		maxNodes:   maxNodes,
		nodeCount:  *nodeCount,
	}
	if err := r.readAll(len(data), depth, nodes); err != nil {
		return nil, err
	}
	*nodeCount = r.nodeCount
	return nodes, nil
}

func (r *reader) levelAt(depth int) *lazyLevel {
	for len(r.levels) < depth {
		r.levels = append(r.levels, &lazyLevel{r: r, depth: len(r.levels) + 1})
	}
	return r.levels[depth-1]
}

// readInner reads the inner nodes of a node, the first time they are asked for. The reader may be
// in the middle of other nodes (a check of the strict rules that needs the inner nodes): it goes
// on from where it was.
func (l *lazyLevel) readInner(node *Node) (*Nodes, error) {
	r := l.r
	pos, nodeCount := r.pos, r.nodeCount
	from := node.offset - r.baseOffset + len(node.header)
	children := &Nodes{}
	r.pos = from
	err := r.readAll(from+node.length, l.depth+1, children)
	r.pos = pos
	if err != nil {
		r.nodeCount = nodeCount
		return nil, err
	}
	return children, nil
}

// readAll reads all the nodes up to end.
func (r *reader) readAll(end, depth int, nodes *Nodes) error {
	for r.pos < end {
		node, err := r.readNode(end, depth)
		if err != nil {
			return err
		}
		nodes.items = append(nodes.items, node)
	}
	return nil
}

// readNode reads one node at the current position, moving past it.
func (r *reader) readNode(end, depth int) (*Node, error) {
	data := r.data
	if r.nodeCount >= r.maxNodes {
		return nil, limitErrorf("Maximum number of nodes (%d) exceeded (offset %d).", r.maxNodes, r.baseOffset+r.pos)
	}
	r.nodeCount++
	node := &Node{offset: r.baseOffset + r.pos, decoded: true, implicitBase: -1}
	headerStart := r.pos
	if err := r.readIdentifier(end, node); err != nil {
		return nil, err
	}
	node.idCount = int32(r.pos - headerStart)
	if err := r.readLength(end, node); err != nil {
		return nil, err
	}
	node.header = data[headerStart:r.pos:r.pos]
	if r.strict {
		if err := checkHeader(node, r.rules); err != nil {
			return nil, err
		}
	}
	if r.noData {
		return r.finishWithoutData(node)
	}
	if node.constructed && depth >= r.maxDepth && (node.indefinite || node.length > 0) {
		return nil, limitErrorf("Maximum nesting depth (%d) exceeded (offset %d).", r.maxDepth, node.offset)
	}
	if node.indefinite {
		return r.readIndefinite(end, depth, node)
	}
	return r.readDefinite(end, depth, node)
}

// finishWithoutData completes a node of data that holds tags and lengths alone.
func (r *reader) finishWithoutData(node *Node) (*Node, error) {
	// The data holds tags and lengths alone: nothing to pass over.
	node.contents = []byte{}
	node.noData = true
	if !r.strict {
		return node, nil
	}
	// What identifier and length octets say by themselves.
	if node.indefinite && !node.constructed {
		return nil, parseErrorf("Indefinite length is not allowed for a primitive encoding (offset %d).", node.offset)
	}
	if err := checkWithoutContents(node, r.rules, &r.openIndefinite); err != nil {
		return nil, err
	}
	return node, nil
}

// readIndefinite reads the contents of a node of indefinite length, and its end-of-contents octets.
func (r *reader) readIndefinite(end, depth int, node *Node) (*Node, error) {
	data := r.data
	contentsStart := r.pos
	// 8.1.3.2 a): indefinite form only for constructed encodings.
	if !node.constructed {
		return nil, parseErrorf("Indefinite length is not allowed for a primitive encoding (offset %d).", node.offset)
	}
	// 8.1.5: contents are nodes one after the other, ended by the end-of-contents octets (00 00).
	children := &Nodes{}
	for {
		if r.pos >= end {
			return nil, ErrUnexpectedEnd
		}
		if data[r.pos] == 0x00 && r.pos+1 < end && data[r.pos+1] == 0x00 {
			break
		}
		child, err := r.readNode(end, depth+1)
		if err != nil {
			return nil, err
		}
		children.items = append(children.items, child)
	}
	node.length = r.pos - contentsStart
	node.contents = data[contentsStart:r.pos:r.pos]
	if len(children.items) > 0 {
		node.inner = children
	}
	// The end-of-contents octets.
	r.pos += 2
	return r.checked(node)
}

// readDefinite reads the contents of a node of definite length.
func (r *reader) readDefinite(end, depth int, node *Node) (*Node, error) {
	if node.length > end-r.pos {
		return nil, ErrUnexpectedEnd
	}
	contentsEnd := r.pos + node.length
	node.contents = r.data[r.pos:contentsEnd:contentsEnd]
	if node.constructed && node.length > 0 {
		if r.lazy {
			// Read when the inner nodes are asked for: by the caller, or by a check of the strict
			// rules that needs them (the order of a SET, the segments of a string).
			node.lazy.Store(r.levelAt(depth))
		} else {
			children := &Nodes{}
			if err := r.readAll(contentsEnd, depth+1, children); err != nil {
				return nil, err
			}
			node.inner = children
		}
	}
	r.pos = contentsEnd
	return r.checked(node)
}

// checked gives a complete node, after the checks of the strict rules on its contents.
func (r *reader) checked(node *Node) (*Node, error) {
	if r.strict {
		if err := checkContents(node, r.rules, r.data, r.baseOffset); err != nil {
			return nil, err
		}
	}
	return node, nil
}

// readIdentifier reads the identifier octets (8.1.2).
func (r *reader) readIdentifier(end int, node *Node) error {
	// The first octet holds:
	// - bits 1 to 5: the tag number (0x1F: the number is in the octets that follow);
	// - bit 6: the form (primitive or constructed);
	// - bits 7 and 8: the class.
	first, err := r.readByte(end)
	if err != nil {
		return err
	}
	node.constructed = first&0b00100000 != 0
	node.class = Class(first >> 6)
	node.tagNumber = int32(first & 0b00011111)
	if node.tagNumber != 0b00011111 {
		return nil
	}
	// 8.1.2.4.2: the octets that follow, base 128, bit 8 set on all but the last one.
	var tagNumber int32
	for {
		b, err := r.readByte(end)
		if err != nil {
			return err
		}
		if tagNumber > NoNodeLimit>>7 {
			return parseErrorf("Tag number too large (offset %d).", node.offset)
		}
		tagNumber = tagNumber*128 + int32(b&0b01111111)
		if b&0b10000000 == 0 {
			break
		}
	}
	node.tagNumber = tagNumber
	return nil
}

// readLength reads the length octets (8.1.3).
func (r *reader) readLength(end int, node *Node) error {
	first, err := r.readByte(end)
	if err != nil {
		return err
	}
	if first < 0b10000000 {
		// 8.1.3.4: short form.
		node.length = int(first)
		return nil
	}
	if first == 0b10000000 {
		// 8.1.3.6: indefinite form. The length is known once the end-of-contents octets are found.
		node.indefinite = true
		node.length = 0
		return nil
	}
	if first == 0xff {
		// 8.1.3.5 c): reserved value.
		return parseErrorf("Invalid length octet 0xFF (offset %d).", node.offset)
	}
	// 8.1.3.5: long form.
	count := int(first & 0b01111111)
	var length int64
	for i := 0; i < count; i++ {
		b, err := r.readByte(end)
		if err != nil {
			return err
		}
		length = length*256 + int64(b)
		// Leading zero octets are allowed in BER, so the value is checked, not the number of octets.
		if length > 0x7fffffff {
			return parseErrorf("Length too large (offset %d).", node.offset)
		}
	}
	node.length = int(length)
	return nil
}

func (r *reader) readByte(end int) (byte, error) {
	if r.pos >= end {
		return 0, ErrUnexpectedEnd
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}
