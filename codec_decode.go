package miniber

import (
	"fmt"
	"math/big"
	"strings"
	"time"
)

// maxContainedDepth: contents constraints inside contents constraints, the levels the data can
// ask for.
const maxContainedDepth = 16

// childrenOf gives the inner nodes. Those of a node decoded with Lazy are read now: contents that
// are not valid stop the decoding with their error, as they do without the option.
func childrenOf(n *Node) []*Node {
	nodes, err := n.ReadNodes()
	if err != nil {
		panic(err)
	}
	if nodes != nil {
		return nodes.Slice()
	}
	return nil
}

// guardRead stops with the error of a read, with the path before it.
func guardRead(path string, err error) {
	if err == nil {
		return
	}
	if isParseError(err) {
		panic(&ParseError{msg: path + ": " + err.Error(), cause: err})
	}
	panic(err)
}

// catchParse runs a function, and gives the error of data that is not valid it stopped with.
func catchParse(run func()) (failure *ParseError) {
	defer func() {
		if r := recover(); r != nil {
			if parse, ok := r.(*ParseError); ok {
				failure = parse
				return
			}
			panic(r)
		}
	}()
	run()
	return nil
}

// decodeFrame is a SEQUENCE or SET being decoded, with the components decoded so far.
type decodeFrame struct {
	typ    *Type
	fields []*Element
}

type valueReader struct {
	schema           *Schema
	strict           EncodingRules
	isStrict         bool
	definedBy        map[string]*Type
	checkConstraints bool
	containedDepth   int
	// The SEQUENCE and SET values being decoded, the innermost last.
	frames []*decodeFrame
	// The components whose DEFAULT value is being read, the innermost last.
	defaulting []*Component
	// The limits of the call, and the nodes read so far: they hold for the nodes read from the
	// contents of a string as well (CONTAINING).
	maxDepth, maxNodes, nodeCount int
	// The nesting level of the node given to decode: 1 for the outermost.
	depth int
}

// at says the nesting level of the node decoded next.
func (d *valueReader) at(depth int) *valueReader {
	d.depth = depth
	return d
}

func (d *valueReader) decode(position *Type, node *Node, name, path string) *Element {
	element := d.decodeValue(position, node, name, path)
	if element.Kind() == KindOctetString || element.Kind() == KindBitString {
		if contained := containedOf(position); contained != nil {
			if tableOf(contained) != nil {
				element.containedType = contained // found with another component: see resolveTables
			} else if plainContained(position) != nil {
				d.decodeContained(element, contained, path)
			}
		}
	}
	return element
}

// decodeContained: OCTET STRING (CONTAINING Type), BIT STRING (CONTAINING Type), the value encoded
// in the string. Contents that are not a value of the type are an error only when the constraints
// are checked; otherwise the string is left as it is.
func (d *valueReader) decodeContained(element *Element, t *Type, path string) {
	contents, ok := containedBytes(element)
	if !ok || element.node == nil {
		return
	}
	if d.containedDepth >= maxContainedDepth {
		if d.checkConstraints {
			panic(decodeError(path, fmt.Sprintf("contents constraints nested more than %d levels", maxContainedDepth), element.node))
		}
		return
	}
	d.containedDepth++
	failure := catchParse(func() { d.readContained(element, contents, t, path) })
	d.containedDepth--
	if failure != nil {
		d.containedFailed(element, t, path, failure)
	}
}

// containedBytes gives the bytes a string holds a value in; false if it is not a string, or is a
// BIT STRING with unused bits.
func containedBytes(element *Element) ([]byte, bool) {
	switch value := element.value.(type) {
	case []byte:
		return value, true
	case BitString:
		return value.Bytes, value.UnusedBits == 0
	}
	return nil, false
}

// strictOptions gives the options that ask the reader for the encoding rules being required.
func (d *valueReader) strictOptions() DecodeOptions {
	if d.isStrict && d.strict == DER {
		return RequireDER
	}
	if d.isStrict && d.strict == CER {
		return RequireCER
	}
	return 0
}

