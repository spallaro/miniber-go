package miniber

import (
	"fmt"
	"math/big"
	"strings"
	"unicode/utf8"
)

// presenceOf begins the reason of a constraint on a component that is there.
const presenceOf = "the presence of "

// A constraint of X.680 (clauses 49 to 51), parsed from the text kept in Type.Constraint, and
// tested against decoded values.
//
// A test has three answers. "Unknown" is given by what can't be decided here: user-defined and
// contents constraints, patterns, values outside the root of an extensible constraint, anything
// the parser doesn't understand. Only a definite "no" refuses a value.
type answer int

const (
	answerNo answer = iota
	answerYes
	answerUnknown
)

// constraintContext is what a test needs besides the value: where to find referenced types, and
// what failed.
type constraintContext struct {
	// What was not allowed, for the message: "the size 9", "the character 'a'"...
	reason   string
	depth    int
	findType func(name string, module *Module) *Type
	testType func(t *Type, value any, context *constraintContext) answer
	// The answers found in this test for the types included, by type and value, each with what
	// was not allowed.
	answers map[answerKey]knownAnswer
}

type answerKey struct {
	t     *Type
	value any
}

type knownAnswer struct {
	answer answer
	reason string
}

// sliceKey stands for a slice in a key: the same octets in the same place.
type sliceKey struct {
	first  *byte
	length int
	unused int
}

// keyOfValue gives a value as the key of a map: the value itself, or what tells it from the
// others. False for a value that can't be one.
func keyOfValue(value any) (any, bool) {
	switch v := value.(type) {
	case nil, bool, string, *big.Int, *Element, *Node:
		return value, true
	case []byte:
		return sliceKey{first: firstOf(v), length: len(v)}, true
	case BitString:
		return sliceKey{first: firstOf(v.Bytes), length: len(v.Bytes), unused: v.UnusedBits + 1}, true
	}
	return nil, false
}

func firstOf(octets []byte) *byte {
	if len(octets) == 0 {
		return nil
	}
	return &octets[0]
}

// known gives the answer found before for a type and a value.
func (c *constraintContext) known(t *Type, value any) (answer, bool) {
	key, ok := keyOfValue(value)
	if !ok {
		return answerUnknown, false
	}
	found, ok := c.answers[answerKey{t, key}]
	if !ok {
		return answerUnknown, false
	}
	if found.answer == answerNo {
		c.reason = found.reason
	}
	return found.answer, true
}

func (c *constraintContext) remember(t *Type, value any, result answer) {
	key, ok := keyOfValue(value)
	if !ok {
		return
	}
	if c.answers == nil {
		c.answers = map[answerKey]knownAnswer{}
	}
	reason := ""
	if result == answerNo {
		reason = c.reason
	}
	c.answers[answerKey{t, key}] = knownAnswer{result, reason}
}

// addContained adds the types a constraint includes for the value itself (contained subtypes), in
// the order they are written: not those for its size or for what is inside it.
func addContained(c constraint, found []containedSubtype) []containedSubtype {
	switch c := c.(type) {
	case fromConstraint:
		// The characters of a string of one character are the string.
		return addContained(c.inner, found)
	case containedSubtype:
		return append(found, c)
	case unionConstraint:
		for _, part := range c.parts {
			found = addContained(part, found)
		}
	case intersectionConstraint:
		for _, part := range c.parts {
			found = addContained(part, found)
		}
	case exceptConstraint:
		if c.included != nil {
			found = addContained(c.included, found)
		}
		return addContained(c.excluded, found)
	case extensibleConstraint:
		return addContained(c.root, found)
	}
	return found
}

// constraint tests a value: a *big.Int, a string, a bool, a []byte, a BitString, or the *Element
// of a constructed value. Inside FROM (alphabet) the value is one character, and a string stands
// for the set of its characters.
type constraint interface {
	test(value any, alphabet bool, context *constraintContext) answer
}

// ---------------------------------------------------------------
// Elements.
// ---------------------------------------------------------------

type notInterpreted struct{}

func (notInterpreted) test(any, bool, *constraintContext) answer { return answerUnknown }

func yesOrNo(allowed bool) answer {
	if allowed {
		return answerYes
	}
	return answerNo
}

func isOneCharacter(text string) bool { return utf8.RuneCountInString(text) == 1 }

func isOf(value any) (*Element, bool) {
	element, ok := value.(*Element)
	if !ok || element == nil || element.Kind() != KindSequenceOf && element.Kind() != KindSetOf {
		return nil, false
	}
	return element, true
}

// singleValue holds a *big.Int, a bool or a string.
type singleValue struct{ literal any }

