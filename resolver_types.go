package miniber

import (
	"fmt"
	"math/big"
	"strings"
	"unicode/utf16"
)

const maxChoiceNesting = 100

// maxValueNesting is how far a value that refers to a value that refers to a value is followed. A
// parameterized value can refer to itself with other arguments, and never end.
const maxValueNesting = 100

// evaluate gives the objects of an element of a set: an object, the objects of a set, or those of
// the elements it is made of, joined (UNION), in common (INTERSECTION), taken away (EXCEPT).
func (r *resolver) evaluate(element *objectSetElement, set *ObjectSet, done, visiting map[*ObjectSet]bool) []*Object {
	var result []*Object
	switch {
	case element.allOfClass:
		// ALL: the objects of the class that have a name in the modules given. Others can be met
		// too: the set is open, like one with "...".
		result = r.namedObjectsOf(set.Class)
		set.IsExtensible = true
	case element.union != nil:
		result = r.evaluateUnion(element.union, set, done, visiting)
	case element.intersection != nil:
		result = r.evaluate(element.intersection[0], set, done, visiting)
		for _, part := range element.intersection[1:] {
			result = objectsAmong(result, r.newSameObjects(r.evaluate(part, set, done, visiting)), true)
		}
	case element.object != nil:
		result = append(result, element.object)
	case element.set != nil:
		result = append(result, r.flatten(element.set, done, visiting)...)
		set.IsExtensible = set.IsExtensible || element.set.IsExtensible
	default:
		result = r.evaluateReference(element, set, done, visiting)
	}
	if element.except != nil {
		result = objectsAmong(result, r.newSameObjects(r.evaluate(element.except, set, done, visiting)), false)
	}
	return result
}

// distinctObjects gathers objects, each of them once.
type distinctObjects struct {
	r    *resolver
	list []*Object
	seen *sameObjects
}

// add adds an object, if it is not there yet.
func (d *distinctObjects) add(item *Object) {
	if d.seen == nil {
		d.seen = d.r.newSameObjects(nil)
	}
	if !d.seen.contains(item) {
		d.list = append(d.list, item)
		d.seen.add(item)
	}
}

// namedObjectsOf gives the objects of a class that have a name in the modules given.
func (r *resolver) namedObjectsOf(class *ObjectClass) []*Object {
	distinct := distinctObjects{r: r}
	for _, item := range r.allObjects {
		if item.Name != "" && item.Class == class {
			distinct.add(item)
		}
	}
	return distinct.list
}

// evaluateUnion gives the objects of the elements of a set, joined.
func (r *resolver) evaluateUnion(parts []*objectSetElement, set *ObjectSet, done, visiting map[*ObjectSet]bool) []*Object {
	distinct := distinctObjects{r: r}
	for _, part := range parts {
		for _, item := range r.evaluate(part, set, done, visiting) {
			distinct.add(item)
		}
	}
	return distinct.list
}

// objectsAmong gives the objects that are among the others (in true), or that are not (in false).
func objectsAmong(objects []*Object, others *sameObjects, in bool) []*Object {
	var kept []*Object
	for _, item := range objects {
		if others.contains(item) == in {
			kept = append(kept, item)
		}
	}
	return kept
}

// leftOutOf gives the end of the diagnostics about what is left out of a set: its name, if it
// has one.
func leftOutOf(set *ObjectSet) string {
	if set.Name != "" {
		return " " + set.Name
	}
	return ""
}

// evaluateReference gives the objects of an element of a set that is a name: an object, what an
// object gives for a field, or the objects of a set.
func (r *resolver) evaluateReference(element *objectSetElement, set *ObjectSet, done, visiting map[*ObjectSet]bool) []*Object {
	var named *Object
	var inner *ObjectSet
	if element.argumentsStart < 0 {
		named = findNamed(r, element.reference, set.Module, func(m *Module) *ordered[*Object] { return &m.objects })
		if named == nil {
			inner = findNamed(r, element.reference, set.Module, func(m *Module) *ordered[*ObjectSet] { return &m.objectSets })
		}
	}
	var result []*Object
	switch {
	case named != nil && element.field == "":
		result = append(result, named)
	case named != nil:
		result = r.evaluateField(named, element, set, done, visiting)
	case inner != nil:
		result = append(result, r.flatten(inner, done, visiting)...)
		set.IsExtensible = set.IsExtensible || inner.IsExtensible // objects not listed can be met in it too
	default:
		// Not defined, passed over, or of a module that was not given.
		parameters := ""
		if element.argumentsStart >= 0 {
			parameters = "{...}"
		}
		r.diagnose(fmt.Sprintf("%s%s is not available: left out of the object set%s.", element.reference, parameters, leftOutOf(set)),
			set.Module.Name, element.line, element.column)
	}
	return result
}

// evaluateField gives object.&field: the object, or the objects of the set, given for the field.
func (r *resolver) evaluateField(named *Object, element *objectSetElement, set *ObjectSet, done, visiting map[*ObjectSet]bool) []*Object {
	var result []*Object
	field := named.Class.Field(element.field)
	if field == nil || field.Kind != FieldObject && field.Kind != FieldObjectSet {
		r.diagnose(fmt.Sprintf("%s.&%s is not an object or an object set: left out of the object set%s.",
			element.reference, element.field, leftOutOf(set)), set.Module.Name, element.line, element.column)
	} else if given := named.Get(element.field); given != nil {
		if given.Object != nil {
			result = append(result, given.Object)
		}
		if given.ObjectSet != nil {
			result = append(result, r.flatten(given.ObjectSet, done, visiting)...)
		}
	}
	return result
}

