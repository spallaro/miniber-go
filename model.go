package miniber

import (
	"math/big"
	"strings"
)

// defaultWord is DEFAULT as it is written between a component or a field and its value.
const defaultWord = " DEFAULT "

// What ASN.1 modules are made of: modules, types, values, and the information object classes,
// objects and object sets of X.681.

// TagDefault is the tagging environment of a module (X.680 13.1).
type TagDefault int

// The tagging environments.
const (
	ExplicitTags TagDefault = iota
	ImplicitTags
	AutomaticTags
)

func (d TagDefault) String() string {
	return [...]string{"Explicit", "Implicit", "Automatic"}[d]
}

// TagMode is how a tag is applied (X.680 31.2).
type TagMode int

// The modes of a tag.
const (
	// NoTagMode is the mode of a type without a tag.
	NoTagMode TagMode = iota
	// ExplicitMode: the tag wraps the encoding of the inner type ([n] EXPLICIT).
	ExplicitMode
	// ImplicitMode: the tag replaces the tag of the inner type ([n] IMPLICIT).
	ImplicitMode
)

func (m TagMode) String() string {
	return [...]string{"", "Explicit", "Implicit"}[m]
}

// TypeKind is the kind of an ASN.1 type.
type TypeKind int

// The kinds of an ASN.1 type.
const (
	KindBoolean TypeKind = iota
	KindInteger
	KindEnumerated
	KindReal
	KindNull
	KindBitString
	KindOctetString
	KindObjectIdentifier
	KindRelativeOID
	// KindCharacterString is a restricted character string: UniversalType says which one.
	KindCharacterString
	// KindTime is UTCTime, GeneralizedTime and the X.680 time types: UniversalType says which one.
	KindTime
	KindSequence
	KindSet
	KindSequenceOf
	KindSetOf
	KindChoice
	// KindAny is ANY or ANY DEFINED BY (1988 syntax).
	KindAny
	// KindOpenType is a type MiniBer can't describe (information object class fields,
	// parameterized references, INSTANCE OF): its values are kept as plain nodes.
	KindOpenType
	// KindOther is EXTERNAL, EMBEDDED PDV, CHARACTER STRING.
	KindOther
	// KindReference is a reference to a type defined elsewhere: see ReferenceName and Resolve.
	KindReference
)

var typeKindNames = [...]string{
	"Boolean", "Integer", "Enumerated", "Real", "Null", "BitString", "OctetString", "ObjectIdentifier",
	"RelativeOid", "CharacterString", "Time", "Sequence", "Set", "SequenceOf", "SetOf", "Choice", "Any",
	"OpenType", "Other", "Reference",
}

func (k TypeKind) String() string { return typeKindNames[k] }

// ValueKind is the kind of an ASN.1 value in the text of a module.
type ValueKind int

// The kinds of a value.
const (
	ValueInteger ValueKind = iota
	ValueBoolean
	ValueNull
	// ValueString is "text".
	ValueString
	// ValueBinaryString is '0101'B.
	ValueBinaryString
	// ValueHexString is '0AFF'H.
	ValueHexString
	// ValueIdentifier is a name: a value reference, a named number, an enumeration item; Number
	// is set for name(number).
	ValueIdentifier
	// ValueBraces is { ... }: OBJECT IDENTIFIER, SEQUENCE, SET, BIT STRING named bits... Elements
	// has the contents.
	ValueBraces
	// ValueChoice is name : value, a CHOICE value.
	ValueChoice
	// ValueSpecial is MIN, MAX, PLUS-INFINITY, MINUS-INFINITY.
	ValueSpecial
	// ValueReal is a real number with a fraction or an exponent: 3.14, 1.5E3.
	ValueReal
)

// NoUniversalType is the universal type of a type that has none: a CHOICE, ANY, an open type, a
// reference.
const NoUniversalType UniversalType = -1

// NamedNumber is a name and number: INTEGER named numbers, ENUMERATED items, BIT STRING named
// bits.
type NamedNumber struct {
	Name string
	// Number is the number, once resolved (ENUMERATED items without a number are numbered
	// automatically).
	Number *big.Int
	// Value is the value as written (a number, or a value reference); nil if not written.
	Value *Value
	// IsExtensionAddition is true for ENUMERATED items after the extension marker.
	IsExtensionAddition bool
}

func newNamedNumber(name string, value *Value, isExtension bool) *NamedNumber {
	return &NamedNumber{Name: name, Number: new(big.Int), Value: value, IsExtensionAddition: isExtension}
}

func (n *NamedNumber) String() string {
	return n.Name + "(" + n.Number.String() + ")"
}

