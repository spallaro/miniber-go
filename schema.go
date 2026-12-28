package miniber

import (
	"fmt"
	"math/big"
	"strings"
	"sync"
)

// The classes every module has without defining or importing them (X.681 annex A and B).
const builtinClasses = `
    ASN1 DEFINITIONS ::= BEGIN
        TYPE-IDENTIFIER ::= CLASS { &id OBJECT IDENTIFIER UNIQUE, &Type }
            WITH SYNTAX { &Type IDENTIFIED BY &id }
        ABSTRACT-SYNTAX ::= CLASS {
            &id OBJECT IDENTIFIER UNIQUE,
            &Type,
            &property BIT STRING { handles-invalid-encodings(0) } DEFAULT {}
        } WITH SYNTAX { &Type IDENTIFIED BY &id [HAS PROPERTY &property] }
    END`

func isBuiltinClass(name string) bool {
	return name == "TYPE-IDENTIFIER" || name == "ABSTRACT-SYNTAX"
}

// parseSignedInteger gives an optional sign and digits alone as a number; nil for anything else.
func parseSignedInteger(text string) *big.Int {
	digits := text
	if strings.HasPrefix(text, "-") || strings.HasPrefix(text, "+") {
		digits = text[1:]
	}
	if digits == "" {
		return nil
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return nil
		}
	}
	n, _ := new(big.Int).SetString(digits, 10)
	if strings.HasPrefix(text, "-") {
		n.Neg(n)
	}
	return n
}

// Schema is a set of ASN.1 modules, read from text, with the references between them resolved.
//
// Supported: the X.680 type notation (SEQUENCE, SET, CHOICE, OF, OPTIONAL, DEFAULT, extensions,
// COMPONENTS OF, tags with EXPLICIT/IMPLICIT/AUTOMATIC TAGS), the 1988 ANY DEFINED BY, value
// assignments (OBJECT IDENTIFIER and INTEGER values are resolved), IMPORTS between the given
// modules, information object classes, objects and object sets (X.681), parameterized types
// (X.683). MACROs are not supported: they are reported in Diagnostics, and types that depend on
// them become open types. Imports from modules that are not given are reported in Diagnostics
// too, and their references have no target.
type Schema struct {
	modules     []*Module
	diagnostics []Diagnostic
	// Not one of the modules: it holds the built-in classes alone.
	builtin *Module

	// What is worked out once for a type or a component, the first time it is needed: a schema
	// can be used by several goroutines at once.
	firstTags   sync.Map // *Type to *tagSet
	constraints sync.Map // *Type to constraint
	defaults    sync.Map // *Component to *builtDefault
}

// ParseSchema reads ASN.1 modules. Each text can hold one or more modules; modules can import
// from each other. The error is a *SchemaError for a syntax error, a reference that is not
// known, a value that is not valid.
func ParseSchema(texts ...string) (schema *Schema, err error) {
	defer func() {
		if r := recover(); r != nil {
			schema = nil
			err = schemaFailure(r)
		}
	}()
	s := &Schema{}
	for _, text := range texts {
		s.modules = append(s.modules, parseModules(text, &s.diagnostics)...)
	}
	names := map[string]bool{}
	for _, module := range s.modules {
		if names[module.Name] {
			failGivenTwice(s.modules)
		}
		names[module.Name] = true
	}
	var none []Diagnostic
	s.builtin = parseModules(builtinClasses, &none)[0]
	newResolver(s).run()
	return s, nil
}

// schemaFailure gives the error for what stopped the reading of the modules; anything that is
// not one of its failures goes on.
func schemaFailure(r any) *SchemaError {
	switch failure := r.(type) {
	case *SchemaError:
		return failure
	case *unsupportedAssignment:
		// Inside a parameterized type, read when it is used: there is no assignment to skip.
		return &SchemaError{
			Message:    strings.Replace(failure.message, ": skipped.", " here.", 1),
			ModuleName: failure.moduleName, Line: failure.line, Column: failure.column,
		}
	case *missingModuleValue:
		return &SchemaError{Message: "A value comes from a module that is not given."}
	}
	panic(r)
}