// classifyField: X.681 9.9, 9.11, a field followed by the name of a class is an object field
// (lower case) or an object set field (upper case).
func (r *resolver) classifyField(field *ClassField, module *Module) {
	reference := field.Type
	if reference == nil || reference.Kind != KindReference || reference.Tag != nil {
		return
	}
	name := reference.ReferenceName
	found := r.findClass(name, reference.ReferenceModule, module)
	if found == nil {
		return
	}
	if field.Kind == FieldValueSet {
		field.Kind = FieldObjectSet
	} else {
		field.Kind = FieldObject
	}
	field.ClassName = name
	field.Class = found
	field.Type = nil
}

// walk visits a type and the types inside it (not through references), once for each pass.
func (r *resolver) walk(root *Type, action func(*Type)) {
	stack := []*Type{root}
	seen := map[*Type]bool{}
	for len(stack) > 0 {
		t := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[t] {
			continue
		}
		seen[t] = true
		action(t)
		for _, c := range *t.parsedComponents {
			stack = append(stack, c.Type)
		}
		for _, c := range t.Components {
			stack = append(stack, c.Type)
		}
		if t.ElementType != nil {
			stack = append(stack, t.ElementType)
		}
		if t.Contained != nil {
			stack = append(stack, t.Contained)
		}
		if t.Kind == KindReference && t.Target != nil && t.Target.Name == "" {
			stack = append(stack, t.Target)
		}
	}
}

// --- 1. References ---

func (r *resolver) linkReference(t *Type) {
	if t.Kind != KindReference || t.Target != nil {
		return
	}
	if t.selection != "" {
		t.Target = r.selected(t)
		return
	}
	t.Target = r.lookup(t)
}

// selected gives identifier < Type (X.680 30): the type of that alternative of the CHOICE, with
// its tag. An open type if the CHOICE can't be resolved.
func (r *resolver) selected(t *Type) *Type {
	r.walk(t.selectionOf, r.linkReference)
	choice := t.selectionOf
	for guard := 0; choice != nil && choice.Kind == KindReference && guard < 1000; guard++ {
		choice = choice.Target
	}
	if choice == nil || choice.Kind == KindOpenType || choice.Kind == KindReference {
		return unsupportedType(t.ReferenceName, t) // of a module not given: reported there
	}
	if choice.Kind != KindChoice {
		panic(r.err(fmt.Sprintf("%v is not a CHOICE: %s selects nothing.", t.selectionOf, t.ReferenceName), t))
	}
	for _, alternative := range *choice.parsedComponents {
		if alternative.Name == t.selection {
			return alternative.Type
		}
	}
	panic(r.err(fmt.Sprintf("%s is not an alternative of %v.", t.selection, t.selectionOf), t))
}

func (r *resolver) lookup(reference *Type) *Type {
	module := reference.Module
	name := reference.ReferenceName
	if reference.ReferenceModule != "" {
		return r.lookupIn(reference)
	}
	if local := module.types.at(name); local != nil {
		return local
	}
	if module.unsupportedNames[name] {
		return unsupportedType(name, reference)
	}
	if from, ok := module.imports.get(name); ok {
		return r.lookupImported(reference, from)
	}
	if isBuiltinClass(name) {
		return unsupportedType(name, reference) // built-in information object classes (X.681 annex A, B)
	}
	found := r.builtin(name, reference)
	if found == nil {
		panic(r.err(fmt.Sprintf("Type %s is not defined.", name), reference))
	}
	return found
}

// lookupIn gives the type of a reference written as Module.Name; nil if the module is not given.
func (r *resolver) lookupIn(reference *Type) *Type {
	name := reference.ReferenceName
	other := r.schema.Module(reference.ReferenceModule)
	if other == nil {
		r.warn(fmt.Sprintf("Module %s is not given: %s.%s can't be resolved.",
			reference.ReferenceModule, reference.ReferenceModule, name), reference)
		return nil
	}
	t := other.types.at(name)
	if t == nil {
		panic(r.err(fmt.Sprintf("Type %s is not defined in module %s.", name, other.Name), reference))
	}
	return t
}

// lookupImported gives the type of a reference to a name imported from a module; nil if the
// module is not given.
func (r *resolver) lookupImported(reference *Type, from string) *Type {
	name := reference.ReferenceName
	other := r.schema.Module(from)
	if other == nil {
		return nil // reported once for each module
	}
	if imported := other.types.at(name); imported != nil {
		return imported
	}
	if other.unsupportedNames[name] || isBuiltinClass(name) {
		return unsupportedType(name, reference)
	}
	builtinImported := r.builtin(name, reference)
	if builtinImported == nil {
		panic(r.err(fmt.Sprintf("Type %s is imported from %s, but %s doesn't define it.", name, from, from), reference))
	}
	return builtinImported
}

var builtinTypes = map[string]UniversalType{
	"UTF8String":       TypeUTF8String,
	"NumericString":    TypeNumericString,
	"PrintableString":  TypePrintableString,
	"TeletexString":    TypeT61String,
	"T61String":        TypeT61String,
	"VideotexString":   TypeVideotexString,
	"IA5String":        TypeIA5String,
	"GraphicString":    TypeGraphicString,
	"VisibleString":    TypeVisibleString,
	"ISO646String":     TypeVisibleString,
	"GeneralString":    TypeGeneralString,
	"UniversalString":  TypeUniversalString,
	"BMPString":        TypeBMPString,
	"ObjectDescriptor": TypeObjectDescriptor,
	"UTCTime":          TypeUTCTime,
	"GeneralizedTime":  TypeGeneralizedTime,
	"DATE":             TypeDate,
	"TIME-OF-DAY":      TypeTimeOfDay,
	"DATE-TIME":        TypeDateTime,
	"DURATION":         TypeDuration,
	"TIME":             TypeTime,
}

