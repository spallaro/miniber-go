package miniber

import (
	"fmt"
	"strings"
)

// maxExpansions is how many times parameterized definitions are read for their uses: one that
// uses itself with other parameters each time would never end.
const maxExpansions = 10000

// maxInstantiationDepth: a parameterized type used in a parameterized type, used in another, how
// many levels are read. What is given for a parameter can hold the parameter of the level before
// more than once, and be twice as large at every level; real modules have a few levels.
const maxInstantiationDepth = 16

// maxObjectsInSets is the number of objects the object sets of the modules can hold, counted in
// each set that lists them.
const maxObjectsInSets = 1000000

// maxSetNesting: a set that includes a set that includes a set, written before them, how far it is
// followed.
const maxSetNesting = 100

// missingModuleValue stops the reading of a value that refers to a module that was not given:
// that is reported once, for the module.
type missingModuleValue struct{}

// ignoreMissing runs a function, and takes no notice if it stops for a value of a module that
// was not given.
func ignoreMissing(run func()) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(*missingModuleValue); !ok {
				panic(r)
			}
		}
	}()
	run()
}

// resolverState is what the resolver keeps of parameterized classes, values, objects and object
// sets: each read once for what is given for its parameters.
type resolverState struct {
	classInstances  ordered[*ObjectClass]
	valueInstances  map[string]*ValueAssignment
	objectInstances map[string]any
	checkedSets     int
	checkedChoices  map[*Type]bool
	resolved        map[*ValueAssignment]bool
}

func (s *resolverState) init() {
	s.checkedChoices = map[*Type]bool{}
	s.resolved = map[*ValueAssignment]bool{}
	s.valueInstances = map[string]*ValueAssignment{}
	s.objectInstances = map[string]any{}
}

// readArguments gives what a use gives for the parameters of a parameterized type, object or
// object set.
func (r *resolver) readArguments(definition *parameterizedType, use *Module, argumentsStart int, env *environment) []*argument {
	var kinds []parameterKind
	var classes []*ObjectClass
	for _, param := range definition.parameters {
		var class *ObjectClass
		if param.governor != "" {
			class = r.findClass(param.governor, param.governorModule, definition.module)
		}
		classes = append(classes, class)
		kinds = append(kinds, r.parameterKindOf(param, class, definition.module))
	}
	given := parserAt(use, argumentsStart, env, &r.schema.diagnostics).parseArguments(definition.parameters, kinds, classes,
		func(name, qualifier string) *ObjectClass { return r.classIn(env, name, qualifier, use) })
	for _, arg := range given {
		if arg.objectSet != nil {
			arg.objectSet = r.theSetItIs(arg.objectSet)
		}
	}
	for _, arg := range given {
		if arg.reference != "" {
			arg.object = findNamed(r, arg.reference, use, func(m *Module) *ordered[*Object] { return &m.objects })
			if arg.object == nil {
				panic(&SchemaError{arg.reference + " is not available.", use.Name, 0, 0})
			}
		}
	}
	// Sets and objects written in place for a parameter are read like the others.
	r.collectArguments(given)
	return given
}

// parameterKindOf tells what a parameter stands for, from its name and its governor; class is
// the class the governor names, if it is one.
func (r *resolver) parameterKindOf(param *parameter, class *ObjectClass, module *Module) parameterKind {
	lower := isLowerUnit(firstUnit(param.name))
	switch {
	case !param.hasGovernor && lower:
		return parameterUnsupported
	case !param.hasGovernor:
		return parameterType
	case class != nil && lower:
		return parameterObject
	case class != nil:
		return parameterObjectSet
	case lower:
		return parameterValue
	case r.governorNotGiven(param, module):
		return parameterUnsupported
	}
	// Type:Name with a capital letter is a set of values of the type; not if the governor
	// comes from a module that is not given, where it can be a class.
	return parameterValueSet
}

// governorNotGiven reports whether the governor of a parameter comes from a module that is not
// given.
func (r *resolver) governorNotGiven(param *parameter, module *Module) bool {
	if param.governor != "" && param.governorModule == "" {
		from, imported := module.imports.get(param.governor)
		return imported && r.schema.Module(from) == nil
	}
	return param.governorModule != "" && r.schema.Module(param.governorModule) == nil
}

func (r *resolver) knowsSet(set *ObjectSet) bool { return r.knownSets[set] }

func (r *resolver) knowsObject(object *Object) bool { return r.knownObjects[object] }

func (r *resolver) collectArguments(given []*argument) {
	for _, arg := range given {
		if arg.objectSet != nil && !r.knowsSet(arg.objectSet) {
			r.collectSet(arg.objectSet)
		}
		if arg.object != nil && arg.reference == "" && !r.knowsObject(arg.object) {
			r.collect(arg.object)
		}
	}
}