func (c singleValue) test(value any, alphabet bool, _ *constraintContext) answer {
	switch expected := c.literal.(type) {
	case *big.Int:
		if given, ok := value.(*big.Int); ok {
			return yesOrNo(given.Cmp(expected) == 0)
		}
	case bool:
		if given, ok := value.(bool); ok {
			return yesOrNo(given == expected)
		}
	case string:
		if given, ok := value.(string); ok {
			// In a permitted alphabet a string is the set of its characters (51.7.3).
			if alphabet {
				return yesOrNo(strings.Contains(expected, given))
			}
			return yesOrNo(given == expected)
		}
	}
	return answerUnknown
}

// valueRange: the bounds are numbers or strings of one character; nil is MIN or MAX.
type valueRange struct {
	minimum     any
	minimumOpen bool
	maximum     any
	maximumOpen bool
}

func (c valueRange) test(value any, alphabet bool, _ *constraintContext) answer {
	// Numbers are compared with numbers, characters with characters.
	_, lowText := c.minimum.(string)
	_, highText := c.maximum.(string)
	point, sameKind := rangePoint(value, lowText || highText, alphabet)
	if !sameKind {
		return answerUnknown
	}
	low, lowKnown := rangeBound(c.minimum)
	high, highKnown := rangeBound(c.maximum)
	if point == nil || !lowKnown || !highKnown {
		return answerUnknown
	}
	above := low == nil || point.Cmp(low) > 0 || !c.minimumOpen && point.Cmp(low) == 0
	below := high == nil || point.Cmp(high) < 0 || !c.maximumOpen && point.Cmp(high) == 0
	return yesOrNo(above && below)
}

// rangePoint gives the value as a number to compare with the bounds of a range, nil if it is not
// one; sameKind is false for a number in a range of characters, or a text in a range of numbers.
func rangePoint(value any, characters, alphabet bool) (point *big.Int, sameKind bool) {
	switch given := value.(type) {
	case *big.Int:
		return given, !characters
	case string:
		if !characters {
			return nil, false
		}
		if given != "" && (alphabet || isOneCharacter(given)) {
			first, _ := utf8.DecodeRuneInString(given)
			return big.NewInt(int64(first)), true
		}
	}
	return nil, true
}

// rangeBound gives the bound as a number; nil for MIN and MAX; not known for what is not a bound.
func rangeBound(bound any) (*big.Int, bool) {
	switch value := bound.(type) {
	case nil:
		return nil, true
	case *big.Int:
		return value, true
	case string:
		if isOneCharacter(value) {
			first, _ := utf8.DecodeRuneInString(value)
			return big.NewInt(int64(first)), true
		}
	}
	return nil, false
}

type sizeConstraint struct{ inner constraint }

func (c sizeConstraint) test(value any, _ bool, context *constraintContext) answer {
	size := 0
	switch given := value.(type) {
	case string:
		size = utf8.RuneCountInString(given) // characters
	case []byte:
		size = len(given)
	case BitString:
		size = given.Len()
	default:
		of, ok := isOf(value)
		if !ok {
			return answerUnknown
		}
		size = len(of.items)
	}
	result := c.inner.test(big.NewInt(int64(size)), false, context)
	if result == answerNo {
		context.reason = fmt.Sprintf("the size %d", size)
	}
	return result
}

type fromConstraint struct{ inner constraint }

func (c fromConstraint) test(value any, _ bool, context *constraintContext) answer {
	text, ok := value.(string)
	if !ok {
		return answerUnknown
	}
	result := answerYes
	for _, character := range text {
		switch c.inner.test(string(character), true, context) {
		case answerNo:
			if character >= 0x20 && character <= 0x7e {
				context.reason = fmt.Sprintf("the character '%c'", character)
			} else {
				context.reason = fmt.Sprintf("the character U+%04X", character)
			}
			return answerNo
		case answerUnknown:
			result = answerUnknown
		}
	}
	return result
}

// withComponent is WITH COMPONENT: every element of a SEQUENCE OF or SET OF.
type withComponent struct{ inner constraint }

func (c withComponent) test(value any, _ bool, context *constraintContext) answer {
	of, ok := isOf(value)
	if !ok {
		return answerUnknown
	}
	result := answerYes
	for _, item := range of.items {
		switch c.inner.test(constraintValueOf(item), false, context) {
		case answerNo:
			return answerNo
		case answerUnknown:
			result = answerUnknown
		}
	}
	return result
}

type presence int

const (
	presenceAny presence = iota
	presencePresent
	presenceAbsent
	presenceOptional
)

type componentConstraint struct {
	name     string
	value    constraint
	presence presence
}