func isTimeType(universal UniversalType) bool {
	switch universal {
	case TypeUTCTime, TypeGeneralizedTime, TypeDate, TypeTimeOfDay, TypeDateTime, TypeDuration, TypeTime:
		return true
	}
	return false
}

// builtin gives the useful and character string types written as type references (X.680 41, 45,
// 46, 47).
func (r *resolver) builtin(name string, at *Type) *Type {
	universal, ok := builtinTypes[name]
	if !ok {
		return nil
	}
	kind := KindCharacterString
	if isTimeType(universal) {
		kind = KindTime
	}
	t := newType(kind, at.Module, at.Line, at.Column)
	t.UniversalType = universal
	t.Name = name
	return t
}

// --- 2. COMPONENTS OF, automatic tagging ---

// maxComponents is the number of components a type can have, once those of COMPONENTS OF are in it.
const maxComponents = 10000

var tooManyComponents = fmt.Sprintf("A type with COMPONENTS OF can't have more than %d components.", maxComponents)

// maxNamedBit is the largest number a named bit can have: a string of 128 KiB.
const maxNamedBit = 1048575

// maxOIDComponents is the number of components an OBJECT IDENTIFIER or RELATIVE-OID value can
// have in a module.
const maxOIDComponents = 256

// maxOIDComponent is the largest component: 64 octets of 7 bits.
var maxOIDComponent = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 448), big.NewInt(1))

func (r *resolver) expand(t *Type) {
	if t.Kind != KindSequence && t.Kind != KindSet && t.Kind != KindChoice {
		return
	}
	if r.expanded[t] {
		return
	}
	if r.expanding[t] {
		panic(r.err("COMPONENTS OF refers back to the type itself.", t))
	}
	r.expanding[t] = true
	components := []*Component{}
	includes := false
	for _, c := range *t.parsedComponents {
		if c.componentsOf == nil {
			components = append(components, c)
			continue
		}
		of := r.includedType(t, c)
		if of == nil {
			continue
		}
		components = r.include(components, of, c, t)
		includes = true
	}
	if len(components) > maxComponents && includes {
		panic(r.err(tooManyComponents, t))
	}
	r.tagAutomatically(t, components)
	// COMPONENTS OF can bring in a second component without a name: it is named as one written here.
	nameUnnamed(components)
	t.Components = components
	// The types written inside the components, while this one is still being expanded: one that
	// includes the components of this type would hold itself, and be expanded without end.
	for _, c := range components {
		r.expandInside(c.Type)
	}
	delete(r.expanding, t)
	r.expanded[t] = true
}

// includedType gives the type a COMPONENTS OF written in t refers to, expanded; nil if it can't
// be resolved.
func (r *resolver) includedType(t *Type, c *Component) *Type {
	of := c.componentsOf.Resolve()
	if of == nil {
		r.warn("COMPONENTS OF a type that can't be resolved: no components included.", c.componentsOf)
		return nil
	}
	if of.Kind != t.Kind {
		panic(r.err(fmt.Sprintf("COMPONENTS OF in a %v must refer to a %v.", t.Kind, t.Kind), c.componentsOf))
	}
	r.expandDepth++
	if r.expandDepth > maxNesting {
		panic(r.err(fmt.Sprintf("COMPONENTS OF nested more than %d levels.", maxNesting), c.componentsOf))
	}
	r.expand(of)
	r.expandDepth--
	return of
}

// include adds to the components of t the root components of a type, as copies (X.690 25.5: they
// may be tagged again).
func (r *resolver) include(components []*Component, of *Type, c *Component, t *Type) []*Component {
	for _, included := range of.Components {
		if included.IsExtensionAddition {
			continue
		}
		// A type can include another twice over, which includes another twice over: the
		// components double at every level.
		if len(components) >= maxComponents {
			panic(r.err(tooManyComponents, t))
		}
		components = append(components, included.with(included.Type.clone(), c.IsExtensionAddition))
	}
	return components
}

// hasWrittenTag reports whether a root component written in the type has a tag.
func hasWrittenTag(t *Type) bool {
	for _, c := range *t.parsedComponents {
		if c.componentsOf == nil && !c.IsExtensionAddition && c.Type.Tag != nil {
			return true
		}
	}
	return false
}

// tagAutomatically tags the components [0], [1]... in a module with AUTOMATIC TAGS, if none of
// the root components written in the type has a tag (X.680 25.3).
func (r *resolver) tagAutomatically(t *Type, components []*Component) {
	if t.Module.TagDefault != AutomaticTags || hasWrittenTag(t) {
		return
	}
	number := 0
	for _, additions := range []bool{false, true} {
		for _, c := range components {
			if c.IsExtensionAddition != additions {
				continue
			}
			if c.Type.Tag != nil {
				c.Type = c.Type.clone()
			}
			tag := ContextTag(number)
			number++
			c.Type.Tag = &tag
			c.Type.writtenTagMode = NoTagMode
			c.Type.TagMode = NoTagMode
		}
	}
}

// --- 3. Tag modes, named numbers ---

