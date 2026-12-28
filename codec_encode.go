package miniber

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strings"
	"time"
)

// describeValue says what a value given to encode is, for a message.
func describeValue(value any) string {
	if value == nil {
		return "nil"
	}
	return fmt.Sprintf("%T", value)
}

func expected(path, what string, value any) *ValueError {
	return &ValueError{msg: fmt.Sprintf("%s: expected %s, found %s.", path, what, describeValue(value))}
}

// guardBuild gives a node just built, or stops with what is wrong with it and the path before.
func guardBuild(path string, node *Node) *Node {
	if err := node.Err(); err != nil {
		panic(buildFailure(path, err))
	}
	return node
}

// buildFailure gives what stops the building of a node. A node or an element given as a value can
// hold decoded data that is not valid, which is found when the node around it is built: that is
// the error of the data, as it is. Anything else is the value, with its path.
func buildFailure(path string, err error) any {
	var parse *ParseError
	if errors.As(err, &parse) {
		return parse
	}
	return &ValueError{msg: path + ": " + err.Error()}
}

// catchValue runs a function, and gives the error of a value that is not valid it stopped with.
func catchValue(run func()) (failure *ValueError) {
	defer func() {
		if r := recover(); r != nil {
			if value, ok := r.(*ValueError); ok {
				failure = value
				return
			}
			panic(r)
		}
	}()
	run()
	return nil
}

func rawNode(value any, path, why string) *Node {
	switch given := value.(type) {
	case *Node:
		if given != nil {
			return given
		}
	case []byte:
		nodes, err := Decode(given, 0)
		if err != nil {
			// Bytes that are not an encoding: the error of the data, as it is.
			panic(buildFailure(path, err))
		}
		if nodes.Len() != 1 {
			panic(&ValueError{msg: path + ": the bytes must hold exactly one encoded value."})
		}
		return nodes.At(0)
	case *Element:
		if node, ok := given.Value().(*Node); ok {
			return node
		}
	}
	panic(&ValueError{msg: fmt.Sprintf("%s: %s: give a *Node or its encoded bytes, found %s.", path, why, describeValue(value))})
}

func toInteger(t *Type, value any, path string) *big.Int {
	if number, ok := integerKey(value); ok {
		return number
	}
	if name, ok := value.(string); ok {
		for _, n := range t.NamedNumbers {
			if n.Name == name && n.Number != nil {
				return n.Number
			}
		}
		panic(&ValueError{msg: fmt.Sprintf("%s: %s is not a named number of %v.", path, shortText(name), t)})
	}
	panic(expected(path, "an integer or a named number", value))
}

func toBitString(t *Type, value any, path string) BitString {
	switch given := value.(type) {
	case BitString:
		return given
	case []byte:
		return BitString{Bytes: given}
	case []string:
		return bitsNamed(t, given, path)
	}
	panic(expected(path, "BitString, []byte or names of bits", value))
}

// bitsNamed gives the BIT STRING of the named bits: the bits set, without zero bits at the end
// (X.690 11.2.2).
func bitsNamed(t *Type, names []string, path string) BitString {
	length := 0
	positions := make([]int, 0, len(names))
	for _, name := range names {
		named := numberNamed(t, name)
		if named == nil || named.Number == nil || named.Number.Sign() < 0 || named.Number.Cmp(big.NewInt(math.MaxInt32)) > 0 {
			panic(&ValueError{msg: fmt.Sprintf("%s: %s is not a named bit of %v.", path, shortText(name), t)})
		}
		position := int(named.Number.Int64())
		positions = append(positions, position)
		length = max(length, position+1)
	}
	octets := make([]byte, (length+7)>>3)
	for _, p := range positions {
		octets[p>>3] |= 0x80 >> (p % 8)
	}
	return BitString{octets, len(octets)*8 - length}
}

// withoutTrailingZeroBits: X.690 11.2.2, a BIT STRING with named bits is written without zero bits
// at the end, whatever form the value was given in (DER and CER require it, BER allows it). Kept
// with a SIZE constraint, whose lower bound can require them (the decoder doesn't check those
// either).
func withoutTrailingZeroBits(t, position *Type, bits BitString) BitString {
	if len(t.NamedNumbers) == 0 || hasSizeConstraint(position) {
		return bits
	}
	length := bits.Len()
	for length > 0 && !bits.Bit(length-1) {
		length--
	}
	if length == bits.Len() {
		return bits
	}
	octets := append([]byte(nil), bits.Bytes[:(length+7)>>3]...)
	unused := len(octets)*8 - length
	if len(octets) > 0 {
		octets[len(octets)-1] &= 0xff << unused
	}
	return BitString{octets, unused}
}