// failGivenTwice stops with the error of the first name given twice, at its second module.
func failGivenTwice(modules []*Module) {
	for _, first := range modules {
		var same []*Module
		for _, other := range modules {
			if other.Name == first.Name {
				same = append(same, other)
			}
		}
		if len(same) > 1 {
			second := same[1]
			panic(&SchemaError{fmt.Sprintf("Module %s is given twice.", second.Name), second.Name, second.Line, second.Column})
		}
	}
}

// Modules gives the modules, in the order given.
func (s *Schema) Modules() []*Module { return append([]*Module(nil), s.modules...) }

// Diagnostics gives the warnings: constructs that are not supported, imports from modules that
// were not given.
func (s *Schema) Diagnostics() []Diagnostic { return append([]Diagnostic(nil), s.diagnostics...) }

// Module gives the module with the given name, or nil.
func (s *Schema) Module(name string) *Module {
	for _, module := range s.modules {
		if module.Name == name {
			return module
		}
	}
	return nil
}

// find looks for a name, "Name" (it must be defined in a single module) or "Module.Name", in one
// of the tables of the modules. The text says why nothing was found.
func find[T any](s *Schema, name string, table func(*Module) *ordered[T]) (found T, ok bool, reason string) {
	if dot := strings.Index(name, "."); dot > 0 {
		if module := s.Module(name[:dot]); module != nil {
			if found, ok = table(module).get(name[dot+1:]); ok {
				return found, true, ""
			}
		}
		return found, false, name + " not found."
	}
	var matches []*Module
	for _, module := range s.modules {
		if table(module).has(name) {
			matches = append(matches, module)
		}
	}
	switch len(matches) {
	case 1:
		found, _ = table(matches[0]).get(name)
		return found, true, ""
	case 0:
		return found, false, name + " not found."
	}
	return found, false, fmt.Sprintf("%s is defined in more modules (%s): use Module.%s.", name, joinStrings(matches, ", "), name)
}

func get[T any](s *Schema, name string, table func(*Module) *ordered[T]) (T, error) {
	found, ok, reason := find(s, name, table)
	if !ok {
		return found, &ValueError{reason}
	}
	return found, nil
}

// Type gives a type by name: "Type" (it must be defined in a single module) or "Module.Type". The
// error says why there is none.
func (s *Schema) Type(name string) (*Type, error) {
	return get(s, name, func(m *Module) *ordered[*Type] { return &m.types })
}

// Value gives a value assignment by name: "value" (defined in a single module) or "Module.value".
func (s *Schema) Value(name string) (*ValueAssignment, error) {
	return get(s, name, func(m *Module) *ordered[*ValueAssignment] { return &m.values })
}

// Class gives an information object class by name: "CLASS" (defined in a single module) or
// "Module.CLASS".
func (s *Schema) Class(name string) (*ObjectClass, error) {
	found, ok, reason := find(s, name, func(m *Module) *ordered[*ObjectClass] { return &m.classes })
	if ok {
		return found, nil
	}
	// TYPE-IDENTIFIER and ABSTRACT-SYNTAX, unless a module defines its own.
	if isBuiltinClass(name) {
		own := false
		for _, module := range s.modules {
			own = own || module.classes.has(name)
		}
		if !own {
			return s.builtin.classes.at(name), nil
		}
	}
	return nil, &ValueError{reason}
}

// Object gives an information object by name: "name" (defined in a single module) or
// "Module.name".
func (s *Schema) Object(name string) (*Object, error) {
	return get(s, name, func(m *Module) *ordered[*Object] { return &m.objects })
}

// ObjectSet gives an information object set by name: "Name" (defined in a single module) or
// "Module.Name".
func (s *Schema) ObjectSet(name string) (*ObjectSet, error) {
	return get(s, name, func(m *Module) *ordered[*ObjectSet] { return &m.objectSets })
}