func (r *resolver) finish(t *Type) {
	if t.Tag != nil && t.TagMode == NoTagMode {
		r.setTagMode(t)
	}
	if t.Module.ExtensibilityImplied &&
		(t.Kind == KindSequence || t.Kind == KindSet || t.Kind == KindChoice || t.Kind == KindEnumerated) {
		t.IsExtensible = true
	}
	if len(t.NamedNumbers) > 0 {
		r.resolveNamedNumbers(t)
		if t.Kind == KindBitString {
			r.checkNamedBits(t)
		}
	}
}

// setTagMode says whether the tag of a type is implicit or explicit, where it was not yet known.
func (r *resolver) setTagMode(t *Type) {
	choiceLike := isUntaggedChoiceLike(t)
	switch {
	case t.writtenTagMode == ImplicitMode && choiceLike:
		r.warn("IMPLICIT can't be used on an untagged CHOICE, ANY or open type (X.680 31.2.9): taken as EXPLICIT.", t)
		t.TagMode = ExplicitMode
	case t.writtenTagMode != NoTagMode:
		t.TagMode = t.writtenTagMode
	case t.Module.TagDefault == ExplicitTags || choiceLike:
		// X.680 31.2.7: in IMPLICIT and AUTOMATIC modules, tags are implicit unless the tagged
		// type is an untagged CHOICE, ANY or open type.
		t.TagMode = ExplicitMode
	default:
		t.TagMode = ImplicitMode
	}
}

// checkNamedBits checks the numbers of the named bits: the number of a bit is its place in the
// string, and a value with the bit set has all the octets before it.
func (r *resolver) checkNamedBits(t *Type) {
	for _, bit := range t.NamedNumbers {
		if bit.Number != nil && (bit.Number.Sign() < 0 || bit.Number.Cmp(big.NewInt(maxNamedBit)) > 0) {
			panic(r.err(fmt.Sprintf("%s: the number of a named bit must be from 0 to %d.", bit.Name, maxNamedBit), t))
		}
	}
}

// expandInside expands the SEQUENCE, SET or CHOICE written inside a type: the type itself, or what
// its elements or its contents are. Not through references.
func (r *resolver) expandInside(t *Type) {
	for t != nil && t.Kind != KindReference {
		if t.Kind == KindSequence || t.Kind == KindSet || t.Kind == KindChoice {
			r.expand(t)
			return
		}
		if t.ElementType != nil {
			t = t.ElementType
		} else {
			t = t.Contained
		}
	}
}

// checkDefaultNesting reads the DEFAULT values that are read as data is (those of the structured
// types), as decoding does the first time one is needed: one that holds its own component, absent,
// is found now.
func (r *resolver) checkDefaultNesting(t *Type) {
	for _, c := range t.Components {
		if c.DefaultValue == nil || !isStructuredDefault(c.Type.Resolve()) {
			continue
		}
		func() {
			defer func() {
				if failure, ok := recover().(*SchemaError); ok {
					panic(failure)
				}
				// Anything else is what decoding gives when the value is needed, as before.
			}()
			defaultElement(c, r.schema, nil)
		}()
	}
}

func (r *resolver) checkChoiceNesting(t *Type) {
	if t.Kind == KindChoice {
		r.checkChoice(t, map[*Type]bool{}, t)
	}
}

// checkChoice follows the alternatives that are untagged CHOICEs (directly or through references).
func (r *resolver) checkChoice(choice *Type, path map[*Type]bool, root *Type) {
	if r.checkedChoices[choice] {
		return
	}
	if path[choice] {
		panic(r.err("A CHOICE can't be an alternative of itself without a tag.", root))
	}
	path[choice] = true
	if len(path) > maxChoiceNesting {
		panic(r.err(fmt.Sprintf("Untagged CHOICEs nested more than %d levels.", maxChoiceNesting), root))
	}
	for _, alternative := range choice.Components {
		t := alternative.Type
		for guard := 0; t != nil && t.Tag == nil && guard < 1000; guard++ {
			if t.Kind == KindChoice {
				r.checkChoice(t, path, root)
				break
			}
			if t.Kind != KindReference {
				break
			}
			t = t.Target
		}
	}
	delete(path, choice)
	r.checkedChoices[choice] = true
}

func (r *resolver) resolveNamedNumbers(t *Type) {
	used := map[string]bool{}
	maxRoot := big.NewInt(-1)
	for _, n := range t.NamedNumbers {
		if n.Value == nil {
			continue
		}
		number := r.namedNumber(n, t)
		n.Number = number
		used[number.String()] = true
		if number.Cmp(maxRoot) > 0 {
			maxRoot = number
		}
	}
	numberTheOthers(t, used, maxRoot)
}

// namedNumber gives the number written for a named number.
func (r *resolver) namedNumber(n *NamedNumber, t *Type) *big.Int {
	var number *big.Int
	ignoreMissing(func() {
		number = r.integerValue(n.Value, t.Module, map[*ValueAssignment]bool{}, nil)
	})
	if number == nil && n.Value.Kind == ValueIdentifier && r.fromMissingModule(n.Value.Text, t.Module) {
		r.warn(fmt.Sprintf("%s: %v comes from a module that is not given: numbered 0.", n.Name, n.Value), t)
		number = new(big.Int)
	}
	if number == nil {
		panic(r.err(fmt.Sprintf("%s: %v is not an INTEGER value.", n.Name, n.Value), t))
	}
	return number
}

// numberTheOthers gives the ENUMERATED items without a number the lowest numbers not used
// (X.680 20.3).
func numberTheOthers(t *Type, used map[string]bool, maxRoot *big.Int) {
	one := big.NewInt(1)
	next := new(big.Int)
	for _, n := range t.NamedNumbers {
		if n.Value != nil {
			continue
		}
		if after := new(big.Int).Add(maxRoot, one); n.IsExtensionAddition && after.Cmp(next) > 0 {
			next = after
		}
		for used[next.String()] {
			next = new(big.Int).Add(next, one)
		}
		n.Number = new(big.Int).Set(next)
		used[next.String()] = true
		if !n.IsExtensionAddition && next.Cmp(maxRoot) > 0 {
			maxRoot = n.Number
		}
	}
}