// readContained decodes the one value of the type that the contents of a string hold.
func (d *valueReader) readContained(element *Element, contents []byte, t *Type, path string) {
	// The nodes in the contents are one level inside the string, and count with the others.
	nodes, err := readNodesAt(contents, 0, d.strictOptions(), d.maxDepth, d.maxNodes, element.depth+1, &d.nodeCount)
	if err != nil {
		if parse, ok := err.(*ParseError); ok {
			panic(parse)
		}
		panic(&ParseError{msg: err.Error(), cause: err})
	}
	if nodes.Len() != 1 {
		panic(decodeError(path, fmt.Sprintf("the contents must be one value of %v, found %d", t, nodes.Len()), element.node))
	}
	element.definedValue = d.at(element.depth+1).decode(t, nodes.At(0), element.name, path)
}

// containedFailed: contents that are not a value of the type. An error when the constraints are
// checked, or the limits of the call are passed; otherwise the string is left as it is.
func (d *valueReader) containedFailed(element *Element, t *Type, path string, failure *ParseError) {
	switch {
	case isLimitError(failure):
		// Beyond the limits of the call: an error of the data in every mode.
		if strings.HasPrefix(failure.msg, path) {
			panic(failure)
		}
		panic(&ParseError{msg: path + ": " + failure.msg, cause: failure})
	case !d.checkConstraints:
		element.definedValue = nil
	case strings.HasPrefix(failure.msg, path):
		panic(failure)
	default:
		panic(decodeError(path, fmt.Sprintf("the contents are not a value of %v: %s", t, withoutDotsAtEnd(failure.msg)), element.node))
	}
}

// resolveTables: table constraints, the values whose type the object set gives, for the value of
// another component of the same SEQUENCE or SET.
func (d *valueReader) resolveTables(fields []*Element, path string) {
	for _, field := range fields {
		if field.definedValue != nil || field.node == nil {
			continue
		}
		switch {
		case field.Kind() == KindOpenType:
			d.resolveOpen(field, path)
		case field.containedType != nil:
			if t := d.fromTable(tableOf(field.containedType), field, path); t != nil {
				d.decodeContained(field, t, path+"."+field.name)
			}
		case isOfKind(field.Kind()):
			d.resolveItems(field, path)
		}
	}
}

// resolveOpen decodes an open type component with the type its object set gives.
func (d *valueReader) resolveOpen(field *Element, path string) {
	open := tableOf(field.typ)
	if open == nil {
		return
	}
	if t := d.fromTable(open, field, path); t != nil {
		d.decodeOpen(field, t, path+"."+field.name)
	}
}

// resolveItems decodes the items of values SET OF ATTRIBUTE.&Type({Set}{@type}) with the type the
// object set gives.
func (d *valueReader) resolveItems(field *Element, path string) {
	open := tableOf(field.definition.ElementType)
	if open == nil {
		return
	}
	itemType := d.fromTable(open, field, path)
	if itemType == nil {
		return
	}
	for i, item := range field.items {
		d.decodeOpen(item, itemType, fmt.Sprintf("%s.%s[%d]", path, field.name, i))
	}
}

func setName(set *ObjectSet) string {
	if set.Name != "" {
		return set.Name
	}
	return set.String()
}

func (d *valueReader) fromTable(open *Type, field *Element, path string) *Type {
	found, unknown := typeFromTable(open, d.identify)
	if unknown && d.checkConstraints {
		names := make([]string, len(open.atComponents))
		for i, reference := range open.atComponents {
			names[i] = reference.String()
		}
		panic(decodeError(path+"."+field.name, fmt.Sprintf("the value of %s is not of an object of the set %s",
			strings.Join(names, ", "), setName(open.ObjectSet)), field.node))
	}
	return found
}

// identify gives an identifying component among the values decoded so far: of the innermost
// SEQUENCE or SET ("@.a"), of one further out ("@..a"), or the nearest that has it ("@a").
func (d *valueReader) identify(reference *atReference) identified {
	first := len(d.frames) - 1
	last := 0
	if reference.levels >= 1 {
		first = len(d.frames) - reference.levels
		last = first
	}
	for i := first; i >= last && i >= 0; i-- {
		element := fieldNamed(d.frames[i].fields, reference.path[0])
		for k := 1; k < len(reference.path) && element != nil; k++ {
			element = element.Field(reference.path[k])
		}
		if element != nil {
			return identified{element, element.typ}
		}
	}
	return identified{}
}

