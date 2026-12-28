package miniber

import (
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"time"
)

// Codec decodes and encodes the values of one ASN.1 type as values of a Go type: the types that
// the command "miniber generate" writes for the modules, each with its Codec, or types written by
// hand in the same way.
//
// A SEQUENCE or SET is a struct, each field with the name of its component in the tag
// `miniber:"name"`; a component that can be absent is a pointer, a slice or a []byte, nil when it
// is. A CHOICE is a struct with a pointer for each alternative, one of them set. SEQUENCE OF and
// SET OF are slices; ENUMERATED and INTEGER an integer type, or *big.Int; BOOLEAN bool; REAL
// float64; character strings and object identifiers string; OCTET STRING []byte; BIT STRING
// BitString; UTCTime and GeneralizedTime time.Time; NULL struct{}; anything else *Node.
//
// A Codec is safe for use by several goroutines.
type Codec[T any] struct {
	source   func() *Schema
	typeName string
	once     sync.Once
	schema   *Schema
	typ      *Type
	err      error
}

// NewCodec gives the Codec of a type of a schema, by its name: "Order", or "Module.Order".
func NewCodec[T any](schema *Schema, typeName string) *Codec[T] {
	return &Codec[T]{source: func() *Schema { return schema }, typeName: typeName}
}

// NewLazyCodec gives the Codec of a type of the schema a function gives, asked for when the Codec
// is first used.
func NewLazyCodec[T any](schema func() *Schema, typeName string) *Codec[T] {
	return &Codec[T]{source: schema, typeName: typeName}
}

func (c *Codec[T]) resolve() error {
	c.once.Do(func() {
		if c.source != nil {
			c.schema = c.source()
		}
		if c.schema == nil {
			c.err = valueErrorf("The schema must be given.")
			return
		}
		c.typ, c.err = c.schema.Type(c.typeName)
	})
	return c.err
}

// Schema gives the modules.
func (c *Codec[T]) Schema() (*Schema, error) {
	if err := c.resolve(); err != nil {
		return nil, err
	}
	return c.schema, nil
}

// Type gives the ASN.1 type.
func (c *Codec[T]) Type() (*Type, error) {
	if err := c.resolve(); err != nil {
		return nil, err
	}
	return c.typ, nil
}

// Decode decodes BER, DER or CER data.
func (c *Codec[T]) Decode(data []byte, options DecodeOptions) (value T, err error) {
	if err := c.resolve(); err != nil {
		return value, err
	}
	element, err := SchemaDecoder{Schema: c.schema, Options: options}.Decode(data, c.typ)
	if err != nil {
		return value, err
	}
	return c.FromElement(element)
}

// Encode encodes a value.
func (c *Codec[T]) Encode(value T, rules EncodingRules) ([]byte, error) {
	return c.encode(value, rules, false)
}

// EncodeChecked encodes a value, after checking it against the constraints of the type.
func (c *Codec[T]) EncodeChecked(value T, rules EncodingRules) ([]byte, error) {
	return c.encode(value, rules, true)
}

func (c *Codec[T]) encode(value T, rules EncodingRules, check bool) ([]byte, error) {
	given, err := c.Value(value)
	if err != nil {
		return nil, err
	}
	return SchemaEncoder{Schema: c.schema, Rules: rules, CheckConstraints: check}.Encode(c.typ, given)
}

// element gives the element of a value: the value is encoded and read back.
func (c *Codec[T]) element(value T) (*Element, error) {
	given, err := c.Value(value)
	if err != nil {
		return nil, err
	}
	node, err := SchemaEncoder{Schema: c.schema}.ToNode(c.typ, given)
	if err != nil {
		return nil, err
	}
	element, err := SchemaDecoder{Schema: c.schema}.DecodeNode(node, c.typ)
	if err != nil {
		return nil, err
	}
	element.given = true
	return element, nil
}

// ToJSON writes a value as JSON, with the JSON Encoding Rules (X.697).
func (c *Codec[T]) ToJSON(value T, indented bool) (string, error) {
	element, err := c.element(value)
	if err != nil {
		return "", err
	}
	return c.schema.ToJSON(element, indented)
}