// --- 4. Values ---

func (r *resolver) resolveValueAssignment(assignment *ValueAssignment, visiting map[*ValueAssignment]bool) {
	if r.resolved[assignment] {
		return
	}
	if visiting[assignment] {
		panic(r.errAt(fmt.Sprintf("Value %s refers back to itself.", assignment.Name), assignment.Value, assignment.Module))
	}
	visiting[assignment] = true
	if len(visiting) > maxValueNesting {
		delete(visiting, assignment)
		panic(r.errAt(fmt.Sprintf("Values that refer to other values, more than %d levels: %s never ends.",
			maxValueNesting, assignment.Name), assignment.Value, assignment.Module))
	}
	defer func() {
		delete(visiting, assignment)
		r.resolved[assignment] = true
	}()
	// A value of a module that was not given is reported by the diagnostic of that module: the
	// OBJECT IDENTIFIER and the number stay empty.
	ignoreMissing(func() {
		t := assignment.Type.Resolve()
		if t == nil {
			return
		}
		value := assignment.Value
		switch t.Kind {
		case KindObjectIdentifier, KindRelativeOID:
			if value.ObjectIdentifier == "" {
				value.ObjectIdentifier = r.oid(value, assignment.Module, visiting, t.Kind == KindRelativeOID)
			}
		case KindInteger, KindEnumerated:
			if value.Number == nil {
				value.Number = r.integerValue(value, assignment.Module, visiting, t)
			}
		}
	})
}

// fromMissingModule is true if the name is imported from a module that was not given (or is
// Module.value of one).
func (r *resolver) fromMissingModule(name string, module *Module) bool {
	if dot := strings.Index(name, "."); dot > 0 {
		return r.schema.Module(name[:dot]) == nil
	}
	from, imported := module.imports.get(name)
	return !module.values.has(name) && imported && r.schema.Module(from) == nil
}

func (r *resolver) findValueOrThrow(at *Value, name string, module *Module) *ValueAssignment {
	if found := r.findValue(name, module); found != nil {
		return found
	}
	if r.fromMissingModule(name, module) {
		panic(&missingModuleValue{})
	}
	panic(r.errAt(fmt.Sprintf("Value %s is not defined.", name), at, module))
}

func (r *resolver) resolveDefaults(t *Type) {
	for _, c := range t.Components {
		value := c.DefaultValue
		if value == nil || value.Number != nil {
			continue
		}
		resolved := c.Type.Resolve()
		if resolved == nil {
			continue
		}
		switch {
		case resolved.Kind == KindInteger || resolved.Kind == KindEnumerated:
			value.Number = r.integerValue(value, t.Module, map[*ValueAssignment]bool{}, resolved)
		case resolved.Kind == KindObjectIdentifier && (value.Kind == ValueBraces || value.Kind == ValueIdentifier):
			value.ObjectIdentifier = r.tryOID(value, t.Module, true)
		case isStructuredDefault(resolved):
			r.linkReferences(value, t.Module, 0)
		}
	}
}

// linkReferences keeps, with the names in a DEFAULT value that are value assignments, what they
// refer to.
func (r *resolver) linkReferences(value *Value, module *Module, depth int) {
	if depth > maxValueNesting {
		return
	}
	if value.Kind == ValueIdentifier {
		if value.referenced == nil && value.argumentsStart < 0 {
			if assignment := r.findValue(value.Text, module); assignment != nil {
				r.resolveValueAssignment(assignment, map[*ValueAssignment]bool{})
				value.referenced = assignment
				r.linkReferences(assignment.Value, assignment.Module, depth+1)
			}
		}
		return
	}
	for _, inner := range value.Elements {
		r.linkReferences(inner, module, depth+1)
	}
}

// integerValue gives an INTEGER value: a number, a named number of the type, or a reference to an
// INTEGER value. Nil if it is none of them.
func (r *resolver) integerValue(value *Value, module *Module, visiting map[*ValueAssignment]bool, t *Type) *big.Int {
	if value.Number != nil {
		return value.Number
	}
	if value.Kind != ValueIdentifier {
		return nil
	}
	if t != nil {
		for _, named := range t.NamedNumbers {
			if named.Name == value.Text {
				if named.Value != nil {
					return r.integerValue(named.Value, module, visiting, nil)
				}
				return named.Number
			}
		}
	}
	assignment := r.referencedValue(value, module)
	if assignment == nil {
		return nil
	}
	r.resolveValueAssignment(assignment, visiting)
	return assignment.Value.Number
}

func (r *resolver) findValue(name string, module *Module) *ValueAssignment {
	return findNamed(r, name, module, func(m *Module) *ordered[*ValueAssignment] { return &m.values })
}

// tryOID gives the OBJECT IDENTIFIER of a value; empty if it has none.
func (r *resolver) tryOID(value *Value, module *Module, allowReferences bool) (result string) {
	var visiting map[*ValueAssignment]bool
	if allowReferences {
		visiting = map[*ValueAssignment]bool{}
	}
	ignoreMissing(func() {
		if attempt(func() { result = r.oid(value, module, visiting, false) }) != nil {
			result = ""
		}
	})
	return result
}