func environmentOf(definition *parameterizedType, given []*argument) *environment {
	env := &environment{}
	for i, arg := range given {
		env.set(definition.parameters[i].name, arg)
	}
	return env
}

func qualified(qualifier, name string) string {
	if qualifier != "" {
		return qualifier + "." + name
	}
	return name
}

// ---------------------------------------------------------------
// Parameterized classes and values (X.683).
// ---------------------------------------------------------------

// classInstance gives CLASS{...}: the parameterized class, read with what is given for its
// parameters. Nil if no parameterized class has that name.
func (r *resolver) classInstance(name, qualifier string, module *Module, argumentsStart int, env *environment) *ObjectClass {
	definition := findNamed(r, qualified(qualifier, name), module,
		func(m *Module) *ordered[*parameterizedType] { return &m.parameterizedClasses })
	if definition == nil {
		return nil
	}
	given := r.readArguments(definition, module, argumentsStart, env)
	key := r.keyOf(definition, given, module)
	if known, ok := r.classInstances.get(key); ok {
		return known
	}
	if r.classInstances.len() >= maxExpansions {
		panic(&SchemaError{fmt.Sprintf("Parameterized classes expanded more than %d times.", maxExpansions),
			module.Name, definition.line, definition.column})
	}
	instance := parseClassAt(definition.module, definition.bodyStart, definition.name,
		environmentOf(definition, given), &r.schema.diagnostics)
	for _, field := range instance.Fields {
		r.classifyField(field, definition.module)
	}
	r.classInstances.set(key, instance)
	return instance
}

// valueInstance gives name{...}: the parameterized value, read with what is given for its
// parameters. Nil if no parameterized value has that name.
func (r *resolver) valueInstance(use *Value, module *Module) *ValueAssignment {
	definition := findNamed(r, use.Text, module,
		func(m *Module) *ordered[*parameterizedType] { return &m.parameterizedValues })
	if definition == nil {
		return nil
	}
	given := r.readArguments(definition, module, use.argumentsStart, use.environment)
	key := r.keyOf(definition, given, module)
	if known, ok := r.valueInstances[key]; ok {
		return known
	}
	if len(r.valueInstances) >= maxExpansions {
		panic(r.errAt(fmt.Sprintf("Parameterized values expanded more than %d times: %s{...} never ends.",
			maxExpansions, use.Text), use, module))
	}
	t, value := parseValueDefinitionAt(definition.module, definition.bodyStart,
		environmentOf(definition, given), &r.schema.diagnostics)
	r.walk(t, r.linkReference)
	r.walk(t, r.expand)
	r.walk(t, r.finish)
	instance := &ValueAssignment{Name: definition.name, Type: t, Value: value, Module: definition.module, bodyStart: -1}
	r.valueInstances[key] = instance
	return instance
}

// referencedValue gives the value a name in a value stands for: a value of the modules, or a
// parameterized value with what is given for its parameters.
func (r *resolver) referencedValue(reference *Value, module *Module) *ValueAssignment {
	if reference.argumentsStart >= 0 {
		return r.valueInstance(reference, module)
	}
	return r.findValue(reference.Text, module)
}

// ---------------------------------------------------------------
// Parameterized objects and object sets (X.683).
// ---------------------------------------------------------------

// expandParameterizedObjects reads Name{...} in the object sets read so far: the object or the
// set, with what is given for the parameters.
func (r *resolver) expandParameterizedObjects() {
	for ; r.checkedSets < len(r.allSets); r.checkedSets++ {
		set := r.allSets[r.checkedSets]
		var elements []*objectSetElement
		for _, top := range set.elements {
			elements = append(elements, top.all()...)
		}
		for _, element := range elements {
			r.expandObjectUse(set, element)
		}
	}
}

// expandObjectUse reads Name{...} written in an object set; if it can't be read, it is left out
// of the set.
func (r *resolver) expandObjectUse(set *ObjectSet, element *objectSetElement) {
	if element.argumentsStart < 0 || element.object != nil || element.set != nil || element.reference == "" {
		return
	}
	definition := findNamed(r, element.reference, set.Module,
		func(m *Module) *ordered[*parameterizedType] { return &m.parameterizedObjects })
	if definition == nil {
		return // reported when the objects of the set are put together
	}
	if len(r.objectInstances) >= maxExpansions {
		panic(&SchemaError{fmt.Sprintf("Parameterized objects expanded more than %d times: %s{...} never ends.",
			maxExpansions, element.reference), set.Module.Name, element.line, element.column})
	}
	failure := attempt(func() {
		instance := r.objectInstance(definition, set, element)
		element.set, _ = instance.(*ObjectSet)
		element.object, _ = instance.(*Object)
	})
	if failure != nil {
		r.diagnose(fmt.Sprintf("Parameterized %s{...} is not supported (%s): left out of the object set%s.",
			element.reference, trimEnd(failure.Error(), '.'), leftOutOf(set)), set.Module.Name, element.line, element.column)
		element.reference = ""
		element.argumentsStart = -1
		element.union = []*objectSetElement{} // nothing
	}
}