// FromJSON reads JSON written with the JSON Encoding Rules.
func (c *Codec[T]) FromJSON(json string, options DecodeOptions) (value T, err error) {
	if err := c.resolve(); err != nil {
		return value, err
	}
	element, err := SchemaDecoder{Schema: c.schema, Options: options}.FromJSON(json, c.typ)
	if err != nil {
		return value, err
	}
	return c.FromElement(element)
}

// ToXML writes a value as XML, with the basic XML Encoding Rules (X.693).
func (c *Codec[T]) ToXML(value T, indented bool) (string, error) {
	element, err := c.element(value)
	if err != nil {
		return "", err
	}
	return c.schema.ToXML(element, indented)
}

// FromXML reads XML written with the basic XML Encoding Rules.
func (c *Codec[T]) FromXML(xml string, options DecodeOptions) (value T, err error) {
	if err := c.resolve(); err != nil {
		return value, err
	}
	element, err := SchemaDecoder{Schema: c.schema, Options: options}.FromXML(xml, c.typ)
	if err != nil {
		return value, err
	}
	return c.FromElement(element)
}

// FromElement gives the value of an element decoded as this type.
func (c *Codec[T]) FromElement(element *Element) (value T, err error) {
	if err := c.resolve(); err != nil {
		return value, err
	}
	if element == nil {
		return value, valueErrorf("There is no element to read.")
	}
	if err := fromElementInto(element, reflect.ValueOf(&value).Elem(), c.path()); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}

// Value gives a value in the form Schema.Encode takes.
func (c *Codec[T]) Value(value T) (any, error) {
	if err := c.resolve(); err != nil {
		return nil, err
	}
	return toSchemaValue(reflect.ValueOf(&value).Elem(), c.typ, c.path())
}

func (c *Codec[T]) path() string {
	if c.typ.Name != "" {
		return c.typ.Name
	}
	return c.typ.String()
}

// ---------------------------------------------------------------
// The fields of the Go types.
// ---------------------------------------------------------------

var (
	nodeType    = reflect.TypeOf((*Node)(nil))
	elementType = reflect.TypeOf((*Element)(nil))
	bigIntType  = reflect.TypeOf((*big.Int)(nil))
	timeType    = reflect.TypeOf(time.Time{})
	bitsType    = reflect.TypeOf(BitString{})
	bytesType   = reflect.TypeOf([]byte(nil))
)

// typedField is a field of a struct that stands for a SEQUENCE, a SET or a CHOICE.
type typedField struct {
	index int
	// The name of the component or of the alternative.
	name string
	// What the field is, if not a component: tagDecoded, tagExtensions, tagUnknown.
	role string
}

var typedFields sync.Map // reflect.Type to []typedField

// fieldsOf gives the fields of a struct that have the tag `miniber:"..."`.
func fieldsOf(t reflect.Type) []typedField {
	if found, ok := typedFields.Load(t); ok {
		return found.([]typedField)
	}
	var fields []typedField
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		tag, ok := field.Tag.Lookup("miniber")
		if !ok || !field.IsExported() {
			continue
		}
		name, role, _ := strings.Cut(tag, ",")
		if role == tagUnnamed {
			name, role = "", ""
		}
		fields = append(fields, typedField{index: i, name: name, role: role})
	}
	typedFields.Store(t, fields)
	return fields
}

func isNilable(kind reflect.Kind) bool {
	return kind == reflect.Pointer || kind == reflect.Slice || kind == reflect.Interface || kind == reflect.Map
}

// ---------------------------------------------------------------
// From an element to a Go value.
// ---------------------------------------------------------------

func notInto(e *Element, target reflect.Value, path string) error {
	return valueErrorf("%s: a value of %v can't be given as %v.", path, e.Kind(), target.Type())
}

// implicitStringOf gives the string type an OCTET STRING is tagged as (1988 modules); none if it
// is not.
func implicitStringOf(position *Type) UniversalType {
	if s := shapeOf(position, false); s.kind == shapeOctetText {
		return s.universal
	}
	return NoUniversalType
}

