package miniber

import (
	"fmt"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf16"
)

// unsupportedAssignment is an assignment that can't be read as a whole: it is passed over, with a
// diagnostic.
type unsupportedAssignment struct {
	message string
	// Where it is, for the one that stops the reading of a parameterized type.
	moduleName   string
	line, column int
}

// try runs a function and gives what it stopped with: a *SchemaError, an *unsupportedAssignment,
// or nil. Anything else goes on.
func try(run func()) (caught any) {
	defer func() {
		if r := recover(); r != nil {
			switch r.(type) {
			case *SchemaError, *unsupportedAssignment:
				caught = r
			default:
				panic(r)
			}
		}
	}()
	run()
	return nil
}

// trimEnd gives the text without the given character at its end, however many times it is there.
func trimEnd(text string, ch byte) string {
	end := len(text)
	for end > 0 && text[end-1] == ch {
		end--
	}
	return text[:end]
}

// unitLength is the length of a text in UTF-16 units: what columns are counted in.
func unitLength(text string) int {
	n := 0
	for _, r := range text {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// maxNesting is the maximum nesting of types and of values: the parser calls itself, and deeper
// text would use up the stack. Real modules nest a few levels.
const maxNesting = 100

// parser is a recursive-descent parser of ASN.1 modules (X.680), 1988 syntax included (ANY
// DEFINED BY).
//
// MACROs and parameterized assignments other than types are passed over with a diagnostic.
// References are resolved afterwards by Schema. Errors are raised with panic, as *SchemaError,
// and taken where the modules are read.
type parser struct {
	tokens      []*token
	diagnostics *[]Diagnostic
	pos         int
	module      *Module
	// True while a type is read only to find where it ends: nothing is reported.
	muted bool
	// "[[" and "]]" are single tokens for the lexer (version brackets); in a WITH SYNTAX they are
	// two brackets each. This is 1 when the first half of such a token was already taken.
	syntaxHalf int
	// While a parameterized type is read for one of its uses: what was given for its parameters.
	environment *environment
	nesting     int
}

func parseModules(text string, diagnostics *[]Diagnostic) []*Module {
	tokens, err := tokenize(text)
	if err != nil {
		panic(err)
	}
	p := &parser{tokens: tokens, diagnostics: diagnostics}
	var modules []*Module
	for p.peek(0).kind != tokenEndOfText {
		modules = append(modules, p.parseModule())
	}
	if len(modules) == 0 {
		panic(p.err("No ASN.1 module found.", p.peek(0)))
	}
	return modules
}

// ---------------------------------------------------------------
// Tokens.
// ---------------------------------------------------------------

func (p *parser) peek(ahead int) *token {
	return p.tokens[min(p.pos+ahead, len(p.tokens)-1)]
}

func (p *parser) next() *token {
	t := p.tokens[p.pos]
	if t.kind != tokenEndOfText {
		p.pos++
	}
	return t
}

func (p *parser) accept(text string) bool {
	if p.peek(0).is(text) {
		p.pos++
		return true
	}
	return false
}

func (p *parser) expect(text string) *token {
	t := p.peek(0)
	if !t.is(text) {
		panic(p.err(fmt.Sprintf(`Expected "%s", found %v.`, text, t), t))
	}
	return p.next()
}

func (p *parser) expectIdentifier(what string) *token {
	t := p.peek(0)
	if t.kind != tokenIdentifier {
		panic(p.err(fmt.Sprintf("Expected %s, found %v.", what, t), t))
	}
	return p.next()
}

func (p *parser) moduleName() string {
	if p.module == nil {
		return ""
	}
	return p.module.Name
}

func (p *parser) err(message string, at *token) *SchemaError {
	return &SchemaError{Message: message, ModuleName: p.moduleName(), Line: at.line, Column: at.column}
}

func (p *parser) warn(message string, at *token) {
	if !p.muted {
		*p.diagnostics = append(*p.diagnostics, Diagnostic{message, p.moduleName(), at.line, at.column})
	}
}

// ---------------------------------------------------------------
// Modules.
// ---------------------------------------------------------------

func (p *parser) parseModule() *Module {
	nameToken := p.expectIdentifier("a module name")
	if !nameToken.isTypeReference() {
		panic(p.err(fmt.Sprintf("Module names start with an upper-case letter: %v.", nameToken), nameToken))
	}
	module := newModule(nameToken.text, nameToken.line, nameToken.column)
	module.tokens = p.tokens
	p.module = module
	if p.peek(0).is("{") {
		module.headerOID = p.parseBraces()
	}
	if p.peek(0).kind == tokenCString {
		p.next() // IRI value of the module
	}
	p.expect("DEFINITIONS")
	if p.peek(0).kind == tokenIdentifier && p.peek(1).is("INSTRUCTIONS") {
		p.pos += 2 // encoding reference default, e.g. XER INSTRUCTIONS
	}
	if p.accept("EXPLICIT") {
		p.expect("TAGS")
		module.TagDefault = ExplicitTags
	} else if p.accept("IMPLICIT") {
		p.expect("TAGS")
		module.TagDefault = ImplicitTags
	} else if p.accept("AUTOMATIC") {
		p.expect("TAGS")
		module.TagDefault = AutomaticTags
	}
	if p.accept("EXTENSIBILITY") {
		p.expect("IMPLIED")
		module.ExtensibilityImplied = true
	}
	p.expect("::=")
	p.expect("BEGIN")
	if p.accept("EXPORTS") {
		for !p.accept(";") {
			if p.peek(0).kind == tokenEndOfText || p.peek(0).is("END") {
				panic(p.err(`Expected ";" at the end of EXPORTS.`, p.peek(0)))
			}
			p.next()
		}
	}
	if p.accept("IMPORTS") {
		p.parseImports()
	}
	for !p.peek(0).is("END") {
		if p.peek(0).kind == tokenEndOfText {
			panic(p.err(fmt.Sprintf("Module %s has no END.", module.Name), p.peek(0)))
		}
		p.parseAssignment()
	}
	p.expect("END")
	p.module = nil
	return module
}

func (p *parser) parseImports() {
	module := p.module
	for !p.accept(";") {
		var symbols []*token
		for {
			symbol := p.expectIdentifier("an imported symbol")
			if p.peek(0).is("{") && p.peek(1).is("}") {
				p.pos += 2 // parameterized reference: Name{}
			}
			symbols = append(symbols, symbol)
			if !p.accept(",") {
				break
			}
		}
		p.expect("FROM")
		from := p.expectIdentifier("a module name")
		// AssignedIdentifier: an OID, or a value reference not followed by "," or FROM (X.680 13.13).
		var identifier *Value
		if p.peek(0).is("{") {
			identifier = p.parseBraces()
		} else if p.peek(0).isValueReference() && !p.peek(1).is(",") && !p.peek(1).is("FROM") {
			p.next()
		}
		if p.peek(0).is("WITH") && (p.peek(1).is("SUCCESSORS") || p.peek(1).is("DESCENDANTS")) {
			p.pos += 2
		}
		module.importedModules = append(module.importedModules,
			&importedModule{module: from.text, line: from.line, column: from.column, identifier: identifier})
		for _, symbol := range symbols {
			module.imports.set(symbol.text, from.text)
		}
		if p.peek(0).kind == tokenEndOfText || p.peek(0).is("END") {
			panic(p.err(`Expected ";" at the end of IMPORTS.`, p.peek(0)))
		}
	}
}

// ---------------------------------------------------------------
// Assignments.
// ---------------------------------------------------------------

func (p *parser) isPending(name string) bool { return p.module.pendingSetNames[name] }

func (p *parser) addPending(set *pendingSet) {
	module := p.module
	module.pendingSets = append(module.pendingSets, set)
	if module.pendingSetNames == nil {
		module.pendingSetNames = map[string]bool{}
	}
	module.pendingSetNames[set.name] = true
}

func (p *parser) parseAssignment() {
	module := p.module
	start := p.pos
	first := p.peek(0)
	caught := try(func() { p.parseAssignmentCore(start, first) })
	switch failure := caught.(type) {
	case *SchemaError:
		panic(failure)
	case *unsupportedAssignment:
		p.warn(failure.message, first)
		module.unsupportedNames[first.text] = true
		p.skipToNextAssignment(start)
	}
}

func (p *parser) parseAssignmentCore(start int, first *token) {
	module := p.module
	tokens := p.tokens
	twice := func() {
		panic(p.err(first.text+" is defined twice.", first))
	}
	if first.isTypeReference() {
		if p.peek(1).is("::=") {
			p.pos += 2
			if p.peek(0).is("CLASS") {
				var parsed *ObjectClass
				caught := try(func() { parsed = p.parseClass(first) })
				if failure, ok := caught.(*SchemaError); ok {
					// A form of class definition that is not understood: the module is still read.
					p.syntaxHalf = 0
					panic(&unsupportedAssignment{message: fmt.Sprintf(
						"Information object class %s is not supported (%s): skipped.", first.text, trimEnd(failure.Error(), '.'))})
				}
				if caught != nil {
					// A construct that is not supported inside the class: the assignment is skipped.
					panic(caught)
				}
				if module.classes.has(first.text) || module.types.has(first.text) {
					twice()
				}
				module.classes.set(first.text, parsed)
				// Not a type: where it is written as one, it stands for an open type.
				module.unsupportedNames[first.text] = true
				return
			}
			t := p.parseType()
			t.Name = first.text
			p.addType(first, t)
			return
		}
		if p.peek(1).is("MACRO") {
			p.skipMacro(first)
			return
		}
		if p.peek(1).is("{") {
			// Name { parameters } ::= Type: kept, and read where it is used.
			p.pos++
			parameters := p.parseParameters()
			if parameters != nil && p.tryParameterizedObjects(first, parameters, true) {
				return
			}
			if parameters != nil && !p.peek(0).is("::=") && p.isValueSetOfType(0) {
				// Name { parameters } Type ::= { values }: a parameterized set of values of a type
				// (X.683), kept and read where it is used.
				if module.types.has(first.text) || module.classes.has(first.text) ||
					module.parameterized.has(first.text) || p.isPending(first.text) {
					twice()
				}
				module.parameterized.set(first.text, &parameterizedType{name: first.text, module: module,
					parameters: parameters, bodyStart: p.pos, isValueSet: true, line: first.line, column: first.column})
				module.unsupportedNames[first.text] = true // without parameters, it is not a type
				p.skipDefinition(start, func() { p.parseValueSetType() })
				return
			}
			if parameters == nil || !p.accept("::=") {
				p.pos = start
				panic(&unsupportedAssignment{message: fmt.Sprintf("Parameterized assignment %s is not supported: skipped.", first.text)})
			}
			if p.peek(0).is("CLASS") {
				// NAME { parameters } ::= CLASS { ... }: kept, and read for the objects and the
				// object sets that are of it.
				if module.classes.has(first.text) || module.types.has(first.text) ||
					module.parameterizedClasses.has(first.text) || module.parameterized.has(first.text) {
					twice()
				}
				module.parameterizedClasses.set(first.text, &parameterizedType{name: first.text, module: module,
					parameters: parameters, bodyStart: p.pos, line: first.line, column: first.column})
				module.unsupportedNames[first.text] = true // not a type
				p.skipDefinition(start, func() { p.parseClass(first) })
				return
			}
			if module.types.has(first.text) || module.classes.has(first.text) ||
				module.parameterized.has(first.text) || p.isPending(first.text) {
				twice()
			}
			module.parameterized.set(first.text, &parameterizedType{name: first.text, module: module,
				parameters: parameters, bodyStart: p.pos})
			module.unsupportedNames[first.text] = true // without parameters, it is not a type
			// To the end of the type: read once, with the parameters as plain names. If it is not
			// understood, that is reported where the type is used.
			p.muted = true
			caught := try(func() { p.parseType() })
			p.muted = false
			switch failure := caught.(type) {
			case *SchemaError:
				p.nesting = 0
				p.skipToNextAssignment(start)
			case *unsupportedAssignment:
				panic(failure)
			}
			return
		}
		// Name GOVERNOR ::= { ... }, Name Module.GOVERNOR ::= { ... }: an object set, if the
		// governor is a class. Known when the modules are resolved.
		after := 2
		if p.peek(1).isTypeReference() && p.peek(2).is(".") && p.peek(3).isTypeReference() {
			after = 4
		}
		if p.peek(1).isTypeReference() && p.peek(after).is("::=") {
			if !p.peek(after + 1).is("{") {
				panic(&unsupportedAssignment{message: fmt.Sprintf("Information object (set) %s is not supported: skipped.", first.text)})
			}
			if module.types.has(first.text) || module.classes.has(first.text) || p.isPending(first.text) {
				twice()
			}
			governor := p.peek(after - 1).text
			governorModule := ""
			if after == 4 {
				governorModule = p.peek(1).text
			}
			p.pos += after + 1
			p.addPending(&pendingSet{name: first.text, governor: governor,
				governorModule: governorModule, bodyStart: p.pos, line: first.line, column: first.column, governorArguments: -1})
			module.unsupportedNames[first.text] = true // not a type either
			p.skipBalanced("{", "}")
			return
		}
		if p.peek(1).isTypeReference() && p.peek(2).is("{") {
			// Name CLASS{...} ::= { ... }: an object set of a parameterized class, if CLASS is one.
			closing := p.pos + 2
			for depth := 0; closing < len(tokens); closing++ {
				if tokens[closing].is("{") {
					depth++
				} else if tokens[closing].is("}") {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if closing+2 < len(tokens) && tokens[closing+1].is("::=") && tokens[closing+2].is("{") &&
				!module.types.has(first.text) && !module.classes.has(first.text) && !p.isPending(first.text) {
				p.addPending(&pendingSet{name: first.text, governor: p.peek(1).text,
					bodyStart: closing + 2, line: first.line, column: first.column, governorArguments: p.pos + 2})
				module.unsupportedNames[first.text] = true
				p.pos = closing + 2
				p.skipBalanced("{", "}")
				return
			}
		}
		if p.isValueSetOfType(1) {
			// Name OBJECT IDENTIFIER ::= { a | b, ... }: a set of values of a type (X.680 16.6).
			p.pos++
			subtype := p.parseValueSetType()
			subtype.Name = first.text
			p.addType(first, subtype)
			return
		}
		panic(p.err(fmt.Sprintf(`Expected "::=" after %v, found %v.`, first, p.peek(1)), p.peek(1)))
	}
	if first.isValueReference() {
		if p.peek(1).is("{") {
			// name { parameters } CLASS ::= { ... }: a parameterized object, kept and read where it
			// is used.
			p.pos++
			parameters := p.parseParameters()
			if parameters != nil && p.tryParameterizedObjects(first, parameters, false) {
				return
			}
			if parameters != nil && p.tryParameterizedValue(first, parameters) {
				return
			}
			p.pos = start
			panic(&unsupportedAssignment{message: fmt.Sprintf("Parameterized assignment %s is not supported: skipped.", first.text)})
		}
		p.next()
		t := p.parseType()
		p.expect("::=")
		bodyStart := -1
		if t.Kind == KindReference && t.Tag == nil && p.peek(0).is("{") {
			bodyStart = p.pos
		}
		value := p.parseValueOrUse()
		if module.values.has(first.text) {
			panic(p.err(fmt.Sprintf("Value %s is defined twice.", first.text), first))
		}
		module.values.set(first.text, &ValueAssignment{Name: first.text, Type: t, Value: value, Module: module, bodyStart: bodyStart})
		return
	}
	panic(p.err(fmt.Sprintf("Expected an assignment, found %v.", first), first))
}

// skipDefinition reads a definition that is kept as it is, only to find where it ends: nothing is
// reported. If it is not understood (that is reported where it is used), the next assignment is
// looked for.
func (p *parser) skipDefinition(start int, read func()) {
	wasMuted := p.muted
	p.muted = true
	caught := try(read)
	p.muted = wasMuted
	switch caught.(type) {
	case *SchemaError:
		p.nesting = 0
		p.syntaxHalf = 0
		p.skipToNextAssignment(start)
	case *unsupportedAssignment:
		p.nesting = 0
		p.skipToNextAssignment(start)
	}
}

// tryParameterizedValue: after the parameters, Type "::=" value, a parameterized value. Kept as
// it is, and read where it is used. False (and nothing kept) if what follows is something else.
func (p *parser) tryParameterizedValue(name *token, parameters []*parameter) bool {
	module := p.module
	typeStart := p.pos
	depth := p.nesting
	wasMuted := p.muted
	p.muted = true
	caught := try(func() {
		p.parseType()
		p.expect("::=")
		p.parseValueOrUse()
	})
	p.muted = wasMuted
	if caught != nil {
		p.nesting = depth
		return false
	}
	if module.parameterizedValues.has(name.text) || module.values.has(name.text) {
		panic(p.err(name.text+" is defined twice.", name))
	}
	module.parameterizedValues.set(name.text, &parameterizedType{name: name.text, module: module,
		parameters: parameters, bodyStart: typeStart, line: name.line, column: name.column})
	return true
}

// parseValueOrUse reads a value, or name{...}: a parameterized value with what is given for its
// parameters, read when the modules are resolved. Where a value stands alone: after "::=" and
// after DEFAULT.
func (p *parser) parseValueOrUse() *Value {
	t := p.peek(0)
	if !t.isValueReference() || !p.peek(1).is("{") {
		return p.parseValue()
	}
	p.pos++
	use := newValue(ValueIdentifier, t.text, t.line, t.column)
	use.argumentsStart = p.pos
	use.environment = p.environment
	p.skipBalanced("{", "}")
	return use
}

func parserAt(module *Module, start int, env *environment, diagnostics *[]Diagnostic) *parser {
	return &parser{tokens: module.tokens, diagnostics: diagnostics, module: module, pos: start, environment: env}
}

func parseClassAt(module *Module, start int, name string, env *environment, diagnostics *[]Diagnostic) *ObjectClass {
	p := parserAt(module, start, env, diagnostics)
	at := module.tokens[start]
	return p.parseClass(&token{tokenIdentifier, name, at.line, at.column, false})
}

// parseValueDefinitionAt reads Type "::=" value, of a parameterized value read for one of its uses.
func parseValueDefinitionAt(module *Module, start int, env *environment, diagnostics *[]Diagnostic) (*Type, *Value) {
	p := parserAt(module, start, env, diagnostics)
	t := p.parseType()
	p.expect("::=")
	return t, p.parseValueOrUse()
}

// tryParameterizedObjects: after the parameters, CLASS "::=" "{" ... "}", a parameterized object
// or object set. Kept as it is, and read where it is used. False (and nothing read) if what
// follows is something else.
func (p *parser) tryParameterizedObjects(name *token, parameters []*parameter, isSet bool) bool {
	module := p.module
	qualified := p.peek(0).isTypeReference() && p.peek(1).is(".") && p.peek(2).isTypeReference()
	after := 1
	if qualified {
		after = 3
	}
	if !p.peek(0).isTypeReference() || !p.peek(after).is("::=") || !p.peek(after+1).is("{") {
		return false
	}
	if module.parameterizedObjects.has(name.text) || module.types.has(name.text) ||
		module.values.has(name.text) || module.classes.has(name.text) {
		panic(p.err(name.text+" is defined twice.", name))
	}
	governor := p.peek(after - 1).text
	governorModule := ""
	if qualified {
		governorModule = p.peek(0).text
	}
	p.pos += after + 1
	module.parameterizedObjects.set(name.text, &parameterizedType{name: name.text, module: module, parameters: parameters,
		bodyStart: p.pos, governor: governor, governorModule: governorModule, isSet: isSet, line: name.line, column: name.column})
	if isSet {
		module.unsupportedNames[name.text] = true // not a type
	}
	p.skipBalanced("{", "}")
	return true
}

// isValueSetOfType is true if after the name comes a type, then "::=" and "{": a value set of a
// built-in type.
func (p *parser) isValueSetOfType(skip int) bool {
	saved := p.pos
	depth := p.nesting
	wasMuted := p.muted
	p.muted = true
	found := false
	caught := try(func() {
		p.pos += skip
		p.parseType()
		found = p.peek(0).is("::=") && p.peek(1).is("{")
	})
	p.pos = saved
	p.nesting = depth
	p.muted = wasMuted
	return caught == nil && found
}

// ---------------------------------------------------------------
// Information object classes (X.681 9 and 10).
// ---------------------------------------------------------------

// parseClass reads CLASS "{" field "," ... "}" [ WITH SYNTAX "{" ... "}" ].
func (p *parser) parseClass(name *token) *ObjectClass {
	p.expect("CLASS")
	p.expect("{")
	var fields []*ClassField
	has := func(fieldName string) bool {
		for _, f := range fields {
			if f.Name == fieldName {
				return true
			}
		}
		return false
	}
	for {
		field := p.parseClassField()
		if has(field.Name) {
			panic(p.err(fmt.Sprintf("Field &%s is defined twice.", field.Name), p.peek(0)))
		}
		fields = append(fields, field)
		if !p.accept(",") {
			break
		}
	}
	p.expect("}")
	var syntax []*SyntaxItem
	if p.accept("WITH") {
		p.expect("SYNTAX")
		p.expect("{")
		syntax = p.parseSyntaxItems("}")
		for _, item := range allSyntaxFields(syntax) {
			if !has(item) {
				panic(p.err(fmt.Sprintf("WITH SYNTAX names &%s, which is not a field of the class.", item), name))
			}
		}
	}
	return &ObjectClass{Name: name.text, Module: p.module, Fields: fields, Syntax: syntax, Line: name.line, Column: name.column}
}

// parseFieldPath reads &field, &field.&field...
func (p *parser) parseFieldPath() string {
	path := ""
	for {
		p.expect("&")
		if path != "" {
			path += ".&"
		} else {
			path = "&"
		}
		path += p.expectIdentifier("a field name").text
		if !p.accept(".") {
			return path
		}
	}
}

// parseClassField reads a field: its name says whether it holds one thing (lower case: a value or
// an object) or a type or a set (upper case); what follows says of what.
func (p *parser) parseClassField() *ClassField {
	p.expect("&")
	name := p.expectIdentifier("a field name")
	upper := isUpperUnit(firstUnit(name.text))
	field := &ClassField{Name: name.text, Kind: FieldFixedTypeValue, Line: name.line, Column: name.column}
	if upper {
		field.Kind = FieldType
	}
	ends := p.peek(0).is(",") || p.peek(0).is("}") || p.peek(0).is("OPTIONAL") || p.peek(0).is("DEFAULT")
	if upper && ends {
		// &Type [OPTIONAL | DEFAULT Type]
		if p.accept("OPTIONAL") {
			field.IsOptional = true
		} else if p.accept("DEFAULT") {
			field.HasDefault = true
			field.DefaultType = p.parseType()
		}
		return field
	}
	if p.peek(0).is("&") {
		// The type is the one held by another field: &value &Type, &Values &Type.
		field.Kind = FieldVariableTypeValue
		if upper {
			field.Kind = FieldVariableTypeValueSet
		}
		field.TypeField = p.parseFieldPath()
	} else {
		// A type, or the name of a class: which one is known when the modules are resolved.
		field.Kind = FieldFixedTypeValue
		if upper {
			field.Kind = FieldValueSet
		}
		field.Type = p.parseType()
		if !upper && p.accept("UNIQUE") {
			field.IsUnique = true
		}
	}
	if p.accept("OPTIONAL") {
		field.IsOptional = true
	} else if p.accept("DEFAULT") {
		field.HasDefault = true
		if upper {
			// A value set or an object set: kept out of the model.
			p.skipBalanced("{", "}")
		} else {
			field.DefaultValue = p.parseValue()
		}
	}
	return field
}

func (p *parser) syntaxSymbol() string {
	t := p.peek(0)
	if t.is("[[") || t.is("]]") {
		half := t.text[:1]
		if p.syntaxHalf == 0 {
			p.syntaxHalf = 1
		} else {
			p.syntaxHalf = 0
			p.pos++
		}
		return half
	}
	p.pos++
	if t.kind == tokenSymbol {
		return t.text
	}
	return ""
}

func hasLowerUnit(text string) bool {
	for _, r := range text {
		if r <= 0xffff && unicode.Is(unicode.Ll, r) {
			return true
		}
	}
	return false
}

// parseSyntaxItems reads the items of a WITH SYNTAX, up to the closing "}" or "]": words in
// capital letters and commas, &fields, and optional groups in brackets.
func (p *parser) parseSyntaxItems(closing string) []*SyntaxItem {
	p.enter(p.peek(0))
	defer func() { p.nesting-- }()
	var items []*SyntaxItem
	for {
		t := p.peek(0)
		if t.kind == tokenEndOfText {
			panic(p.err("WITH SYNTAX not closed.", t))
		}
		if t.kind == tokenIdentifier {
			if hasLowerUnit(t.text) {
				panic(p.err(fmt.Sprintf("A word of a WITH SYNTAX is in capital letters, found %v.", t), t))
			}
			p.pos++
			items = append(items, &SyntaxItem{Literal: t.text})
			continue
		}
		symbol := p.syntaxSymbol()
		if symbol == closing {
			if len(items) == 0 {
				panic(p.err("An empty WITH SYNTAX or optional group.", t))
			}
			return items
		}
		switch symbol {
		case "&":
			items = append(items, &SyntaxItem{Field: p.expectIdentifier("a field name").text})
		case ",":
			items = append(items, &SyntaxItem{Literal: ","})
		case "[":
			items = append(items, &SyntaxItem{Group: p.parseSyntaxItems("]")})
		default:
			panic(p.err(fmt.Sprintf("Unexpected %v in a WITH SYNTAX.", t), t))
		}
	}
}

// ---------------------------------------------------------------
// Information objects and object sets (X.681 11 and 12). Read when the modules are resolved, from
// the tokens of the module: the class says how an object is written.
// ---------------------------------------------------------------

func parseObjectAt(module *Module, start int, name string, class *ObjectClass, diagnostics *[]Diagnostic, env *environment) *Object {
	return parserAt(module, start, env, diagnostics).parseObjectDefinition(name, class)
}

func parseObjectSetAt(module *Module, start int, name string, class *ObjectClass, diagnostics *[]Diagnostic, env *environment) *ObjectSet {
	return parserAt(module, start, env, diagnostics).parseObjectSetDefinition(name, class)
}

// parseObjectDefinition reads "{" ... "}": the fields in the WITH SYNTAX of the class or, if it
// has none, as &field setting, ...
func (p *parser) parseObjectDefinition(name string, class *ObjectClass) *Object {
	open := p.expect("{")
	p.enter(open)
	defer func() { p.nesting-- }()
	result := &Object{Name: name, Class: class, Module: p.module, Line: open.line, Column: open.column}
	if class.Syntax == nil || p.peek(0).is("&") {
		if !p.peek(0).is("}") {
			for {
				p.expect("&")
				fieldName := p.expectIdentifier("a field name")
				field := class.Field(fieldName.text)
				if field == nil {
					panic(p.err(fmt.Sprintf("Class %s has no field &%s.", class.Name, fieldName.text), fieldName))
				}
				p.addSetting(result, field)
				if !p.accept(",") {
					break
				}
			}
		}
	} else {
		p.parseDefinedSyntax(class.Syntax, result)
	}
	p.expect("}")
	for _, f := range class.Fields {
		if !f.CanBeAbsent() && result.Get(f.Name) == nil {
			panic(p.err(fmt.Sprintf("Field &%s of class %s is not given.", f.Name, class.Name), open))
		}
	}
	return result
}

func (p *parser) parseDefinedSyntax(items []*SyntaxItem, result *Object) {
	for _, item := range items {
		if item.Literal != "" {
			t := p.peek(0)
			if !isLiteral(t, item.Literal) {
				panic(p.err(fmt.Sprintf("Expected %s, found %v.", item.Literal, t), t))
			}
			p.pos++
		} else if item.Field != "" {
			p.addSetting(result, result.Class.Field(item.Field))
		} else if p.groupStarts(item.Group) {
			p.parseDefinedSyntax(item.Group, result)
		}
	}
}

// groupStarts is true if what comes next is the beginning of the optional group.
func (p *parser) groupStarts(group []*SyntaxItem) bool {
	for _, item := range group {
		if item.Group == nil {
			if item.Literal != "" {
				return isLiteral(p.peek(0), item.Literal)
			}
			return !p.peek(0).is("}")
		}
		if p.groupStarts(item.Group) {
			return true
		}
	}
	return false
}

// addSetting reads what an object gives for a field: a type, a value, a set in braces, an object
// or an object set.
func (p *parser) addSetting(result *Object, field *ClassField) {
	t := p.peek(0)
	if result.Get(field.Name) != nil {
		panic(p.err(fmt.Sprintf("Field &%s is given twice.", field.Name), t))
	}
	setting := &FieldSetting{Field: field, Line: t.line, Column: t.column}
	switch field.Kind {
	case FieldType:
		setting.Type = p.parseType()
	case FieldFixedTypeValue, FieldVariableTypeValue:
		setting.Value = p.parseValue()
	case FieldValueSet, FieldVariableTypeValueSet:
		if !t.is("{") {
			panic(p.err(fmt.Sprintf("Expected a value set in braces for &%s, found %v.", field.Name, t), t))
		}
		setting.Value = p.parseBraces()
	case FieldObject:
		if t.is("{") {
			setting.Object = p.parseObjectDefinition("", p.classOf(field, t))
		} else {
			setting.reference = p.parseObjectReference(1, false)
		}
	default:
		if t.is("{") {
			setting.ObjectSet = p.parseObjectSetDefinition("", p.classOf(field, t))
		} else {
			setting.reference = p.parseObjectReference(0, false)
		}
	}
	result.Settings = append(result.Settings, setting)
}

func (p *parser) classOf(field *ClassField, at *token) *ObjectClass {
	if field.Class == nil {
		panic(p.err(fmt.Sprintf("Objects of class %s are not supported.", field.ClassName), at))
	}
	return field.Class
}

// parseObjectReference reads name, Module.name (an object: lower is 1), Name, Module.Name (an
// object set: lower is 0); with lower -1, either.
func (p *parser) parseObjectReference(lower int, fieldAllowed bool) string {
	what := "an object"
	if lower == 0 {
		what = "an object set"
	}
	t := p.expectIdentifier(what)
	text := t.text
	last := t
	if t.isTypeReference() && p.peek(0).is(".") && p.peek(1).kind == tokenIdentifier {
		p.next()
		last = p.next()
		text += "." + last.text
	}
	if lower >= 0 && last.isValueReference() != (lower == 1) {
		panic(p.err(fmt.Sprintf("Expected %s, found %v.", what, t), t))
	}
	if p.peek(0).is(".") && !fieldAllowed {
		panic(p.err(fmt.Sprintf("A field of %s (%s.&...) as an object or object set is not supported.", text, text), t))
	}
	return text
}

// parseObjectSetDefinition reads "{" objects and object sets "}" (X.681 12): joined with "|" or
// UNION, "^" or INTERSECTION, EXCEPT and parentheses, with "..." for an extensible set.
func (p *parser) parseObjectSetDefinition(name string, class *ObjectClass) *ObjectSet {
	open := p.expect("{")
	p.enter(open)
	defer func() { p.nesting-- }()
	result := &ObjectSet{Name: name, Class: class, Module: p.module, Line: open.line, Column: open.column}
	for !p.accept("}") {
		t := p.peek(0)
		if t.kind == tokenEndOfText {
			panic(p.err(`"{" not closed.`, open))
		}
		if p.accept(",") {
			continue
		}
		if p.accept("...") {
			result.IsExtensible = true
			continue
		}
		result.elements = append(result.elements, p.parseSetUnion(class))
	}
	return result
}

func (p *parser) parseSetUnion(class *ObjectClass) *objectSetElement {
	if p.peek(0).is("ALL") && p.peek(1).is("EXCEPT") {
		// ALL EXCEPT elements (X.680 50.3): every object of the class, without those.
		all := p.peek(0)
		p.pos += 2
		element := newObjectSetElement()
		element.allOfClass = true
		element.except = p.parseSetElement(class)
		element.line = all.line
		element.column = all.column
		return element
	}
	first := p.parseSetIntersection(class)
	if !p.peek(0).is("|") && !p.peek(0).is("UNION") {
		return first
	}
	parts := []*objectSetElement{first}
	for p.accept("|") || p.accept("UNION") {
		parts = append(parts, p.parseSetIntersection(class))
	}
	union := newObjectSetElement()
	union.union = parts
	union.line = first.line
	union.column = first.column
	return union
}

func (p *parser) parseSetIntersection(class *ObjectClass) *objectSetElement {
	first := p.parseSetExclusion(class)
	if !p.peek(0).is("^") && !p.peek(0).is("INTERSECTION") {
		return first
	}
	parts := []*objectSetElement{first}
	for p.accept("^") || p.accept("INTERSECTION") {
		parts = append(parts, p.parseSetExclusion(class))
	}
	intersection := newObjectSetElement()
	intersection.intersection = parts
	intersection.line = first.line
	intersection.column = first.column
	return intersection
}

func (p *parser) parseSetExclusion(class *ObjectClass) *objectSetElement {
	first := p.parseSetElement(class)
	if !p.accept("EXCEPT") {
		return first
	}
	exclusion := newObjectSetElement()
	exclusion.union = []*objectSetElement{first}
	exclusion.except = p.parseSetElement(class)
	exclusion.line = first.line
	exclusion.column = first.column
	return exclusion
}

func (p *parser) parseSetElement(class *ObjectClass) *objectSetElement {
	t := p.peek(0)
	if t.is("(") {
		p.enter(t)
		defer func() { p.nesting-- }()
		p.next()
		inner := p.parseSetUnion(class)
		p.expect(")")
		return inner
	}
	element := newObjectSetElement()
	element.line = t.line
	element.column = t.column
	given, isGiven := p.environment.get(t.text)
	switch {
	case t.is("{"):
		element.object = p.parseObjectDefinition("", class)
	case isGiven && (given.objectSet != nil || given.object != nil) && !p.peek(1).is("."):
		// A parameter: the object set, or the object, given for it.
		p.pos++
		element.set = given.objectSet
		element.object = given.object
	case t.kind == tokenIdentifier && !t.is("EXCEPT") && !t.is("INTERSECTION") && !t.is("UNION") && !t.is("ALL"):
		element.reference = p.parseObjectReference(-1, true)
		if p.peek(0).is(".") && p.peek(1).is("&") {
			// object.&field: what the object gives for a field that holds objects.
			p.pos += 2
			element.field = p.expectIdentifier("a field name").text
			if p.peek(0).is(".") {
				panic(p.err(fmt.Sprintf("A field of a field (%s.&%s.&...) in an object set is not supported.",
					element.reference, element.field), t))
			}
		} else if p.peek(0).is("{") {
			// Name{...}: a parameterized object or object set, read when the modules are resolved.
			element.argumentsStart = p.pos
			element.environment = p.environment
			p.skipBalanced("{", "}")
		}
	default:
		panic(p.err(fmt.Sprintf("%v in an object set is not supported.", t), t))
	}
	return element
}

// ---------------------------------------------------------------
// Parameterized types (X.683).
// ---------------------------------------------------------------

// parseParameters reads "{" Name | Governor ":" name, ... "}". Nil if the list is not understood.
func (p *parser) parseParameters() []*parameter {
	tokens := p.tokens
	if !p.accept("{") {
		return nil
	}
	var list []*parameter
	for {
		from := p.pos
		colon := -1
		depth := 0
		for {
			t := p.peek(0)
			if t.kind == tokenEndOfText {
				return nil
			}
			if depth == 0 && (t.is(",") || t.is("}")) {
				break
			}
			if t.is("{") || t.is("(") {
				depth++
			} else if t.is("}") || t.is(")") {
				depth--
			} else if depth == 0 && t.is(":") && colon < 0 {
				colon = p.pos
			}
			p.pos++
		}
		nameAt := p.pos - 1
		if nameAt < from || tokens[nameAt].kind != tokenIdentifier {
			return nil
		}
		name := tokens[nameAt].text
		for _, known := range list {
			if known.name == name {
				return nil
			}
		}
		if colon < 0 {
			if nameAt != from {
				return nil
			}
			list = append(list, &parameter{name: name})
		} else {
			if colon != nameAt-1 || colon == from {
				return nil
			}
			governor, governorModule := "", ""
			if colon-from == 1 && tokens[from].isTypeReference() {
				governor = tokens[from].text
			} else if colon-from == 3 && tokens[from].isTypeReference() && tokens[from+1].is(".") &&
				tokens[from+2].isTypeReference() {
				governorModule = tokens[from].text
				governor = tokens[from+2].text
			}
			list = append(list, &parameter{name: name, hasGovernor: true, governor: governor, governorModule: governorModule})
		}
		if !p.accept(",") {
			break
		}
	}
	if p.accept("}") {
		return list
	}
	return nil
}

// parseArgumentsAt reads "{" what is given for each parameter "}", where a parameterized type is
// used.
func parseArgumentsAt(module *Module, start int, parameters []*parameter, kinds []parameterKind, classes []*ObjectClass,
	env *environment, classOf func(name, module string) *ObjectClass, diagnostics *[]Diagnostic) []*argument {
	return parserAt(module, start, env, diagnostics).parseArguments(parameters, kinds, classes, classOf)
}

func parseTypeAt(module *Module, start int, env *environment, diagnostics *[]Diagnostic) *Type {
	return parserAt(module, start, env, diagnostics).parseType()
}

func (p *parser) tokensText(from, to int) string {
	if to <= from {
		return ""
	}
	parts := make([]string, 0, to-from)
	for _, t := range p.tokens[from:to] {
		parts = append(parts, p.tokenText(t))
	}
	return strings.Join(parts, " ")
}

func (p *parser) parseArguments(parameters []*parameter, kinds []parameterKind, classes []*ObjectClass,
	classOf func(name, module string) *ObjectClass) []*argument {
	open := p.expect("{")
	var list []*argument
	for i, param := range parameters {
		if i > 0 {
			p.expect(",")
		}
		from := p.pos
		t := p.peek(0)
		arg := &argument{}
		valueSet, isValueSet := "", false
		kind := kinds[i]
		var class *ObjectClass
		if i < len(classes) {
			class = classes[i]
		}
		// Name{CLASS, CLASS:Set}: the parameter is governed by an earlier one, which stands for a
		// class. The class is the one given for it.
		governor := -1
		if param.governor != "" && param.governorModule == "" {
			for index, other := range parameters {
				if other.name == param.governor {
					governor = index
					break
				}
			}
		}
		if governor >= 0 && governor < i && list[governor].class != nil {
			class = list[governor].class
			kind = parameterObjectSet
			if isLowerUnit(firstUnit(param.name)) {
				kind = parameterObject
			}
		} else if kind == parameterType && t.isTypeReference() {
			// A name in capital letters alone stands for a type or for a class: here a class is given.
			qualified := p.peek(1).is(".") && p.peek(2).isTypeReference()
			after := p.peek(1)
			if qualified {
				after = p.peek(3)
			}
			if after.is(",") || after.is("}") {
				var given *ObjectClass
				if qualified {
					given = classOf(p.peek(2).text, t.text)
				} else {
					given = classOf(t.text, "")
				}
				if given != nil {
					if qualified {
						p.pos += 3
					} else {
						p.pos++
					}
					arg.class = given
					kind = parameterClass
				}
			}
		}
		switch kind {
		case parameterClass:
		case parameterType:
			arg.typ = p.parseType()
		case parameterValue:
			arg.value = p.parseValueOrUse()
		case parameterObject:
			known, isKnown := p.environment.get(t.text)
			if t.is("{") {
				arg.object = p.parseObjectDefinition("", class)
			} else if isKnown && known.object != nil {
				p.pos++
				arg.object = known.object
			} else {
				arg.reference = p.parseObjectReference(1, false)
			}
		case parameterObjectSet:
			if !t.is("{") {
				panic(p.err(fmt.Sprintf("Expected an object set in braces for %s, found %v.", param.name, t), t))
			}
			arg.objectSet = p.parseObjectSetDefinition("", class)
		case parameterValueSet:
			if !t.is("{") {
				panic(p.err(fmt.Sprintf("Expected a set of values in braces for %s, found %v.", param.name, t), t))
			}
			valueSet, isValueSet = p.parseConstraintText("{", "}"), true
		default:
			panic(p.err(fmt.Sprintf("The kind of the parameter %s is not supported.", param.name), open))
		}
		// An object set, without its braces: where the parameter is written, it is in braces.
		inner := 0
		if kind == parameterObjectSet {
			inner = 1
		}
		arg.text = p.tokensText(from+inner, p.pos-inner)
		if isValueSet {
			// A set of values: where the parameter is written, in a constraint, it is the set in
			// parentheses.
			arg.text = "(" + strings.TrimSpace(valueSet[1:len(valueSet)-1]) + ")"
		}
		list = append(list, arg)
	}
	if !p.peek(0).is("}") {
		panic(p.err(fmt.Sprintf("Expected %d parameter(s), found more.", len(parameters)), p.peek(0)))
	}
	return list
}

func (p *parser) addType(name *token, t *Type) {
	module := p.module
	if module.types.has(name.text) || module.classes.has(name.text) ||
		module.parameterized.has(name.text) || p.isPending(name.text) {
		panic(p.err(fmt.Sprintf("Type %s is defined twice.", name.text), name))
	}
	module.types.set(name.text, t)
}

func (p *parser) skipMacro(name *token) {
	p.warn(fmt.Sprintf("MACRO %s is not supported: skipped.", name.text), name)
	p.module.unsupportedNames[name.text] = true
	p.pos += 2
	p.expect("::=")
	p.expect("BEGIN")
	for !p.peek(0).is("END") {
		if p.peek(0).kind == tokenEndOfText {
			panic(p.err(fmt.Sprintf("MACRO %s has no END.", name.text), name))
		}
		p.next()
	}
	p.next()
}

// skipToNextAssignment moves to the next assignment after the one starting at start: the first
// token of the line holding the next "::=" at nesting level 0, or the END of the module.
func (p *parser) skipToNextAssignment(start int) {
	tokens := p.tokens
	depth := 0
	ownAssignment := -1
	for i := start; i < len(tokens); i++ {
		t := tokens[i]
		if t.kind == tokenEndOfText {
			p.pos = i
			return
		}
		switch {
		case t.is("{") || t.is("(") || t.is("["):
			depth++
		case t.is("}") || t.is(")") || t.is("]"):
			depth = max(0, depth-1)
		case depth == 0 && t.is("END") && ownAssignment >= 0:
			p.pos = i
			return
		case depth == 0 && t.is("::="):
			if ownAssignment < 0 {
				ownAssignment = i
				continue
			}
			// Back to the start of the left side: over a parameter list, then to the line start,
			// never before the end of the assignment being passed over.
			k := i - 1
			if tokens[k].is("}") {
				braces := 0
				for ; k > ownAssignment; k-- {
					if tokens[k].is("}") {
						braces++
					} else if tokens[k].is("{") {
						braces--
						if braces == 0 {
							break
						}
					}
				}
				k--
			}
			lineStart := k
			for lineStart > ownAssignment+1 && !tokens[lineStart].firstOnLine {
				lineStart--
			}
			if tokens[lineStart].firstOnLine && lineStart > ownAssignment {
				p.pos = lineStart
			} else if k > ownAssignment+1 && tokens[k].isTypeReference() && tokens[k-1].kind == tokenIdentifier {
				// Same line as the assignment passed over: "name Type ::=" or "Name ::=".
				p.pos = k - 1
			} else {
				p.pos = k
			}
			// Never back into the assignment passed over, or it would be read again without end:
			// a "}" before "::=" with no "{" of its own takes k there.
			if p.pos <= ownAssignment {
				p.pos = max(i-1, ownAssignment+1)
			}
			return
		}
	}
}

// ---------------------------------------------------------------
// Types.
// ---------------------------------------------------------------

func (p *parser) newType(kind TypeKind, at *token, universal UniversalType) *Type {
	t := newType(kind, p.module, at.line, at.column)
	t.UniversalType = universal
	t.environment = p.environment
	return t
}

func (p *parser) enter(at *token) {
	p.nesting++
	if p.nesting > maxNesting {
		panic(p.err(fmt.Sprintf("Types or values nested more than %d levels.", maxNesting), at))
	}
}

func (p *parser) parseType() *Type {
	p.enter(p.peek(0))
	defer func() { p.nesting-- }()
	return p.parseTypeCore()
}

func (p *parser) parseTypeCore() *Type {
	start := p.peek(0)
	if start.is("[") {
		tag := p.parseTag()
		mode := NoTagMode
		if p.accept("IMPLICIT") {
			mode = ImplicitMode
		} else if p.accept("EXPLICIT") {
			mode = ExplicitMode
		}
		inner := p.parseType()
		if inner.Tag != nil {
			// [1] [2] T: the model keeps one tag for a type, so the inner type goes in a reference.
			wrapper := p.newType(KindReference, start, NoUniversalType)
			wrapper.ReferenceName = inner.String()
			wrapper.Target = inner
			inner = wrapper
		}
		inner.Tag = &tag
		inner.writtenTagMode = mode
		return inner
	}
	t := p.parseUntaggedType()
	for p.peek(0).is("(") {
		p.noteConstraint(t)
		constraint := p.parseConstraintText("(", ")")
		if t.Constraint == "" {
			t.Constraint = constraint
		} else {
			t.Constraint += " " + constraint
		}
	}
	return t
}

// noteConstraint takes, before a constraint is taken as text, what the decoder uses of it. A
// table constraint, ({ObjectSet}) or ({ObjectSet}{@component}), and a contents constraint,
// (CONTAINING Type).
func (p *parser) noteConstraint(t *Type) {
	saved := p.pos
	depth := p.nesting
	caught := try(func() {
		if p.peek(1).is("{") {
			p.pos++
			start := p.pos
			p.skipBalanced("{", "}")
			var components []*atReference
			hasComponents := false
			if p.accept("{") {
				// {@component, ...}: the components that identify the object (X.682 10.7).
				hasComponents = true
				for {
					p.expect("@")
					levels := 0
					for p.peek(0).kind == tokenSymbol && onlyDots(p.peek(0).text) {
						levels += len(p.next().text)
					}
					path := []string{p.expectIdentifier("a component name").text}
					for p.accept(".") {
						path = append(path, p.expectIdentifier("a component name").text)
					}
					components = append(components, &atReference{levels, path})
					if !p.accept(",") {
						break
					}
				}
				p.expect("}")
			}
			if p.peek(0).is(")") {
				t.tableStart = start
				t.atComponents = components
				// The component, when it is one alone and of the same SEQUENCE or SET.
				t.DefinedBy = ""
				if hasComponents && len(components) == 1 && components[0].levels <= 1 && len(components[0].path) == 1 {
					t.DefinedBy = components[0].path[0]
				}
			}
		} else if p.peek(1).is("CONTAINING") {
			p.pos += 2
			contained := p.parseType()
			if p.peek(0).is(")") {
				t.Contained = contained // not with ENCODED BY: another encoding
			}
		}
	})
	p.pos = saved
	switch failure := caught.(type) {
	case *SchemaError:
		// Kept as text only.
		p.nesting = depth
	case *unsupportedAssignment:
		panic(failure)
	}
}

func (p *parser) parseTag() Tag {
	p.expect("[")
	class := ClassContextSpecific
	if p.accept("UNIVERSAL") {
		class = ClassUniversal
	} else if p.accept("APPLICATION") {
		class = ClassApplication
	} else if p.accept("PRIVATE") {
		class = ClassPrivate
	}
	number := p.peek(0)
	var value int
	if n, ok := int32Of(number.text); number.kind == tokenNumber && ok {
		p.next()
		value = n
	} else if number.isValueReference() {
		p.next()
		assignment := p.module.values.at(number.text)
		var n *big.Int
		if assignment != nil && assignment.Value.Kind == ValueInteger {
			n = assignment.Value.Number
		}
		if n == nil || n.Sign() < 0 || n.Cmp(big.NewInt(0x7fffffff)) > 0 {
			panic(p.err(fmt.Sprintf("Tag number %s must be an INTEGER value defined before it.", number.text), number))
		}
		value = int(n.Int64())
	} else {
		panic(p.err(fmt.Sprintf("Expected a tag number, found %v.", number), number))
	}
	p.expect("]")
	return Tag{class, value}
}

func (p *parser) parseUntaggedType() *Type {
	t := p.peek(0)
	if t.kind != tokenIdentifier {
		panic(p.err(fmt.Sprintf("Expected a type, found %v.", t), t))
	}
	simple := func(kind TypeKind, universal UniversalType) *Type {
		p.next()
		return p.newType(kind, t, universal)
	}
	switch t.text {
	case "BOOLEAN":
		return simple(KindBoolean, TypeBoolean)
	case "NULL":
		return simple(KindNull, TypeNull)
	case "REAL":
		return simple(KindReal, TypeReal)
	case "EXTERNAL":
		return simple(KindOther, TypeExternal)
	case "RELATIVE-OID":
		return simple(KindRelativeOID, TypeRelativeOID)
	case "OID-IRI":
		return simple(KindOther, TypeOIDIRI)
	case "RELATIVE-OID-IRI":
		return simple(KindOther, TypeRelativeOIDIRI)
	case "INTEGER":
		result := simple(KindInteger, TypeInteger)
		if p.peek(0).is("{") {
			result.NamedNumbers = p.parseNamedNumbers(false, result)
		}
		return result
	case "ENUMERATED":
		result := simple(KindEnumerated, TypeEnumerated)
		result.NamedNumbers = p.parseNamedNumbers(true, result)
		return result
	case "BIT":
		p.next()
		p.expect("STRING")
		result := p.newType(KindBitString, t, TypeBitString)
		if p.peek(0).is("{") {
			result.NamedNumbers = p.parseNamedNumbers(false, result)
		}
		return result
	case "OCTET":
		p.next()
		p.expect("STRING")
		return p.newType(KindOctetString, t, TypeOctetString)
	case "OBJECT":
		p.next()
		p.expect("IDENTIFIER")
		return p.newType(KindObjectIdentifier, t, TypeObjectIdentifier)
	case "EMBEDDED":
		p.next()
		p.expect("PDV")
		return p.newType(KindOther, t, TypeEmbeddedPDV)
	case "CHARACTER":
		p.next()
		p.expect("STRING")
		return p.newType(KindOther, t, TypeCharacterString)
	case "SEQUENCE", "SET":
		p.next()
		sequence := t.text == "SEQUENCE"
		kind, ofKind, universal := KindSet, KindSetOf, TypeSet
		if sequence {
			kind, ofKind, universal = KindSequence, KindSequenceOf, TypeSequence
		}
		if p.peek(0).is("{") {
			result := p.newType(kind, t, universal)
			p.parseComponents(result, false)
			return result
		}
		// SEQUENCE OF, SEQUENCE SIZE (...) OF, SEQUENCE (SIZE (...)) OF.
		constraint := ""
		if p.accept("SIZE") {
			constraint = "SIZE " + p.parseConstraintText("(", ")")
		} else if p.peek(0).is("(") {
			constraint = p.parseConstraintText("(", ")")
		}
		p.expect("OF")
		of := p.newType(ofKind, t, universal)
		of.Constraint = constraint
		if p.peek(0).isValueReference() {
			of.ElementName = p.next().text
		}
		of.ElementType = p.parseType()
		return of
	case "CHOICE":
		p.next()
		result := p.newType(KindChoice, t, NoUniversalType)
		p.parseComponents(result, true)
		return result
	case "ANY":
		p.next()
		result := p.newType(KindAny, t, NoUniversalType)
		if p.accept("DEFINED") {
			p.expect("BY")
			result.DefinedBy = p.expectIdentifier("a component name").text
		}
		return result
	case "INSTANCE":
		p.next()
		p.expect("OF")
		// The class, written as a type would be. INSTANCE OF INSTANCE OF ... is a level each time.
		named := func() *Type {
			p.enter(t)
			defer func() { p.nesting-- }()
			return p.parseUntaggedType()
		}()
		if named.Kind != KindReference || named.Target != nil || named.classReference != "" {
			// INSTANCE OF INTEGER, INSTANCE OF SEQUENCE { ... }: X.681 annex C wants a class.
			panic(p.err(fmt.Sprintf("INSTANCE OF needs an information object class: %v is a type.", named), t))
		}
		// X.681 annex C: INSTANCE OF CLASS is
		// [UNIVERSAL 8] IMPLICIT SEQUENCE { type-id CLASS.&id, value [0] EXPLICIT CLASS.&Type },
		// and a table constraint on it is on both components, the value identified by type-id.
		field := func(path string) *Type {
			result := p.newType(KindOpenType, t, NoUniversalType)
			result.classReference = named.ReferenceName
			result.classModule = named.ReferenceModule
			result.classFieldPath = path
			result.classArgumentsStart = named.argumentsStart // INSTANCE OF CLASS{...}
			result.instanceOf = named.String()
			return result
		}
		id := field("&id")
		value := field("&Type")
		contextZero := ContextTag(0)
		value.Tag = &contextZero
		value.writtenTagMode = ExplicitMode
		if p.peek(0).is("(") && p.peek(1).is("{") {
			id.tableStart = p.pos + 1
			value.tableStart = p.pos + 1
			value.DefinedBy = "type-id"
			value.atComponents = []*atReference{{1, []string{"type-id"}}}
		}
		instance := p.newType(KindSequence, t, TypeSequence)
		*instance.parsedComponents = append(*instance.parsedComponents,
			newComponent("type-id", id, false, nil, false, t.line, t.column),
			newComponent("value", value, false, nil, false, t.line, t.column))
		external := UniversalTag(TypeExternal)
		instance.Tag = &external
		instance.writtenTagMode = ImplicitMode
		return instance
	case "CLASS":
		panic(&unsupportedAssignment{
			message:    "Information object classes are not supported: skipped.",
			moduleName: p.moduleName(), line: t.line, column: t.column,
		})
	}
	if t.isValueReference() && p.peek(1).is("<") {
		// Selection type: identifier < Type (X.680 30). The type of that alternative of the
		// CHOICE, known when the modules are resolved.
		p.next()
		p.next()
		choice := p.parseType()
		selected := p.newType(KindReference, t, NoUniversalType)
		selected.ReferenceName = t.text + " < " + choice.String()
		selected.selection = t.text
		selected.selectionOf = choice
		return selected
	}
	if !t.isTypeReference() {
		panic(p.err(fmt.Sprintf("Expected a type, found %v.", t), t))
	}
	p.next()
	classFields := func() string {
		path := ""
		for p.peek(0).is(".") && p.peek(1).is("&") {
			p.pos += 2
			if path != "" {
				path += ".&"
			} else {
				path = "&"
			}
			path += p.expectIdentifier("a field name").text
		}
		return path
	}
	// CLASS.&field, CLASS.&field.&field...
	if p.peek(0).is(".") && p.peek(1).is("&") {
		// What it is, is known when the modules are resolved: the type of the field, or an open type.
		fieldType := p.newType(KindOpenType, t, NoUniversalType)
		fieldType.classReference = t.text
		fieldType.classFieldPath = classFields()
		return fieldType
	}
	reference := p.newType(KindReference, t, NoUniversalType)
	reference.ReferenceName = t.text
	if given, ok := p.environment.get(t.text); ok && given.typ != nil && !p.peek(0).is(".") {
		// A parameter: the type given for it.
		reference.ReferenceName = given.text
		reference.Target = given.typ
		return reference
	}
	if p.peek(0).is(".") && p.peek(1).isTypeReference() {
		// Module.Type
		p.next()
		reference.ReferenceModule = t.text
		reference.ReferenceName = p.next().text
	}
	if p.peek(0).is("{") {
		// Name{...}: read when the modules are resolved, and the parameterized type is known.
		reference.argumentsStart = p.pos
		p.skipBalanced("{", "}")
		if p.peek(0).is(".") && p.peek(1).is("&") {
			// CLASS{...}.&field: a field of a parameterized class, with what is given for its
			// parameters.
			ofInstance := p.newType(KindOpenType, t, NoUniversalType)
			ofInstance.classReference = reference.ReferenceName
			ofInstance.classModule = reference.ReferenceModule
			ofInstance.classFieldPath = classFields()
			ofInstance.classArgumentsStart = reference.argumentsStart
			return ofInstance
		}
	}
	return reference
}

func (p *parser) parseComponents(t *Type, choice bool) {
	p.expect("{")
	if p.accept("}") {
		return
	}
	markers := 0
	for {
		current := p.peek(0)
		if current.is("...") {
			p.next()
			markers++
			t.IsExtensible = true
			if p.accept("!") {
				p.skipExceptionSpec()
			}
		} else if current.is("[[") {
			p.next()
			if p.peek(0).kind == tokenNumber && p.peek(1).is(":") {
				p.pos += 2 // version
			}
			for {
				*t.parsedComponents = append(*t.parsedComponents, p.parseComponent(choice, true))
				if !p.accept(",") {
					break
				}
			}
			p.expect("]]")
		} else {
			*t.parsedComponents = append(*t.parsedComponents, p.parseComponent(choice, markers == 1))
		}
		if p.accept(",") {
			continue
		}
		p.expect("}")
		nameUnnamed(*t.parsedComponents)
		return
	}
}

func (p *parser) parseComponent(choice, isExtension bool) *Component {
	t := p.peek(0)
	if !choice && t.is("COMPONENTS") {
		p.next()
		p.expect("OF")
		of := p.parseType()
		included := newComponent("", of, false, nil, isExtension, t.line, t.column)
		included.componentsOf = of
		return included
	}
	// 1988 syntax allowed components without a name: SEQUENCE { INTEGER, BOOLEAN }.
	name := ""
	if t.isValueReference() && !p.peek(1).is("<") {
		name = p.next().text
	}
	componentType := p.parseType()
	optional := false
	var defaultValue *Value
	if !choice {
		if p.accept("OPTIONAL") {
			optional = true
		} else if p.accept("DEFAULT") {
			defaultValue = p.parseValueOrUse()
		}
	}
	return newComponent(name, componentType, optional, defaultValue, isExtension, t.line, t.column)
}

func (p *parser) parseNamedNumbers(enumerated bool, t *Type) []*NamedNumber {
	var list []*NamedNumber
	p.expect("{")
	markers := 0
	for {
		if enumerated && p.peek(0).is("...") {
			p.next()
			markers++
			t.IsExtensible = true
			if p.accept("!") {
				p.skipExceptionSpec()
			}
		} else {
			name := p.expectIdentifier("a name")
			var value *Value
			if p.accept("(") {
				value = p.parseSignedNumberOrReference()
				p.expect(")")
			} else if !enumerated {
				panic(p.err(fmt.Sprintf(`Expected "(" and a number after %v.`, name), p.peek(0)))
			}
			list = append(list, newNamedNumber(name.text, value, markers == 1))
		}
		if p.accept(",") {
			continue
		}
		p.expect("}")
		return list
	}
}

// isExponent reports e or E, an optional minus, and digits: the exponent of a real number.
func isExponent(text string) bool {
	if len(text) < 2 || (text[0] != 'e' && text[0] != 'E') {
		return false
	}
	digits := strings.TrimPrefix(text[1:], "-")
	if digits == "" {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// parseRealNumber: X.680 12.9, after a number, a fraction and an exponent written right after it
// (3.14, 1.5E3, 2E-3) make a real number. A "." or a name that is apart from the number is
// something else.
func (p *parser) parseRealNumber(integer *Value) *Value {
	text := integer.Text
	column := integer.Column + unitLength(text)
	follows := func(t *token) bool { return t.line == integer.Line && t.column == column }
	dot := p.peek(0)
	digits := p.peek(1)
	if dot.kind == tokenSymbol && dot.text == "." && follows(dot) &&
		digits.kind == tokenNumber && digits.line == integer.Line && digits.column == column+1 {
		p.next()
		p.next()
		text += "." + digits.text
		column += 1 + unitLength(digits.text)
	}
	exponent := p.peek(0)
	if exponent.kind == tokenIdentifier && follows(exponent) && isExponent(exponent.text) {
		text += p.next().text
	}
	if len(text) == len(integer.Text) {
		return integer
	}
	return newValue(ValueReal, text, integer.Line, integer.Column)
}

func (p *parser) numberOf(t *token) *big.Int {
	n, ok := new(big.Int).SetString(t.text, 10)
	if !ok {
		panic(p.err(fmt.Sprintf("Expected a number, found %v.", t), t))
	}
	return n
}

func (p *parser) parseSignedNumberOrReference() *Value {
	t := p.peek(0)
	if t.is("-") && p.peek(1).kind == tokenNumber {
		p.next()
		n := p.next()
		negative := newValue(ValueInteger, "-"+n.text, t.line, t.column)
		negative.Number = new(big.Int).Neg(p.numberOf(n))
		return negative
	}
	if t.kind == tokenNumber {
		p.next()
		number := newValue(ValueInteger, t.text, t.line, t.column)
		number.Number = p.numberOf(t)
		return number
	}
	if t.isValueReference() {
		p.next()
		return newValue(ValueIdentifier, t.text, t.line, t.column)
	}
	panic(p.err(fmt.Sprintf("Expected a number, found %v.", t), t))
}

// parseValueSetType reads Type "::=" "{" values "}" (X.680 16.6): the type whose values are those
// of the set, which is the type with the set as a constraint.
func (p *parser) parseValueSetType() *Type {
	t := p.parseType()
	p.expect("::=")
	set := p.parseConstraintText("{", "}")
	constraint := "(" + strings.TrimSpace(set[1:len(set)-1]) + ")"
	if t.Name != "" || t.Constraint != "" || t.Kind == KindReference && t.Target != nil {
		// Already a type with a name, or with a constraint of its own: the set is on a reference
		// to it.
		wrapper := p.newType(KindReference, p.peek(0), NoUniversalType)
		wrapper.ReferenceName = t.String()
		wrapper.Target = t
		t = wrapper
	}
	t.Constraint = constraint
	return t
}

func parseValueSetTypeAt(module *Module, start int, diagnostics *[]Diagnostic, env *environment) *Type {
	return parserAt(module, start, env, diagnostics).parseValueSetType()
}

// parseConstraintText reads "(" ... ")" with parentheses inside, and gives it as text (tokens
// with spaces between them).
func (p *parser) parseConstraintText(opening, closing string) string {
	open := p.expect(opening)
	var sb strings.Builder
	sb.WriteString(opening)
	depth := 1
	previous := open
	for depth > 0 {
		t := p.next()
		if t.kind == tokenEndOfText {
			panic(p.err("Constraint not closed.", open))
		}
		if t.is(opening) {
			depth++
		} else if t.is(closing) {
			depth--
		}
		// Spaces between tokens, except: after "(", before ")" and ",", around "..", after a
		// unary minus.
		written := sb.String()
		var before byte
		if len(written) >= 2 {
			before = written[len(written)-2]
		}
		unaryMinus := previous.is("-") && (before == '(' || before == '.' || before == ' ')
		space := !previous.is("(") && !t.is(")") && !t.is(",") && !t.is("..") && !previous.is("..") && !unaryMinus
		if space {
			sb.WriteString(" ")
		}
		sb.WriteString(p.tokenText(t))
		previous = t
	}
	return sb.String()
}

// tokenText gives a token as it is written; for a parameter, what was given for it.
func (p *parser) tokenText(t *token) string {
	switch t.kind {
	case tokenCString:
		return `"` + t.text + `"`
	case tokenBString:
		return "'" + t.text + "'B"
	case tokenHString:
		return "'" + t.text + "'H"
	case tokenIdentifier:
		if given, ok := p.environment.get(t.text); ok {
			return given.text
		}
	}
	return t.text
}

func (p *parser) skipBalanced(open, closing string) {
	start := p.expect(open)
	depth := 1
	for depth > 0 {
		t := p.next()
		if t.kind == tokenEndOfText {
			panic(p.err(fmt.Sprintf(`"%s" not closed.`, open), start))
		}
		if t.is(open) {
			depth++
		} else if t.is(closing) {
			depth--
		}
	}
}

// skipExceptionSpec passes over an exception specification after "!": up to the next "," or "}"
// at the same level.
func (p *parser) skipExceptionSpec() {
	depth := 0
	for {
		t := p.peek(0)
		if t.kind == tokenEndOfText {
			return
		}
		if depth == 0 && (t.is(",") || t.is("}")) {
			return
		}
		if t.is("{") || t.is("(") {
			depth++
		} else if t.is("}") || t.is(")") {
			depth--
		}
		p.next()
	}
}

// ---------------------------------------------------------------
// Values.
// ---------------------------------------------------------------

func (p *parser) parseValue() *Value {
	p.enter(p.peek(0))
	defer func() { p.nesting-- }()
	return p.parseValueCore()
}

func (p *parser) parseValueCore() *Value {
	t := p.peek(0)
	switch t.kind {
	case tokenNumber:
		return p.parseRealNumber(p.parseSignedNumberOrReference())
	case tokenCString:
		p.next()
		return newValue(ValueString, t.text, t.line, t.column)
	case tokenBString:
		p.next()
		return newValue(ValueBinaryString, t.text, t.line, t.column)
	case tokenHString:
		p.next()
		return newValue(ValueHexString, t.text, t.line, t.column)
	case tokenSymbol:
		if t.is("-") && p.peek(1).kind == tokenNumber {
			return p.parseRealNumber(p.parseSignedNumberOrReference())
		}
		if t.is("{") {
			return p.parseBraces()
		}
	case tokenIdentifier:
		p.next()
		if given, ok := p.environment.get(t.text); ok && given.value != nil {
			return given.value // a parameter: the value given for it
		}
		switch t.text {
		case "TRUE", "FALSE":
			return newValue(ValueBoolean, t.text, t.line, t.column)
		case "NULL":
			return newValue(ValueNull, t.text, t.line, t.column)
		case "MIN", "MAX", "PLUS-INFINITY", "MINUS-INFINITY":
			return newValue(ValueSpecial, t.text, t.line, t.column)
		}
		if p.peek(0).is(":") {
			p.next()
			chosen := p.parseValue()
			choice := newValue(ValueChoice, t.text, t.line, t.column)
			choice.Elements = []*Value{chosen}
			return choice
		}
		if t.isTypeReference() && p.peek(0).is(".") && p.peek(1).isValueReference() {
			p.next()
			name := p.next()
			return newValue(ValueIdentifier, t.text+"."+name.text, t.line, t.column)
		}
		return newValue(ValueIdentifier, t.text, t.line, t.column)
	}
	panic(p.err(fmt.Sprintf("Expected a value, found %v.", t), t))
}

// parseBraces reads { ... }: OBJECT IDENTIFIER components (numbers, name(number), references),
// named values, bit names, braces inside. Symbols that are not known (object sets) are kept as
// special values.
func (p *parser) parseBraces() *Value {
	at := p.pos
	open := p.expect("{")
	var elements []*Value
	for !p.accept("}") {
		t := p.peek(0)
		if t.kind == tokenEndOfText {
			panic(p.err(`"{" not closed.`, open))
		}
		if p.accept(",") {
			continue
		}
		if t.kind == tokenIdentifier && p.peek(1).is("(") &&
			(p.peek(2).kind == tokenNumber || p.peek(2).isValueReference()) && p.peek(3).is(")") {
			// name(number) in an OBJECT IDENTIFIER.
			p.next()
			p.next()
			n := p.next()
			p.next()
			value := newValue(ValueIdentifier, t.text, t.line, t.column)
			if n.kind == tokenNumber {
				value.writtenNumber = p.numberOf(n)
				value.Number = value.writtenNumber
			} else {
				value.Elements = []*Value{newValue(ValueIdentifier, n.text, n.line, n.column)}
			}
			elements = append(elements, value)
			continue
		}
		if t.kind == tokenSymbol && !t.is("{") && !(t.is("-") && p.peek(1).kind == tokenNumber) {
			p.next()
			elements = append(elements, newValue(ValueSpecial, t.text, t.line, t.column))
			continue
		}
		elements = append(elements, p.parseValue())
	}
	braces := newValue(ValueBraces, "", open.line, open.column)
	braces.Elements = elements
	braces.bracesStart = at
	braces.environment = p.environment
	return braces
}

func allSyntaxFields(items []*SyntaxItem) []string {
	var names []string
	for _, item := range items {
		if item.Field != "" {
			names = append(names, item.Field)
		}
		if item.Group != nil {
			names = append(names, allSyntaxFields(item.Group)...)
		}
	}
	return names
}

func isLiteral(t *token, literal string) bool {
	return (t.kind == tokenIdentifier || t.kind == tokenSymbol) && t.text == literal
}

func onlyDots(text string) bool {
	return text != "" && strings.Trim(text, ".") == ""
}

// int32Of gives the number written with digits alone, if it is one up to 2^31 - 1.
func int32Of(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, false
		}
		n = n*10 + int(text[i]-'0')
		if n > 0x7fffffff {
			return 0, false
		}
	}
	return n, true
}

// nameUnnamed gives names to components without one. A type can have one component without a
// name, which is told apart by having none. The others take the name of their type with a small
// initial (Time: time; INTEGER: integer), and a number if another component has that name: so
// every component can be given, and found.
func nameUnnamed(components []*Component) {
	first := true
	// The names taken, and for each name given here the next number to try: found once, not
	// looked for again among all the components for each one.
	var names map[string]bool
	var next map[string]int
	for _, c := range components {
		if c.Name != "" || c.componentsOf != nil {
			continue
		}
		if first {
			first = false
			continue
		}
		typeName := c.Type.ReferenceName
		if typeName == "" {
			typeName = c.Type.Kind.String()
		}
		typeName = typeName[strings.LastIndex(typeName, ".")+1:]
		units := utf16.Encode([]rune(typeName))
		baseName := strings.ToLower(string(utf16.Decode(units[:1]))) + string(utf16.Decode(units[1:]))
		if names == nil {
			names, next = map[string]bool{}, map[string]int{}
			for _, other := range components {
				names[other.Name] = true
			}
		}
		name := baseName
		n := next[baseName]
		if n == 0 {
			n = 2
		}
		for ; names[name]; n++ {
			name = fmt.Sprintf("%s%d", baseName, n)
		}
		next[baseName] = n
		c.Name = name
		names[name] = true
	}
}