// oidOf gives the OBJECT IDENTIFIER a value assignment was resolved to; it stops if it has none.
func (r *resolver) oidOf(target *ValueAssignment, name string, at *Value, module *Module) string {
	if found := target.Value.ObjectIdentifier; found != "" {
		return found
	}
	if fromUnresolved(target) {
		panic(&missingModuleValue{})
	}
	panic(r.errAt(name+" is not an OBJECT IDENTIFIER value.", at, module))
}

func arcsOf(dotted string) []*big.Int {
	var arcs []*big.Int
	for _, part := range strings.Split(dotted, ".") {
		n, _ := new(big.Int).SetString(part, 10)
		arcs = append(arcs, n)
	}
	return arcs
}

// oid gives an OBJECT IDENTIFIER value { ... } (X.680 32.3): numbers, name(number), well-known
// names, a reference to another OBJECT IDENTIFIER as first component. Without visiting, no
// references are followed.
func (r *resolver) oid(value *Value, module *Module, visiting map[*ValueAssignment]bool, relative bool) string {
	if value.Kind == ValueIdentifier && visiting != nil {
		return r.oidReference(value, module, visiting)
	}
	if value.Kind != ValueBraces {
		panic(r.errAt(fmt.Sprintf("Expected an OBJECT IDENTIFIER value, found %v.", value), value, module))
	}
	reader := oidReader{r: r, value: value, module: module, visiting: visiting, relative: relative}
	for i := 0; i < len(value.Elements); i++ {
		i += reader.component(i)
	}
	return reader.text()
}

// oidReference gives the OBJECT IDENTIFIER of "oid-value ::= other-oid-value".
func (r *resolver) oidReference(value *Value, module *Module, visiting map[*ValueAssignment]bool) string {
	var target *ValueAssignment
	if value.argumentsStart >= 0 {
		target = r.valueInstance(value, module)
		if target == nil {
			panic(r.errAt(fmt.Sprintf("Parameterized value %s{...} is not defined.", value.Text), value, module))
		}
	} else {
		target = r.findValueOrThrow(value, value.Text, module)
	}
	r.resolveValueAssignment(target, visiting)
	return r.oidOf(target, value.Text, value, module)
}

// oidReader reads the components of an OBJECT IDENTIFIER value written in braces.
type oidReader struct {
	r        *resolver
	value    *Value
	module   *Module
	visiting map[*ValueAssignment]bool
	relative bool
	arcs     []*big.Int
}

// component reads the component at an index, and gives how many of the elements after it were
// part of it.
func (o *oidReader) component(i int) int {
	e := o.value.Elements[i]
	if e.Kind == ValueInteger && e.Number != nil && e.Number.Sign() >= 0 {
		o.arcs = append(o.arcs, e.Number)
		return 0
	}
	if e.Kind != ValueIdentifier {
		panic(o.r.errAt(fmt.Sprintf("Invalid OBJECT IDENTIFIER component %v.", e), e, o.module))
	}
	if e.writtenNumber != nil {
		o.arcs = append(o.arcs, e.writtenNumber)
		return 0
	}
	use, taken := o.parameterizedUse(i)
	if use != nil && o.visiting != nil {
		o.instance(e, use)
		return taken
	}
	o.named(e, i == 0)
	return taken
}

// parameterizedUse gives name{...} at an index: a parameterized value with what is given for its
// parameters, written here (the braces are the next element, and taken is 1) or given for a
// parameter. Nil if the component is not one.
func (o *oidReader) parameterizedUse(i int) (use *Value, taken int) {
	e := o.value.Elements[i]
	if e.argumentsStart >= 0 {
		return e, 0
	}
	if i+1 >= len(o.value.Elements) {
		return nil, 0
	}
	given := o.value.Elements[i+1]
	if given.Kind == ValueBraces && given.bracesStart >= 0 &&
		findNamed(o.r, e.Text, o.module, func(m *Module) *ordered[*parameterizedType] { return &m.parameterizedValues }) != nil {
		use = newValue(ValueIdentifier, e.Text, e.Line, e.Column)
		use.argumentsStart = given.bracesStart
		use.environment = given.environment
		return use, 1
	}
	return nil, 0
}

// instance adds the components a parameterized value gives: first, it can be an OBJECT IDENTIFIER
// the others follow; anywhere, an INTEGER.
func (o *oidReader) instance(e, use *Value) {
	instance := o.r.valueInstance(use, o.module)
	if instance == nil {
		panic(o.r.errAt(fmt.Sprintf("Parameterized value %s{...} is not defined.", e.Text), e, o.module))
	}
	o.r.resolveValueAssignment(instance, o.visiting)
	start := instance.Value.ObjectIdentifier
	one := instance.Value.Number
	if len(o.arcs) == 0 && start != "" {
		o.arcs = append(o.arcs, arcsOf(start)...)
	} else if one != nil && one.Sign() >= 0 {
		o.arcs = append(o.arcs, one)
	} else {
		panic(o.r.errAt(e.Text+"{...} is not an INTEGER value.", e, o.module))
	}
}

// named adds the component a name stands for: name(valuereference), a well-known name, another
// OBJECT IDENTIFIER as the first component, an INTEGER value.
func (o *oidReader) named(e *Value, first bool) {
	if len(e.Elements) == 1 {
		o.numbered(e)
		return
	}
	if !o.relative && o.wellKnown(e.Text) {
		return
	}
	if first && o.visiting != nil {
		o.start(e)
		return
	}
	if o.visiting != nil && o.integer(e) {
		return
	}
	if o.r.fromMissingModule(e.Text, o.module) {
		panic(&missingModuleValue{})
	}
	panic(o.r.errAt(fmt.Sprintf("Unknown OBJECT IDENTIFIER component %s.", e.Text), e, o.module))
}

