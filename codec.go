package miniber

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// Decoding and encoding of values with the types of the schema: what the two share.

func rulesName(rules EncodingRules) string { return strings.ToUpper(rules.String()) }

func isOfKind(kind TypeKind) bool { return kind == KindSequenceOf || kind == KindSetOf }

// ---------------------------------------------------------------
// Constraints.
// ---------------------------------------------------------------

// constraintOf gives the constraint of a type, parsed the first time it is needed.
func constraintOf(schema *Schema, t *Type) constraint {
	if cached, ok := schema.constraints.Load(t); ok {
		return cached.(constraint)
	}
	// A name in the constraint is a named number of the type (INTEGER { low(0) } (low..5)) or an
	// item of the ENUMERATED, before being a value of the module.
	var named []*NamedNumber
	if resolved := t.Resolve(); resolved != nil {
		named = resolved.NamedNumbers
	}
	parsed := parseConstraint(t.Constraint, t.Module, func(name string, module *Module) any {
		for _, n := range named {
			if n.Name == name {
				if n.Number == nil {
					return nil
				}
				return n.Number
			}
		}
		return constantOf(schema, name, module)
	})
	schema.constraints.Store(t, parsed)
	return parsed
}

// constantOf gives the value a name stands for in a constraint: an INTEGER, or an OBJECT
// IDENTIFIER (dotted); nil if it is neither.
func constantOf(schema *Schema, name string, module *Module) any {
	found := module.values.at(name)
	if found == nil {
		if from, ok := module.imports.get(name); ok {
			found, _ = schema.Value(from + "." + name)
		}
	}
	if found == nil {
		return nil
	}
	if found.Value.Number != nil {
		return found.Value.Number
	}
	if found.Value.ObjectIdentifier != "" {
		return found.Value.ObjectIdentifier
	}
	return nil
}

func newConstraintContext(schema *Schema) *constraintContext {
	return &constraintContext{
		findType: func(name string, module *Module) *Type { return findTypeFrom(schema, name, module) },
		testType: func(t *Type, value any, context *constraintContext) answer {
			return testConstraintsOf(schema, t, value, context)
		},
	}
}

func findTypeFrom(schema *Schema, name string, module *Module) *Type {
	if !strings.Contains(name, ".") {
		if local := module.types.at(name); local != nil {
			return local
		}
		if from, ok := module.imports.get(name); ok {
			name = from + "." + name
		}
	}
	found, _ := schema.Type(name)
	return found
}

// testConstraintsOf tests a contained subtype: the constraints of the type and of the types it
// refers to.
func testConstraintsOf(schema *Schema, t *Type, value any, context *constraintContext) answer {
	if context.depth > 50 {
		return answerUnknown // types that contain each other
	}
	// The same type can be included many times over, by the types that include it: the answer for
	// a value is found once in a test. One that is being found is not known yet.
	included := t
	if known, ok := context.known(included, value); ok {
		return known
	}
	context.remember(included, value, answerUnknown)
	context.depth++
	result := answerYes
loop:
	for guard := 0; t != nil && guard < 1000; guard++ {
		if t.Constraint != "" {
			switch constraintOf(schema, t).test(value, false, context) {
			case answerNo:
				result = answerNo
				break loop
			case answerUnknown:
				result = answerUnknown
			}
		}
		if t.Kind != KindReference {
			break
		}
		t = t.Target
	}
	context.depth--
	context.remember(included, value, result)
	return result
}

// checkContainedSubtypes: a constraint that includes the type it is written for, as in
// D ::= INTEGER (D), says nothing about its values: an error when the modules are read. The type
// can be named in the constraint by another name too (D ::= INTEGER (E) with E ::= D). Two types
// that include each other, each in its own constraint, are not an error: their constraints are
// not decided.
func checkContainedSubtypes(schema *Schema, types []*Type) {
	var included []containedSubtype
	for _, t := range types {
		included = addContained(constraintOf(schema, t), included[:0])
		for _, contained := range included {
			// Through the references, to the type the name stands for.
			if standsFor(findTypeFrom(schema, contained.typeName, contained.module), t) {
				panic(&SchemaError{
					fmt.Sprintf("The constraint %s includes the type it is written for.", shortText(t.Constraint)),
					t.Module.Name, t.Line, t.Column,
				})
			}
		}
	}
}