// fromElementInto sets a Go value to the value of an element.
func fromElementInto(e *Element, target reflect.Value, path string) error {
	if done, err := intoLibraryType(e, target); done {
		return err
	}
	switch target.Kind() {
	case reflect.Pointer:
		value := reflect.New(target.Type().Elem())
		if err := fromElementInto(e, value.Elem(), path); err != nil {
			return err
		}
		target.Set(value)
		return nil
	case reflect.Bool:
		value, err := e.Boolean()
		if err != nil {
			return err
		}
		target.SetBool(value)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return intInto(e, target, path)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return uintInto(e, target, path)
	case reflect.Float32, reflect.Float64:
		number, err := e.Real()
		if err != nil {
			return err
		}
		target.SetFloat(number)
		return nil
	case reflect.String:
		return textInto(e, target, path)
	case reflect.Slice:
		return itemsInto(e, target, path)
	case reflect.Struct:
		return structFromElement(e, target, path)
	}
	return notInto(e, target, path)
}

// intoLibraryType sets a Go value that is of a type of the library, a *big.Int, a time or bytes;
// false if it is of another type.
func intoLibraryType(e *Element, target reflect.Value) (bool, error) {
	switch target.Type() {
	case nodeType:
		if node, ok := e.value.(*Node); ok {
			target.Set(reflect.ValueOf(node))
		} else {
			target.Set(reflect.ValueOf(e.node))
		}
	case elementType:
		target.Set(reflect.ValueOf(e))
	case bigIntType:
		number, err := e.Integer()
		if err != nil {
			return true, err
		}
		target.Set(reflect.ValueOf(new(big.Int).Set(number)))
	case timeType:
		value, err := e.Time()
		if err != nil {
			return true, err
		}
		target.Set(reflect.ValueOf(value))
	case bitsType:
		bits, err := e.Bits()
		if err != nil {
			return true, err
		}
		target.Set(reflect.ValueOf(bits))
	case bytesType:
		octets, err := e.Bytes()
		if err != nil {
			return true, err
		}
		target.SetBytes(append([]byte{}, octets...))
	default:
		return false, nil
	}
	return true, nil
}

// intInto sets a signed integer to an INTEGER that fits it.
func intInto(e *Element, target reflect.Value, path string) error {
	number, err := e.Integer()
	if err != nil {
		return err
	}
	if !number.IsInt64() || target.OverflowInt(number.Int64()) {
		return parseErrorf("%s: %s is out of the range of its type, and doesn't fit %v.", path, shortNumber(number), target.Type())
	}
	target.SetInt(number.Int64())
	return nil
}

// uintInto sets an unsigned integer to an INTEGER that fits it.
func uintInto(e *Element, target reflect.Value, path string) error {
	number, err := e.Integer()
	if err != nil {
		return err
	}
	if !number.IsUint64() || target.OverflowUint(number.Uint64()) {
		return parseErrorf("%s: %s is out of the range of its type, and doesn't fit %v.", path, shortNumber(number), target.Type())
	}
	target.SetUint(number.Uint64())
	return nil
}

// textInto sets a string to the text of a string type, to a dotted OBJECT IDENTIFIER, or to the
// text of an OCTET STRING tagged as a string.
func textInto(e *Element, target reflect.Value, path string) error {
	var text string
	var err error
	switch e.Kind() {
	case KindObjectIdentifier, KindRelativeOID:
		text, err = e.ObjectIdentifier()
	case KindOctetString:
		universal := implicitStringOf(e.typ)
		if universal == NoUniversalType {
			return notInto(e, target, path)
		}
		var octets []byte
		if octets, err = e.Bytes(); err == nil {
			text, err = NewNode(UniversalTag(universal), octets).ReadStringAs(universal)
		}
	default:
		text, err = e.Text()
	}
	if err != nil {
		return err
	}
	target.SetString(text)
	return nil
}