// fieldNamed gives the first of the elements that has the name; nil if none has it.
func fieldNamed(fields []*Element, name string) *Element {
	for _, f := range fields {
		if f.name == name {
			return f
		}
	}
	return nil
}

// decodeOpen decodes an open type, with the type found for it. A value that is not of the type is
// an error only when the constraints are checked; otherwise it stays a node.
func (d *valueReader) decodeOpen(element *Element, t *Type, path string) {
	value, ok := element.value.(*Node)
	if !ok || element.definedValue != nil {
		return
	}
	failure := catchParse(func() { element.definedValue = d.at(element.depth).decode(t, value, element.name, path) })
	if failure != nil {
		if d.checkConstraints || isLimitError(failure) {
			panic(failure)
		}
		element.definedValue = nil
	}
}

// tagWalk is where the decoder is on the way from a position to the definition of its type,
// through the tags written at the position and at the references behind it.
type tagWalk struct {
	n       *Node // the node the next type is read from
	level   int   // of n: one more at every explicit tag
	matched bool  // the outermost tag of the next level was replaced by an implicit tag
}

// throughTag checks the tag of a type against the node, and goes inside an explicit tag.
func (w *tagWalk) throughTag(t *Type, path string) {
	tag := *t.Tag
	if !w.matched && w.n.Tag() != tag {
		panic(decodeError(path, fmt.Sprintf("expected %v, found %v", tag, w.n.Tag()), w.n))
	}
	if t.TagMode != ExplicitMode {
		w.matched = true
		return
	}
	inner, err := w.n.ReadNodes()
	if err != nil {
		panic(err)
	}
	if !w.n.IsConstructed() || inner.Len() != 1 {
		panic(decodeError(path, fmt.Sprintf("the explicit tag %v must hold exactly one value", tag), w.n))
	}
	w.n = inner.At(0)
	w.level++
	w.matched = false
}

// withRange adds a type whose value range is checked in strict decoding.
func (d *valueReader) withRange(ranges []*Type, t *Type) []*Type {
	if t.hasValueRange && d.isStrict {
		return append(ranges, t)
	}
	return ranges
}

// withConstraint adds a type whose constraint is checked with CheckConstraints.
func (d *valueReader) withConstraint(constrained []*Type, t *Type) []*Type {
	if d.checkConstraints && t.Constraint != "" {
		return append(constrained, t)
	}
	return constrained
}

func (d *valueReader) decodeValue(position *Type, node *Node, name, path string) *Element {
	// Tags of the position and of the references behind it, outermost first.
	walk := tagWalk{n: node, level: d.depth}
	var ranges []*Type      // value ranges written at the position or at a reference behind it
	var constrained []*Type // the same, for CheckConstraints
	t := position
	for guard := 0; ; guard++ {
		if guard > 1000 {
			panic(decodeError(path, "references loop", node))
		}
		if t == nil {
			// Import from a module that was not given.
			unresolved := newElement(name, position, nil, node)
			unresolved.value = walk.n
			return unresolved
		}
		ranges = d.withRange(ranges, t)
		constrained = d.withConstraint(constrained, t)
		if t.Tag != nil {
			walk.throughTag(t, path)
		}
		if t.Kind != KindReference {
			break
		}
		t = t.Target
	}
	definition, n := t, walk.n
	element := newElement(name, position, definition, node)
	element.depth = walk.level
	switch definition.Kind {
	case KindChoice:
		d.decodeChoice(element, definition, n, path)
	case KindAny, KindOpenType:
		element.value = n
		return element
	default:
		d.decodeUniversal(element, n, walk.matched, ranges, path)
	}
	d.checkAgainstConstraints(constrained, element, path, n)
	return element
}