// componentName gives the component a key stands for: its ASN.1 name, or the name without
// hyphens, underscores and case: ship_to, shipTo and ShipTo are ship-to. Empty if none, or more
// than one, is like it.
func componentName(t *Type, key string) (string, bool) {
	for _, c := range t.Components {
		if c.Name == key {
			return c.Name, true
		}
	}
	fold := func(name string) string {
		return strings.ToUpper(strings.NewReplacer("-", "", "_", "").Replace(name))
	}
	wanted := fold(key)
	found, ok := "", false
	for _, c := range t.Components {
		if c.Name != "" && fold(c.Name) == wanted {
			if ok {
				return "", false
			}
			found, ok = c.Name, true
		}
	}
	return found, ok
}

// isEncoded reports a value that is given as it will be written: nothing, a node, bytes, a decoded
// element.
func isEncoded(value any) bool {
	switch value.(type) {
	case nil, *Node, []byte, *Element:
		return true
	}
	return false
}

// listOf gives the values of a slice or an array; not for bytes, which are one value.
func listOf(value any) ([]any, bool) {
	switch given := value.(type) {
	case nil, []byte, *Node, string:
		return nil, false
	case []any:
		return given, true
	case []*Element:
		items := make([]any, len(given))
		for i, item := range given {
			items[i] = item
		}
		return items, true
	}
	list := reflect.ValueOf(value)
	if list.Kind() != reflect.Slice && list.Kind() != reflect.Array {
		return nil, false
	}
	items := make([]any, list.Len())
	for i := range items {
		items[i] = list.Index(i).Interface()
	}
	return items, true
}

// elementFields are the components of a decoded SEQUENCE or SET given to encode: those that were
// in the data, and the nodes the type doesn't know.
type elementFields struct {
	names   []string
	values  []any
	unknown []*Node
}

type pair struct {
	name  string
	value any
}

// pairsOf gives the names and values of a map; not known for anything else.
func pairsOf(value any) ([]pair, bool) {
	switch given := value.(type) {
	case map[string]any:
		pairs := make([]pair, 0, len(given))
		for name, one := range given {
			pairs = append(pairs, pair{name, one})
		}
		sort.Slice(pairs, func(i, j int) bool { return pairs[i].name < pairs[j].name })
		return pairs, true
	case *elementFields:
		pairs := make([]pair, len(given.names))
		for i, name := range given.names {
			pairs[i] = pair{name, given.values[i]}
		}
		return pairs, true
	}
	if value == nil {
		return nil, false
	}
	if m := reflect.ValueOf(value); m.Kind() == reflect.Map && m.Type().Key().Kind() == reflect.String {
		pairs := make([]pair, 0, m.Len())
		for it := m.MapRange(); it.Next(); {
			pairs = append(pairs, pair{it.Key().String(), it.Value().Interface()})
		}
		sort.Slice(pairs, func(i, j int) bool { return pairs[i].name < pairs[j].name })
		return pairs, true
	}
	return nil, false
}

// fromElement gives the value of an element in the form body takes.
func fromElement(e *Element) any {
	if e == nil {
		return nil
	}
	switch e.Kind() {
	case KindSequence, KindSet:
		fields := &elementFields{unknown: e.unknownExtensions}
		for _, f := range e.fields {
			if !f.isDefault {
				fields.names = append(fields.names, f.name)
				fields.values = append(fields.values, f)
			}
		}
		return fields
	case KindSequenceOf, KindSetOf:
		return e.items
	case KindChoice:
		if e.hasChoice {
			return &Choice{e.choice, e.chosen}
		}
		if e.chosen != nil {
			return e.chosen.value
		}
		return nil
	}
	return e.value
}

// normalize gives a value in the form defaultValueOf gives, to compare with the DEFAULT.
func normalize(t *Type, value any) (result any) {
	if element, ok := value.(*Element); ok {
		value = element.Value()
	}
	if t == nil {
		return value
	}
	result = value
	catchValue(func() {
		switch t.Kind {
		case KindInteger, KindEnumerated:
			result = toInteger(t, value, "")
		case KindBitString:
			result = toBitString(t, value, "")
		}
	})
	return result
}

// valueBuilder builds the nodes of values given for the types of a schema.
type valueBuilder struct {
	schema *Schema
	// The SEQUENCE and SET values being built, the innermost last: an identifying component can
	// be of an outer one.
	building []buildFrame
	// Contents constraints inside contents constraints, the levels being built.
	containedLevels int
}