// standsFor reports whether a name stands for the type, itself or through the references.
func standsFor(named, t *Type) bool {
	for guard := 0; named != nil && guard < 1000; guard++ {
		if named == t {
			return true
		}
		if named.Kind != KindReference {
			return false
		}
		named = named.Target
	}
	return false
}

// ---------------------------------------------------------------
// Table and contents constraints (X.682 10 and 11).
// ---------------------------------------------------------------

// tableOf gives the open type of a position whose type is found in an object set, by the value of
// another component: CLASS.&Type({ObjectSet}{@component}). Nil if the position is not one.
func tableOf(t *Type) *Type {
	for guard := 0; t != nil && guard < 1000; guard++ {
		if t.Kind == KindOpenType {
			if t.ObjectSet != nil && len(t.atComponents) > 0 && t.ClassField != nil {
				return t
			}
			return nil
		}
		if t.Kind != KindReference {
			return nil
		}
		t = t.Target
	}
	return nil
}

// containedOf gives the type of the contents constraint of a position, written there or at a
// reference behind it.
func containedOf(t *Type) *Type {
	for guard := 0; t != nil && guard < 1000; guard++ {
		if t.Contained != nil {
			return t.Contained
		}
		if t.Kind != KindReference {
			return nil
		}
		t = t.Target
	}
	return nil
}

// identified is an identifying component: its value (or the element that holds it) and its type.
type identified struct {
	key any
	typ *Type
}

// integerKey gives a key that is a whole number.
func integerKey(key any) (*big.Int, bool) {
	switch value := key.(type) {
	case *big.Int:
		return value, value != nil
	case int:
		return big.NewInt(int64(value)), true
	case int8:
		return big.NewInt(int64(value)), true
	case int16:
		return big.NewInt(int64(value)), true
	case int32:
		return big.NewInt(int64(value)), true
	case int64:
		return big.NewInt(value), true
	case uint:
		return new(big.Int).SetUint64(uint64(value)), true
	case uint8:
		return big.NewInt(int64(value)), true
	case uint16:
		return big.NewInt(int64(value)), true
	case uint32:
		return big.NewInt(int64(value)), true
	case uint64:
		return new(big.Int).SetUint64(value), true
	}
	return nil, false
}

// typeFromTable gives the type the object set gives for the values of the identifying components.
// open comes from tableOf. identify gives, for an identifying component, its value (an OBJECT
// IDENTIFIER or an INTEGER, or the element that holds it) and its type, or nothing. unknown is
// true if the set has no object for the values, and is not extensible.
func typeFromTable(open *Type, identify func(*atReference) identified) (found *Type, unknown bool) {
	set := open.ObjectSet
	// Most tables have one identifying component: no allocation for them.
	var few [2]tableCondition
	conditions, ok := tableConditions(open, identify, few[:0])
	if !ok {
		return nil, false
	}
	object := objectMeeting(set, conditions)
	if object == nil {
		return nil, !set.IsExtensible
	}
	// The type the object gives for the field; for a value of that type (CLASS.&value), the same.
	field := open.ClassField
	typeField := field.TypeField
	if field.Kind == FieldType {
		typeField = field.Name
	}
	if typeField == "" {
		return nil, false
	}
	if setting := object.Get(typeField); setting != nil {
		return setting.Type, false
	}
	return nil, false
}

// tableCondition is a field of the class and the value an object must give for it.
type tableCondition struct {
	field *ClassField
	key   any
}