// decodeUniversal decodes a value of a type that is not a CHOICE or an open type, from the node
// that holds it: its tag and its form are checked first.
func (d *valueReader) decodeUniversal(element *Element, n *Node, matched bool, ranges []*Type, path string) {
	position, definition := element.typ, element.definition
	universal := definition.UniversalType
	known := universal != NoUniversalType
	if !matched && known && n.Tag() != UniversalTag(universal) {
		panic(decodeError(path, fmt.Sprintf("expected %v (%v), found %v", UniversalTag(universal), definition, n.Tag()), n))
	}
	constructedKind := definition.Kind == KindSequence || definition.Kind == KindSet || isOfKind(definition.Kind)
	if matched && d.isStrict && known && !constructedKind {
		// The decoder couldn't check an implicitly tagged value: check it as its base type.
		base := n.Implicit(UniversalTag(universal))
		guardRead(path, base.Err())
		guardRead(path, checkContents(base, d.strict, nil, 0))
	}
	if constructedKind && !n.IsConstructed() {
		// X.690 8.9.1, 8.10.1, 8.11.1, 8.12.1: always constructed, in every encoding rule.
		panic(decodeError(path, fmt.Sprintf("%v must use the constructed form", definition), n))
	}
	switch definition.Kind {
	case KindSequence:
		d.decodeSequence(element, definition, n, path)
	case KindSet:
		d.decodeSet(element, definition, n, path)
	case KindSequenceOf, KindSetOf:
		d.decodeOf(element, definition, n, path)
	default:
		guardRead(path, readPrimitive(element, definition, n))
		checkEnumerated(definition, element, path, n)
		d.checkValueRanges(ranges, definition, element, path, n)
		d.checkNamedBits(position, definition, element, path, n)
	}
}

// checkValueRanges: strict decoding, an INTEGER must be within its value range constraints (X.680
// 51.4). Like the character sets, not a rule of DER or CER alone, but checked when strictly valid
// data is asked for.
func (d *valueReader) checkValueRanges(ranges []*Type, t *Type, element *Element, path string, n *Node) {
	value, ok := element.value.(*big.Int)
	if ranges == nil || !d.isStrict || t.Kind != KindInteger || !ok {
		return
	}
	for _, r := range ranges {
		if r.rangeMinimum != nil && value.Cmp(r.rangeMinimum) < 0 || r.rangeMaximum != nil && value.Cmp(r.rangeMaximum) > 0 {
			panic(decodeError(path, fmt.Sprintf("Not valid %s: the INTEGER is out of the range %s (X.680 51.4)",
				rulesName(d.strict), r.Constraint), n))
		}
	}
}

// checkAgainstConstraints: CheckConstraints, the value against the constraints written at the
// position and at the references behind it (X.680 49 to 51). Only a definite "no" refuses it.
func (d *valueReader) checkAgainstConstraints(constrained []*Type, element *Element, path string, n *Node) {
	if constrained == nil {
		return
	}
	value := constraintValueOf(element)
	for _, t := range constrained {
		context := newConstraintContext(d.schema)
		if constraintOf(d.schema, t).test(value, false, context) == answerNo {
			what := context.reason
			if what == "" {
				what = "the value"
				if element.Kind() == KindInteger {
					what = "the INTEGER"
				}
			}
			panic(decodeError(path, fmt.Sprintf("%s is not allowed by the constraint %s", what, t.Constraint), n))
		}
	}
}

// checkNamedBits: X.690 11.2.2, in DER and CER a BIT STRING with named bits has no zero bits at
// the end. Not checked with a SIZE constraint, whose lower bound can require them.
func (d *valueReader) checkNamedBits(position, t *Type, element *Element, path string, n *Node) {
	bits, ok := element.value.(BitString)
	if d.isStrict && t.Kind == KindBitString && len(t.NamedNumbers) > 0 && ok && bits.Len() > 0 &&
		!bits.Bit(bits.Len()-1) && !hasSizeConstraint(position) {
		panic(decodeError(path, fmt.Sprintf("Not valid %s: a BIT STRING with named bits must not end with zero bits (11.2.2)",
			rulesName(d.strict)), n))
	}
}

func (d *valueReader) decodeChoice(element *Element, t *Type, n *Node, path string) {
	for _, c := range t.Components {
		if canStart(d.schema, c.Type, n) {
			element.choice, element.hasChoice = c.Name, true
			// The alternative is the same node.
			element.chosen = d.at(element.depth).decode(c.Type, n, c.Name, path+"."+c.Name)
			return
		}
	}
	if t.IsExtensible {
		// An alternative added in a later version.
		unknown := newElement("?", t, nil, n)
		unknown.value = n
		element.chosen = unknown
		return
	}
	panic(decodeError(path, fmt.Sprintf("%v is not an alternative of %v", n.Tag(), t), n))
}

