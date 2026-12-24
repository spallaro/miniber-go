package miniber

import "strings"

const schemaAndTypeNeeded = "The schema and the type must be given."

// SchemaDecoder decodes values with the types of a schema, with settings of its own. A decoder
// with the schema alone decodes as Schema.Decode does without options.
type SchemaDecoder struct {
	Schema  *Schema
	Options DecodeOptions
	// MaxDepth is the nesting depth accepted; 0 is DefaultMaxDepth.
	MaxDepth int
	// MaxNodes is the number of nodes accepted, at all depths together; 0 is NoNodeLimit.
	MaxNodes int
	// DefinedBy gives the types for ANY DEFINED BY: the key is the value of the identifying
	// component (a dotted OBJECT IDENTIFIER, or an INTEGER in decimal); see Element.DefinedValue.
	DefinedBy map[string]*Type
}

// Decode decodes the data, which must hold one value of the type.
func (d SchemaDecoder) Decode(data []byte, t *Type) (*Element, error) {
	if d.Schema == nil || t == nil {
		return nil, valueErrorf(schemaAndTypeNeeded)
	}
	// The schema reads the nodes it needs at once: reading them later would only move the errors.
	maxDepth, maxNodes := Decoder{MaxDepth: d.MaxDepth, MaxNodes: d.MaxNodes}.limits()
	nodeCount := 0
	nodes, err := readNodesAt(data, 0, d.Options&^Lazy, maxDepth, maxNodes, 1, &nodeCount)
	if err != nil {
		return nil, err
	}
	switch nodes.Len() {
	case 0:
		return nil, parseErrorf("No value in the data.")
	case 1:
		// The limits hold for what is read later from the contents of a string too (CONTAINING).
		return d.decodeNode(nodes.At(0), t, nodeCount)
	}
	return nil, parseErrorf("The data holds %d values, one expected (offset %d).", nodes.Len(), nodes.At(1).offset)
}

// DecodeNode decodes a node as a value of the type. MaxDepth and MaxNodes are the limits of what
// is read from the contents of a string (CONTAINING), counted from the node.
func (d SchemaDecoder) DecodeNode(node *Node, t *Type) (*Element, error) {
	return d.decodeNode(node, t, 0)
}

// decodeNode decodes a node; nodeCount is the number of nodes read to have it.
func (d SchemaDecoder) decodeNode(node *Node, t *Type, nodeCount int) (element *Element, err error) {
	if d.Schema == nil || t == nil {
		return nil, valueErrorf(schemaAndTypeNeeded)
	}
	if node == nil {
		return nil, errNoNode
	}
	if err := node.Err(); err != nil {
		return nil, err
	}
	rules, strict, err := rulesFromOptions(d.Options)
	if err != nil {
		return nil, err
	}
	name := t.Name
	if name == "" {
		name = t.String()
	}
	maxDepth, maxNodes := Decoder{MaxDepth: d.MaxDepth, MaxNodes: d.MaxNodes}.limits()
	if maxDepth < 1 {
		return nil, valueErrorf("Maximum depth must be at least 1.")
	}
	if maxNodes < 1 {
		return nil, valueErrorf("Maximum number of nodes must be at least 1.")
	}
	reader := &valueReader{
		schema: d.Schema, strict: rules, isStrict: strict, definedBy: d.DefinedBy,
		checkConstraints: d.Options&CheckConstraints != 0,
		maxDepth:         maxDepth, maxNodes: maxNodes, nodeCount: nodeCount, depth: 1,
	}
	defer func() {
		if r := recover(); r != nil {
			failure, ok := r.(error)
			if !ok {
				panic(r)
			}
			element, err = nil, failure
		}
	}()
	return reader.decode(t, node, name, name), nil
}