func newValueBuilder(schema *Schema) *valueBuilder { return &valueBuilder{schema: schema} }

// buildNode builds the node of a value; the error says what is not a value of the type: a
// *ValueError, or a *ParseError for bytes given as an encoding that are not one and for decoded
// data given as a value (a node, an element) that is not valid.
func (b *valueBuilder) buildNode(position *Type, value any, path string) (node *Node, err error) {
	var failure *ValueError
	if parse := catchParse(func() { failure = catchValue(func() { node = b.build(position, value, path) }) }); parse != nil {
		return nil, parse
	}
	if failure != nil {
		return nil, failure
	}
	return node, nil
}

func (b *valueBuilder) build(position *Type, value any, path string) *Node {
	// Tags of the position and of the references behind it, outermost first.
	var layers []*Type
	t := position
	for guard := 0; t != nil; guard++ {
		if guard > 1000 {
			panic(&ValueError{msg: path + ": references loop."})
		}
		layers = append(layers, t)
		if t.Kind != KindReference {
			break
		}
		t = t.Target
	}
	var body *Node
	if t == nil {
		body = rawNode(value, path, "its type can't be resolved")
	} else {
		body = b.body(t, position, value, path)
	}
	return tagged(body, layers, path)
}

// tagged gives a node with the tags of its position and of the references behind it. Innermost
// tag first: an outer IMPLICIT tag replaces an inner one.
func tagged(body *Node, layers []*Type, path string) *Node {
	for i := len(layers) - 1; i >= 0; i-- {
		layer := layers[i]
		if layer.Tag == nil {
			continue
		}
		if layer.TagMode == ExplicitMode {
			body = body.Explicit(*layer.Tag)
		} else {
			body = body.Implicit(*layer.Tag)
		}
		guardBuild(path, body)
	}
	return body
}

// ofData runs the building of the value of a decoded element: what is wrong with it is in the data
// the element was decoded from, and is the error of data.
func ofData(run func() *Node) *Node {
	defer func() {
		if r := recover(); r != nil {
			if value, ok := r.(*ValueError); ok {
				panic(&ParseError{msg: value.msg, cause: value})
			}
			panic(r)
		}
	}()
	return run()
}

func (b *valueBuilder) body(t, position *Type, value any, path string) *Node {
	if element, ok := value.(*Element); ok {
		if element != nil && !element.given {
			// Decoding without the checks takes what building refuses: a "!" in a PrintableString.
			return ofData(func() *Node { return b.body(t, position, fromElement(element), path) })
		}
		value = fromElement(element)
	}
	if choice, ok := value.(Choice); ok {
		value = &choice
	}
	switch t.Kind {
	case KindBoolean:
		given, ok := value.(bool)
		if !ok {
			panic(expected(path, "bool", value))
		}
		return NewBoolean(given)
	case KindInteger:
		return NewInteger(toInteger(t, value, path))
	case KindEnumerated:
		return NewNode(TagEnumerated, integerContents(toInteger(t, value, path)))
	case KindNull:
		return NewNull()
	case KindBitString:
		return guardBuild(path, NewBitString(withoutTrailingZeroBits(t, position, toBitString(t, value, path))))
	case KindOctetString:
		return b.octetString(position, value, path)
	case KindObjectIdentifier:
		return guardBuild(path, NewObjectIdentifier(textGiven(value, path, "string (dotted OBJECT IDENTIFIER)")))
	case KindRelativeOID:
		return guardBuild(path, NewRelativeOID(textGiven(value, path, "string (dotted RELATIVE-OID)")))
	case KindCharacterString:
		return guardBuild(path, NewString(t.UniversalType, textGiven(value, path, "string")))
	case KindTime:
		return timeNode(t, value, path)
	case KindSequence, KindSet:
		return b.constructed(t, value, path)
	case KindSequenceOf, KindSetOf:
		return b.listNode(t, value, path)
	case KindChoice:
		return b.choiceNode(t, value, path)
	case KindReal:
		// A number for a REAL; a node or its encoding are still accepted.
		if node := realNode(value); node != nil {
			return node
		}
	}
	// ANY, open types, REAL, EXTERNAL...: a node already built, or its encoding.
	return rawNode(value, path, fmt.Sprintf("%v has no typed representation", t))
}

// textGiven gives the string given for a value; what says what is expected, if it is not one.
func textGiven(value any, path, what string) string {
	given, ok := value.(string)
	if !ok {
		panic(expected(path, what, value))
	}
	return given
}