func (d *valueReader) decodeSequence(element *Element, t *Type, n *Node, path string) {
	frame := &decodeFrame{typ: t}
	d.frames = append(d.frames, frame)
	defer func() { d.frames = d.frames[:len(d.frames)-1] }()

	children := childrenOf(n)
	unknown := []*Node{}
	i := 0
	components := t.Components
	for k, c := range components {
		// Elements of later versions (extensible types) before a known component are passed over.
		for t.IsExtensible && i < len(children) && !canStart(d.schema, c.Type, children[i]) &&
			!d.startsOneOf(components[k:], children[i]) {
			unknown = append(unknown, children[i])
			i++
		}
		switch {
		case i < len(children) && canStart(d.schema, c.Type, children[i]):
			field := d.at(element.depth+1).decode(c.Type, children[i], c.Name, path+"."+c.Name)
			d.checkNotDefault(c, field, path, children[i])
			frame.fields = append(frame.fields, field)
			i++
		case c.CanBeAbsent():
			if c.DefaultValue != nil {
				frame.fields = append(frame.fields, defaultElement(c, d.schema, d.defaulting))
			}
		case i < len(children):
			panic(decodeError(path, fmt.Sprintf("component %s (%v) expected, found %v", c.Name, c.Type, children[i].Tag()), children[i]))
		default:
			panic(decodeError(path, fmt.Sprintf("component %s (%v) is missing", c.Name, c.Type), n))
		}
	}
	unknown = afterLast(t, children[i:], unknown, path)
	element.fields = frame.fields
	element.unknownExtensions = unknown
	d.resolveDefinedBy(frame.fields, path)
	d.resolveTables(frame.fields, path)
}

// afterLast adds the elements after the last component to those of later versions: an error, if
// the type is not extensible.
func afterLast(t *Type, rest, unknown []*Node, path string) []*Node {
	for _, child := range rest {
		if !t.IsExtensible {
			panic(decodeError(path, fmt.Sprintf("unexpected %v after the last component", child.Tag()), child))
		}
		unknown = append(unknown, child)
	}
	return unknown
}

// startsOneOf reports whether a value of one of the components can start with the node.
func (d *valueReader) startsOneOf(components []*Component, node *Node) bool {
	for _, other := range components {
		if canStart(d.schema, other.Type, node) {
			return true
		}
	}
	return false
}

func (d *valueReader) decodeSet(element *Element, t *Type, n *Node, path string) {
	frame := &decodeFrame{typ: t}
	d.frames = append(d.frames, frame)
	defer func() { d.frames = d.frames[:len(d.frames)-1] }()

	children := childrenOf(n)
	found := map[*Component]*Element{}
	unknown := []*Node{}
	for _, child := range children {
		c := d.componentStarting(t, found, child)
		if c == nil {
			if !t.IsExtensible {
				panic(decodeError(path, fmt.Sprintf("%v is not a component of %v", child.Tag(), t), child))
			}
			unknown = append(unknown, child)
			continue
		}
		field := d.at(element.depth+1).decode(c.Type, child, c.Name, path+"."+c.Name)
		d.checkNotDefault(c, field, path, child)
		found[c] = field
		frame.fields = append(frame.fields, field)
	}
	d.checkTagOrder(children, path)
	fields := d.setFields(t, found, n, path)
	frame.fields = fields // with the DEFAULT values, in the order of the definition
	element.fields = fields
	element.unknownExtensions = unknown
	d.resolveDefinedBy(fields, path)
	d.resolveTables(fields, path)
}

// componentStarting gives the first component of a SET not found yet that the node can start.
func (d *valueReader) componentStarting(t *Type, found map[*Component]*Element, child *Node) *Component {
	for _, x := range t.Components {
		if found[x] == nil && canStart(d.schema, x.Type, child) {
			return x
		}
	}
	return nil
}

// checkTagOrder: X.690 10.3, DER and CER put SET components in tag order.
func (d *valueReader) checkTagOrder(children []*Node, path string) {
	if !d.isStrict {
		return
	}
	for i := 1; i < len(children); i++ {
		if compareTags(children[i-1].Tag(), children[i].Tag()) > 0 {
			panic(decodeError(path, fmt.Sprintf("Not valid %s: SET components must be in tag order (10.3)", rulesName(d.strict)),
				children[i]))
		}
	}
}

