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
	r.resolveModuleIdentifiers()
	r.importByIdentifier()
	r.reportMissingModules()
	// A name imported from a module that imports it in turn (X.680 13.13: a module exports what
	// it imports too): the import is taken from the module that defines the name.
	r.importFromDefiningModules()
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
		renamed = r.renameClasses()
	}
	// The fields of the classes: a field written with the name of a class holds objects, not
	// values. Known only now that every module is there.
	r.classifyFields()
	// Objects and object sets: read now that the classes, which say how they are written, are known.
	r.readObjects()
	// Parameterized objects and object sets, parameterized types (read once for each way they are
	// used), CLASS.&field as a type and the object sets of the table constraints. What one of
	// these reads can use the others: again, until nothing new comes out.
	for round, before := 0, -1; round < 20 && before != r.expansions(); round++ {
		before = r.expansions()
		r.expandParameterizedObjects()
		r.expandParameterized()
		r.resolveClassFields()
	}
	// 1. References.
	r.outside(r.linkReference, true)
	r.everywhere(r.linkReference, true, true)
	// Information objects of a class that is not there (passed over, or one of the classes every
	// module has) can't be described: dropped.
	r.dropUnknownObjects()
	// 2. COMPONENTS OF and automatic tagging (needs the referenced SEQUENCEs).
	r.outside(r.expand, true)
	r.everywhere(r.expand, true, true)
	// 3. Tag modes, named numbers.
	r.outside(r.finish, true)
	r.everywhere(r.finish, true, true)
	// A CHOICE can't be one of its own alternatives without a tag in between: no data could tell
	// the levels apart, and decoding would never end.
	r.everywhere(r.checkChoiceNesting, false, true)
	r.outside(r.checkChoiceNesting, false)
	// 4. Values.
	r.resolveValues()
	r.everywhere(r.resolveDefaults, false, false)
	r.outside(r.resolveDefaults, false)
	r.linkObjects()
	// 5. Value ranges of INTEGER types (needs the values).
	r.everywhere(r.resolveValueRange, false, false)
	r.outside(r.resolveValueRange, false)
	// A DEFAULT value in which the component itself is absent has no end (needs the values).
	r.everywhere(r.checkDefaultNesting, false, false)
	r.outside(r.checkDefaultNesting, false)
	// A constraint can't include the type it is written for (needs the values).
	var constrained []*Type
	addConstrained := func(t *Type) {
		if t.Constraint != "" {
			constrained = append(constrained, t)
		}
	}
	r.everywhere(addConstrained, false, false)
	r.outside(addConstrained, false)
	checkContainedSubtypes(r.schema, constrained)
	// The text of the modules is no longer needed.
	for _, module := range r.modules {
		module.tokens = nil
	}
}

// resolveModuleIdentifiers gives each module the identifier written in its header.
func (r *resolver) resolveModuleIdentifiers() {
	for _, module := range r.modules {
		if module.headerOID != nil {
			module.ObjectIdentifier = r.tryOID(module.headerOID, module, false)
		}
	}
}

// resolveValues resolves the identifiers of the modules and the values assigned in them.
func (r *resolver) resolveValues() {
	for _, module := range r.modules {
		if module.headerOID != nil {
			module.ObjectIdentifier = r.tryOID(module.headerOID, module, false)
		}
		for _, value := range module.values.values() {
			r.resolveValueAssignment(value, map[*ValueAssignment]bool{})
		}
	}
}

// importByIdentifier takes the imports that name a module no one has from the only module with
// the identifier written in the import.
func (r *resolver) importByIdentifier() {
	for _, module := range r.modules {
		for _, imported := range module.importedModules {
			r.importOneByIdentifier(module, imported)
		}
	}
}

// importOneByIdentifier takes an import that names a module no one has from the only module with
// the identifier written in the import.
func (r *resolver) importOneByIdentifier(module *Module, imported *importedModule) {
	if imported.identifier == nil || r.schema.Module(imported.module) != nil {
		return
	}
	identifier := r.tryOID(imported.identifier, module, false)
	if identifier == "" {
		return
	}
	same := r.onlyModuleIdentifiedBy(identifier)
	if same == nil {
		return
	}
	for _, symbol := range module.imports.keys {
		if module.imports.at(symbol) == imported.module {
			module.imports.set(symbol, same.Name)
		}
	}
	imported.module = same.Name
}