// itemsInto sets a slice to the items of a SEQUENCE OF or SET OF.
func itemsInto(e *Element, target reflect.Value, path string) error {
	if !isOfKind(e.Kind()) {
		return notInto(e, target, path)
	}
	items := reflect.MakeSlice(target.Type(), len(e.items), len(e.items))
	for i, item := range e.items {
		if err := fromElementInto(item, items.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	target.Set(items)
	return nil
}

func structFromElement(e *Element, target reflect.Value, path string) error {
	fields := fieldsOf(target.Type())
	switch e.Kind() {
	case KindNull:
		return nil
	case KindChoice:
		return choiceInto(e, fields, target, path)
	case KindSequence, KindSet:
		return componentsInto(e, fields, target, path)
	}
	return notInto(e, target, path)
}

// choiceInto sets the field of a struct that stands for the alternative chosen in a CHOICE.
func choiceInto(e *Element, fields []typedField, target reflect.Value, path string) error {
	var unknown *Node
	if !e.hasChoice && e.chosen != nil {
		unknown, _ = e.chosen.value.(*Node) // of a later version of the type
	}
	for _, f := range fields {
		switch {
		case f.role == tagUnknown && unknown != nil:
			return fromRaw(unknown, target.Field(f.index), path)
		case f.role == "" && e.hasChoice && e.chosen != nil && f.name == e.choice:
			return fromElementInto(e.chosen, target.Field(f.index), path+"."+f.name)
		}
	}
	if e.hasChoice && e.chosen != nil {
		return valueErrorf("%s: %v has no field for the alternative %s.", path, target.Type(), e.choice)
	}
	if unknown != nil {
		return valueErrorf("%s: %v has no field for an alternative of a later version.", path, target.Type())
	}
	return parseErrorf("%s: no alternative chosen.", path)
}

// componentsInto sets the fields of a struct that stand for the components of a SEQUENCE or SET.
func componentsInto(e *Element, fields []typedField, target reflect.Value, path string) error {
	for _, f := range fields {
		field := target.Field(f.index)
		if f.role == tagExtensions {
			if err := extensionsInto(e, field, path); err != nil {
				return err
			}
			continue
		}
		if err := componentInto(e, f, field, path); err != nil {
			return err
		}
	}
	return nil
}

// extensionsInto sets the field for the components of later versions, if the value has any.
func extensionsInto(e *Element, field reflect.Value, path string) error {
	if len(e.unknownExtensions) == 0 {
		return nil
	}
	if field.Type() != reflect.TypeOf([]*Node(nil)) {
		return valueErrorf("%s: the field for the components of later versions must be a []*Node.", path)
	}
	field.Set(reflect.ValueOf(append([]*Node{}, e.unknownExtensions...)))
	return nil
}

// componentInto sets a field to the component it stands for, if the value has it.
func componentInto(e *Element, f typedField, field reflect.Value, path string) error {
	component := e.Field(f.name)
	if component == nil {
		return nil
	}
	inner := path + "." + f.name
	if f.role == tagDecoded {
		return decodedInto(component, field, inner)
	}
	// A DEFAULT the library can't give as a value (one of a NULL, or a value it can't read): left
	// out.
	if component.isDefault && component.value == nil && component.node == nil {
		return nil
	}
	return fromElementInto(component, field, inner)
}

func fromRaw(node *Node, target reflect.Value, path string) error {
	if target.Type() != nodeType {
		return valueErrorf("%s: the field must be a *Node.", path)
	}
	target.Set(reflect.ValueOf(node))
	return nil
}

// decodedInto sets the field with the value in a component as it was decoded, with the type found
// for it: the element, the elements of a list, or the value of the type the schema says.
func decodedInto(component *Element, target reflect.Value, path string) error {
	switch {
	case target.Type() == reflect.TypeOf([]*Element(nil)):
		items := make([]*Element, len(component.items))
		for i, item := range component.items {
			items[i] = item.definedValue
		}
		target.Set(reflect.ValueOf(items))
	case component.definedValue == nil:
	case target.Type() == elementType:
		target.Set(reflect.ValueOf(component.definedValue))
	default:
		return fromElementInto(component.definedValue, target, path)
	}
	return nil
}

// ---------------------------------------------------------------
// From a Go value to the values the schema encodes.
// ---------------------------------------------------------------

// toSchemaValue gives a Go value in the form the schema encodes; nil for a value that is not
// there.
func toSchemaValue(v reflect.Value, position *Type, path string) (any, error) {
	if isNilable(v.Kind()) && v.IsNil() {
		return nil, nil
	}
	switch v.Type() {
	case nodeType, elementType, bigIntType, timeType, bitsType:
		return v.Interface(), nil
	case bytesType:
		return v.Bytes(), nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		return toSchemaValue(v.Elem(), position, path)
	case reflect.Bool:
		return v.Bool(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint(), nil
	case reflect.Float32, reflect.Float64:
		return v.Float(), nil
	case reflect.String:
		if universal := implicitStringOf(position); universal != NoUniversalType {
			octets, err := stringContents(universal, v.String())
			if err != nil {
				return nil, valueErrorf("%s: %s", path, err.Error())
			}
			return octets, nil
		}
		return v.String(), nil
	case reflect.Slice, reflect.Array:
		var itemType *Type
		if definition := position.Resolve(); definition != nil {
			itemType = definition.ElementType
		}
		items := make([]any, v.Len())
		for i := range items {
			item, err := toSchemaValue(v.Index(i), itemType, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			items[i] = item
		}
		return items, nil
	case reflect.Struct:
		return structToSchemaValue(v, position, path)
	}
	return nil, valueErrorf("%s: a value of %v can't be encoded.", path, v.Type())
}

func structToSchemaValue(v reflect.Value, position *Type, path string) (any, error) {
	definition := position.Resolve()
	if definition == nil {
		return nil, valueErrorf("%s: a value of %v can't be encoded: its ASN.1 type is not known.", path, v.Type())
	}
	fields := fieldsOf(v.Type())
	switch definition.Kind {
	case KindNull:
		return nil, nil
	case KindChoice:
		return choiceOfStruct(v, fields, definition, path)
	case KindSequence, KindSet:
		return componentsOfStruct(v, fields, definition, path)
	}
	return nil, valueErrorf("%s: a value of %v can't be given as %v.", path, definition.Kind, v.Type())
}

// isUnset reports a field without a value: nil, or the zero value of a type that has no nil.
func isUnset(field reflect.Value) bool {
	if isNilable(field.Kind()) {
		return field.IsNil()
	}
	return field.IsZero()
}

// choiceOfStruct gives the alternative of a CHOICE that the one field set in a struct stands for.
func choiceOfStruct(v reflect.Value, fields []typedField, definition *Type, path string) (any, error) {
	var chosen any
	set := 0
	for _, f := range fields {
		field := v.Field(f.index)
		if f.role == tagDecoded || isUnset(field) {
			continue
		}
		set++
		if f.role == tagUnknown {
			chosen = field.Interface()
			continue
		}
		c := componentNamed(definition, f.name)
		if c == nil {
			return nil, valueErrorf("%s: %s is not an alternative of %v.", path, f.name, definition)
		}
		value, err := toSchemaValue(field, c.Type, path+"."+f.name)
		if err != nil {
			return nil, err
		}
		chosen = &Choice{c.Name, value}
	}
	if set != 1 {
		return nil, valueErrorf("%s: one alternative must be set, found %d.", path, set)
	}
	return chosen, nil
}

// componentsOfStruct gives the components of a SEQUENCE or SET that the fields of a struct stand
// for.
func componentsOfStruct(v reflect.Value, fields []typedField, definition *Type, path string) (any, error) {
	values := &elementFields{}
	for _, f := range fields {
		field := v.Field(f.index)
		if f.role == tagDecoded {
			continue // not used to encode
		}
		if f.role == tagExtensions {
			unknown, ok := field.Interface().([]*Node)
			if !ok {
				return nil, valueErrorf("%s: the field for the components of later versions must be a []*Node.", path)
			}
			values.unknown = append(values.unknown, unknown...)
			continue
		}
		c := componentNamed(definition, f.name)
		if c == nil {
			return nil, valueErrorf("%s: %s is not a component of %v.", path, f.name, definition)
		}
		value, there, err := componentOfField(field, c, path)
		if err != nil {
			return nil, err
		}
		if there {
			values.names = append(values.names, c.Name)
			values.values = append(values.values, value)
		}
	}
	return values, nil
}

// componentOfField gives the value of a component from its field; false if the field has no value
// to encode.
func componentOfField(field reflect.Value, c *Component, path string) (value any, there bool, err error) {
	if !isNilable(field.Kind()) || !field.IsNil() {
		value, err = toSchemaValue(field, c.Type, path+"."+c.Name)
		return value, err == nil, err
	}
	// Not there. A slice that must be there is an empty one; anything else is missing, which
	// encoding says.
	if c.CanBeAbsent() || field.Kind() != reflect.Slice {
		return nil, false, nil
	}
	if field.Type() == bytesType {
		return []byte{}, true, nil
	}
	return []any{}, true, nil
}