// Decode decodes the data, which must hold one value of the type with that name ("Type", or
// "Module.Type").
func (s *Schema) Decode(data []byte, typeName string, options DecodeOptions) (*Element, error) {
	t, err := s.Type(typeName)
	if err != nil {
		return nil, err
	}
	return SchemaDecoder{Schema: s, Options: options}.Decode(data, t)
}

// DecodeNode decodes a node as a value of the type with that name.
func (s *Schema) DecodeNode(node *Node, typeName string, options DecodeOptions) (*Element, error) {
	t, err := s.Type(typeName)
	if err != nil {
		return nil, err
	}
	return SchemaDecoder{Schema: s, Options: options}.DecodeNode(node, t)
}

// SchemaEncoder encodes values with the types of a schema, with settings of its own. The zero
// value of Rules is BER.
type SchemaEncoder struct {
	Schema *Schema
	Rules  EncodingRules
	// CheckConstraints has the value checked against the constraints of the type, as decoding
	// with the option CheckConstraints does.
	CheckConstraints bool
}

// ToNode builds the node of a value of the type, to be encoded later or put inside another.
//
// The value is given as: bool; an integer of any size, a *big.Int, or the name of a named number;
// string for character strings and object identifiers; []byte; BitString, or the names of the
// bits as []string; float64 for a REAL; time.Time; nil for NULL; map[string]any for a SEQUENCE or
// SET, by the names of the components; a slice for SEQUENCE OF and SET OF; *Choice for a CHOICE.
// A *Node, encoded bytes and a decoded *Element are accepted wherever a value is.
func (e SchemaEncoder) ToNode(t *Type, value any) (*Node, error) {
	if e.Schema == nil || t == nil {
		return nil, valueErrorf(schemaAndTypeNeeded)
	}
	name := t.Name
	if name == "" {
		name = t.String()
	}
	return newValueBuilder(e.Schema).buildNode(t, value, name)
}

// Encode encodes a value of the type: see ToNode for how the value is given.
func (e SchemaEncoder) Encode(t *Type, value any) ([]byte, error) {
	node, err := e.ToNode(t, value)
	if err != nil {
		return nil, err
	}
	if e.CheckConstraints {
		// The node just built, read back with the schema: the same check as in decoding.
		if _, err := (SchemaDecoder{Schema: e.Schema, Options: CheckConstraints}).DecodeNode(node, t); err != nil {
			if !isParseError(err) {
				return nil, err
			}
			message := err.Error()
			if offset := strings.LastIndex(message, " (offset "); offset > 0 {
				message = message[:offset]
			} else {
				message = withoutDotsAtEnd(message)
			}
			return nil, &ValueError{msg: message + "."}
		}
	}
	return Encode(e.Rules, node)
}

// Encode encodes a value of the type with that name: see SchemaEncoder.ToNode for how the value is
// given.
func (s *Schema) Encode(typeName string, value any, rules EncodingRules) ([]byte, error) {
	t, err := s.Type(typeName)
	if err != nil {
		return nil, err
	}
	return SchemaEncoder{Schema: s, Rules: rules}.Encode(t, value)
}

// EncodeElement encodes a decoded element again. With DER and CER the value is written in that
// form, whatever the form it was decoded from. Elements are read-only: to change a value, give
// Encode a map with the elements to keep and the new values.
//
// Decoding without RequireDER or RequireCER takes values that can't be written again, such as a
// PrintableString with a character it doesn't have: the error is then a *ParseError, as it is of
// the data.
func (s *Schema) EncodeElement(element *Element, rules EncodingRules) ([]byte, error) {
	if element == nil {
		return nil, valueErrorf("There is no element to encode.")
	}
	return SchemaEncoder{Schema: s, Rules: rules}.Encode(element.typ, element)
}

// ToNode builds the node of a value of the type with that name.
func (s *Schema) ToNode(typeName string, value any) (*Node, error) {
	t, err := s.Type(typeName)
	if err != nil {
		return nil, err
	}
	return SchemaEncoder{Schema: s}.ToNode(t, value)
}