// onlyModuleIdentifiedBy gives the module with an identifier, or nil if none or more than one
// have it.
func (r *resolver) onlyModuleIdentifiedBy(identifier string) *Module {
	var only *Module
	for _, other := range r.modules {
		if other.ObjectIdentifier != identifier {
			continue
		}
		if only != nil {
			return nil
		}
		only = other
	}
	return only
}

// reportMissingModules notes, once for each, the modules named in IMPORTS that are not given.
func (r *resolver) reportMissingModules() {
	for _, module := range r.modules {
		for _, imported := range module.importedModules {
			key := module.Name + ">" + imported.module
			if r.schema.Module(imported.module) == nil && !r.reportedMissingModules[key] {
				r.reportedMissingModules[key] = true
				r.diagnose(fmt.Sprintf("Module %s is not given: types imported from it can't be resolved.", imported.module),
					module.Name, imported.line, imported.column)
			}
		}
	}
}

// importFromDefiningModules takes each import from the module that defines the name.
func (r *resolver) importFromDefiningModules() {
	for _, module := range r.modules {
		for _, name := range module.imports.keys {
			source := r.definingModule(r.schema.Module(module.imports.at(name)), name)
			if source != nil && defines(source, name) {
				module.imports.set(name, source.Name)
			}
		}
	}
}

// definingModule follows a name through the modules that import it in turn, from the one an
// import names, up to the module that defines it or the last one that is there.
func (r *resolver) definingModule(source *Module, name string) *Module {
	for guard := 0; source != nil && guard < 100 && !defines(source, name); guard++ {
		next, ok := source.imports.get(name)
		if !ok {
			break
		}
		further := r.schema.Module(next)
		if further == nil {
			break
		}
		source = further
	}
	return source
}

// renameClasses makes classes of the types that are only the name of a class, and gives how many
// they were.
func (r *resolver) renameClasses() int {
	renamed := 0
	for _, module := range r.modules {
		renamed += r.renameClassesOf(module)
	}
	return renamed
}

// renameClassesOf makes classes of the types of a module that are only the name of a class, and
// gives how many they were.
func (r *resolver) renameClassesOf(module *Module) int {
	renamed := 0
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
	return renamed
}

// classifyFields tells, for every field of every class, whether it holds objects or values.
func (r *resolver) classifyFields() {
	for _, module := range r.modules {
		for _, class := range module.classes.values() {
			for _, field := range class.Fields {
				r.classifyField(field, module)
			}
		}
	}
}

// expansions counts what reading the parameterized definitions has made so far.
func (r *resolver) expansions() int {
	return len(r.allSets) + len(r.allObjects) + r.instances.len()
}

// everywhere runs an action on the types of the modules, and on those of their classes and
// values if asked.
func (r *resolver) everywhere(action func(*Type), classes, values bool) {
	for _, module := range r.modules {
		if classes {
			r.walkAll(classTypes(module), action)
		}
		r.walkAll(module.types.values(), action)
		if values {
			for _, value := range module.values.values() {
				r.walk(value.Type, action)
			}
		}
	}
}

// outside runs an action on the types that are in no module, and on those of the objects if
// asked.
func (r *resolver) outside(action func(*Type), objects bool) {
	r.walkAll(r.instanceTypes(), action)
	if objects {
		r.walkAll(r.objectTypes(), action)
	}
}

// walkAll runs an action on each of the types and on the types inside them.
func (r *resolver) walkAll(types []*Type, action func(*Type)) {
	for _, t := range types {
		r.walk(t, action)
	}
}