// tableConditions adds to conditions what the identifying components ask of the object; false if
// one of them has no value, or no field of the class.
func tableConditions(open *Type, identify func(*atReference) identified, conditions []tableCondition) ([]tableCondition, bool) {
	for _, reference := range open.atComponents {
		given := identify(reference)
		key := given.key
		if element, ok := key.(*Element); ok {
			key = element.Value()
		}
		if key == nil {
			return nil, false
		}
		keyField := keyFieldOf(open, given.typ)
		if keyField == nil {
			return nil, false
		}
		conditions = append(conditions, tableCondition{keyField, key})
	}
	return conditions, true
}

// keyFieldOf gives the field the identifying component is of (EXTENSION.&id); for one component
// alone, otherwise the UNIQUE field of the class.
func keyFieldOf(open, identifying *Type) *ClassField {
	set := open.ObjectSet
	var keyField *ClassField
	for guard := 0; identifying != nil && keyField == nil && guard < 1000; guard++ {
		keyField = identifying.ClassField
		if identifying.Kind != KindReference {
			break
		}
		identifying = identifying.Target
	}
	if keyField != nil && keyField.Kind == FieldFixedTypeValue && set.Class.Field(keyField.Name) == keyField {
		return keyField
	}
	if len(open.atComponents) != 1 {
		return nil
	}
	for _, f := range set.Class.Fields {
		if f.IsUnique {
			return f
		}
	}
	return nil
}

// objectMeeting gives the first object of the set that meets all the conditions.
func objectMeeting(set *ObjectSet, conditions []tableCondition) *Object {
	for _, item := range set.Objects {
		if meetsAll(item, conditions) {
			return item
		}
	}
	return nil
}

// meetsAll reports whether the object gives, for each field, the value asked for.
func meetsAll(item *Object, conditions []tableCondition) bool {
	for _, c := range conditions {
		var value *Value
		if setting := item.Get(c.field.Name); setting != nil {
			value = setting.Value
		}
		if !isTheKey(value, c.key) {
			return false
		}
	}
	return true
}

// isTheKey reports whether the value of a field is the OBJECT IDENTIFIER or the INTEGER of a key.
func isTheKey(value *Value, key any) bool {
	if text, ok := key.(string); ok {
		return value != nil && value.ObjectIdentifier != "" && value.ObjectIdentifier == text
	}
	if number, ok := integerKey(key); ok {
		return value != nil && value.Number != nil && value.Number.Cmp(number) == 0
	}
	return false
}

// buildFrame is a SEQUENCE or SET being built, with the values given for its components.
type buildFrame struct {
	typ    *Type
	values map[string]any
}