// isStructuredDefault reports the types whose DEFAULT is given as a node, built from the value
// written in the module, and as the element decoded from it: a REAL, and what has other values
// inside.
func isStructuredDefault(definition *Type) bool {
	if definition == nil {
		return false
	}
	switch definition.Kind {
	case KindReal, KindSequence, KindSet, KindSequenceOf, KindSetOf, KindChoice:
		return true
	}
	return false
}

// Component is a component of a SEQUENCE or SET, or an alternative of a CHOICE.
type Component struct {
	// Name is the name; empty for a component without one (1988 syntax).
	Name string
	Type *Type
	// IsOptional is true for OPTIONAL.
	IsOptional bool
	// DefaultValue is the DEFAULT value, or nil.
	DefaultValue *Value
	// IsExtensionAddition is true for components after the extension marker "...".
	IsExtensionAddition bool
	Line                int
	Column              int

	// For COMPONENTS OF: the type whose components are included (replaced by them when the
	// modules are resolved).
	componentsOf *Type
}

func newComponent(name string, t *Type, optional bool, defaultValue *Value, isExtension bool, line, column int) *Component {
	return &Component{Name: name, Type: t, IsOptional: optional, DefaultValue: defaultValue,
		IsExtensionAddition: isExtension, Line: line, Column: column}
}

// CanBeAbsent reports whether the component can be absent: OPTIONAL, DEFAULT, or an extension
// addition.
func (c *Component) CanBeAbsent() bool {
	return c.IsOptional || c.DefaultValue != nil || c.IsExtensionAddition
}

func (c *Component) with(t *Type, isExtension bool) *Component {
	return newComponent(c.Name, t, c.IsOptional, c.DefaultValue, isExtension, c.Line, c.Column)
}

func (c *Component) String() string {
	text := c.Name + " " + c.Type.String()
	if c.IsOptional {
		text += " OPTIONAL"
	}
	if c.DefaultValue != nil {
		text += defaultWord + c.DefaultValue.String()
	}
	return text
}

// Value is a value written in the text of a module: DEFAULT values and value assignments.
type Value struct {
	Kind ValueKind
	// Text is the value as written: the number, the name, the string without quotes, the digits
	// of a binary or hexadecimal string.
	Text string
	// Number is the integer value: of a number, of name(number), or of a value reference to an
	// INTEGER once resolved. Nil if there is none.
	Number *big.Int
	// ObjectIdentifier is the dotted OBJECT IDENTIFIER (or RELATIVE-OID), once resolved.
	ObjectIdentifier string
	// Elements: for braces, the values inside, in order (commas are not kept); for a CHOICE
	// value, the chosen value.
	Elements []*Value
	Line     int
	Column   int

	// For name(number) in braces: the number as written.
	writtenNumber *big.Int
	// For a name inside a DEFAULT value: the value assignment it refers to, if it is one.
	referenced *ValueAssignment
	// name{...}: a parameterized value. Where the "{" is among the tokens of the module, and what
	// was given for the parameters of the type the value is written in.
	argumentsStart int
	environment    *environment
	// { ... }: where the "{" is among the tokens of the module. After a name inside other braces,
	// it is what is given for the parameters of a parameterized value: { 1 2 arc{3} }.
	bracesStart int
}

func newValue(kind ValueKind, text string, line, column int) *Value {
	return &Value{Kind: kind, Text: text, Line: line, Column: column, argumentsStart: -1, bracesStart: -1}
}

func (v *Value) String() string {
	switch v.Kind {
	case ValueString:
		return `"` + v.Text + `"`
	case ValueBinaryString:
		return "'" + v.Text + "'B"
	case ValueHexString:
		return "'" + v.Text + "'H"
	case ValueBraces:
		return "{ " + joinStrings(v.Elements, " ") + " }"
	case ValueChoice:
		return v.Text + " : " + v.Elements[0].String()
	}
	if v.Kind == ValueIdentifier && v.writtenNumber != nil {
		return v.Text + "(" + v.writtenNumber.String() + ")"
	}
	return v.Text
}

// joinStrings joins what the items say of themselves.
func joinStrings[T interface{ String() string }](items []T, separator string) string {
	parts := make([]string, len(items))
	for i, item := range items {
		parts[i] = item.String()
	}
	return strings.Join(parts, separator)
}

// ValueAssignment is a value assignment: name Type ::= value.
type ValueAssignment struct {
	Name   string
	Type   *Type
	Value  *Value
	Module *Module

	// Where the "{" of the value is among the tokens of the module, if the value is in braces and
	// its type is a plain reference: it may turn out to be an information object. -1 otherwise.
	bodyStart int
}

func (a *ValueAssignment) String() string {
	return a.Name + " " + a.Type.String() + " ::= " + a.Value.String()
}

