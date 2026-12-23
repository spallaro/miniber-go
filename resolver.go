package miniber

import (
	"fmt"
	"math/big"
	"strings"
)

// typeSet is a set of types that keeps the order they were added in.
type typeSet struct {
	list []*Type
	in   map[*Type]bool
}

func (s *typeSet) has(t *Type) bool { return s.in[t] }

func (s *typeSet) add(t *Type) {
	if s.in == nil {
		s.in = map[*Type]bool{}
	}
	if !s.in[t] {
		s.in[t] = true
		s.list = append(s.list, t)
	}
}

func (s *typeSet) remove(t *Type) { delete(s.in, t) }

// resolver links what the modules refer to, once they are all read.
type resolver struct {
	schema                 *Schema
	modules                []*Module
	reportedMissingModules map[string]bool
	expanded               map[*Type]bool
	expanding              map[*Type]bool
	expandDepth            int

	// Every object, those written in place inside sets and other objects included.
	allObjects []*Object
	allSets    []*ObjectSet
	// The same, to tell at once if one is there.
	knownObjects map[*Object]bool
	knownSets    map[*ObjectSet]bool
	// What each object gives for the UNIQUE field of its class: looked for once.
	uniqueValues map[*Object]*Value
	// The objects the object sets hold, counted in each set that lists them.
	objectsInSets int
	// A parameterized type with what is given for its parameters: read once.
	instances       ordered[*Type]
	classFieldsDone map[*Type]bool
	identities      map[any]int

	resolverState
}

func newResolver(schema *Schema) *resolver {
	r := &resolver{
		schema:                 schema,
		modules:                schema.modules,
		reportedMissingModules: map[string]bool{},
		expanded:               map[*Type]bool{},
		expanding:              map[*Type]bool{},
		classFieldsDone:        map[*Type]bool{},
		identities:             map[any]int{},
	}
	r.resolverState.init()
	return r
}

func (r *resolver) diagnose(message, moduleName string, line, column int) {
	r.schema.diagnostics = append(r.schema.diagnostics, Diagnostic{message, moduleName, line, column})
}

// attempt runs a function and gives the *SchemaError it stopped with, or nil.
func attempt(run func()) *SchemaError {
	switch failure := try(run).(type) {
	case *SchemaError:
		return failure
	case *unsupportedAssignment:
		panic(failure)
	}
	return nil
}