// withComponents is WITH COMPONENTS: the components of a SEQUENCE, SET or CHOICE.
type withComponents struct {
	components []componentConstraint
	partial    bool
}

func (c withComponents) test(value any, _ bool, context *constraintContext) answer {
	element, ok := value.(*Element)
	if !ok || element == nil || element.Kind() != KindSequence && element.Kind() != KindSet && element.Kind() != KindChoice {
		return answerUnknown
	}
	result := answerYes
	listed := map[string]bool{}
	for _, component := range c.components {
		listed[component.name] = true
		switch c.testComponent(component, element, context) {
		case answerNo:
			return answerNo
		case answerUnknown:
			result = answerUnknown
		}
	}
	if !c.partial {
		// 51.8.9: components that are not listed must be absent.
		if extra, found := unlistedComponent(element, listed); found {
			context.reason = presenceOf + extra
			return answerNo
		}
	}
	return result
}

// componentOf gives the component of a SEQUENCE or SET that is there, or the alternative of a
// CHOICE that is chosen, by name; nil if it is absent.
func componentOf(element *Element, name string) *Element {
	if element.Kind() == KindChoice {
		if element.hasChoice && element.choice == name {
			return element.chosen
		}
		return nil
	}
	for _, f := range element.fields {
		if f.name == name && !f.isDefault {
			return f
		}
	}
	return nil
}

// testComponent tests what WITH COMPONENTS says of one component: its presence and its value.
func (c withComponents) testComponent(component componentConstraint, element *Element, context *constraintContext) answer {
	field := componentOf(element, component.name)
	// 51.8.9: in a full specification, a component without PRESENT or ABSENT is PRESENT.
	expected := component.presence
	if expected == presenceAny && !c.partial && component.value == nil {
		expected = presencePresent
	}
	if expected == presencePresent && field == nil {
		context.reason = "the absence of " + component.name
		return answerNo
	}
	if expected == presenceAbsent && field != nil {
		context.reason = presenceOf + component.name
		return answerNo
	}
	if field == nil || component.value == nil {
		return answerYes
	}
	tested := component.value.test(constraintValueOf(field), false, context)
	if tested == answerNo {
		reason := context.reason
		if reason == "" {
			reason = "the value"
		}
		context.reason = reason + " of " + component.name
	}
	return tested
}

// unlistedComponent gives the name of a component that is there and is not among the listed
// ones, if there is one.
func unlistedComponent(element *Element, listed map[string]bool) (name string, found bool) {
	if element.Kind() == KindChoice {
		if element.hasChoice && !listed[element.choice] {
			return element.choice, true
		}
		return "", false
	}
	for _, f := range element.fields {
		if !f.isDefault && !listed[f.name] {
			return f.name, true
		}
	}
	return "", false
}

// containedSubtype holds the values of another type.
type containedSubtype struct {
	typeName string
	module   *Module
}

func (c containedSubtype) test(value any, _ bool, context *constraintContext) answer {
	t := context.findType(c.typeName, c.module)
	if t == nil {
		return answerUnknown
	}
	return context.testType(t, value, context)
}

type unionConstraint struct{ parts []constraint }

func (c unionConstraint) test(value any, alphabet bool, context *constraintContext) answer {
	result := answerNo
	reason := ""
	for _, part := range c.parts {
		switch part.test(value, alphabet, context) {
		case answerYes:
			context.reason = ""
			return answerYes
		case answerUnknown:
			result = answerUnknown
		}
		if reason == "" {
			reason = context.reason
		}
	}
	context.reason = ""
	if len(c.parts) == 1 {
		context.reason = reason
	}
	return result
}

type intersectionConstraint struct{ parts []constraint }

func (c intersectionConstraint) test(value any, alphabet bool, context *constraintContext) answer {
	result := answerYes
	for _, part := range c.parts {
		switch part.test(value, alphabet, context) {
		case answerNo:
			return answerNo
		case answerUnknown:
			result = answerUnknown
		}
	}
	return result
}

// exceptConstraint is "included EXCEPT excluded"; ALL EXCEPT has no included part.
type exceptConstraint struct {
	included constraint
	excluded constraint
}

func (c exceptConstraint) test(value any, alphabet bool, context *constraintContext) answer {
	inside := answerYes
	if c.included != nil {
		inside = c.included.test(value, alphabet, context)
	}
	if inside == answerNo {
		return answerNo
	}
	outside := c.excluded.test(value, alphabet, context)
	context.reason = ""
	if outside == answerYes {
		return answerNo
	}
	if inside == answerYes && outside == answerNo {
		return answerYes
	}
	return answerUnknown
}