// octetString builds an OCTET STRING from its bytes or, with a contents constraint, from the value
// encoded in it.
func (b *valueBuilder) octetString(position *Type, value any, path string) *Node {
	if given, ok := value.([]byte); ok {
		return NewOctetString(given)
	}
	if value != nil && b.containedLevels < maxContainedDepth {
		if contained := containedOf(position); contained != nil && tableOf(contained) == nil {
			// OCTET STRING (CONTAINING Type), given the value: its DER encoding. A type can be
			// the contents of itself: after the levels decoding reads, the octets must be given.
			b.containedLevels++
			defer func() { b.containedLevels-- }()
			return NewOctetString(b.encoded(contained, value, path))
		}
	}
	panic(expected(path, "[]byte", value))
}

// timeNode builds a time from a time.Time or from its text.
func timeNode(t *Type, value any, path string) *Node {
	switch given := value.(type) {
	case time.Time:
		if t.UniversalType == TypeUTCTime {
			return guardBuild(path, NewUTCTime(given))
		}
		if t.UniversalType == TypeGeneralizedTime {
			return guardBuild(path, NewGeneralizedTime(given))
		}
	case string:
		// As written: UTCTime and GeneralizedTime text, or DATE, TIME-OF-DAY... values.
		contents, err := stringContents(TypeVisibleString, given)
		if err != nil {
			panic(&ValueError{msg: path + ": " + err.Error()})
		}
		return guardBuild(path, NewNode(UniversalTag(t.UniversalType), contents))
	}
	panic(expected(path, "time.Time", value))
}

// listNode builds a SEQUENCE OF or SET OF from a slice of values.
func (b *valueBuilder) listNode(t *Type, value any, path string) *Node {
	items, ok := listOf(value)
	if !ok {
		panic(expected(path, "a slice of values", value))
	}
	nodes := make([]*Node, 0, len(items))
	for i, item := range items {
		nodes = append(nodes, b.build(t.ElementType, item, fmt.Sprintf("%s[%d]", path, i)))
	}
	if t.Kind == KindSetOf {
		return guardBuild(path, NewSetOf(nodes...))
	}
	return guardBuild(path, NewSequence(nodes...))
}

// choiceNode builds a CHOICE from a *Choice or a map with one entry; a node given for an
// extensible type is an unknown alternative.
func (b *valueBuilder) choiceNode(t *Type, value any, path string) *Node {
	var alternative string
	var chosen any
	if choice, ok := value.(*Choice); ok && choice != nil {
		alternative, chosen = choice.Alternative, choice.Value
	} else if pairs, ok := pairsOf(value); ok && len(pairs) == 1 {
		// A map with one entry: the alternative and its value.
		alternative, chosen = pairs[0].name, pairs[0].value
	} else if node, ok := value.(*Node); ok && node != nil && t.IsExtensible {
		return node // unknown alternative kept from decoding
	} else {
		panic(expected(path, "*Choice", value))
	}
	name, ok := componentName(t, alternative)
	if !ok {
		name = alternative
	}
	c := componentNamed(t, name)
	if c == nil {
		panic(&ValueError{msg: fmt.Sprintf("%s: %s is not an alternative of %v.", path, shortText(alternative), t)})
	}
	return b.build(c.Type, chosen, path+"."+c.Name)
}

// realNode builds a REAL from a number; nil if the value is not a number.
func realNode(value any) *Node {
	switch given := value.(type) {
	case float64:
		return NewReal(given)
	case float32:
		return NewReal(float64(given))
	}
	if number, ok := integerKey(value); ok {
		asFloat, _ := new(big.Float).SetInt(number).Float64()
		return NewReal(asFloat)
	}
	return nil
}

// encoded gives the DER encoding of a value of a type.
func (b *valueBuilder) encoded(t *Type, value any, path string) []byte {
	octets, err := Encode(DER, b.build(t, value, path))
	if err != nil {
		panic(buildFailure(path, err))
	}
	return octets
}

func (b *valueBuilder) constructed(t *Type, value any, path string) *Node {
	pairs, ok := pairsOf(value)
	if !ok {
		panic(expected(path, "a map of field names and values", value))
	}
	values := map[string]any{}
	for _, given := range pairs {
		name, known := componentName(t, given.name)
		if !known {
			panic(&ValueError{msg: fmt.Sprintf("%s: %s is not a component of %v.", path, shortText(given.name), t)})
		}
		values[name] = given.value
	}
	b.building = append(b.building, buildFrame{t, values})
	nodes := func() []*Node {
		defer func() { b.building = b.building[:len(b.building)-1] }()
		return b.buildComponents(t, values, path)
	}()
	if fields, ok := value.(*elementFields); ok {
		nodes = append(nodes, fields.unknown...)
	}
	if t.Kind == KindSet {
		return guardBuild(path, NewSet(nodes...))
	}
	return guardBuild(path, NewSequence(nodes...))
}