// dropUnknownObjects removes the values that are information objects of a class that is not
// there.
func (r *resolver) dropUnknownObjects() {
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

// notSupported notes that an object or object set is passed over, with the error that says why.
func (r *resolver) notSupported(what, name string, failure *SchemaError, module *Module, line, column int) {
	r.diagnose(fmt.Sprintf("%s %s is not supported (%s): skipped.", what, name, trimEnd(failure.Error(), '.')),
		module.Name, line, column)
}

func (r *resolver) readObjects() {
	// name{parameters} GOVERNOR ::= { ... }: a parameterized object or object set if the governor
	// is a class, or one of the parameters. A parameterized value otherwise.
	for _, module := range r.modules {
		for _, definition := range module.parameterizedObjects.values() {
			r.sortParameterizedObject(module, definition)
		}
	}
	for _, module := range r.modules {
		// name CLASS ::= { ... } was read as a value: an object, if CLASS is a class.
		for _, value := range module.values.values() {
			r.readObject(module, value)
		}
		for _, pending := range module.pendingSets {
			r.readObjectSet(module, pending)
		}
	}
	r.collectObjects()
}

// collectObjects notes the objects and the object sets of the modules, with those written in
// place inside them.
func (r *resolver) collectObjects() {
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

// governorIsParameter reports whether the governor of a parameterized assignment is one of its
// parameters.
func governorIsParameter(definition *parameterizedType) bool {
	for _, p := range definition.parameters {
		if p.name == definition.governor {
			return true
		}
	}
	return false
}

// sortParameterizedObject leaves "name{parameters} GOVERNOR ::= { ... }" among the objects if the
// governor is a class, and moves it among the parameterized values or types otherwise.
func (r *resolver) sortParameterizedObject(module *Module, definition *parameterizedType) {
	if r.findClass(definition.governor, definition.governorModule, module) != nil ||
		definition.governorModule == "" && governorIsParameter(definition) {
		return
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
		return
	}
	if definition.isSet && !module.parameterized.has(definition.name) && !module.types.has(definition.name) {
		// Name{...} Type ::= { ... }: a parameterized set of values of a type.
		module.parameterized.set(definition.name, &parameterizedType{name: definition.name, module: module,
			parameters: definition.parameters, bodyStart: typeStart, isValueSet: true,
			line: definition.line, column: definition.column})
		return
	}
	r.diagnose(fmt.Sprintf("Parameterized assignment %s is not supported: skipped.", definition.name),
		module.Name, definition.line, definition.column)
}

// readObject reads "name CLASS ::= { ... }", first read as a value, as an object if CLASS is a
// class.
func (r *resolver) readObject(module *Module, value *ValueAssignment) {
	const what = "Information object"
	if value.bodyStart < 0 {
		return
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
			r.notSupported(what, value.Name, failure, module, value.Value.Line, value.Value.Column)
			return
		}
	}
	if class == nil {
		return
	}
	module.values.remove(value.Name)
	if failure := attempt(func() {
		module.objects.set(value.Name,
			parseObjectAt(module, value.bodyStart, value.Name, class, &r.schema.diagnostics, nil))
	}); failure != nil {
		module.unsupportedNames[value.Name] = true
		r.notSupported(what, value.Name, failure, module, value.Value.Line, value.Value.Column)
	}
}

// readObjectSet reads "Name GOVERNOR ::= { ... }" as an object set if the governor is a class,
// and as a set of values of a type otherwise.
func (r *resolver) readObjectSet(module *Module, pending *pendingSet) {
	const what = "Information object set"
	class := r.findClass(pending.governor, pending.governorModule, module)
	if class == nil && pending.governorArguments >= 0 {
		// Name CLASS{...} ::= { ... }: an object set of a parameterized class.
		if failure := attempt(func() {
			class = r.classInstance(pending.governor, "", module, pending.governorArguments, nil)
		}); failure != nil {
			r.notSupported(what, pending.name, failure, module, pending.line, pending.column)
			return
		}
	}
	if class == nil {
		// A set of values of a type (X.680 16.6): the type with the set as a constraint.
		if subtype := r.valueSetType(module, pending); subtype != nil {
			subtype.Name = pending.name
			module.types.set(pending.name, subtype)
			delete(module.unsupportedNames, pending.name)
			return
		}
		// Or a set of objects of a class that is not there.
		r.diagnose(fmt.Sprintf("Information object (set) %s is not supported: skipped.", pending.name),
			module.Name, pending.line, pending.column)
		return
	}
	if failure := attempt(func() {
		module.objectSets.set(pending.name,
			parseObjectSetAt(module, pending.bodyStart, pending.name, class, &r.schema.diagnostics, nil))
	}); failure != nil {
		r.notSupported(what, pending.name, failure, module, pending.line, pending.column)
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

// parameterizedUse is a use of a parameterized type, with how many parameterized types it is
// inside of.
type parameterizedUse struct {
	use   *Type
	depth int
}

// parameterizedUses are the uses of parameterized types still to be read.
type parameterizedUses struct {
	pending []parameterizedUse
}

// noteAt gives the action that adds the uses found in a type, at the given depth.
func (u *parameterizedUses) noteAt(depth int) func(*Type) {
	return func(t *Type) {
		if t.argumentsStart >= 0 && t.Target == nil && t.Kind == KindReference {
			u.pending = append(u.pending, parameterizedUse{t, depth})
		}
	}
}

func (r *resolver) expandParameterized() {
	uses := &parameterizedUses{}
	r.everyType(uses.noteAt(1))
	for next := 0; next < len(uses.pending); next++ {
		use, depth := uses.pending[next].use, uses.pending[next].depth
		if use.Target != nil {
			continue
		}
		reason := ""
		if definition := r.parameterizedDefinition(use); definition != nil {
			failure := r.instantiateUse(uses, use, depth, definition)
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

// parameterizedDefinition gives the parameterized type a use names, or nil.
func (r *resolver) parameterizedDefinition(use *Type) *parameterizedType {
	name := use.ReferenceName
	if use.ReferenceModule != "" {
		name = use.ReferenceModule + "." + use.ReferenceName
	}
	return findNamed(r, name, use.Module, func(m *Module) *ordered[*parameterizedType] { return &m.parameterized })
}

// instantiateUse reads a parameterized type for one use, and notes the uses it has in turn; it
// gives the error the reading stopped with, or nil.
func (r *resolver) instantiateUse(uses *parameterizedUses, use *Type, depth int, definition *parameterizedType) *SchemaError {
	if r.instances.len() >= maxExpansions {
		panic(r.err(fmt.Sprintf("Parameterized types expanded more than %d times: %s{...} never ends.",
			maxExpansions, use.ReferenceName), use))
	}
	if depth > maxInstantiationDepth {
		panic(r.err(fmt.Sprintf("Parameterized types used one in the other for more than %d levels: %s{...} never ends.",
			maxInstantiationDepth, use.ReferenceName), use))
	}
	return attempt(func() {
		before := r.instances.len()
		use.Target = r.instantiate(use, definition)
		if r.instances.len() > before {
			r.walk(use.Target, uses.noteAt(depth+1)) // the parameterized types it uses in turn
		}
	})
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
		r.resolveClassField(t)
	}
}

// resolveClassField links CLASS.&field written as a type to the field of its class, and to the
// object set of its table constraint.
func (r *resolver) resolveClassField(t *Type) {
	class := r.classOfField(t)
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
	if field == nil || !holdsType(field) {
		// A class that is not there, a field of a field, a set: an open type, as before.
		r.classFieldNotSupported(t, class, written)
		t.DefinedBy = ""
		t.atComponents = nil
		return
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

// classOfField gives the class CLASS.&field is written with, or nil if it is not there.
func (r *resolver) classOfField(t *Type) *ObjectClass {
	if t.classArgumentsStart < 0 {
		return r.classIn(t.environment, t.classReference, t.classModule, t.Module)
	}
	// CLASS{...}.&field: the parameterized class, with what is given for its parameters.
	var class *ObjectClass
	if attempt(func() {
		class = r.classInstance(t.classReference, t.classModule, t.Module, t.classArgumentsStart, t.environment)
	}) != nil {
		return nil
	}
	return class
}

// holdsType reports whether a field of a class is a type, or a value with a type.
func holdsType(field *ClassField) bool {
	return field.Kind == FieldType || field.Kind == FieldFixedTypeValue || field.Kind == FieldVariableTypeValue
}

// classFieldNotSupported says why CLASS.&field written as a type is left as an open type.
func (r *resolver) classFieldNotSupported(t *Type, class *ObjectClass, written string) {
	if t.instanceOf == "" {
		r.warn(fmt.Sprintf("Information object class field %s is not supported: its values are kept as plain nodes.", written), t)
	} else if class == nil && t.classArgumentsStart < 0 && r.isTypeName(t) {
		// The name of a type: X.681 annex C wants a class.
		panic(r.err(fmt.Sprintf("INSTANCE OF needs an information object class: %s is a type.", t.instanceOf), t))
	} else if t.classFieldPath == "&id" {
		// A class that is not there (of a module not given), or without &id and &Type.
		r.warn(fmt.Sprintf("INSTANCE OF %s is not supported: its values are kept as plain nodes.", t.instanceOf), t)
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