func componentNamed(t *Type, name string) *Component {
	if t == nil {
		return nil
	}
	for _, c := range t.Components {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// identifyIn gives an identifying component among values given to encode: the SEQUENCE or SET
// types being built, the innermost last, each with its values.
func identifyIn(frames []buildFrame, reference *atReference) identified {
	// "@.a" is of the innermost type, one more dot one level out; "@a" is searched from the
	// innermost out.
	first := len(frames) - 1
	last := 0
	if reference.levels >= 1 {
		first = len(frames) - reference.levels
		last = first
	}
	for i := first; i >= last && i >= 0; i-- {
		frame := frames[i]
		component := componentNamed(frame.typ, reference.path[0])
		value, given := frame.values[reference.path[0]]
		if component == nil || !given {
			continue
		}
		value, t := followPath(reference.path, value, component.Type)
		if element, ok := value.(*Element); ok && element == nil {
			value = nil
		}
		if value != nil {
			return identified{value, t}
		}
	}
	return identified{}
}

// followPath follows the rest of the path of a reference inside a value, and gives the value at
// its end with its type; no value if the path can't be followed.
func followPath(path []string, value any, t *Type) (any, *Type) {
	for k := 1; k < len(path) && value != nil; k++ {
		name := path[k]
		inner := componentNamed(t.Resolve(), name)
		value = heldUnder(value, name)
		if inner == nil {
			return nil, t
		}
		t = inner.Type
	}
	return value, t
}

// heldUnder gives the value a SEQUENCE or SET value holds for a component; nil if it holds none.
func heldUnder(value any, name string) any {
	switch held := value.(type) {
	case *Element:
		if field := held.Field(name); field != nil {
			return field
		}
	case map[string]any:
		return held[name]
	}
	return nil
}

// plainContained gives the type of a contents constraint that needs nothing else to be known:
// OCTET STRING (CONTAINING Type), with a type that is not open.
func plainContained(position *Type) *Type {
	contained := containedOf(position)
	if contained == nil || tableOf(contained) != nil {
		return nil
	}
	resolved := contained.Resolve()
	if resolved == nil || resolved.Kind == KindOpenType || resolved.Kind == KindAny {
		return nil
	}
	return contained
}

// tableShape is how a component holds the values whose type an object set gives.
type tableShape int

const (
	tableValue    tableShape = iota // the component is the open type
	tableContents                   // an OCTET STRING, with the value encoded in it
	tableItems                      // a SEQUENCE OF or SET OF the open type
)

// tableOfComponent gives the open type that says, with another component, the type of the values
// of a component; nil if the component is not one of these.
func tableOfComponent(t *Type) (*Type, tableShape) {
	definition := t.Resolve()
	if definition == nil {
		return nil, tableValue
	}
	switch definition.Kind {
	case KindOctetString:
		return tableOf(containedOf(t)), tableContents
	case KindSequenceOf, KindSetOf:
		return tableOf(definition.ElementType), tableItems
	case KindOpenType:
		return tableOf(t), tableValue
	}
	return nil, tableValue
}

// ---------------------------------------------------------------
// Shared helpers.
// ---------------------------------------------------------------

func tagKey(tag Tag) int { return tag.Number*256 + int(tag.Class) }

// tagSet holds the tags a value of a type can start with; any means any tag (ANY, open types,
// what is not resolved).
type tagSet struct {
	any  bool
	tags map[int]bool
}

func firstTags(schema *Schema, t *Type, depth int) map[int]bool {
	// Through the references, to the type that has a tag or says what it is.
	for guard := 0; t != nil && t.Tag == nil && t.Kind == KindReference; guard++ {
		if guard > 1000 {
			return nil
		}
		t = t.Target
	}
	if t == nil || depth > 200 {
		return nil
	}
	if t.Tag != nil {
		return map[int]bool{tagKey(*t.Tag): true}
	}
	switch t.Kind {
	case KindChoice:
		return choiceFirstTags(schema, t, depth)
	case KindAny, KindOpenType:
		return nil
	}
	if t.UniversalType != NoUniversalType {
		return map[int]bool{tagKey(UniversalTag(t.UniversalType)): true}
	}
	return nil
}

// choiceFirstTags gives the tags of all the alternatives of a CHOICE; nil if one can be any tag.
func choiceFirstTags(schema *Schema, t *Type, depth int) map[int]bool {
	all := map[int]bool{}
	for _, c := range t.Components {
		// Found once for each type: an alternative can be the type of many others.
		set := cachedFirstTags(schema, c.Type, depth+1)
		if set.any {
			return nil
		}
		for tag := range set.tags {
			all[tag] = true
		}
	}
	return all
}

// canStart reports whether a value of the type can start with the node. The tags are computed
// once for each type: decoding asks for every component of every value.
func canStart(schema *Schema, t *Type, node *Node) bool {
	set := cachedFirstTags(schema, t, 0)
	return set.any || set.tags[tagKey(node.Tag())]
}

func cachedFirstTags(schema *Schema, t *Type, depth int) *tagSet {
	if cached, ok := schema.firstTags.Load(t); ok {
		return cached.(*tagSet)
	}
	tags := firstTags(schema, t, depth)
	set := &tagSet{any: tags == nil, tags: tags}
	schema.firstTags.Store(t, set)
	return set
}

// builtDefault is the node of a DEFAULT, or the lack of one.
type builtDefault struct{ node *Node }

// defaultNodeOf gives the node of the DEFAULT of a component (nil if the value can't be read as
// one of its type).
func defaultNodeOf(schema *Schema, c *Component) *Node {
	if cached, ok := schema.defaults.Load(c); ok {
		return cached.(*builtDefault).node
	}
	built := &builtDefault{}
	if c.DefaultValue != nil {
		if input := defaultInput(c.Type, c.DefaultValue, 0); input != notAValue {
			// Not a value of the type: the component has no value when it is absent.
			if node, err := newValueBuilder(schema).buildNode(c.Type, input, c.Name); err == nil {
				built.node = node
			}
		}
	}
	schema.defaults.Store(c, built)
	return built.node
}

// defaultTimeOf gives the DEFAULT of a UTCTime or GeneralizedTime component, as the time it is:
// the same time can be written in more than one way. False for the other types, and for a text
// that is not a time.
func defaultTimeOf(c *Component) (time.Time, bool) {
	definition := c.Type.Resolve()
	if definition == nil || definition.Kind != KindTime || c.DefaultValue == nil || c.DefaultValue.Kind != ValueString {
		return time.Time{}, false
	}
	return timeOfText(definition, c.DefaultValue.Text)
}

func timeOfText(definition *Type, text string) (time.Time, bool) {
	if definition.UniversalType != TypeUTCTime && definition.UniversalType != TypeGeneralizedTime {
		return time.Time{}, false
	}
	contents, err := stringContents(TypeVisibleString, text)
	if err != nil {
		return time.Time{}, false
	}
	node := NewNode(UniversalTag(definition.UniversalType), contents)
	var value time.Time
	if definition.UniversalType == TypeUTCTime {
		value, err = node.ReadUTCTime()
	} else {
		value, err = node.ReadGeneralizedTime()
	}
	return value, err == nil
}

// isTheDefault reports X.690 11.5: a value is the DEFAULT of its component, whatever the type, if
// the two are written in the same way, or are the same time. node is the value, with its tags;
// given is the value, if it is a time.
func isTheDefault(schema *Schema, c *Component, node *Node, given time.Time, isTime bool) bool {
	if sameAs := defaultNodeOf(schema, c); sameAs != nil && sameEncoding(sameAs, node) {
		return true
	}
	if isTime {
		if written, ok := defaultTimeOf(c); ok && written.Equal(given) {
			return true
		}
	}
	return false
}

func sameEncoding(a, b *Node) bool {
	x, errX := Encode(DER, a)
	y, errY := Encode(DER, b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

type notValue struct{}

// notAValue is what is given for a value written in a module that is not one of its type.
var notAValue any = notValue{}

// maxDefaultDepth: values inside values, and references to values, are not followed further.
const maxDefaultDepth = 32

// defaultInput gives a value written in a module, as the value the encoder takes for the type
// (notAValue if it is not one).
func defaultInput(position *Type, value *Value, depth int) any {
	t := position.Resolve()
	if t == nil || depth > maxDefaultDepth {
		return notAValue
	}
	if isNamedNumberOf(t, value) {
		return value.Text
	}
	if value.Kind == ValueIdentifier && value.referenced != nil {
		return defaultInput(position, value.referenced.Value, depth+1)
	}
	switch t.Kind {
	case KindReal:
		return realInput(value)
	case KindNull:
		return nullInput(value)
	case KindSequence, KindSet:
		return fieldsInput(t, value, depth)
	case KindSequenceOf, KindSetOf:
		return itemsInput(t, value, depth)
	case KindChoice:
		return choiceInput(t, value, depth)
	}
	if written := writtenInput(t, value); written != nil {
		return written
	}
	if isArcsOf(t, value) {
		return arcsInput(t, value)
	}
	simple, _ := defaultValueOf(t, value)
	if simple == nil {
		return notAValue
	}
	return simple
}

// isNamedNumberOf reports whether a value is the name of a number of an INTEGER or ENUMERATED type.
func isNamedNumberOf(t *Type, value *Value) bool {
	if value.Kind != ValueIdentifier || (t.Kind != KindInteger && t.Kind != KindEnumerated) {
		return false
	}
	for _, n := range t.NamedNumbers {
		if n.Name == value.Text {
			return true
		}
	}
	return false
}

// nullInput gives the value of a NULL: nil.
func nullInput(value *Value) any {
	if value.Kind == ValueNull {
		return nil
	}
	return notAValue
}

// writtenInput gives the values the encoder takes as they are written: a time, a RELATIVE-OID, an
// OCTET STRING in bits. Nil if the value is not one of these.
func writtenInput(t *Type, value *Value) any {
	switch t.Kind {
	case KindTime:
		if value.Kind == ValueString {
			return value.Text // as written
		}
	case KindRelativeOID:
		if value.ObjectIdentifier != "" {
			return value.ObjectIdentifier
		}
	case KindOctetString:
		if value.Kind == ValueBinaryString && len(value.Text)%8 == 0 {
			return octetsOfBits(value.Text)
		}
	}
	return nil
}

// octetsOfBits gives the bytes of 'binary digits'B, the first bit in the high bit of the first byte.
func octetsOfBits(bits string) []byte {
	octets := make([]byte, (len(bits)+7)>>3)
	for i := 0; i < len(bits); i++ {
		if bits[i] == '1' {
			octets[i>>3] |= 0x80 >> (i % 8)
		}
	}
	return octets
}

// fieldsInput gives the value of a SEQUENCE or SET: { name value, name value }.
func fieldsInput(t *Type, value *Value, depth int) any {
	if value.Kind != ValueBraces || len(value.Elements)%2 != 0 {
		return notAValue
	}
	fields := map[string]any{}
	for i := 0; i < len(value.Elements); i += 2 {
		name := value.Elements[i]
		var c *Component
		if name.Kind == ValueIdentifier {
			c = componentNamed(t, name.Text)
		}
		if c == nil {
			return notAValue
		}
		if _, twice := fields[c.Name]; twice {
			return notAValue
		}
		field := defaultInput(c.Type, value.Elements[i+1], depth+1)
		if field == notAValue {
			return notAValue
		}
		fields[c.Name] = field
	}
	return fields
}

// itemsInput gives the value of a SEQUENCE OF or SET OF: { value, value }.
func itemsInput(t *Type, value *Value, depth int) any {
	if value.Kind != ValueBraces || t.ElementType == nil {
		return notAValue
	}
	items := []any{}
	for _, item := range value.Elements {
		one := defaultInput(t.ElementType, item, depth+1)
		if one == notAValue {
			return notAValue
		}
		items = append(items, one)
	}
	return items
}

// choiceInput gives the value of a CHOICE: alternative : value.
func choiceInput(t *Type, value *Value, depth int) any {
	if value.Kind != ValueChoice || len(value.Elements) == 0 {
		return notAValue
	}
	alternative := componentNamed(t, value.Text)
	if alternative == nil {
		return notAValue
	}
	chosen := defaultInput(alternative.Type, value.Elements[0], depth+1)
	if chosen == notAValue {
		return notAValue
	}
	return &Choice{alternative.Name, chosen}
}

// isArcsOf reports whether a value of an OBJECT IDENTIFIER or RELATIVE-OID was not read as one.
func isArcsOf(t *Type, value *Value) bool {
	return (t.Kind == KindObjectIdentifier || t.Kind == KindRelativeOID) && value.ObjectIdentifier == ""
}

// arcsInput gives an OBJECT IDENTIFIER or RELATIVE-OID inside another value: the numbers alone.
func arcsInput(t *Type, value *Value) any {
	least := 2
	if t.Kind == KindRelativeOID {
		least = 1
	}
	if value.Kind != ValueBraces || len(value.Elements) < least {
		return notAValue
	}
	arcs := make([]string, 0, len(value.Elements))
	for _, e := range value.Elements {
		if e.Number == nil {
			return notAValue
		}
		arcs = append(arcs, e.Number.String())
	}
	return strings.Join(arcs, ".")
}

// realInput: X.680 21.6, a REAL as a number, as PLUS-INFINITY, MINUS-INFINITY or NOT-A-NUMBER, or
// as { mantissa m, base b, exponent e } with base 2 or 10.
func realInput(value *Value) any {
	switch value.Kind {
	case ValueInteger:
		if value.Number == nil {
			return notAValue
		}
		number, _ := new(big.Float).SetInt(value.Number).Float64()
		return number
	case ValueReal:
		number, err := strconv.ParseFloat(value.Text, 64)
		if err != nil && number == 0 {
			return notAValue
		}
		return number
	case ValueSpecial:
		switch value.Text {
		case "PLUS-INFINITY":
			return math.Inf(1)
		case "MINUS-INFINITY":
			return math.Inf(-1)
		}
		return notAValue
	case ValueIdentifier:
		if value.Text == "NOT-A-NUMBER" {
			return math.NaN()
		}
		return notAValue
	case ValueBraces:
		return realOfParts(value)
	}
	return notAValue
}

// realPart gives the number written after a name in { mantissa m, base b, exponent e }.
func realPart(value *Value, index int, name string) *big.Int {
	if word := value.Elements[index]; word.Kind == ValueIdentifier && word.Text == name {
		return value.Elements[index+1].Number
	}
	return nil
}

// realOfParts gives the REAL written as { mantissa m, base b, exponent e }, with base 2 or 10.
func realOfParts(value *Value) any {
	if len(value.Elements) != 6 {
		return notAValue
	}
	mantissa, base, exponent := realPart(value, 0, "mantissa"), realPart(value, 2, "base"), realPart(value, 4, "exponent")
	if mantissa == nil || base == nil || exponent == nil || !exponent.IsInt64() ||
		exponent.Int64() > 100000 || exponent.Int64() < -100000 {
		return notAValue
	}
	switch {
	case base.Cmp(big.NewInt(10)) == 0:
		number, _ := strconv.ParseFloat(mantissa.String()+"E"+exponent.String(), 64)
		return number
	case base.Cmp(big.NewInt(2)) == 0:
		number, _ := new(big.Float).SetInt(mantissa).Float64()
		return number * math.Pow(2, float64(exponent.Int64()))
	}
	return notAValue
}

// maxDefaultBit: a named bit of a DEFAULT written by names is not looked for further than this.
const maxDefaultBit = 65535

func nameOfNumber(t *Type, number *big.Int) string {
	for _, n := range t.NamedNumbers {
		if n.Number != nil && n.Number.Cmp(number) == 0 {
			return n.Name
		}
	}
	return ""
}

// defaultValueOf gives the value of a DEFAULT, as the decoder would give it (nil if it can't be
// given so), and its name among the named numbers of the type.
func defaultValueOf(t *Type, value *Value) (result any, named string) {
	if t == nil {
		return nil, ""
	}
	switch t.Kind {
	case KindBoolean:
		if value.Kind == ValueBoolean {
			return value.Text == "TRUE", ""
		}
	case KindInteger, KindEnumerated:
		if value.Number != nil {
			return value.Number, nameOfNumber(t, value.Number)
		}
	case KindObjectIdentifier:
		if value.ObjectIdentifier != "" {
			return value.ObjectIdentifier, ""
		}
	case KindBitString:
		return defaultBits(t, value), ""
	case KindOctetString:
		if value.Kind == ValueHexString {
			return hexStringBytes(value.Text), ""
		}
	case KindCharacterString:
		if value.Kind == ValueString {
			return value.Text, ""
		}
	}
	return nil, ""
}

// defaultBits gives the BIT STRING of a DEFAULT written in hex digits, in bits or by the names of
// its bits; nil if it is written in another way.
func defaultBits(t *Type, value *Value) any {
	switch value.Kind {
	case ValueHexString:
		return BitString{hexStringBytes(value.Text), len(value.Text) % 2 * 4}
	case ValueBraces:
		return namedBitsValue(t, value)
	case ValueBinaryString:
		bits := value.Text
		return BitString{octetsOfBits(bits), (8 - len(bits)%8) % 8}
	}
	return nil
}

// numberNamed gives the named number or named bit of the type that has the name.
func numberNamed(t *Type, name string) *NamedNumber {
	for _, n := range t.NamedNumbers {
		if n.Name == name {
			return n
		}
	}
	return nil
}

// namedBitsValue gives { read, write }: the bits with those names (X.680 22.13), up to the last
// one; nil if a name is not one of a bit of the type.
func namedBitsValue(t *Type, value *Value) any {
	last := -1
	var positions []int
	for _, item := range value.Elements {
		var bit *NamedNumber
		if item.Kind == ValueIdentifier {
			bit = numberNamed(t, item.Text)
		}
		if bit == nil || bit.Number == nil || bit.Number.Sign() < 0 || bit.Number.Cmp(big.NewInt(maxDefaultBit)) > 0 {
			return nil
		}
		position := int(bit.Number.Int64())
		positions = append(positions, position)
		last = max(last, position)
	}
	if len(positions) == 0 {
		return BitString{Bytes: []byte{}}
	}
	octets := make([]byte, last>>3+1)
	for _, position := range positions {
		octets[position>>3] |= 0x80 >> (position % 8)
	}
	return BitString{octets, 7 - last%8}
}

// hexStringBytes gives the bytes of 'hex digits'H: an odd digit at the end is the high half of a byte.
func hexStringBytes(digits string) []byte {
	if len(digits)%2 != 0 {
		digits += "0"
	}
	octets := make([]byte, len(digits)/2)
	for i := range octets {
		n, _ := strconv.ParseUint(digits[i*2:i*2+2], 16, 8)
		octets[i] = byte(n)
	}
	return octets
}

// namedBitsOf gives the names of the bits that are set, among those the type names.
func namedBitsOf(t *Type, bits BitString) []string {
	var names []string
	for _, n := range t.NamedNumbers {
		if n.Number != nil && n.Number.Sign() >= 0 && n.Number.IsInt64() && n.Number.Int64() < int64(bits.Len()) &&
			bits.Bit(int(n.Number.Int64())) {
			names = append(names, n.Name)
		}
	}
	return names
}

// sameValue compares two simple values. With namedBits the type is a BIT STRING with named bits:
// zero bits at the end don't change its value (X.680 22.7). Without named bits, they do.
func sameValue(a, b any, namedBits bool) bool {
	switch x := a.(type) {
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case *big.Int:
		y, ok := b.(*big.Int)
		return ok && x != nil && y != nil && x.Cmp(y) == 0
	case string:
		y, ok := b.(string)
		return ok && x == y
	case []byte:
		y, ok := b.([]byte)
		return ok && bytes.Equal(x, y)
	case BitString:
		y, ok := b.(BitString)
		if !ok {
			return false
		}
		if namedBits {
			return strings.TrimRight(x.String(), "0") == strings.TrimRight(y.String(), "0")
		}
		return x.String() == y.String()
	}
	return false
}

func hasNamedBits(t *Type) bool {
	resolved := t.Resolve()
	return resolved != nil && len(resolved.NamedNumbers) > 0
}

func hasSizeConstraint(t *Type) bool {
	for guard := 0; t != nil && guard < 1000; guard++ {
		if strings.Contains(t.Constraint, "SIZE") {
			return true
		}
		if t.Kind != KindReference {
			return false
		}
		t = t.Target
	}
	return false
}

func withoutDotsAtEnd(text string) string { return strings.TrimRight(text, ".") }

func decodeError(path, message string, at *Node) *ParseError {
	return &ParseError{msg: fmt.Sprintf("%s: %s (offset %d).", path, message, at.offset)}
}