// numbered adds the component of name(valuereference).
func (o *oidReader) numbered(e *Value) {
	following := o.visiting
	if following == nil {
		following = map[*ValueAssignment]bool{}
	}
	number := o.r.integerValue(e.Elements[0], o.module, following, nil)
	if number == nil {
		panic(o.r.errAt(fmt.Sprintf("%v is not an INTEGER value.", e.Elements[0]), e, o.module))
	}
	o.arcs = append(o.arcs, number)
}

// wellKnown adds the first or the second component from its X.660 name, and reports whether the
// name is one of those.
func (o *oidReader) wellKnown(name string) bool {
	number := -1
	switch len(o.arcs) {
	case 0:
		number = wellKnownRoot(name)
	case 1:
		number = wellKnownSecond(o.arcs[0], name)
	}
	if number < 0 {
		return false
	}
	o.arcs = append(o.arcs, big.NewInt(int64(number)))
	return true
}

// start adds the components of the OBJECT IDENTIFIER value the first component names.
func (o *oidReader) start(e *Value) {
	if o.r.findValue(e.Text, o.module) == nil && o.r.fromMissingModule(e.Text, o.module) {
		panic(&missingModuleValue{})
	}
	target := o.r.findValueOrThrow(e, e.Text, o.module)
	o.r.resolveValueAssignment(target, o.visiting)
	o.arcs = append(o.arcs, arcsOf(o.r.oidOf(target, e.Text, e, o.module))...)
}

// integer adds the component an INTEGER value gives, and reports whether the name is one.
func (o *oidReader) integer(e *Value) bool {
	numberValue := o.r.findValue(e.Text, o.module)
	if numberValue == nil {
		return false
	}
	o.r.resolveValueAssignment(numberValue, o.visiting)
	if numberValue.Value.Number == nil {
		return false
	}
	o.arcs = append(o.arcs, numberValue.Value.Number)
	return true
}

// text checks the components read and gives them in dotted form.
func (o *oidReader) text() string {
	if len(o.arcs) == 0 || !o.relative && len(o.arcs) < 2 {
		panic(o.r.errAt("An OBJECT IDENTIFIER needs at least two components.", o.value, o.module))
	}
	// A value can start with another, which starts with another: each one is written whole, and a
	// chain of them takes a memory that grows with the square of its length.
	if len(o.arcs) > maxOIDComponents {
		panic(o.r.errAt(fmt.Sprintf("An OBJECT IDENTIFIER value of more than %d components is not supported.", maxOIDComponents), o.value, o.module))
	}
	// What no encoding can hold (MaxOIDSubidentifierOctets).
	for _, arc := range o.arcs {
		if arc.Cmp(maxOIDComponent) > 0 {
			name := "OBJECT IDENTIFIER"
			if o.relative {
				name = "RELATIVE-OID"
			}
			panic(o.r.errAt(name+" arc too large (maximum 64 octets).", o.value, o.module))
		}
	}
	return joinStrings(o.arcs, ".")
}

func (r *resolver) warn(message string, at *Type) {
	r.diagnose(message, at.Module.Name, at.Line, at.Column)
}

func (r *resolver) err(message string, at *Type) *SchemaError {
	return &SchemaError{message, at.Module.Name, at.Line, at.Column}
}

func (r *resolver) errAt(message string, at *Value, module *Module) *SchemaError {
	return &SchemaError{message, module.Name, at.Line, at.Column}
}

// classTypes gives the types written in the fields of the classes of a module.
func classTypes(module *Module) []*Type {
	var types []*Type
	for _, class := range module.classes.values() {
		for _, field := range class.Fields {
			if field.Type != nil {
				types = append(types, field.Type)
			}
			if field.DefaultType != nil {
				types = append(types, field.DefaultType)
			}
		}
	}
	return types
}

// unsupportedType is what a reference to something passed over (information object class, object
// set, parameterized assignment, MACRO) refers to: an open type.
func unsupportedType(name string, at *Type) *Type {
	t := newType(KindOpenType, at.Module, at.Line, at.Column)
	t.Name = name
	return t
}

// isUntaggedChoiceLike reports whether the type, without its own tag, is an untagged CHOICE, ANY
// or open type.
func isUntaggedChoiceLike(t *Type) bool {
	choiceLike := func(kind TypeKind) bool {
		return kind == KindChoice || kind == KindAny || kind == KindOpenType
	}
	if choiceLike(t.Kind) {
		return true
	}
	if t.Kind != KindReference {
		return false
	}
	target := t.Target
	for guard := 0; target != nil && guard < 1000; guard++ {
		if target.Tag != nil {
			return false
		}
		if target.Kind != KindReference {
			return choiceLike(target.Kind)
		}
		target = target.Target
	}
	return false
}

// sameObjects holds objects, to tell if one is among them. Two objects are the same if they are
// one object, or have the same value in the UNIQUE field of their class (an object written in
// place twice). Found at once, however many the objects are: a set that includes a set that
// includes a set compares each object with all the others otherwise.
type sameObjects struct {
	r           *resolver
	items       map[*Object]bool
	identifiers map[*ObjectClass]map[string]bool
	numbers     map[*ObjectClass]map[string]bool
}

func (r *resolver) newSameObjects(objects []*Object) *sameObjects {
	s := &sameObjects{
		r: r, items: map[*Object]bool{},
		identifiers: map[*ObjectClass]map[string]bool{}, numbers: map[*ObjectClass]map[string]bool{},
	}
	for _, item := range objects {
		s.add(item)
	}
	return s
}

