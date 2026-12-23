package miniber

import (
	"errors"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"strings"
	"testing"
)

func hostileModule(body string) string { return "M DEFINITIONS ::= BEGIN " + body + " END" }

// Modules whose types or values have no end are an error when they are read: reading them, or
// decoding with them, went on until the memory or the stack of the process ended.
func TestTypesAndValuesWithoutEnd(t *testing.T) {
	cases := []struct{ body, message string }{
		{"B ::= SEQUENCE { b SEQUENCE { COMPONENTS OF B } }", "COMPONENTS OF refers back to the type itself"},
		{"B ::= SEQUENCE { b SEQUENCE OF SEQUENCE { COMPONENTS OF C } } C ::= SEQUENCE { COMPONENTS OF B }", "COMPONENTS OF refers back to the type itself"},
		{"A ::= SEQUENCE { a A DEFAULT {} }", "The DEFAULT of component a holds the component itself"},
		{"A ::= SEQUENCE { a A DEFAULT {}, b A DEFAULT {} }", "The DEFAULT of component a holds the component itself"},
		{"A ::= SEQUENCE { a B DEFAULT {} } B ::= SEQUENCE { b A DEFAULT {} }", "holds the component itself"},
		{"T ::= " + strings.Repeat("INSTANCE OF ", 200000) + "X", "nested more than 100 levels"},
	}
	for _, c := range cases {
		_, err := ParseSchema(hostileModule(c.body))
		var failure *SchemaError
		if !errors.As(err, &failure) || !strings.Contains(failure.Message, c.message) || failure.ModuleName != "M" {
			t.Errorf("%.60s: %v", c.body, err)
		}
	}
}

// A class with something not supported inside it is skipped, as a class that is not understood is.
func TestClassWithAClassInside(t *testing.T) {
	_, err := ParseSchema("M DEFINITIONS ::= BEGIN N ::= CLASS { &a CLASS ::= INTEGER END")
	var failure *SchemaError
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, "has no END") {
		t.Errorf("without END: %v", err)
	}
	schema, err := ParseSchema(hostileModule("N ::= CLASS { &a CLASS { &b INTEGER } } T ::= BOOLEAN"))
	if err != nil || mustType(t, schema, "T") == nil || len(schema.Diagnostics()) != 1 {
		t.Errorf("skipped: %v", err)
	}
}

// The types written inside a type are expanded with it: these have an end.
func TestComponentsOfInsideAnotherType(t *testing.T) {
	schema, err := ParseSchema(hostileModule(
		"B ::= SEQUENCE { b P{B} OPTIONAL } P{T} ::= SEQUENCE { COMPONENTS OF T } " +
			"X ::= SEQUENCE { x B OPTIONAL, COMPONENTS OF Y } " +
			"Y ::= SEQUENCE { y SEQUENCE OF SEQUENCE { COMPONENTS OF Z } } " +
			"Z ::= SEQUENCE { z INTEGER DEFAULT 3, w Y OPTIONAL }"))
	if err != nil {
		t.Fatal(err)
	}
	names := func(components []*Component) string {
		var all []string
		for _, c := range components {
			all = append(all, c.Name)
		}
		return strings.Join(all, " ")
	}
	if got := names(mustType(t, schema, "X").Components); got != "x y" {
		t.Errorf("X: %s", got)
	}
	if got := names(mustType(t, schema, "Y").Components[0].Type.ElementType.Components); got != "z w" {
		t.Errorf("inside Y: %s", got)
	}
}

// A type can be the contents of itself: the value in the value is read for the levels decoding
// reads, and then it is the octets.
func TestTypeThatIsItsOwnContents(t *testing.T) {
	schema, err := ParseSchema(hostileModule("A ::= OCTET STRING (CONTAINING A)"))
	if err != nil {
		t.Fatal(err)
	}
	element, err := schema.FromJSON(`"00"`, "A", 0)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := schema.EncodeElement(element, DER)
	if err != nil {
		t.Fatal(err)
	}
	expected := []byte{0x00}
	for i := 0; i <= maxContainedDepth; i++ {
		expected, _ = Encode(DER, NewOctetString(expected))
	}
	if string(encoded) != string(expected) {
		t.Errorf("from JSON: % X", encoded)
	}
	var value *ValueError
	if _, err := schema.Encode("A", []any{}, DER); !errors.As(err, &value) {
		t.Errorf("a value that is never the octets: %v", err)
	}
	if encoded, err := schema.Encode("A", []byte{7}, DER); err != nil || string(encoded) != "\x04\x01\x07" {
		t.Errorf("the octets: % X, %v", encoded, err)
	}
}

// Nodes decoded with Lazy and given to the schema are read then: inner nodes that are not valid
// stop the decoding, as they do without the option. They were taken as no nodes at all.
func TestLazyNodesGivenToTheSchema(t *testing.T) {
	schema, err := ParseSchema(hostileModule("L ::= SEQUENCE OF INTEGER O ::= SEQUENCE { b BOOLEAN OPTIONAL } E ::= [0] EXPLICIT INTEGER"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		typeName string
		data     []byte
	}{
		{"L", []byte{0x30, 0x02, 0x02, 0x05}},
		{"O", []byte{0x30, 0x03, 0x01, 0x01, 0x05}},
		{"E", []byte{0xA0, 0x02, 0x02, 0x05}},
	}
	for _, c := range cases {
		_, eager := schema.Decode(c.data, c.typeName, RequireDER)
		if eager == nil {
			t.Fatalf("%s: accepted at once", c.typeName)
		}
		nodes := mustDecode(t, c.data, Lazy|RequireDER)
		_, lazy := schema.DecodeNode(nodes.At(0), c.typeName, RequireDER)
		var failure *ParseError
		if !errors.As(lazy, &failure) || failure.Error() != eager.Error() {
			t.Errorf("%s: with Lazy %v, at once %v", c.typeName, lazy, eager)
		}
	}
}

// What a module says is never read as Go in the code written from it: a name can be the text of a
// type, with the strings in it.
func TestGeneratedCodeKeepsTheTextOfTheModuleInItsStrings(t *testing.T) {
	text := "Evil DEFINITIONS ::= BEGIN\n  A{T} ::= SEQUENCE { INTEGER, T }\n" +
		"  B ::= A{ IA5String (\"x`};func init(){panic(`injected`)};type Zz struct{X int `\") }\nEND\n"
	code, err := GenerateGo([]string{text}, GenerateOptions{Package: "evil"})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range code.Files {
		parsed, err := goparser.ParseFile(gotoken.NewFileSet(), file.Name, file.Text, 0)
		if err != nil {
			t.Fatalf("%s: %v", file.Name, err)
		}
		for _, declaration := range parsed.Decls {
			if function, ok := declaration.(*ast.FuncDecl); ok && function.Name.Name == "init" {
				t.Errorf("%s declares func init, which only the module names", file.Name)
			}
		}
		if parsed.Scope.Lookup("Zz") != nil {
			t.Errorf("%s declares Zz, which only the module names", file.Name)
		}
	}
}

func mustType(t *testing.T, schema *Schema, name string) *Type {
	t.Helper()
	found, err := schema.Type(name)
	if err != nil {
		t.Fatal(err)
	}
	return found
}