// setFields gives the components of a SET in the order of the definition, with the DEFAULT values
// of those that are absent.
func (d *valueReader) setFields(t *Type, found map[*Component]*Element, n *Node, path string) []*Element {
	fields := []*Element{}
	for _, c := range t.Components {
		switch field := found[c]; {
		case field != nil:
			fields = append(fields, field)
		case c.DefaultValue != nil:
			fields = append(fields, defaultElement(c, d.schema, d.defaulting))
		case !c.CanBeAbsent():
			panic(decodeError(path, fmt.Sprintf("component %s (%v) is missing", c.Name, c.Type), n))
		}
	}
	return fields
}

func itemNameOf(t *Type) string {
	if t.ElementName != "" {
		return t.ElementName
	}
	if t.ElementType != nil {
		if t.ElementType.Name != "" {
			return t.ElementType.Name
		}
		if t.ElementType.ReferenceName != "" {
			return t.ElementType.ReferenceName
		}
	}
	return "item"
}

func (d *valueReader) decodeOf(element *Element, t *Type, n *Node, path string) {
	children := childrenOf(n)
	itemName := itemNameOf(t)
	items := make([]*Element, 0, len(children))
	for i, child := range children {
		items = append(items, d.at(element.depth+1).decode(t.ElementType, child, itemName, fmt.Sprintf("%s[%d]", path, i)))
	}
	// X.690 11.6: DER and CER put SET OF components in the order of their encodings.
	if t.Kind == KindSetOf && d.isStrict {
		var previous []byte
		for i, child := range children {
			encoded, err := Encode(BER, child)
			guardRead(path, err)
			if i > 0 && compareEncodings(previous, encoded) > 0 {
				panic(decodeError(fmt.Sprintf("%s[%d]", path, i), fmt.Sprintf(
					"Not valid %s: SET OF components must be in the order of their encodings (11.6)", rulesName(d.strict)), child))
			}
			previous = encoded
		}
	}
	element.items = items
}

// checkNotDefault: X.690 11.5, in DER and CER a component equal to its DEFAULT value is not
// encoded.
func (d *valueReader) checkNotDefault(c *Component, field *Element, path string, node *Node) {
	if !d.isStrict || c.DefaultValue == nil {
		return
	}
	simple, _ := defaultValueOf(c.Type.Resolve(), c.DefaultValue)
	given, isTime := field.value.(time.Time)
	if sameValue(simple, field.value, hasNamedBits(c.Type)) || isTheDefault(d.schema, c, node, given, isTime) {
		panic(decodeError(path+"."+c.Name, fmt.Sprintf("Not valid %s: a value equal to the DEFAULT must not be encoded (11.5)",
			rulesName(d.strict)), node))
	}
}

// resolveDefinedBy: ANY DEFINED BY, the value decoded with the type given for the identifying
// component.
func (d *valueReader) resolveDefinedBy(fields []*Element, path string) {
	if d.definedBy == nil {
		return
	}
	for _, field := range fields {
		value, isNode := field.value.(*Node)
		if field.Kind() != KindAny && field.Kind() != KindOpenType || field.definition == nil ||
			field.definition.DefinedBy == "" || !isNode {
			continue
		}
		key := definedByKey(fields, field.definition.DefinedBy)
		if t := d.definedBy[key]; key != "" && t != nil {
			field.definedValue = d.at(field.depth).decode(t, value, field.name, path+"."+field.name)
		}
	}
}

// definedByKey gives the value of the identifying component, as the key of its type: an OBJECT
// IDENTIFIER or an INTEGER in digits.
func definedByKey(fields []*Element, name string) string {
	identifying := fieldNamed(fields, name)
	if identifying == nil {
		return ""
	}
	switch value := identifying.value.(type) {
	case string:
		return value
	case *big.Int:
		return value.String()
	}
	return ""
}