// extensibleConstraint is "root, ...": values outside the root may come from a later version, so
// they are not refused (X.680 50.4).
type extensibleConstraint struct{ root constraint }

func (c extensibleConstraint) test(value any, alphabet bool, context *constraintContext) answer {
	result := c.root.test(value, alphabet, context)
	context.reason = ""
	if result == answerYes {
		return answerYes
	}
	return answerUnknown
}

// constraintValueOf gives the value a constraint is tested against: plain for the simple types,
// the element itself for the constructed ones.
func constraintValueOf(element *Element) any {
	if element.Kind() == KindChoice && element.chosen != nil {
		return element
	}
	switch element.Kind() {
	case KindSequence, KindSet, KindSequenceOf, KindSetOf:
		return element
	case KindTime:
		if element.timeText != "" {
			return element.timeText
		}
	}
	return element.value
}

// ---------------------------------------------------------------
// Parser.
// ---------------------------------------------------------------

type notUnderstood struct{}

// parseConstraint parses the text of Type.Constraint: a series of "(...)" constraints, all of
// which apply, or "SIZE (...)" written before OF. Text that is not understood is not interpreted.
// constantValue gives the *big.Int or the string a name stands for, or nil.
func parseConstraint(text string, module *Module, constantValue func(name string, module *Module) any) (result constraint) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(notUnderstood); !ok {
				if _, schema := r.(*SchemaError); !schema {
					panic(r)
				}
			}
			result = notInterpreted{}
		}
	}()
	tokens, err := tokenize(text)
	if err != nil {
		return notInterpreted{}
	}
	p := &constraintParser{tokens: tokens, module: module, constantValue: constantValue}
	return p.parseAll()
}

const maxConstraintNesting = 50

type constraintParser struct {
	tokens        []*token
	pos           int
	nesting       int
	module        *Module
	constantValue func(name string, module *Module) any
}

func (p *constraintParser) peekAt(ahead int) *token {
	return p.tokens[min(p.pos+ahead, len(p.tokens)-1)]
}

func (p *constraintParser) peek() *token { return p.peekAt(0) }

func (p *constraintParser) next() *token {
	t := p.tokens[min(p.pos, len(p.tokens)-1)]
	p.pos++
	return t
}

func (p *constraintParser) accept(text string) bool {
	if !p.peek().is(text) {
		return false
	}
	p.pos++
	return true
}

func (p *constraintParser) expect(text string) {
	if !p.accept(text) {
		panic(notUnderstood{})
	}
}

func (p *constraintParser) parseAll() constraint {
	var all []constraint
	for p.peek().kind != tokenEndOfText {
		if p.accept("SIZE") {
			all = append(all, sizeConstraint{p.parenthesized()})
		} else {
			all = append(all, p.parenthesized())
		}
	}
	if len(all) == 0 {
		panic(notUnderstood{})
	}
	if len(all) == 1 {
		return all[0]
	}
	return intersectionConstraint{all}
}

// parenthesized: "(" ElementSetSpecs [ "," "..." [ "," additions ] ] [ "!" exception ] ")"
func (p *constraintParser) parenthesized() constraint {
	p.nesting++
	if p.nesting > maxConstraintNesting {
		panic(notUnderstood{})
	}
	p.expect("(")
	var result constraint
	if t := p.peek(); t.is("CONSTRAINED") || t.is("CONTAINING") || t.is("ENCODED") || t.is("{") {
		// User-defined, contents and table constraints: nothing to test.
		p.skipToClosing()
		result = notInterpreted{}
	} else {
		result = p.elementSet()
		if p.accept(",") {
			p.expect("...")
			if p.accept(",") {
				p.elementSet() // additions: values of later versions
			}
			result = extensibleConstraint{result}
		}
		if p.peek().is("!") {
			p.skipToClosing() // exception specification
		}
	}
	p.expect(")")
	p.nesting--
	return result
}

func (p *constraintParser) skipToClosing() {
	depth := 0
	for {
		t := p.peek()
		switch {
		case t.kind == tokenEndOfText:
			panic(notUnderstood{})
		case t.is("(") || t.is("{") || t.is("["):
			depth++
		case t.is(")") && depth == 0:
			return
		case t.is(")") || t.is("}") || t.is("]"):
			depth--
		}
		p.pos++
	}
}

func (p *constraintParser) elementSet() constraint {
	if p.accept("ALL") {
		p.expect("EXCEPT")
		return exceptConstraint{nil, p.elements()}
	}
	unions := []constraint{p.intersections()}
	for p.accept("|") || p.accept("UNION") {
		unions = append(unions, p.intersections())
	}
	if len(unions) == 1 {
		return unions[0]
	}
	return unionConstraint{unions}
}