// isNothing reports a value that is not there: nil, or a nil pointer in an interface.
func isNothing(value any) bool {
	switch given := value.(type) {
	case nil:
		return true
	case *Element:
		return given == nil
	case *Node:
		return given == nil
	case *Choice:
		return given == nil
	}
	return false
}

func (b *valueBuilder) buildComponents(t *Type, values map[string]any, path string) []*Node {
	nodes := []*Node{}
	for _, c := range t.Components {
		v, given := values[c.Name]
		definition := c.Type.Resolve()
		if isNotGiven(c, definition, v, given) {
			if !c.CanBeAbsent() {
				panic(&ValueError{msg: fmt.Sprintf("%s: component %s is missing.", path, c.Name)})
			}
			continue
		}
		// X.690 11.5: a value equal to the DEFAULT is not encoded.
		if givenIsDefault(c, definition, v) {
			continue
		}
		inner := path + "." + c.Name
		built := b.build(c.Type, b.withTable(c, v, inner), inner)
		if b.builtIsDefault(c, definition, v, built) {
			continue
		}
		nodes = append(nodes, built)
	}
	return nodes
}

// isNotGiven reports a component without a value: none given, or nothing given for a component
// that can be absent and is not a NULL.
func isNotGiven(c *Component, definition *Type, value any, given bool) bool {
	return !given || isNothing(value) && c.CanBeAbsent() && (definition == nil || definition.Kind != KindNull)
}

// givenIsDefault reports a simple value that is the DEFAULT of its component.
func givenIsDefault(c *Component, definition *Type, value any) bool {
	if c.DefaultValue == nil {
		return false
	}
	simple, _ := defaultValueOf(definition, c.DefaultValue)
	return sameValue(simple, normalize(definition, value), hasNamedBits(c.Type))
}

// builtIsDefault reports a value that, once built, is written as the DEFAULT of its component is.
func (b *valueBuilder) builtIsDefault(c *Component, definition *Type, value any, built *Node) bool {
	if c.DefaultValue == nil {
		return false
	}
	given, isTime := timeGiven(definition, value)
	return isTheDefault(b.schema, c, built, given, isTime)
}

// timeGiven gives the time a value given for a UTCTime or GeneralizedTime is, to compare with the
// DEFAULT.
func timeGiven(definition *Type, value any) (time.Time, bool) {
	if definition == nil || definition.Kind != KindTime {
		return time.Time{}, false
	}
	if element, ok := value.(*Element); ok && element != nil {
		value = element.value
	}
	switch given := value.(type) {
	case time.Time:
		return given, true
	case string:
		return timeOfText(definition, given)
	}
	return time.Time{}, false
}

// withTable gives a value whose type the object set gives, for the value of another component:
// built with that type. Values already encoded (a node, bytes, a decoded element) are left as they
// are.
func (b *valueBuilder) withTable(c *Component, value any, path string) any {
	if isEncoded(value) {
		return value
	}
	definition := c.Type.Resolve()
	if definition == nil {
		return value
	}
	switch definition.Kind {
	case KindOpenType:
		if t := b.tableType(tableOf(c.Type)); t != nil {
			return b.build(t, value, path)
		}
	case KindOctetString:
		if contained := b.tableType(tableOf(containedOf(c.Type))); contained != nil {
			return b.encoded(contained, value, path)
		}
	case KindSequenceOf, KindSetOf:
		return b.itemsWithTable(definition, value, path)
	}
	return value
}

// tableType gives the type the object set of an open type gives, for the values being built.
func (b *valueBuilder) tableType(open *Type) *Type {
	if open == nil {
		return nil
	}
	t, _ := typeFromTable(open, func(reference *atReference) identified { return identifyIn(b.building, reference) })
	return t
}

// itemsWithTable gives the items of a SEQUENCE OF or SET OF, built with the type the object set
// gives; the value as it is, if it gives none.
func (b *valueBuilder) itemsWithTable(definition *Type, value any, path string) any {
	items, ok := listOf(value)
	if !ok {
		return value
	}
	itemType := b.tableType(tableOf(definition.ElementType))
	if itemType == nil {
		return value
	}
	built := make([]any, 0, len(items))
	for i, item := range items {
		if isEncoded(item) {
			built = append(built, item)
		} else {
			built = append(built, b.build(itemType, item, fmt.Sprintf("%s[%d]", path, i)))
		}
	}
	return built
}