func readPrimitive(element *Element, t *Type, n *Node) (err error) {
	switch t.Kind {
	case KindBoolean:
		element.value, err = keep(n.ReadBoolean())
	case KindInteger, KindEnumerated:
		var number *big.Int
		if number, err = n.ReadInteger(); err == nil {
			element.value = number
			element.namedValue = nameOfNumber(t, number)
		}
	case KindNull:
		err = n.ReadNull()
	case KindBitString:
		var bits BitString
		if bits, err = n.ReadBitString(); err == nil {
			element.value = bits
			element.namedBits = namedBitsOf(t, bits)
		}
	case KindOctetString:
		element.value, err = keep(n.ReadOctetString())
	case KindObjectIdentifier:
		element.value, err = keep(n.ReadObjectIdentifier())
	case KindRelativeOID:
		element.value, err = keep(n.ReadRelativeOID())
	case KindCharacterString:
		element.value, err = keep(n.ReadStringAs(t.UniversalType))
	case KindTime:
		err = readTime(element, t, n)
	default:
		element.value = n // REAL, EXTERNAL, EMBEDDED PDV, CHARACTER STRING: as a node
	}
	return err
}

// readTime reads a UTCTime or GeneralizedTime as a time, with its text; the other time types as text.
func readTime(element *Element, t *Type, n *Node) (err error) {
	switch t.UniversalType {
	case TypeUTCTime:
		if element.timeText, err = n.ReadStringAs(TypeUTCTime); err == nil {
			element.value, err = keep(n.ReadUTCTime())
		}
	case TypeGeneralizedTime:
		if element.timeText, err = n.ReadStringAs(TypeGeneralizedTime); err == nil {
			element.value, err = keep(n.ReadGeneralizedTime())
		}
	default:
		element.value, err = keep(n.ReadStringAs(TypeVisibleString)) // DATE, TIME-OF-DAY...: as text
	}
	return err
}

// keep gives a value read as the value of an element: nothing, if it could not be read.
func keep[T any](value T, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return value, nil
}

// checkEnumerated: X.680 20, the values of an ENUMERATED are its enumeration items; others can
// only come from a later version of an extensible type. Like an unknown CHOICE alternative, an
// unknown item of a type that is not extensible is an error in every mode.
func checkEnumerated(t *Type, element *Element, path string, n *Node) {
	if t.Kind == KindEnumerated && !t.IsExtensible && len(t.NamedNumbers) > 0 && element.namedValue == "" {
		panic(decodeError(path, fmt.Sprintf("the value is not an item of %v", t), n))
	}
}

// defaultElement gives the element of an absent component with a DEFAULT. reading are the
// components whose DEFAULT is being read: a value that is absent in its own DEFAULT would be read
// without end.
func defaultElement(c *Component, schema *Schema, reading []*Component) *Element {
	definition := c.Type.Resolve()
	if isStructuredDefault(definition) {
		checkDefaultEnds(c, reading)
		if node := defaultNodeOf(schema, c); node != nil {
			// The value is read from its node, as one in the data is: so it has all of an element.
			var read *Element
			decoder := &valueReader{
				schema: schema, defaulting: append(reading[:len(reading):len(reading)], c),
				maxDepth: DefaultMaxDepth, maxNodes: NoNodeLimit, depth: 1,
			}
			if catchParse(func() { read = decoder.decode(c.Type, node, c.Name, c.Name) }) == nil {
				read.isDefault = true
				return read
			}
			// Not a value the decoder reads: the element has no value, as before.
		}
	}
	element := newElement(c.Name, c.Type, definition, nil)
	element.isDefault = true
	element.value, element.namedValue = defaultValueOf(definition, c.DefaultValue)
	if bits, ok := element.value.(BitString); ok && definition != nil {
		element.namedBits = namedBitsOf(definition, bits)
	}
	return element
}

// checkDefaultEnds stops with an error if the DEFAULT of the component is being read already.
func checkDefaultEnds(c *Component, reading []*Component) {
	for _, outer := range reading {
		if outer == c {
			panic(&SchemaError{
				fmt.Sprintf("The DEFAULT of %s holds the component itself: the value has no end.", nameOrUnnamed(c)),
				moduleNameOf(c), c.Line, c.Column,
			})
		}
	}
}

func nameOrUnnamed(c *Component) string {
	if c.Name == "" {
		return "a component without a name"
	}
	return "component " + c.Name
}

func moduleNameOf(c *Component) string {
	if c.Type != nil && c.Type.Module != nil {
		return c.Type.Module.Name
	}
	return ""
}