// atReference is "@component" in a table constraint (X.682 10.7): the component that identifies
// the object.
type atReference struct {
	// The dots after "@": 1 for a component of the innermost SEQUENCE or SET the constraint is
	// written in, one more for each level out; 0 for a path from the outermost.
	levels int
	// The component, and the components inside it.
	path []string
}

func (r *atReference) String() string { return strings.Join(r.path, ".") }

type parameterKind int

const (
	parameterType parameterKind = iota
	parameterValue
	parameterObject
	parameterObjectSet
	parameterClass
	parameterValueSet
	parameterUnsupported
)

// parameter is a parameter of a parameterized type (X.683 8): "Name", or "Governor : name".
type parameter struct {
	name        string
	hasGovernor bool
	// The governor, when it is a reference: a type or a class. Empty for other types (INTEGER...).
	governor       string
	governorModule string
}

// parameterizedType is "Name { parameters } ::= Type", kept as it is: the type is read each time
// it is used, with what is given for the parameters.
type parameterizedType struct {
	name       string
	module     *Module
	parameters []*parameter
	bodyStart  int
	// For a parameterized object or object set, "name { parameters } CLASS ::= { ... }": the
	// class as written (it can be one of the parameters), and whether it is a set.
	governor       string
	governorModule string
	isSet          bool
	// Name { parameters } Type ::= { values }: a parameterized set of values of a type. The body
	// starts at the type.
	isValueSet bool
	line       int
	column     int
}

// argument is what is given for a parameter where a parameterized type is used.
type argument struct {
	typ       *Type
	value     *Value
	object    *Object
	objectSet *ObjectSet
	// For a parameter that stands for a class: AlgorithmIdentifier{SIGNATURE-ALGORITHM, {...}}.
	class *ObjectClass
	// An object given by name, until it is found.
	reference string
	// As written, with the parameters of the type it is written in replaced.
	text string
}

// environment is what was given for the parameters of a parameterized type, by name, in the order
// of the parameters.
type environment = ordered[*argument]

// pendingSet is "Name GOVERNOR ::= { ... }", kept until the modules are resolved: an object set
// if the governor is a class.
type pendingSet struct {
	name           string
	governor       string
	governorModule string
	bodyStart      int
	line           int
	column         int
	// Name CLASS{...} ::= { ... }: where the "{" of what is given for the parameters of the class is.
	governorArguments int
}

// governorStart is where the governor is among the tokens: one name, or Module.Name, then "::="
// and the "{".
func (p *pendingSet) governorStart() int {
	if p.governorArguments >= 0 {
		return p.governorArguments - 1
	}
	if p.governorModule != "" {
		return p.bodyStart - 4
	}
	return p.bodyStart - 2
}

// importedModule is a module named in IMPORTS, with the position of its name.
type importedModule struct {
	// The name as written; the name of the module with the same identifier, if no module has that
	// name.
	module string
	line   int
	column int
	// The identifier written after the name: FROM Name { iso(1) ... }.
	identifier *Value
}

// ordered is a map that keeps the order its keys were added in.
type ordered[V any] struct {
	keys  []string
	items map[string]V
}

func (o *ordered[V]) get(key string) (V, bool) {
	if o == nil {
		var none V
		return none, false
	}
	value, ok := o.items[key]
	return value, ok
}

// at gives the value of a key; the zero value if there is none.
func (o *ordered[V]) at(key string) V {
	if o == nil {
		var none V
		return none
	}
	return o.items[key]
}

func (o *ordered[V]) has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.items[key]
	return ok
}