func (r *resolver) run() {
	schema := r.schema
	// A module is known by its name and by its identifier: an import that names a module no one
	// has, with the identifier of one that is there, is from that one. (RFC 5911 imports from
	// "PKIX-CommonTypes" with the identifier of PKIX-CommonTypes-2009.)
	for _, module := range r.modules {
		if module.headerOID != nil {
			module.ObjectIdentifier = r.tryOID(module.headerOID, module, false)
		}
	}
	for _, module := range r.modules {
		for _, imported := range module.importedModules {
			if imported.identifier == nil || schema.Module(imported.module) != nil {
				continue
			}
			identifier := r.tryOID(imported.identifier, module, false)
			if identifier == "" {
				continue
			}
			var same []*Module
			for _, other := range r.modules {
				if other.ObjectIdentifier == identifier {
					same = append(same, other)
				}
			}
			if len(same) != 1 {
				continue
			}
			for _, symbol := range module.imports.keys {
				if module.imports.at(symbol) == imported.module {
					module.imports.set(symbol, same[0].Name)
				}
			}
			imported.module = same[0].Name
		}
	}
	for _, module := range r.modules {
		for _, imported := range module.importedModules {
			key := module.Name + ">" + imported.module
			if schema.Module(imported.module) == nil && !r.reportedMissingModules[key] {
				r.reportedMissingModules[key] = true
				r.diagnose(fmt.Sprintf("Module %s is not given: types imported from it can't be resolved.", imported.module),
					module.Name, imported.line, imported.column)
			}
		}
	}
	// A name imported from a module that imports it in turn (X.680 13.13: a module exports what
	// it imports too): the import is taken from the module that defines the name.
	for _, module := range r.modules {
		for _, name := range module.imports.keys {
			source := schema.Module(module.imports.at(name))
			for guard := 0; source != nil && guard < 100 && !defines(source, name); guard++ {
				next, ok := source.imports.get(name)
				if !ok {
					break
				}
				further := schema.Module(next)
				if further == nil {
					break
				}
				source = further
			}
			if source != nil && defines(source, name) {
				module.imports.set(name, source.Name)
			}
		}
	}
	// The classes every module has: their fields have types of their own.
	for _, t := range classTypes(schema.builtin) {
		r.walk(t, r.linkReference)
		r.walk(t, r.expand)
		r.walk(t, r.finish)
	}
	schema.builtin.tokens = nil
	// OTHER-NAME ::= TYPE-IDENTIFIER: another name for a class, read as a type that is a
	// reference. Known only now that every module is there.
	for round, renamed := 0, 1; renamed > 0 && round < 100; round++ {
		renamed = 0
		for _, module := range r.modules {
			for _, t := range module.types.values() {
				if t.Kind != KindReference || t.Tag != nil || t.Constraint != "" || t.Target != nil || t.argumentsStart >= 0 {
					continue
				}
				if same := r.findClass(t.ReferenceName, t.ReferenceModule, module); same != nil {
					module.types.remove(t.Name)
					module.classes.set(t.Name, same)
					module.unsupportedNames[t.Name] = true
					renamed++
				}
			}
		}
	}
	// The fields of the classes: a field written with the name of a class holds objects, not
	// values. Known only now that every module is there.
	for _, module := range r.modules {
		for _, class := range module.classes.values() {
			for _, field := range class.Fields {
				r.classifyField(field, module)
			}
		}
	}
	// Objects and object sets: read now that the classes, which say how they are written, are known.
	r.readObjects()
	// Parameterized objects and object sets, parameterized types (read once for each way they are
	// used), CLASS.&field as a type and the object sets of the table constraints. What one of
	// these reads can use the others: again, until nothing new comes out.
	count := func() int { return len(r.allSets) + len(r.allObjects) + r.instances.len() }
	for round, before := 0, -1; round < 20 && before != count(); round++ {
		before = count()
		r.expandParameterizedObjects()
		r.expandParameterized()
		r.resolveClassFields()
	}
	everywhere := func(action func(*Type), classes, values bool) {
		for _, module := range r.modules {
			if classes {
				for _, t := range classTypes(module) {
					r.walk(t, action)
				}
			}
			for _, t := range module.types.values() {
				r.walk(t, action)
			}
			if values {
				for _, value := range module.values.values() {
					r.walk(value.Type, action)
				}
			}
		}
	}
	outside := func(action func(*Type), objects bool) {
		for _, t := range r.instanceTypes() {
			r.walk(t, action)
		}
		if objects {
			for _, t := range r.objectTypes() {
				r.walk(t, action)
			}
		}
	}
	// 1. References.
	outside(r.linkReference, true)
	everywhere(r.linkReference, true, true)
	// Information objects of a class that is not there (passed over, or one of the classes every
	// module has) can't be described: dropped.
	for _, module := range r.modules {
		for _, value := range module.values.values() {
			if resolved := value.Type.Resolve(); resolved == nil || resolved.Kind != KindOpenType {
				continue
			}
			module.values.remove(value.Name)
			module.unsupportedNames[value.Name] = true
			r.diagnose(fmt.Sprintf("Information object %s is not supported: skipped.", value.Name),
				module.Name, value.Value.Line, value.Value.Column)
		}
	}
	// 2. COMPONENTS OF and automatic tagging (needs the referenced SEQUENCEs).
	outside(r.expand, true)
	everywhere(r.expand, true, true)
	// 3. Tag modes, named numbers.
	outside(r.finish, true)
	everywhere(r.finish, true, true)
	// A CHOICE can't be one of its own alternatives without a tag in between: no data could tell
	// the levels apart, and decoding would never end.
	everywhere(r.checkChoiceNesting, false, true)
	outside(r.checkChoiceNesting, false)
	// 4. Values.
	for _, module := range r.modules {
		if module.headerOID != nil {
			module.ObjectIdentifier = r.tryOID(module.headerOID, module, false)
		}
		for _, value := range module.values.values() {
			r.resolveValueAssignment(value, map[*ValueAssignment]bool{})
		}
	}
	everywhere(r.resolveDefaults, false, false)
	outside(r.resolveDefaults, false)
	r.linkObjects()
	// 5. Value ranges of INTEGER types (needs the values).
	everywhere(r.resolveValueRange, false, false)
	outside(r.resolveValueRange, false)
	// A DEFAULT value in which the component itself is absent has no end (needs the values).
	everywhere(r.checkDefaultNesting, false, false)
	outside(r.checkDefaultNesting, false)
	// A constraint can't include the type it is written for (needs the values).
	var constrained []*Type
	addConstrained := func(t *Type) {
		if t.Constraint != "" {
			constrained = append(constrained, t)
		}
	}
	everywhere(addConstrained, false, false)
	outside(addConstrained, false)
	checkContainedSubtypes(r.schema, constrained)
	// The text of the modules is no longer needed.
	for _, module := range r.modules {
		module.tokens = nil
	}
}