// uniqueValue gives what an object gives for the UNIQUE field of its class, or nil.
func (r *resolver) uniqueValue(item *Object) *Value {
	if value, ok := r.uniqueValues[item]; ok {
		return value
	}
	var value *Value
	for _, field := range item.Class.Fields {
		if field.IsUnique {
			if setting := item.Get(field.Name); setting != nil {
				value = setting.Value
			}
			break
		}
	}
	if r.uniqueValues == nil {
		r.uniqueValues = map[*Object]*Value{}
	}
	r.uniqueValues[item] = value
	return value
}

func (s *sameObjects) contains(item *Object) bool {
	if s.items[item] {
		return true
	}
	value := s.r.uniqueValue(item)
	return value != nil && (value.ObjectIdentifier != "" && s.identifiers[item.Class][value.ObjectIdentifier] ||
		value.Number != nil && s.numbers[item.Class][value.Number.String()])
}

func (s *sameObjects) add(item *Object) {
	if s.items[item] {
		return
	}
	s.items[item] = true
	value := s.r.uniqueValue(item)
	if value == nil {
		return
	}
	note := func(table map[*ObjectClass]map[string]bool, key string) {
		if table[item.Class] == nil {
			table[item.Class] = map[string]bool{}
		}
		table[item.Class][key] = true
	}
	if value.ObjectIdentifier != "" {
		note(s.identifiers, value.ObjectIdentifier)
	}
	if value.Number != nil {
		note(s.numbers, value.Number.String())
	}
}

// fromUnresolved reports a resolved value assignment whose value stayed empty because of a module
// that was not given.
func fromUnresolved(assignment *ValueAssignment) bool {
	if assignment.Value.ObjectIdentifier != "" || assignment.Value.Number != nil {
		return false
	}
	t := assignment.Type.Resolve()
	return t == nil || t.Kind == KindObjectIdentifier || t.Kind == KindRelativeOID
}

// argumentNames gives the names of what is given for the parameters. A class is left out when
// other parameters follow (the set it governs says more), and is the only name when one of them
// has none (a set written in place). Nil if something has no name, and no class is given.
func argumentNames(given []*argument) []string {
	names := []string{}
	className := classNameAmong(given)
	for _, arg := range given {
		name, leftOut := nameOfArgument(arg, len(given) > 1)
		if leftOut {
			continue
		}
		if !isPlainName(name) {
			if className != "" {
				return []string{className}
			}
			return nil
		}
		names = append(names, name)
	}
	return names
}

// classNameAmong gives the name of the first class given for a parameter, or "".
func classNameAmong(given []*argument) string {
	for _, arg := range given {
		if arg.class != nil {
			return arg.class.Name
		}
	}
	return ""
}

// nameOfArgument gives the name of what is given for a parameter, "" if it has none; leftOut is
// true for a class that other parameters follow.
func nameOfArgument(arg *argument, others bool) (name string, leftOut bool) {
	switch {
	case arg.class != nil:
		if others {
			return "", true
		}
		return arg.class.Name, false
	case arg.typ != nil:
		return typeArgumentName(arg.typ), false
	case arg.value != nil:
		if arg.value.Kind == ValueIdentifier || arg.value.Kind == ValueInteger {
			return arg.text, false
		}
	case arg.object != nil && arg.object.Name != "":
		return arg.object.Name, false
	case arg.objectSet != nil:
		return arg.objectSet.Name, false
	}
	return "", false
}

// typeArgumentName gives the name of a type given for a parameter: the one it refers to, or the
// type as written if it is a plain one.
func typeArgumentName(t *Type) string {
	if t.Kind == KindReference {
		if t.argumentsStart < 0 && t.Tag == nil {
			return t.ReferenceName
		}
		return ""
	}
	if t.Tag == nil && len(*t.parsedComponents) == 0 && t.ElementType == nil && len(t.NamedNumbers) == 0 {
		return t.String()
	}
	return ""
}

// isPlainName reports whether a name is made of letters, digits, hyphens and spaces only.
func isPlainName(name string) bool {
	plain := name != ""
	for _, unit := range utf16.Encode([]rune(name)) {
		plain = plain && (isLetterOrDigitUnit(unit) || unit == '-' || unit == ' ')
	}
	return plain
}

// wellKnownRoot gives the X.660 A.2 names of the root arcs; -1 for another name.
func wellKnownRoot(name string) int {
	switch name {
	case "itu-t", "ccitt", "itu-r":
		return 0
	case "iso":
		return 1
	case "joint-iso-itu-t", "joint-iso-ccitt":
		return 2
	}
	return -1
}

// wellKnownSecond gives the X.660 A.3 and A.4 names of the arcs under itu-t and iso; -1 for
// another name.
func wellKnownSecond(root *big.Int, name string) int {
	var names []string
	switch {
	case root.Sign() == 0:
		names = []string{"recommendation", "question", "administration", "network-operator", "identified-organization"}
	case root.Cmp(big.NewInt(1)) == 0:
		names = []string{"standard", "registration-authority", "member-body", "identified-organization"}
	}
	for index, known := range names {
		if known == name {
			return index
		}
	}
	return -1
}

func defines(module *Module, name string) bool {
	if module.types.has(name) || module.values.has(name) || module.classes.has(name) ||
		module.parameterized.has(name) || module.parameterizedObjects.has(name) ||
		module.parameterizedValues.has(name) || module.parameterizedClasses.has(name) || module.unsupportedNames[name] {
		return true
	}
	return module.pendingSetNames[name]
}