func (o *ordered[V]) set(key string, value V) {
	if o.items == nil {
		o.items = map[string]V{}
	}
	if _, ok := o.items[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.items[key] = value
}

func (o *ordered[V]) remove(key string) {
	if _, ok := o.items[key]; !ok {
		return
	}
	delete(o.items, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

func (o *ordered[V]) len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// values gives the values in the order their keys were added.
func (o *ordered[V]) values() []V {
	if o == nil {
		return nil
	}
	values := make([]V, len(o.keys))
	for i, key := range o.keys {
		values[i] = o.items[key]
	}
	return values
}

// Module is an ASN.1 module: its type and value assignments.
type Module struct {
	Name string
	// ObjectIdentifier is the module identifier (DefinitiveIdentification), dotted, if given and
	// resolvable.
	ObjectIdentifier string
	TagDefault       TagDefault
	// ExtensibilityImplied is EXTENSIBILITY IMPLIED: every SEQUENCE, SET, CHOICE and ENUMERATED
	// is extensible.
	ExtensibilityImplied bool
	Line                 int
	Column               int

	types      ordered[*Type]
	values     ordered[*ValueAssignment]
	imports    ordered[string]
	classes    ordered[*ObjectClass]
	objects    ordered[*Object]
	objectSets ordered[*ObjectSet]

	// The module identifier as written, resolved into ObjectIdentifier.
	headerOID *Value
	// Until the modules are resolved: objects and object sets are read then, when their classes
	// are known, from the tokens of the module.
	pendingSets []*pendingSet
	// Their names: asked for every assignment of the module.
	pendingSetNames      map[string]bool
	parameterized        ordered[*parameterizedType]
	parameterizedObjects ordered[*parameterizedType]
	parameterizedValues  ordered[*parameterizedType]
	parameterizedClasses ordered[*parameterizedType]
	tokens               []*token
	// Names of assignments that were passed over (classes, object sets, parameterized
	// assignments, MACROs): references to them become open types instead of errors.
	unsupportedNames map[string]bool
	importedModules  []*importedModule
}

func newModule(name string, line, column int) *Module {
	return &Module{Name: name, Line: line, Column: column, unsupportedNames: map[string]bool{}}
}

func (m *Module) String() string { return m.Name }

// Types gives the type assignments, in the order of the text.
func (m *Module) Types() []*Type { return m.types.values() }

// Type gives the type assigned to a name; nil if there is none.
func (m *Module) Type(name string) *Type { return m.types.at(name) }

// Values gives the value assignments, in the order of the text.
func (m *Module) Values() []*ValueAssignment { return m.values.values() }

// Value gives the value assigned to a name; nil if there is none.
func (m *Module) Value(name string) *ValueAssignment { return m.values.at(name) }

// Imports gives the imported symbols, in the order of the text.
func (m *Module) Imports() []string { return append([]string(nil), m.imports.keys...) }

// ImportedFrom gives the name of the module a symbol is imported from; false if it is not
// imported.
func (m *Module) ImportedFrom(symbol string) (string, bool) { return m.imports.get(symbol) }

// Classes gives the information object classes (X.681), in the order of the text.
func (m *Module) Classes() []*ObjectClass { return m.classes.values() }

// Class gives the information object class of a name; nil if there is none.
func (m *Module) Class(name string) *ObjectClass { return m.classes.at(name) }

// Objects gives the information objects (X.681), in the order they were read.
func (m *Module) Objects() []*Object { return m.objects.values() }

// Object gives the information object of a name; nil if there is none.
func (m *Module) Object(name string) *Object { return m.objects.at(name) }

// ObjectSets gives the information object sets (X.681), in the order they were read.
func (m *Module) ObjectSets() []*ObjectSet { return m.objectSets.values() }

// ObjectSet gives the information object set of a name; nil if there is none.
func (m *Module) ObjectSet(name string) *ObjectSet { return m.objectSets.at(name) }

// Type is an ASN.1 type, as written in a module.
//
// Tag and TagMode describe the tag written on this type (after automatic tagging). A reference
// keeps its own tag; Resolve gives the definition it refers to. Types come from a Schema, and are
// not to be changed.
type Type struct {
	Kind TypeKind
	// Module is the module where the type is written.
	Module *Module
	// Name is the name, for types defined by a type assignment (Name ::= ...); empty for inner
	// types.
	Name string
	// UniversalType is the universal type, for built-in types (e.g. TypeUTF8String for a
	// character string, TypeUTCTime for a time, TypeSequence for a SEQUENCE). NoUniversalType for
	// CHOICE, ANY, open types and references.
	UniversalType UniversalType
	// Tag is the tag written on this type ([APPLICATION 1], [0]...), or nil.
	Tag *Tag
	// TagMode is the mode of the tag, as resolved from the text (IMPLICIT/EXPLICIT) and the
	// module's tag default. NoTagMode if the type has no tag.
	TagMode TagMode
	// Components are the components of a SEQUENCE or SET, the alternatives of a CHOICE
	// (COMPONENTS OF already replaced).
	Components []*Component
	// IsExtensible is true if SEQUENCE, SET, CHOICE or ENUMERATED has the extension marker "...".
	IsExtensible bool
	// ElementType is the element type of SEQUENCE OF and SET OF.
	ElementType *Type
	// ElementName is the element name of SEQUENCE OF and SET OF, if written (SEQUENCE OF name
	// Type).
	ElementName string
	// NamedNumbers are the named numbers of INTEGER, the items of ENUMERATED, the named bits of
	// BIT STRING.
	NamedNumbers []*NamedNumber
	// DefinedBy: for ANY DEFINED BY, the name of the component that identifies the type.
	DefinedBy string
	// ReferenceName: for references, the name of the referenced type.
	ReferenceName string
	// ReferenceModule: for references written as Module.Type, the module name.
	ReferenceModule string
	// Target: for references, once resolved, the referenced type. Nil if it comes from a module
	// that was not given (see Schema.Diagnostics).
	Target *Type
	// ClassField: for a type written as a field of an information object class, the field.
	// EXTENSION.&id is a reference to the type of the field; EXTENSION.&ExtnType is an open type.
	ClassField *ClassField
	// ObjectSet is the object set of a table constraint (X.682 10), e.g. CertExtensions for
	// EXTENSION.&ExtnType({CertExtensions}{@extnID}): the value is of an object of the set, the
	// one DefinedBy says.
	ObjectSet *ObjectSet
	// Contained is the type of a contents constraint (X.682 11): for OCTET STRING (CONTAINING
	// Type) and BIT STRING (CONTAINING Type), the type of the value encoded in the string.
	Contained *Type
	// Constraint is the constraint text, if any (e.g. "SIZE (1..MAX)"), as written.
	Constraint string
	Line       int
	Column     int

	// The mode written in the text, if any.
	writtenTagMode TagMode
	// Name{...}: where the "{" is among the tokens of the module; -1 for a plain reference.
	argumentsStart int
	// CLASS{...}.&field: where the "{" is, for a field of a parameterized class.
	classArgumentsStart int
	// identifier < Type, a selection type (X.680 30): the alternative, and the CHOICE as written.
	selection   string
	selectionOf *Type
	// CLASS.&field as written, until the modules are resolved.
	classReference string
	classModule    string
	classFieldPath string
	// The class of an INSTANCE OF, on the two components it stands for.
	instanceOf string
	// ({ObjectSet}...): where the "{" is among the tokens of the module.
	tableStart int
	// ({ObjectSet}{@a, @.b}): the components that say which object of the set the value is of.
	atComponents []*atReference
	// For a type read as part of a parameterized type: what was given for the parameters.
	environment *environment
	// For a parameterized type read for one of its uses: the names of what was given for its
	// parameters, when each has one (a type, a value, an object or an object set by name).
	argumentNames []string
	// True when Constraint is a single value range, "(lower..upper)", whose bounds could be
	// resolved (numbers, MIN, MAX, INTEGER value references) and that is not extensible.
	hasValueRange bool
	// Bounds of the value range; nil for MIN and MAX.
	rangeMinimum *big.Int
	rangeMaximum *big.Int
	// The components as they were read. The copies of a type share them: see clone.
	parsedComponents *[]*Component
}

func newType(kind TypeKind, module *Module, line, column int) *Type {
	return &Type{Kind: kind, Module: module, Line: line, Column: column, UniversalType: NoUniversalType,
		argumentsStart: -1, classArgumentsStart: -1, tableStart: -1, parsedComponents: new([]*Component)}
}

// Resolve gives the definition behind references: it follows Target until a type that is not a
// reference. Nil if a reference can't be resolved (an import from a module that was not given).
// The tags of the references followed are not part of the result: see Tag on each type.
func (t *Type) Resolve() *Type {
	for guard := 0; t != nil && t.Kind == KindReference; guard++ {
		if guard > 1000 {
			return nil
		}
		t = t.Target
	}
	return t
}

// clone gives a copy that shares what this type refers to.
func (t *Type) clone() *Type {
	copied := *t
	return &copied
}

func (t *Type) String() string {
	var text strings.Builder
	if t.Tag != nil {
		t.writeTag(&text)
	}
	switch t.Kind {
	case KindReference:
		if t.ReferenceModule != "" {
			text.WriteString(t.ReferenceModule + ".")
		}
		text.WriteString(t.ReferenceName)
	case KindSequence, KindSet, KindChoice:
		t.writeComponents(&text)
	case KindSequenceOf, KindSetOf:
		t.writeCollection(&text)
	case KindAny:
		if t.DefinedBy != "" {
			text.WriteString("ANY DEFINED BY " + t.DefinedBy)
		} else {
			text.WriteString("ANY")
		}
	case KindOpenType:
		if t.ClassField != nil {
			text.WriteString(t.classReference + "." + t.classFieldPath)
		} else {
			text.WriteString("open type")
		}
	default:
		text.WriteString(keywordFor(t.Kind, t.UniversalType))
		if len(t.NamedNumbers) > 0 {
			text.WriteString(" { " + joinStrings(t.NamedNumbers, ", ") + " }")
		}
	}
	return text.String()
}

// writeTag writes the tag of the type, and how it is applied.
func (t *Type) writeTag(text *strings.Builder) {
	text.WriteString(t.Tag.String() + " ")
	switch t.TagMode {
	case ExplicitMode:
		text.WriteString("EXPLICIT ")
	case ImplicitMode:
		text.WriteString("IMPLICIT ")
	}
}

// writeComponents writes a SEQUENCE, a SET or a CHOICE with its components.
func (t *Type) writeComponents(text *strings.Builder) {
	switch t.Kind {
	case KindSequence:
		text.WriteString("SEQUENCE")
	case KindSet:
		text.WriteString("SET")
	case KindChoice:
		text.WriteString("CHOICE")
	}
	text.WriteString(" { " + joinStrings(t.Components, ", "))
	if t.IsExtensible {
		if len(t.Components) > 0 {
			text.WriteString(", ...")
		} else {
			text.WriteString("...")
		}
	}
	text.WriteString(" }")
}

// writeCollection writes a SEQUENCE OF or a SET OF with its element.
func (t *Type) writeCollection(text *strings.Builder) {
	if t.Kind == KindSequenceOf {
		text.WriteString("SEQUENCE OF ")
	} else {
		text.WriteString("SET OF ")
	}
	if t.ElementName != "" {
		text.WriteString(t.ElementName + " ")
	}
	if t.ElementType != nil {
		text.WriteString(t.ElementType.String())
	}
}

func keywordFor(kind TypeKind, universal UniversalType) string {
	switch kind {
	case KindBoolean:
		return "BOOLEAN"
	case KindInteger:
		return "INTEGER"
	case KindEnumerated:
		return "ENUMERATED"
	case KindReal:
		return "REAL"
	case KindNull:
		return "NULL"
	case KindBitString:
		return "BIT STRING"
	case KindOctetString:
		return "OCTET STRING"
	case KindObjectIdentifier:
		return "OBJECT IDENTIFIER"
	case KindRelativeOID:
		return "RELATIVE-OID"
	}
	switch universal {
	case TypeUTF8String:
		return "UTF8String"
	case TypeIA5String:
		return "IA5String"
	case TypeBMPString:
		return "BMPString"
	case TypeUTCTime:
		return "UTCTime"
	case TypeExternal:
		return "EXTERNAL"
	case TypeEmbeddedPDV:
		return "EMBEDDED PDV"
	case TypeCharacterString:
		return "CHARACTER STRING"
	case TypeTimeOfDay:
		return "TIME-OF-DAY"
	case TypeDateTime:
		return "DATE-TIME"
	case TypeDate:
		return "DATE"
	case TypeDuration:
		return "DURATION"
	case TypeTime:
		return "TIME"
	case TypeT61String:
		return "TeletexString"
	case TypeObjectDescriptor:
		return "ObjectDescriptor"
	case TypeOIDIRI:
		return "OID-IRI"
	case TypeRelativeOIDIRI:
		return "RELATIVE-OID-IRI"
	case NoUniversalType:
		return kind.String()
	}
	return universal.String()
}

// ---------------------------------------------------------------
// Information object classes (X.681).
// ---------------------------------------------------------------

// FieldKind is what a field of an information object class holds (X.681 9).
type FieldKind int

// The kinds of a field.
const (
	// FieldType is a type: &Type.
	FieldType FieldKind = iota
	// FieldFixedTypeValue is a value of a given type: &id OBJECT IDENTIFIER.
	FieldFixedTypeValue
	// FieldVariableTypeValue is a value of the type held by another field: &value &Type.
	FieldVariableTypeValue
	// FieldValueSet is a set of values of a given type: &Values INTEGER.
	FieldValueSet
	// FieldVariableTypeValueSet is a set of values of the type held by another field: &Values &Type.
	FieldVariableTypeValueSet
	// FieldObject is an object of a class: &algorithm ALGORITHM.
	FieldObject
	// FieldObjectSet is a set of objects of a class: &Algorithms ALGORITHM.
	FieldObjectSet
)

var fieldKindNames = [...]string{
	"Type", "FixedTypeValue", "VariableTypeValue", "ValueSet", "VariableTypeValueSet", "Object", "ObjectSet",
}

func (k FieldKind) String() string { return fieldKindNames[k] }

// ClassField is a field of an information object class.
type ClassField struct {
	// Name is the name, without the ampersand: "id" for &id, "Type" for &Type.
	Name string
	Kind FieldKind
	// Type is the type of the values: for FieldFixedTypeValue and FieldValueSet.
	Type *Type
	// TypeField is the field that holds the type of the values, as written (e.g. "&Type"): for
	// FieldVariableTypeValue and FieldVariableTypeValueSet.
	TypeField string
	// ClassName is the name of the class of the objects: for FieldObject and FieldObjectSet.
	ClassName string
	// Class is the class of the objects; nil if it is of a module that was not given.
	Class *ObjectClass
	// IsUnique is UNIQUE: no two objects of a set have the same value in this field, which so
	// identifies them.
	IsUnique   bool
	IsOptional bool
	// HasDefault is true if the field has a DEFAULT, of any kind.
	HasDefault bool
	// DefaultValue is the DEFAULT of a FieldFixedTypeValue or FieldVariableTypeValue field.
	DefaultValue *Value
	// DefaultType is the DEFAULT of a FieldType field.
	DefaultType *Type
	Line        int
	Column      int
}

// CanBeAbsent reports whether an object can leave the field out: OPTIONAL or with a DEFAULT.
func (f *ClassField) CanBeAbsent() bool { return f.IsOptional || f.HasDefault }

// String gives the ASN.1 notation, e.g. "&id OBJECT IDENTIFIER UNIQUE".
func (f *ClassField) String() string {
	text := "&" + f.Name
	if f.Type != nil {
		text += " " + f.Type.String()
	}
	if f.TypeField != "" {
		text += " " + f.TypeField
	}
	if f.ClassName != "" {
		text += " " + f.ClassName
	}
	if f.IsUnique {
		text += " UNIQUE"
	}
	if f.IsOptional {
		text += " OPTIONAL"
	}
	switch {
	case f.DefaultValue != nil:
		text += defaultWord + f.DefaultValue.String()
	case f.DefaultType != nil:
		text += defaultWord + f.DefaultType.String()
	case f.HasDefault:
		text += " DEFAULT ..."
	}
	return text
}

// SyntaxItem is an item of the WITH SYNTAX of a class (X.681 10): a word to write, a field to
// give, or a group of items that can be left out.
type SyntaxItem struct {
	// Literal is a word (or a comma) written as it is, e.g. "IDENTIFIED" or "BY"; empty for a
	// field or a group.
	Literal string
	// Field is the name of a field, without the ampersand; empty for a word or a group.
	Field string
	// Group are the items of an optional group, written in brackets; nil for a word or a field.
	Group []*SyntaxItem
}

func (s *SyntaxItem) String() string {
	switch {
	case s.Literal != "":
		return s.Literal
	case s.Field != "":
		return "&" + s.Field
	}
	return "[" + joinStrings(s.Group, " ") + "]"
}

func withoutAmpersand(name string) string {
	return strings.TrimPrefix(name, "&")
}

// ObjectClass is an information object class (X.681): the definition of the rows of a table, each
// row being an information object, e.g. the extensions of a certificate with their identifier and
// their type.
type ObjectClass struct {
	Name string
	// Module is the module the class is defined in.
	Module *Module
	// Fields are the fields, in the order of the definition.
	Fields []*ClassField
	// Syntax is the WITH SYNTAX of the class: how its objects are written. Nil if it has none
	// (objects are then written as a list of fields: { &id value, &Type Type }).
	Syntax []*SyntaxItem
	Line   int
	Column int
}

// Field gives a field by name, with or without the ampersand; nil if the class has no such field.
func (c *ObjectClass) Field(name string) *ClassField {
	plain := withoutAmpersand(name)
	for _, field := range c.Fields {
		if field.Name == plain {
			return field
		}
	}
	return nil
}

// String gives the ASN.1 notation: CLASS { fields } [WITH SYNTAX { ... }].
func (c *ObjectClass) String() string {
	text := "CLASS { " + joinStrings(c.Fields, ", ") + " }"
	if c.Syntax != nil {
		text += " WITH SYNTAX { " + joinStrings(c.Syntax, " ") + " }"
	}
	return text
}

// FieldSetting is what an information object gives for a field of its class (X.681 11).
type FieldSetting struct {
	// Field is the field of the class.
	Field *ClassField
	// Type is the type: for a FieldType field.
	Type *Type
	// Value is the value: for a FieldFixedTypeValue or FieldVariableTypeValue field
	// (ObjectIdentifier and Number are resolved for OBJECT IDENTIFIER and INTEGER values). For a
	// FieldValueSet or FieldVariableTypeValueSet field, the set as it is written, in braces.
	Value *Value
	// Object is the object: for a FieldObject field.
	Object *Object
	// ObjectSet is the object set: for a FieldObjectSet field.
	ObjectSet *ObjectSet
	Line      int
	Column    int

	// A reference to an object or to an object set, until it is linked.
	reference string
}

// Name is the name of the field, without the ampersand.
func (s *FieldSetting) Name() string { return s.Field.Name }

// String gives the ASN.1 notation, e.g. "&id 2.5.29.15" or "&ExtnType KeyUsage".
func (s *FieldSetting) String() string {
	var what string
	switch {
	case s.Type != nil:
		what = s.Type.String()
	case s.Value != nil:
		switch {
		case s.Value.ObjectIdentifier != "":
			what = s.Value.ObjectIdentifier
		case s.Value.Number != nil:
			what = s.Value.Number.String()
		default:
			what = s.Value.String()
		}
	case s.Object != nil:
		what = s.Object.nameOrText()
	case s.ObjectSet != nil:
		what = s.ObjectSet.nameOrText()
	default:
		what = s.reference
	}
	return "&" + s.Name() + " " + what
}

// Object is an information object (X.681 11): a row of the table its class describes, e.g. an
// extension of a certificate with its identifier and the type of its value.
type Object struct {
	// Name is the name; empty for an object written in place, inside an object set or another
	// object.
	Name  string
	Class *ObjectClass
	// Module is the module the object is defined in.
	Module *Module
	// Settings are the fields the object gives, in the order they are written. Fields left out
	// (OPTIONAL, or with a DEFAULT) are not there.
	Settings []*FieldSetting
	Line     int
	Column   int
}

// Get gives what the object gives for a field, by name, with or without the ampersand; nil if the
// object leaves the field out, or the class has no such field.
func (o *Object) Get(field string) *FieldSetting {
	plain := withoutAmpersand(field)
	for _, setting := range o.Settings {
		if setting.Name() == plain {
			return setting
		}
	}
	return nil
}

// String gives the fields, in the notation every class has: { &id 2.5.29.15, &ExtnType KeyUsage }.
func (o *Object) String() string {
	if len(o.Settings) == 0 {
		return "{ }"
	}
	return "{ " + joinStrings(o.Settings, ", ") + " }"
}

func (o *Object) nameOrText() string {
	if o.Name != "" {
		return o.Name
	}
	return o.String()
}

// objectSetElement is an element of an object set as written: an object in place, or a reference
// to an object or to a set.
type objectSetElement struct {
	object    *Object
	set       *ObjectSet
	reference string
	// object.&field: the object, or the objects of the set, the object gives for the field.
	field string
	// Name{...}: a parameterized object or object set. Where the "{" is among the tokens of the
	// module, and what was given for the parameters of the type the element is written in.
	argumentsStart int
	environment    *environment
	// The elements joined with "|" or UNION, or with "^" or INTERSECTION; what EXCEPT takes away.
	union        []*objectSetElement
	intersection []*objectSetElement
	except       *objectSetElement
	// ALL EXCEPT ...: the objects of the class that are known, without those taken away.
	allOfClass bool
	line       int
	column     int
}

func newObjectSetElement() *objectSetElement {
	return &objectSetElement{argumentsStart: -1}
}

// isPlain is true for one object or one set alone, as written.
func (e *objectSetElement) isPlain() bool {
	return e.union == nil && e.intersection == nil && e.except == nil && e.field == "" &&
		e.argumentsStart < 0 && !e.allOfClass
}

// all gives this element and those it is made of.
func (e *objectSetElement) all() []*objectSetElement {
	found := []*objectSetElement{e}
	for _, part := range e.union {
		found = append(found, part.all()...)
	}
	for _, part := range e.intersection {
		found = append(found, part.all()...)
	}
	if e.except != nil {
		found = append(found, e.except.all()...)
	}
	return found
}

// ObjectSet is an information object set (X.681 12): the rows of a table, e.g. the extensions a
// certificate can have.
type ObjectSet struct {
	// Name is the name; empty for a set written in place, inside an object.
	Name  string
	Class *ObjectClass
	// Module is the module the set is defined in.
	Module *Module
	// Objects are the objects of the set, those of the sets it refers to included, each once, in
	// the order they are written.
	Objects []*Object
	// IsExtensible is true if the set has an extension marker ("..."): objects not listed can be
	// met.
	IsExtensible bool
	Line         int
	Column       int

	elements []*objectSetElement
}

// Find gives the object with the given OBJECT IDENTIFIER (dotted) in the given field, e.g.
// Find("id", "2.5.29.15"); nil if the set has no such object.
func (s *ObjectSet) Find(field, objectIdentifier string) *Object {
	for _, object := range s.Objects {
		if setting := object.Get(field); setting != nil && setting.Value != nil &&
			setting.Value.ObjectIdentifier != "" && setting.Value.ObjectIdentifier == objectIdentifier {
			return object
		}
	}
	return nil
}

// String gives the names of the objects (their fields, for objects written in place), e.g.
// "{ ext-KeyUsage | ext-BasicConstraints, ... }".
func (s *ObjectSet) String() string {
	names := make([]string, len(s.Objects))
	for i, object := range s.Objects {
		names[i] = object.nameOrText()
	}
	text := "{ " + strings.Join(names, " | ")
	if s.IsExtensible {
		if len(s.Objects) > 0 {
			text += ", ..."
		} else {
			text += "..."
		}
	}
	return text + " }"
}

func (s *ObjectSet) nameOrText() string {
	if s.Name != "" {
		return s.Name
	}
	return s.String()
}

var valueKindNames = [...]string{"Integer", "Boolean", "Null", "String", "BinaryString", "HexString", "Identifier", "Braces",
	"Choice", "Special", "Real"}

// String gives the name of the kind.
func (k ValueKind) String() string {
	if int(k) < len(valueKindNames) {
		return valueKindNames[k]
	}
	return "?"
}