// instanceTypes gives the types that are in no module: parameterized types read for their uses,
// and the types in the fields of parameterized classes read for theirs.
func (r *resolver) instanceTypes() []*Type {
	types := r.instances.values()
	for _, instance := range r.classInstances.values() {
		for _, field := range instance.Fields {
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

// resolveValueRange takes "(lower..upper)" alone: other constraints (unions, extensible ranges,
// SIZE, FROM...) are left as text.
func (r *resolver) resolveValueRange(t *Type) {
	text := strings.TrimSpace(t.Constraint)
	if len(text) < 2 || !strings.HasPrefix(text, "(") || !strings.HasSuffix(text, ")") {
		return
	}
	parts := strings.Split(text[1:len(text)-1], "..")
	if len(parts) != 2 {
		return
	}
	minimum, ok := r.tryBound(strings.TrimSpace(parts[0]), "MIN", t)
	if !ok {
		return
	}
	maximum, ok := r.tryBound(strings.TrimSpace(parts[1]), "MAX", t)
	if !ok {
		return
	}
	t.rangeMinimum = minimum
	t.rangeMaximum = maximum
	t.hasValueRange = true
}

// tryBound gives the bound; nil for MIN or MAX; false if it is not understood.
func (r *resolver) tryBound(text, unbounded string, t *Type) (*big.Int, bool) {
	if text == unbounded {
		return nil, true
	}
	// A named number of the type: INTEGER { low(0), high(9) } (low..high).
	if resolved := t.Resolve(); resolved != nil {
		for _, named := range resolved.NamedNumbers {
			if named.Name == text {
				return named.Number, true
			}
		}
	}
	if number := parseSignedInteger(text); number != nil {
		return number, true
	}
	if text != "" && isLowerUnit(firstUnit(text)) {
		if value := r.findValue(text, t.Module); value != nil && value.Value.Number != nil {
			return value.Value.Number, true
		}
	}
	return nil, false
}

// ---------------------------------------------------------------
// Information objects and object sets.
// ---------------------------------------------------------------

// findClass gives a class with a definition among the given modules, by the name written in a
// module.
func (r *resolver) findClass(name, qualifier string, module *Module) *ObjectClass {
	if qualifier != "" {
		if other := r.schema.Module(qualifier); other != nil {
			return other.classes.at(name)
		}
		return nil
	}
	if own := module.classes.at(name); own != nil {
		return own
	}
	if module.types.has(name) {
		return nil
	}
	if from, ok := module.imports.get(name); ok {
		if other := r.schema.Module(from); other != nil {
			if imported := other.classes.at(name); imported != nil {
				return imported
			}
		}
	}
	// The classes every module has (X.681 annex A and B).
	if isBuiltinClass(name) {
		return r.schema.builtin.classes.at(name)
	}
	return nil
}

// classIn gives a class by the name written in a type that is part of a parameterized type: the
// class given for a parameter, or a class of the modules.
func (r *resolver) classIn(env *environment, name, qualifier string, module *Module) *ObjectClass {
	if qualifier == "" {
		if given, ok := env.get(name); ok && given.class != nil {
			return given.class
		}
	}
	return r.findClass(name, qualifier, module)
}

func (r *resolver) readObjects() {
	notSupported := func(what, name string, failure *SchemaError, module *Module, line, column int) {
		r.diagnose(fmt.Sprintf("%s %s is not supported (%s): skipped.", what, name, trimEnd(failure.Error(), '.')),
			module.Name, line, column)
	}
	// name{parameters} GOVERNOR ::= { ... }: a parameterized object or object set if the governor
	// is a class, or one of the parameters. A parameterized value otherwise.
	for _, module := range r.modules {
		for _, definition := range module.parameterizedObjects.values() {
			isParameter := false
			for _, p := range definition.parameters {
				isParameter = isParameter || p.name == definition.governor
			}
			if r.findClass(definition.governor, definition.governorModule, module) != nil ||
				definition.governorModule == "" && isParameter {
				continue
			}
			module.parameterizedObjects.remove(definition.name)
			typeStart := definition.bodyStart - 2
			if definition.governorModule != "" {
				typeStart = definition.bodyStart - 4
			}
			if !definition.isSet && !module.parameterizedValues.has(definition.name) {
				// name{...} Type ::= { ... }: a parameterized value of a type, in braces.
				module.parameterizedValues.set(definition.name, &parameterizedType{name: definition.name, module: module,
					parameters: definition.parameters, bodyStart: typeStart, line: definition.line, column: definition.column})
				continue
			}
			if definition.isSet && !module.parameterized.has(definition.name) && !module.types.has(definition.name) {
				// Name{...} Type ::= { ... }: a parameterized set of values of a type.
				module.parameterized.set(definition.name, &parameterizedType{name: definition.name, module: module,
					parameters: definition.parameters, bodyStart: typeStart, isValueSet: true,
					line: definition.line, column: definition.column})
				continue
			}
			r.diagnose(fmt.Sprintf("Parameterized assignment %s is not supported: skipped.", definition.name),
				module.Name, definition.line, definition.column)
		}
	}
	for _, module := range r.modules {
		// name CLASS ::= { ... } was read as a value: an object, if CLASS is a class.
		for _, value := range module.values.values() {
			if value.bodyStart < 0 {
				continue
			}
			class := r.findClass(value.Type.ReferenceName, value.Type.ReferenceModule, module)
			if class == nil && value.Type.argumentsStart >= 0 {
				// name CLASS{...} ::= { ... }: an object of a parameterized class.
				if failure := attempt(func() {
					class = r.classInstance(value.Type.ReferenceName, value.Type.ReferenceModule, module,
						value.Type.argumentsStart, value.Type.environment)
				}); failure != nil {
					module.values.remove(value.Name)
					module.unsupportedNames[value.Name] = true
					notSupported("Information object", value.Name, failure, module, value.Value.Line, value.Value.Column)
					continue
				}
			}
			if class == nil {
				continue
			}
			module.values.remove(value.Name)
			if failure := attempt(func() {
				module.objects.set(value.Name,
					parseObjectAt(module, value.bodyStart, value.Name, class, &r.schema.diagnostics, nil))
			}); failure != nil {
				module.unsupportedNames[value.Name] = true
				notSupported("Information object", value.Name, failure, module, value.Value.Line, value.Value.Column)
			}
		}
		for _, pending := range module.pendingSets {
			class := r.findClass(pending.governor, pending.governorModule, module)
			if class == nil && pending.governorArguments >= 0 {
				// Name CLASS{...} ::= { ... }: an object set of a parameterized class.
				if failure := attempt(func() {
					class = r.classInstance(pending.governor, "", module, pending.governorArguments, nil)
				}); failure != nil {
					notSupported("Information object set", pending.name, failure, module, pending.line, pending.column)
					continue
				}
			}
			if class == nil {
				// A set of values of a type (X.680 16.6): the type with the set as a constraint.
				if subtype := r.valueSetType(module, pending); subtype != nil {
					subtype.Name = pending.name
					module.types.set(pending.name, subtype)
					delete(module.unsupportedNames, pending.name)
					continue
				}
				// Or a set of objects of a class that is not there.
				r.diagnose(fmt.Sprintf("Information object (set) %s is not supported: skipped.", pending.name),
					module.Name, pending.line, pending.column)
				continue
			}
			if failure := attempt(func() {
				module.objectSets.set(pending.name,
					parseObjectSetAt(module, pending.bodyStart, pending.name, class, &r.schema.diagnostics, nil))
			}); failure != nil {
				notSupported("Information object set", pending.name, failure, module, pending.line, pending.column)
			}
		}
	}
	for _, module := range r.modules {
		for _, item := range module.objects.values() {
			r.collect(item)
		}
		for _, set := range module.objectSets.values() {
			r.collectSet(set)
		}
		module.pendingSets, module.pendingSetNames = nil, nil
	}
}

// ---------------------------------------------------------------
// Parameterized types (X.683).
// ---------------------------------------------------------------

// everyType runs an action on every type written in the modules, in the fields of their classes
// and in their objects.
func (r *resolver) everyType(action func(*Type)) {
	for _, module := range r.modules {
		for _, t := range classTypes(module) {
			r.walk(t, action)
		}
		for _, t := range module.types.values() {
			r.walk(t, action)
		}
		for _, value := range module.values.values() {
			r.walk(value.Type, action)
		}
	}
	for _, t := range r.objectTypes() {
		r.walk(t, action)
	}
}

func (r *resolver) expandParameterized() {
	// The uses, each with how many parameterized types it is inside of.
	type found struct {
		use   *Type
		depth int
	}
	var pending []found
	noteAt := func(depth int) func(*Type) {
		return func(t *Type) {
			if t.argumentsStart >= 0 && t.Target == nil && t.Kind == KindReference {
				pending = append(pending, found{t, depth})
			}
		}
	}
	r.everyType(noteAt(1))
	for next := 0; next < len(pending); next++ {
		use, depth := pending[next].use, pending[next].depth
		if use.Target != nil {
			continue
		}
		name := use.ReferenceName
		if use.ReferenceModule != "" {
			name = use.ReferenceModule + "." + use.ReferenceName
		}
		definition := findNamed(r, name, use.Module, func(m *Module) *ordered[*parameterizedType] { return &m.parameterized })
		reason := ""
		if definition != nil {
			if r.instances.len() >= maxExpansions {
				panic(r.err(fmt.Sprintf("Parameterized types expanded more than %d times: %s{...} never ends.",
					maxExpansions, use.ReferenceName), use))
			}
			if depth > maxInstantiationDepth {
				panic(r.err(fmt.Sprintf("Parameterized types used one in the other for more than %d levels: %s{...} never ends.",
					maxInstantiationDepth, use.ReferenceName), use))
			}
			failure := attempt(func() {
				before := r.instances.len()
				use.Target = r.instantiate(use, definition)
				if r.instances.len() > before {
					r.walk(use.Target, noteAt(depth+1)) // the parameterized types it uses in turn
				}
			})
			if failure == nil {
				continue
			}
			reason = " (" + trimEnd(failure.Error(), '.') + ")"
		}
		r.warn(fmt.Sprintf("Parameterized type %s{...} is not supported%s: its values are kept as plain nodes.",
			use.ReferenceName, reason), use)
		use.Kind = KindOpenType
		use.ReferenceName = ""
		use.ReferenceModule = ""
	}
}

// ---------------------------------------------------------------
// Fields of classes as types, table constraints (X.681 14, X.682 10).
// ---------------------------------------------------------------

func (r *resolver) resolveClassFields() {
	var found typeSet
	note := func(t *Type) {
		if t.classReference != "" {
			found.add(t)
		}
	}
	r.everyType(note)
	for _, t := range r.instanceTypes() {
		r.walk(t, note)
	}
	for _, t := range found.list {
		if r.classFieldsDone[t] {
			continue
		}
		r.classFieldsDone[t] = true
		var class *ObjectClass
		if t.classArgumentsStart >= 0 {
			// CLASS{...}.&field: the parameterized class, with what is given for its parameters.
			if attempt(func() {
				class = r.classInstance(t.classReference, t.classModule, t.Module, t.classArgumentsStart, t.environment)
			}) != nil {
				class = nil
			}
		} else {
			class = r.classIn(t.environment, t.classReference, t.classModule, t.Module)
		}
		if class != nil && t.environment.has(t.classReference) {
			t.classReference = class.Name // a parameter: the class given for it
		}
		written := t.classReference
		if t.classArgumentsStart >= 0 {
			written += "{...}"
		}
		written += "." + t.classFieldPath
		var field *ClassField
		if class != nil {
			field = class.Field(t.classFieldPath)
		}
		if field == nil || field.Kind != FieldType && field.Kind != FieldFixedTypeValue && field.Kind != FieldVariableTypeValue {
			// A class that is not there, a field of a field, a set: an open type, as before.
			if t.instanceOf == "" {
				r.warn(fmt.Sprintf("Information object class field %s is not supported: its values are kept as plain nodes.", written), t)
			} else if class == nil && t.classArgumentsStart < 0 && r.isTypeName(t) {
				// The name of a type: X.681 annex C wants a class.
				panic(r.err(fmt.Sprintf("INSTANCE OF needs an information object class: %s is a type.", t.instanceOf), t))
			} else if t.classFieldPath == "&id" {
				// A class that is not there (of a module not given), or without &id and &Type.
				r.warn(fmt.Sprintf("INSTANCE OF %s is not supported: its values are kept as plain nodes.", t.instanceOf), t)
			}
			t.DefinedBy = ""
			t.atComponents = nil
			continue
		}
		t.ClassField = field
		if t.tableStart >= 0 {
			if failure := attempt(func() { t.ObjectSet = r.tableSet(t, class) }); failure != nil {
				r.warn(fmt.Sprintf("The table constraint of %s is not supported (%s): its values are kept as plain nodes.",
					written, trimEnd(failure.Error(), '.')), t)
			}
		}
		if t.ObjectSet == nil {
			t.DefinedBy = ""
			t.atComponents = nil
		}
		if field.Kind == FieldFixedTypeValue {
			// EXTENSION.&id: a value of the type of the field.
			t.Kind = KindReference
			t.ReferenceName = written
			t.Target = field.Type
			t.DefinedBy = ""
			t.atComponents = nil
		}
	}
}

// isTypeName reports whether what an INSTANCE OF names as its class is a type.
func (r *resolver) isTypeName(t *Type) bool {
	name := t.classReference
	if t.classModule != "" {
		name = t.classModule + "." + t.classReference
	}
	if findNamed(r, name, t.Module, func(m *Module) *ordered[*Type] { return &m.types }) != nil {
		return true
	}
	return t.classModule == "" && r.builtin(t.classReference, t) != nil
}

// tableSet gives the object set of a table constraint: the one named, if it is one alone.
func (r *resolver) tableSet(t *Type, class *ObjectClass) *ObjectSet {
	set := parseObjectSetAt(t.Module, t.tableStart, "", class, &r.schema.diagnostics, t.environment)
	same := r.theSetItIs(set)
	if same == set {
		r.collectSet(set)
	}
	return same
}

// theSetItIs: { OtherSet } is OtherSet, the set a set written in place stands for, if it is one
// alone.
func (r *resolver) theSetItIs(set *ObjectSet) *ObjectSet {
	for guard := 0; guard < 100 && set.Name == "" && len(set.elements) == 1 && set.elements[0].isPlain() &&
		!set.IsExtensible; guard++ {
		only := set.elements[0]
		other := only.set
		if other == nil && only.reference != "" {
			other = findNamed(r, only.reference, set.Module, func(m *Module) *ordered[*ObjectSet] { return &m.objectSets })
		}
		if other == nil {
			break
		}
		set = other
	}
	return set
}

// argumentKey gives what tells an argument from another: two uses with the same arguments are
// one type.
func (r *resolver) argumentKey(arg *argument, use *Module) string {
	var thing any
	if arg.object != nil {
		thing = arg.object
	} else if arg.class != nil {
		thing = arg.class
	}
	if arg.typ != nil {
		// Through the parameters of the types it is written in, to the type first given.
		t := arg.typ
		for t.Kind == KindReference && t.Target != nil && t.Tag == nil && t.Constraint == "" {
			t = t.Target
		}
		if t.Kind == KindReference && t.Tag == nil && t.Constraint == "" && t.argumentsStart < 0 {
			return "type " + t.Module.Name + ":" + t.ReferenceModule + "." + t.ReferenceName
		}
		if t.Kind != KindReference && t.Tag == nil && len(*t.parsedComponents) == 0 &&
			t.ElementType == nil && len(t.NamedNumbers) == 0 {
			// BOOLEAN, UTF8String (SIZE (1..8)): written again, it is the same type.
			return "plain " + t.Module.Name + ":" + t.String() + " " + t.Constraint
		}
		thing = t
	}
	if thing == nil {
		// Values and object sets: as written, in the module they are written in.
		return use.Name + ":" + arg.text
	}
	id, known := r.identities[thing]
	if !known {
		id = len(r.identities)
		r.identities[thing] = id
	}
	return fmt.Sprintf("#%d", id)
}

func (r *resolver) keyOf(definition *parameterizedType, arguments []*argument, use *Module) string {
	keys := make([]string, len(arguments))
	for i, arg := range arguments {
		keys[i] = r.argumentKey(arg, use)
	}
	return definition.module.Name + "." + definition.name + ": " + strings.Join(keys, " , ")
}