// objectInstance gives the object or the object set of a parameterized definition, read with what
// an element of a set gives for the parameters; the one already read, if the same was given before.
func (r *resolver) objectInstance(definition *parameterizedType, set *ObjectSet, element *objectSetElement) any {
	given := r.readArguments(definition, set.Module, element.argumentsStart, element.environment)
	env := environmentOf(definition, given)
	class := r.classIn(env, definition.governor, definition.governorModule, definition.module)
	if class == nil {
		panic(&SchemaError{definition.governor + " is not a class.", set.Module.Name, element.line, element.column})
	}
	key := r.keyOf(definition, given, set.Module)
	if instance, known := r.objectInstances[key]; known {
		return instance
	}
	var instance any
	if definition.isSet {
		read := parseObjectSetAt(definition.module, definition.bodyStart, "", class, &r.schema.diagnostics, env)
		r.collectSet(read)
		instance = read
	} else {
		read := parseObjectAt(definition.module, definition.bodyStart, "", class, &r.schema.diagnostics, env)
		r.collect(read)
		instance = read
	}
	r.objectInstances[key] = instance
	return instance
}

// instantiate gives the type, read with what the use gives for the parameters; the one already
// read, if the same was given before.
func (r *resolver) instantiate(use *Type, definition *parameterizedType) *Type {
	given := r.readArguments(definition, use.Module, use.argumentsStart, use.environment)
	key := r.keyOf(definition, given, use.Module)
	if known, ok := r.instances.get(key); ok {
		return known
	}
	env := environmentOf(definition, given)
	var instance *Type
	if definition.isValueSet {
		instance = parseValueSetTypeAt(definition.module, definition.bodyStart, &r.schema.diagnostics, env)
	} else {
		instance = parseTypeAt(definition.module, definition.bodyStart, env, &r.schema.diagnostics)
	}
	instance.Name = definition.name
	instance.argumentNames = argumentNames(given)
	r.instances.set(key, instance)
	r.collectArguments(given)
	return instance
}

// valueSetType: "Name Governor ::= { ... }" where the governor is a type that is there, the value
// set as a type. Nil if the governor is not a type (a class of a module not given, a name that is
// not defined).
func (r *resolver) valueSetType(module *Module, pending *pendingSet) *Type {
	var result *Type
	if attempt(func() {
		t := parseValueSetTypeAt(module, pending.governorStart(), &r.schema.diagnostics, nil)
		governor := t
		for governor.Kind == KindReference && governor.Target != nil {
			governor = governor.Target
		}
		if governor.Kind == KindReference {
			if found := r.lookup(governor); found == nil || found.Kind == KindOpenType {
				return
			}
		}
		result = t
	}) != nil {
		return nil
	}
	return result
}

func (r *resolver) collect(item *Object) {
	r.allObjects = append(r.allObjects, item)
	if r.knownObjects == nil {
		r.knownObjects = map[*Object]bool{}
	}
	r.knownObjects[item] = true
	for _, setting := range item.Settings {
		if setting.Object != nil {
			r.collect(setting.Object)
		}
		if setting.ObjectSet != nil {
			r.collectSet(setting.ObjectSet)
		}
	}
}

func (r *resolver) collectSet(set *ObjectSet) {
	r.allSets = append(r.allSets, set)
	if r.knownSets == nil {
		r.knownSets = map[*ObjectSet]bool{}
	}
	r.knownSets[set] = true
	for _, top := range set.elements {
		for _, element := range top.all() {
			if element.object != nil && !r.knowsObject(element.object) {
				r.collect(element.object)
			}
		}
	}
}

// objectTypes gives the types the objects give for their type fields.
func (r *resolver) objectTypes() []*Type {
	var types []*Type
	for _, item := range r.allObjects {
		for _, setting := range item.Settings {
			if setting.Type != nil {
				types = append(types, setting.Type)
			}
		}
	}
	return types
}

// findNamed looks for a name as it is written in a module: its own, one it imports, or
// Module.Name. The zero value (nil) if there is none.
func findNamed[T any](r *resolver, name string, module *Module, table func(*Module) *ordered[T]) (found T) {
	if dot := strings.Index(name, "."); dot > 0 {
		if other := r.schema.Module(name[:dot]); other != nil {
			return table(other).at(name[dot+1:])
		}
		return found
	}
	if local, ok := table(module).get(name); ok {
		return local
	}
	if from, ok := module.imports.get(name); ok {
		if source := r.schema.Module(from); source != nil {
			return table(source).at(name)
		}
	}
	return found
}