func (p *constraintParser) intersections() constraint {
	parts := []constraint{p.intersectionElements()}
	for p.accept("^") || p.accept("INTERSECTION") {
		parts = append(parts, p.intersectionElements())
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return intersectionConstraint{parts}
}

func (p *constraintParser) intersectionElements() constraint {
	elements := p.elements()
	if p.accept("EXCEPT") {
		return exceptConstraint{elements, p.elements()}
	}
	return elements
}

func (p *constraintParser) elements() constraint {
	t := p.peek()
	if t.is("(") {
		return p.nested()
	}
	if p.accept("SIZE") {
		return sizeConstraint{p.parenthesized()}
	}
	if p.accept("FROM") {
		return fromConstraint{p.parenthesized()}
	}
	if p.accept("PATTERN") {
		p.next()
		return notInterpreted{}
	}
	if p.accept("WITH") {
		return p.innerType()
	}
	if p.accept("INCLUDES") {
		return p.containedType()
	}
	if t.isTypeReference() && !t.is("MIN") && !t.is("MAX") && !t.is("TRUE") && !t.is("FALSE") {
		return p.containedType()
	}
	return p.valueOrRange()
}

// nested reads the elements written in parentheses.
func (p *constraintParser) nested() constraint {
	p.nesting++
	if p.nesting > maxConstraintNesting {
		panic(notUnderstood{})
	}
	p.pos++
	inner := p.elementSet()
	p.expect(")")
	p.nesting--
	return inner
}

// innerType reads what follows WITH: COMPONENT or COMPONENTS.
func (p *constraintParser) innerType() constraint {
	if p.accept("COMPONENT") {
		return withComponent{p.parenthesized()}
	}
	p.expect("COMPONENTS")
	return p.components()
}

// valueOrRange reads a single value, or a range of values.
func (p *constraintParser) valueOrRange() constraint {
	low, lowUnbounded := p.bound()
	lowOpen := p.accept("<")
	if !p.accept("..") {
		if lowOpen || lowUnbounded || low == nil {
			panic(notUnderstood{})
		}
		return singleValue{low}
	}
	highOpen := p.accept("<")
	high, _ := p.bound()
	return valueRange{low, lowOpen, high, highOpen}
}

func (p *constraintParser) containedType() constraint {
	name := p.next()
	if !name.isTypeReference() {
		panic(notUnderstood{})
	}
	text := name.text
	if p.peek().is(".") && p.peekAt(1).isTypeReference() {
		p.pos++
		text += "." + p.next().text
	}
	return containedSubtype{text, p.module}
}

// components: "{" [ "..." "," ] name [ "(" constraint ")" ] [ PRESENT | ABSENT | OPTIONAL ] "," ... "}"
func (p *constraintParser) components() constraint {
	p.expect("{")
	partial := false
	if p.accept("...") {
		partial = true
		p.expect(",")
	}
	var components []componentConstraint
	for {
		name := p.next()
		if !name.isValueReference() {
			panic(notUnderstood{})
		}
		var value constraint
		if p.peek().is("(") {
			value = p.parenthesized()
		}
		present := presenceAny
		switch {
		case p.accept("PRESENT"):
			present = presencePresent
		case p.accept("ABSENT"):
			present = presenceAbsent
		case p.accept("OPTIONAL"):
			present = presenceOptional
		}
		components = append(components, componentConstraint{name.text, value, present})
		if !p.accept(",") {
			break
		}
	}
	p.expect("}")
	return withComponents{components, partial}
}

// bound gives a value: a number, a string, TRUE or FALSE, an INTEGER value reference; nil and
// unbounded for MIN and MAX.
func (p *constraintParser) bound() (value any, unbounded bool) {
	t := p.next()
	switch {
	case t.is("MIN") || t.is("MAX"):
		return nil, true
	case t.is("TRUE"):
		return true, false
	case t.is("FALSE"):
		return false, false
	case t.kind == tokenCString:
		return t.text, false
	}
	negative := false
	if t.is("-") {
		negative = true
		t = p.next()
	}
	if t.kind == tokenNumber && t.text != "" && allDigits([]byte(t.text)) {
		number, _ := new(big.Int).SetString(t.text, 10)
		if negative {
			number.Neg(number)
		}
		return number, false
	}
	if !negative && t.isValueReference() {
		// An INTEGER value, or an OBJECT IDENTIFIER value (dotted, as the decoder gives it).
		if value := p.constantValue(t.text, p.module); value != nil {
			return value, false
		}
	}
	panic(notUnderstood{})
}