// linkObjects links the references between objects and sets, the values of the fields, the
// objects of each set.
func (r *resolver) linkObjects() {
	for _, item := range r.allObjects {
		for _, setting := range item.Settings {
			r.linkSetting(item, setting)
		}
	}
	done := map[*ObjectSet]bool{}
	for _, set := range r.allSets {
		r.flatten(set, done, map[*ObjectSet]bool{})
	}
}

// linkSetting links what an object gives for a field: the object or the set it names, or its
// value.
func (r *resolver) linkSetting(item *Object, setting *FieldSetting) {
	if setting.reference == "" {
		if setting.Value != nil && (setting.Field.Kind == FieldFixedTypeValue || setting.Field.Kind == FieldVariableTypeValue) {
			r.resolveSetting(item, setting)
		}
		return
	}
	if setting.Field.Kind == FieldObject {
		setting.Object = findNamed(r, setting.reference, item.Module, func(m *Module) *ordered[*Object] { return &m.objects })
	} else {
		setting.ObjectSet = findNamed(r, setting.reference, item.Module, func(m *Module) *ordered[*ObjectSet] { return &m.objectSets })
	}
	if setting.Object == nil && setting.ObjectSet == nil {
		// Not defined, passed over, or of a module that was not given.
		r.diagnose(fmt.Sprintf("%s, given for &%s, is not available: the field is left empty.",
			setting.reference, setting.Name()), item.Module.Name, setting.Line, setting.Column)
	}
}

func (r *resolver) resolveSetting(item *Object, setting *FieldSetting) {
	// The type of the value: the one of the field, or the one the object gives for the field that
	// holds it.
	var t *Type
	if setting.Field.Kind == FieldFixedTypeValue {
		t = setting.Field.Type.Resolve()
	} else if held := item.Get(setting.Field.TypeField); held != nil {
		t = held.Type.Resolve()
	}
	if t == nil {
		return
	}
	value := setting.Value
	// A value of a module that was not given is reported by the diagnostic of that module.
	ignoreMissing(func() {
		switch t.Kind {
		case KindObjectIdentifier, KindRelativeOID:
			if value.ObjectIdentifier == "" {
				value.ObjectIdentifier = r.oid(value, item.Module, map[*ValueAssignment]bool{}, t.Kind == KindRelativeOID)
			}
		case KindInteger, KindEnumerated:
			if value.Number == nil {
				value.Number = r.integerValue(value, item.Module, map[*ValueAssignment]bool{}, t)
			}
		}
	})
}

func (r *resolver) flatten(set *ObjectSet, done, visiting map[*ObjectSet]bool) []*Object {
	if done[set] {
		return set.Objects
	}
	if visiting[set] {
		panic(&SchemaError{fmt.Sprintf("Object set %s refers back to itself.", set.Name), set.Module.Name, set.Line, set.Column})
	}
	if len(visiting) >= maxSetNesting {
		// Each set is read inside the one that includes it: the stack of the process has an end.
		name := set.Name
		if name == "" {
			name = "a set"
		}
		panic(&SchemaError{fmt.Sprintf("Object sets that include other object sets, more than %d levels: %s never ends.",
			maxSetNesting, name), set.Module.Name, set.Line, set.Column})
	}
	visiting[set] = true
	objects := r.gather(set, done, visiting)
	// A set can include another, which includes another: each one lists all its objects, and a
	// chain of them takes a memory that grows with the square of its length.
	r.objectsInSets += len(objects)
	if r.objectsInSets > maxObjectsInSets {
		panic(&SchemaError{fmt.Sprintf("The object sets hold more than %d objects in all.", maxObjectsInSets),
			set.Module.Name, set.Line, set.Column})
	}
	set.Objects = objects
	delete(visiting, set)
	done[set] = true
	return objects
}

// gather gives the objects of the elements of a set, each once: all of the class of the set.
func (r *resolver) gather(set *ObjectSet, done, visiting map[*ObjectSet]bool) []*Object {
	var objects []*Object
	seen := map[*Object]bool{}
	for _, element := range set.elements {
		for _, item := range r.evaluate(element, set, done, visiting) {
			if item.Class != set.Class {
				panic(ofAnotherClass(item, set, element))
			}
			if !seen[item] {
				seen[item] = true
				objects = append(objects, item)
			}
		}
	}
	return objects
}

// ofAnotherClass is the error for an object that is not of the class of the set it is in.
func ofAnotherClass(item *Object, set *ObjectSet, element *objectSetElement) *SchemaError {
	name := item.Name
	if name == "" {
		name = "An object"
	}
	return &SchemaError{fmt.Sprintf("%s is of class %s, not %s.", name, item.Class.Name, set.Class.Name),
		set.Module.Name, element.line, element.column}
}
