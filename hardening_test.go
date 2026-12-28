package miniber

import (
	"errors"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"math/big"
	"strconv"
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

// Data that is not valid inside an ANY is found when the element is encoded again: it is an error
// of the data, as it is when the data are decoded with the checks.
func TestDataNotValidInsideAnAnyIsAnErrorOfTheData(t *testing.T) {
	schema, err := ParseSchema(hostileModule("T ::= SEQUENCE { a ANY } C ::= SEQUENCE { a OCTET STRING (CONTAINING T) }"))
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{
		{0x30, 0x04, 0x03, 0x02, 0x08, 0x00},             // 8 unused bits
		{0x30, 0x02, 0x03, 0x00},                         // no octet of the unused bits
		{0x30, 0x06, 0x23, 0x04, 0x04, 0x02, 0x00, 0x00}, // a segment that is not a BIT STRING
		{0x30, 0x05, 0xA0, 0x03, 0x03, 0x01, 0x09},       // inside an explicit tag
	} {
		notValidInsideAnAny(t, schema, data)
	}
	// A value that is not valid is still an error of the value.
	var value *ValueError
	if _, err := schema.Encode("T", map[string]any{"a": NewBits([]byte{1}, 9)}, DER); !errors.As(err, &value) {
		t.Errorf("a value: %T %v", err, err)
	}
}

// notValidInsideAnAny checks that data decoded as T, not valid inside its ANY, are refused when
// they are encoded again, as an element, a node or the contents of a string.
func notValidInsideAnAny(t *testing.T, schema *Schema, data []byte) {
	t.Helper()
	element, err := schema.Decode(data, "T", 0)
	if err != nil {
		t.Fatalf("% X: %v", data, err)
	}
	for _, rules := range []EncodingRules{BER, DER, CER} {
		_, err := schema.EncodeElement(element, rules)
		var failure *ParseError
		if !errors.As(err, &failure) || !strings.Contains(err.Error(), "(offset ") {
			t.Errorf("% X, %v: %T %v", data, rules, err, err)
		}
	}
	// The node given as a value, and the element inside a value.
	for _, value := range []any{map[string]any{"a": element.Field("a").Node()}, map[string]any{"a": element.Field("a")}} {
		_, err := schema.Encode("T", value, DER)
		var failure *ParseError
		if !errors.As(err, &failure) {
			t.Errorf("% X as a value: %T %v", data, err, err)
		}
		if _, err := schema.Encode("C", map[string]any{"a": value}, DER); !errors.As(err, &failure) {
			t.Errorf("% X as the contents: %T %v", data, err, err)
		}
	}
}

// A string of the data can hold a character XML can't: writing the decoded element is an error of
// the data. For a value that was given it is an error of the value.
func TestCharacterXMLCantHold(t *testing.T) {
	schema, err := ParseSchema(hostileModule("U ::= UTF8String S ::= SEQUENCE { a U }"))
	if err != nil {
		t.Fatal(err)
	}
	const message = "Character U+0001 can't be written in XML."
	var parse *ParseError
	var value *ValueError
	element, err := schema.Decode([]byte{0x0C, 0x01, 0x01}, "U", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.ToXML(element, false); !errors.As(err, &parse) || err.Error() != message {
		t.Errorf("decoded: %T %v", err, err)
	}
	element, err = schema.Decode([]byte{0x30, 0x03, 0x0C, 0x01, 0x01}, "S", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.ToXML(element, true); !errors.As(err, &parse) || err.Error() != message {
		t.Errorf("decoded, inside: %T %v", err, err)
	}
	// Read from JSON: the text is data too.
	element, err = schema.FromJSON(`"\u0001"`, "U", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.ToXML(element, false); !errors.As(err, &parse) || err.Error() != message {
		t.Errorf("from JSON: %T %v", err, err)
	}
	element, err = schema.ElementOf("U", "\u0001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.ToXML(element, false); !errors.As(err, &value) || err.Error() != message {
		t.Errorf("given: %T %v", err, err)
	}
	if _, err := NewCodec[string](schema, "U").ToXML("\u0001", false); !errors.As(err, &value) || err.Error() != message {
		t.Errorf("given to the Codec: %T %v", err, err)
	}
}

// The methods of a node accept no node: what a search that finds nothing gives.
func TestMethodsOfNoNode(t *testing.T) {
	var none *Node
	if nodes, ok := none.TryParseSubNodes(0); ok || nodes != nil {
		t.Error("TryParseSubNodes")
	}
	if none.String() != "no node" {
		t.Errorf("String: %s", none.String())
	}
	if none.TagNumber() != 0 || none.Class() != ClassUniversal || none.Tag() != (Tag{}) || none.ContentType() != Primitive ||
		none.IsConstructed() || none.Offset() != 0 || none.Length() != 0 || none.IndefiniteLength() ||
		none.IdentifierOctets() != nil || none.LengthOctets() != nil || none.Contents() != nil || none.Err() != nil ||
		none.Nodes() != nil {
		t.Error("what a node says about itself")
	}
	if nodes, err := none.ReadNodes(); nodes != nil || err != nil {
		t.Error("ReadNodes")
	}
	var value *ValueError
	if _, err := none.Encode(DER); !errors.As(err, &value) {
		t.Errorf("Encode: %v", err)
	}
	for name, built := range map[string]*Node{
		"Implicit": none.Implicit(ContextTag(0)), "Explicit": none.Explicit(ContextTag(0)),
		"WithContents": none.WithContents([]byte{1}), "WithNodes": none.WithNodes(NewNull()),
	} {
		if built == nil || !errors.As(built.Err(), &value) {
			t.Errorf("%s: %v", name, built)
		}
	}
	if _, err := none.ReadInteger(); !errors.As(err, &value) {
		t.Errorf("ReadInteger: %v", err)
	}
	if _, err := none.ReadUTCTime(); !errors.As(err, &value) {
		t.Errorf("ReadUTCTime: %v", err)
	}
}

// A message quotes the first characters of a text of the data, not megabytes of it.
func TestMessagesQuoteTheStartOfTheData(t *testing.T) {
	schema, err := ParseSchema(hostileModule("T ::= SEQUENCE { a INTEGER } E ::= ENUMERATED { one } B ::= BIT STRING { read(0) } " +
		"C ::= CHOICE { a NULL } O ::= OBJECT IDENTIFIER"))
	if err != nil {
		t.Fatal(err)
	}
	integersAreQuotedShort(t, schema)
	namesAreQuotedShort(t, schema)
}

// integersAreQuotedShort checks the messages for an INTEGER that doesn't fit the type of a field.
func integersAreQuotedShort(t *testing.T, schema *Schema) {
	t.Helper()
	type small struct {
		A int64 `miniber:"a"`
	}
	type unsigned struct {
		A uint8 `miniber:"a"`
	}
	codec := NewCodec[small](schema, "T")
	var parse *ParseError
	// Megabytes of INTEGER: the message is short, and takes no time to write.
	huge := NewSequence(NewNode(TagInteger, append([]byte{0x01}, make([]byte, 4<<20)...)))
	data, err := Encode(DER, huge)
	if err != nil {
		t.Fatal(err)
	}
	_, err = codec.Decode(data, 0)
	if !errors.As(err, &parse) || err.Error() != "T.a: an INTEGER of 4194305 octets is out of the range of its type, and doesn't fit int64." {
		t.Errorf("megabytes: %.200v", err)
	}
	digits := strings.Repeat("1234567890", 10)
	number, _ := new(big.Int).SetString(digits, 10)
	data, err = Encode(DER, NewSequence(NewInteger(number)))
	if err != nil {
		t.Fatal(err)
	}
	want := "T.a: " + digits[:64] + "... is out of the range of its type, and doesn't fit int64."
	if _, err = codec.Decode(data, 0); !errors.As(err, &parse) || err.Error() != want {
		t.Errorf("100 digits: %v", err)
	}
	if _, err = NewCodec[unsigned](schema, "T").Decode(data, 0); !errors.As(err, &parse) || !strings.Contains(err.Error(), digits[:64]+"... is out") {
		t.Errorf("100 digits, unsigned: %v", err)
	}
	if _, err = NewCodec[unsigned](schema, "T").Decode([]byte{0x30, 0x04, 0x02, 0x02, 0x01, 0x00}, 0); !errors.As(err, &parse) ||
		err.Error() != "T.a: 256 is out of the range of its type, and doesn't fit uint8." {
		t.Errorf("256: %v", err)
	}
}

// namesAreQuotedShort checks the messages for long names and values read from JSON and XML, or given.
func namesAreQuotedShort(t *testing.T, schema *Schema) {
	t.Helper()
	var parse *ParseError
	// Names and values read from JSON and XML.
	long := strings.Repeat("x", 100_000)
	short := strings.Repeat("x", 64) + "..."
	for _, c := range []struct{ typeName, json, xml string }{
		{"E", `"` + long + `"`, "<E><" + long + "/></E>"},
		{"B", `["` + long + `"]`, "<B><" + long + "/></B>"},
		{"C", `{"` + long + `":null}`, "<C><" + long + "/></C>"},
		{"T", `{"` + long + `":1}`, "<T><" + long + "/></T>"},
		{"O", `"1.2.` + strings.Repeat("9", 100_000) + `x"`, "<O>1.2." + strings.Repeat("9", 100_000) + "x</O>"},
	} {
		for _, read := range []func() (*Element, error){
			func() (*Element, error) { return schema.FromJSON(c.json, c.typeName, 0) },
			func() (*Element, error) { return schema.FromXML(c.xml, c.typeName, 0) },
		} {
			_, err := read()
			if !errors.As(err, &parse) || len(err.Error()) > 300 {
				t.Errorf("%s: %T %.300v", c.typeName, err, err)
			}
		}
	}
	var value *ValueError
	if _, err := schema.Encode("E", long, DER); !errors.As(err, &value) || err.Error() != "E: "+short+" is not a named number of ENUMERATED { one(0) }." {
		t.Errorf("a name given: %.300v", err)
	}
	if _, err := schema.Encode("O", "1.2."+long, DER); !errors.As(err, &value) || err.Error() != `O: Invalid OBJECT IDENTIFIER "1.2.`+short[:60]+`...".` {
		t.Errorf("an OBJECT IDENTIFIER given: %.300v", err)
	}
}

// XML that an XML reader refuses: an XML declaration that is not what the text starts with, and
// "]]>" in the text.
func TestXMLThatIsNotXML(t *testing.T) {
	schema, err := ParseSchema(hostileModule("S ::= UTF8String Q ::= SEQUENCE { a S }"))
	if err != nil {
		t.Fatal(err)
	}
	const declaration = `<?xml version="1.0"?>`
	for _, c := range []struct{ typeName, xml, want string }{
		{"S", " " + declaration + "<S>a</S>", "an XML declaration is only allowed at the start of the text (line 1, position 2)"},
		{"S", "<!-- a -->" + declaration + "<S>a</S>", "an XML declaration is only allowed at the start"},
		{"S", declaration + declaration + "<S>a</S>", "an XML declaration is only allowed at the start"},
		{"S", "<S>a" + declaration + "</S>", "an XML declaration is only allowed at the start of the text (line 1, position 5)"},
		{"Q", "<Q>" + declaration + "<a>b</a></Q>", "an XML declaration is only allowed at the start"},
		{"S", "<S>a</S>" + declaration, "an XML declaration is only allowed at the start"},
		{"S", "<S>a<?xml?></S>", "an XML declaration is only allowed at the start"},
		{"S", `<?XML version="1.0"?><S>a</S>`, "an XML declaration is only allowed at the start"},
		{"S", "<S><?Xml a?>a</S>", "an XML declaration is only allowed at the start"},
		{"S", "<S>a]]>b</S>", `"]]>" is not allowed in text (line 1, position 5)`},
		{"S", "<S>]]></S>", `"]]>" is not allowed in text`},
		{"Q", "<Q> ]]> <a>b</a></Q>", `"]]>" is not allowed in text`},
		{"S", "<S><![CDATA[a]]>]]></S>", `"]]>" is not allowed in text`},
	} {
		_, err := schema.FromXML(c.xml, c.typeName, 0)
		var failure *ParseError
		if !errors.As(err, &failure) || !strings.HasPrefix(err.Error(), "Invalid XML: ") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.xml, err)
		}
	}
	// What is still read: the declaration at the start, other instructions anywhere, "]]" and ">"
	// that are not the three characters together.
	for xml, want := range map[string]string{
		declaration + "\n<S>a</S>":             "a",
		"<?xml-stylesheet a?><S>a<?xmlx?></S>": "a",
		`<?xml-stylesheet href="a"?><S>a</S>`:  "a",
		`<?pi version="9"?><S>a</S>`:           "a",
		" <?x ml?><S>a<?xm?><?xmll b?></S>":    "a",
		"<S>a]] >b]>c]]&gt;d</S>":              "a]] >b]>c]]>d",
		"<S><![CDATA[a]]]]><![CDATA[>b]]></S>": "a]]>b",
		"<S>]]<!-- -->></S>":                   "]]>",
	} {
		element, err := schema.FromXML(xml, "S", 0)
		if err != nil {
			t.Errorf("%s: %v", xml, err)
			continue
		}
		if text, _ := element.Text(); text != want {
			t.Errorf("%s: %q", xml, text)
		}
		// And what is written for it is read.
		written, err := schema.ToXML(element, false)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := schema.FromXML(written, "S", 0); err != nil || again.Value() != want {
			t.Errorf("%s: written %s: %v", xml, written, err)
		}
	}
}

// A type that is a list of itself has no alias in Go: it is written as a type of its own.
func TestGeneratedGoForAListOfItself(t *testing.T) {
	code, err := GenerateGo([]string{hostileModule("T ::= SEQUENCE OF T F ::= SET OF SEQUENCE OF F A ::= SEQUENCE OF B B ::= SET OF A " +
		"V ::= W W ::= SEQUENCE OF V L{X} ::= SEQUENCE OF X P ::= L{P} Q ::= SEQUENCE OF U U ::= SEQUENCE OF U N ::= SEQUENCE OF INTEGER")},
		GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	text := code.Files[1].Text
	for _, want := range []string{
		"type T []T\n", "type F [][]F\n", "type A []B\n", "type B []A\n", "type V = W\n", "type W []V\n", "type P []P\n",
		// Lists of something else are aliases, as they were.
		"type Q = []U\n", "type U []U\n", "type N = []*big.Int\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in:\n%s", want, text)
		}
	}
}

// modulesInCode gives the texts of the modules that generated code holds, as Go reads them.
func modulesInCode(t *testing.T, code *GeneratedCode) []string {
	t.Helper()
	parsed, err := goparser.ParseFile(gotoken.NewFileSet(), code.Files[0].Name, code.Files[0].Text, 0)
	if err != nil {
		t.Fatal(err)
	}
	var value func(expression ast.Expr) string
	value = func(expression ast.Expr) string {
		switch e := expression.(type) {
		case *ast.BinaryExpr:
			return value(e.X) + value(e.Y)
		case *ast.BasicLit:
			text, err := strconv.Unquote(e.Value)
			if err != nil {
				t.Fatal(err)
			}
			return text
		}
		t.Fatalf("not a string: %T", expression)
		return ""
	}
	var texts []string
	ast.Inspect(parsed, func(node ast.Node) bool {
		if spec, ok := node.(*ast.ValueSpec); ok && spec.Names[0].Name == "asn1Modules" {
			for _, element := range spec.Values[0].(*ast.CompositeLit).Elts {
				texts = append(texts, value(element))
			}
		}
		return true
	})
	return texts
}

// The modules in generated code are read as the modules the code was written from, whatever is in
// them: a carriage return alone doesn't end a comment, and Go takes those of its raw strings out.
func TestModulesInGeneratedCodeAreReadTheSame(t *testing.T) {
	for _, c := range []struct{ text, held string }{
		// The comment goes on to the line feed: T is defined once.
		{"M DEFINITIONS ::= BEGIN -- a\rT ::= INTEGER\n T ::= BOOLEAN END", "M DEFINITIONS ::= BEGIN -- a\rT ::= INTEGER\n T ::= BOOLEAN END"},
		// Line ends of two characters are one line feed, where it is the same.
		{"M DEFINITIONS ::= BEGIN\r\n  T ::= BOOLEAN -- a `b`\r\nEND\r\n", "M DEFINITIONS ::= BEGIN\n  T ::= BOOLEAN -- a `b`\nEND\n"},
		// In a string it is not.
		{"M DEFINITIONS ::= BEGIN\r\n T ::= SEQUENCE { a UTF8String DEFAULT \"a\r\nb\rc\" } END", "M DEFINITIONS ::= BEGIN\r\n T ::= SEQUENCE { a UTF8String DEFAULT \"a\r\nb\rc\" } END"},
		// What Go doesn't take in its source, and what is not valid UTF-8, read as U+FFFD.
		{"M DEFINITIONS ::= BEGIN -- \xff\x00\ufeff\n T ::= SEQUENCE { a UTF8String DEFAULT \"\x00\ufeff\xff\u2028\" } END",
			"M DEFINITIONS ::= BEGIN -- \ufffd\x00\ufeff\n T ::= SEQUENCE { a UTF8String DEFAULT \"\x00\ufeff\ufffd\u2028\" } END"},
		{"M DEFINITIONS ::= BEGIN /* \r */ T ::= BIT STRING { a(0) } v T ::= '1\r0'B END", "M DEFINITIONS ::= BEGIN /* \r */ T ::= BIT STRING { a(0) } v T ::= '1\r0'B END"},
	} {
		if _, err := ParseSchema(c.text); err != nil {
			t.Fatalf("%q: %v", c.text, err)
		}
		code, err := GenerateGo([]string{c.text}, GenerateOptions{})
		if err != nil {
			t.Errorf("%q: %T %v", c.text, err, err)
			continue
		}
		held := modulesInCode(t, code)
		if len(held) != 1 || held[0] != c.held {
			t.Errorf("%q is held as %q", c.text, held)
			continue
		}
		if !sameTokens(c.text, held[0]) {
			t.Errorf("%q is not read as %q", held[0], c.text)
		}
		for _, file := range code.Files {
			if _, err := goparser.ParseFile(gotoken.NewFileSet(), file.Name, file.Text, goparser.ParseComments); err != nil {
				t.Errorf("%q: %v", c.text, err)
			}
		}
	}
}

// The errors of GenerateGo for what the modules say are *SchemaError, as those of ParseSchema.
func TestGenerateGoGivesErrorsOfTheModules(t *testing.T) {
	for _, text := range []string{
		"M DEFINITIONS ::= BEGIN T ::= END",
		"\xff DEFINITIONS ::= BEGIN T ::= BOOLEAN END",
		"M DEFINITIONS ::= BEGIN T\xff ::= BOOLEAN END",
		"M DEFINITIONS ::= BEGIN T ::= BOOLEAN /* \xff END",
	} {
		_, parsing := ParseSchema(text)
		_, err := GenerateGo([]string{text}, GenerateOptions{})
		var failure *SchemaError
		if !errors.As(err, &failure) || parsing == nil || parsing.Error() != err.Error() {
			t.Errorf("%q: %T %v; ParseSchema: %v", text, err, err, parsing)
		}
	}
}

// Go passes over the files whose names start with "_" or ".": a module whose name doesn't start
// with a letter of ASCII still has a file that counts.
func TestNamesOfGeneratedFiles(t *testing.T) {
	for module, want := range map[string]string{
		"Shop": "shop_asn1.go", "PKIX1Explicit-2009": "pkix1explicit_2009_asn1.go", "Ünï": "n__asn1.go", "Ωμέγα": "module_asn1.go",
		"É-Shop": "shop_asn1.go", "X509": "x509_asn1.go",
	} {
		if got := fileNameOf(module); got != want {
			t.Errorf("%s: %s", module, got)
		}
	}
	var texts []string
	for _, module := range []string{"Ünï", "Ωμέγα", "Δέλτα", "Module", "Schema", "Én", "Ôn"} {
		texts = append(texts, module+" DEFINITIONS ::= BEGIN T ::= BOOLEAN END")
	}
	code, err := GenerateGo(texts, GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var names []string
	for _, file := range code.Files {
		names = append(names, file.Name)
		if seen[file.Name] || strings.HasPrefix(file.Name, "_") || strings.HasPrefix(file.Name, ".") || !strings.HasSuffix(file.Name, "_asn1.go") {
			t.Errorf("the name %s", file.Name)
		}
		seen[file.Name] = true
	}
	if got := strings.Join(names, " "); got != "schema_asn1.go n__asn1.go module_asn1.go module2_asn1.go module3_asn1.go schema2_asn1.go n_asn1.go n2_asn1.go" {
		t.Errorf("the names: %s", got)
	}
}

// FuzzGenerateGo: whatever the text, GenerateGo gives code or a *SchemaError, and the code is Go.
func FuzzGenerateGo(f *testing.F) {
	for _, text := range seedModules(f) {
		if len(text) < 4000 {
			f.Add(text)
		}
	}
	f.Add(hostileModule("T ::= SEQUENCE OF T F ::= SET OF SEQUENCE OF F -- a\rb\n A{X} ::= SEQUENCE { INTEGER, X } B ::= A{ IA5String (\"`\") }"))
	f.Fuzz(func(t *testing.T, text string) {
		code, err := GenerateGo([]string{text}, GenerateOptions{})
		if err != nil {
			var failure *SchemaError
			if !errors.As(err, &failure) {
				t.Fatalf("an error of another kind: %v", err)
			}
			if _, parsing := ParseSchema(text); parsing == nil {
				t.Fatalf("an error for a module that is read: %v", err)
			}
			return
		}
		if held := modulesInCode(t, code); len(held) != 1 || !sameTokens(held[0], text) {
			t.Fatalf("the module is held as %q", held)
		}
		seen := map[string]bool{}
		for _, file := range code.Files {
			if seen[file.Name] || strings.HasPrefix(file.Name, "_") || strings.HasPrefix(file.Name, ".") {
				t.Fatalf("the name %s", file.Name)
			}
			seen[file.Name] = true
		}
	})
}

// Decoding without the checks takes strings that building refuses. Encoding the element again
// says so with the error of data: the value is not one the caller gave. Found by FuzzSchemaDecode.
func TestElementThatCantBeEncodedAgain(t *testing.T) {
	schema, err := ParseSchema(hostileModule("P ::= PrintableString S ::= SEQUENCE { a SEQUENCE OF CHOICE { p P, i INTEGER } }"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		typeName string
		data     []byte
	}{
		{"P", []byte{0x13, 0x01, 0x21}},
		{"P", []byte{0x13, 0x01, 0x00}},
		{"S", []byte{0x30, 0x0A, 0x30, 0x08, 0x02, 0x01, 0x05, 0x13, 0x03, 0x41, 0x21, 0x42}},
	} {
		element, err := schema.Decode(c.data, c.typeName, 0)
		if err != nil {
			t.Fatalf("% X: %v", c.data, err)
		}
		for _, rules := range []EncodingRules{BER, DER, CER} {
			_, err := schema.EncodeElement(element, rules)
			var failure *ParseError
			if !errors.As(err, &failure) || !strings.Contains(err.Error(), "is not allowed in PrintableString.") {
				t.Errorf("% X, %v: %T %v", c.data, rules, err, err)
			}
		}
		if _, err := schema.Decode(c.data, c.typeName, RequireDER); !isParseError(err) {
			t.Errorf("% X with the checks: %v", c.data, err)
		}
	}
	// The same string given as a value is an error of the value.
	var value *ValueError
	if _, err := schema.Encode("P", "!", DER); !errors.As(err, &value) || err.Error() != "P: Character '!' (U+0021) is not allowed in PrintableString." {
		t.Errorf("a value: %T %v", err, err)
	}
}

// The XML declaration is read, not passed over: the version, which is 1.0, then the encoding and
// standalone, each once and in this order.
func TestXMLDeclaration(t *testing.T) {
	schema, err := ParseSchema(hostileModule("S ::= UTF8String"))
	if err != nil {
		t.Fatal(err)
	}
	for _, declaration := range []string{
		`<?xml version="1.0"?>`,
		`<?xml version='1.0'?>`,
		`<?xml  version = "1.0" ?>`,
		"<?xml\tversion=\"1.0\"\n?>",
		`<?xml version="1.0" encoding="UTF-8"?>`,
		`<?xml version="1.0" encoding='utf-16'?>`,
		`<?xml version="1.0" encoding=""?>`,
		`<?xml version="1.0" encoding="no-such-encoding"?>`,
		`<?xml version="1.0" encoding="ISO-8859-1" ?>`,
		`<?xml version="1.0" standalone="yes"?>`,
		`<?xml version="1.0" standalone='no'?>`,
		`<?xml version='1.0' encoding='UTF-8' standalone='yes'?>`,
		"<?xml version=\"1.0\"\r\n encoding = \"UTF-8\"\tstandalone = \"no\" ?>",
	} {
		element, err := schema.FromXML(declaration+"<S>a</S>", "S", 0)
		if err != nil {
			t.Errorf("%s: %v", declaration, err)
			continue
		}
		if text, _ := element.Text(); text != "a" {
			t.Errorf("%s: got %q", declaration, text)
		}
	}
	for declaration, want := range map[string]string{
		`<?xml version="1.1"?>`:                                 "the version of XML must be 1.0 (line 1, position 16)",
		`<?xml version="2.0"?>`:                                 "the version of XML must be 1.0",
		`<?xml version="1.00"?>`:                                "the version of XML must be 1.0",
		`<?xml version=""?>`:                                    "the version of XML must be 1.0",
		`<?xml?>`:                                               "the XML declaration has no version (line 1, position 6)",
		`<?xml ?>`:                                              "the XML declaration has no version (line 1, position 7)",
		`<?xml encoding="UTF-8"?>`:                              "version expected in the XML declaration (line 1, position 7)",
		`<?xml standalone="yes"?>`:                              "version expected in the XML declaration",
		`<?xml version="1.0" standalone="maybe"?>`:              "standalone must be yes or no (line 1, position 33)",
		`<?xml version="1.0" standalone="YES"?>`:                "standalone must be yes or no",
		`<?xml version="1.0" standalone="yes" encoding="a"?>`:   `"?>" expected in the XML declaration (line 1, position 38)`,
		`<?xml version="1.0" foo="bar"?>`:                       `encoding, standalone or "?>" expected in the XML declaration (line 1, position 21)`,
		`<?xml foo="bar" version="1.0"?>`:                       "version expected in the XML declaration",
		`<?xml version="1.0" version="1.0"?>`:                   `encoding, standalone or "?>" expected in the XML declaration`,
		`<?xml version="1.0" encoding="a" encoding="a"?>`:       `standalone or "?>" expected in the XML declaration`,
		`<?xml version="1.0" standalone="no" standalone="no"?>`: `"?>" expected in the XML declaration`,
		`<?xml version="1.0" versions="1.0"?>`:                  `encoding, standalone or "?>" expected in the XML declaration`,
		`<?xml version="1.0"encoding="UTF-8"?>`:                 "white space expected in the XML declaration (line 1, position 20)",
		`<?xml version="1.0" encoding="UTF-8"standalone="no"?>`: "white space expected in the XML declaration",
		`<?xml version=1.0?>`:                                   "a value in quotes expected in the XML declaration (line 1, position 15)",
		`<?xml version="1.0'?>`:                                 "a value of the XML declaration is not closed (line 1, position 15)",
		`<?xml version='1.0"?>`:                                 "a value of the XML declaration is not closed",
		`<?xml version="1.0?>`:                                  "a value of the XML declaration is not closed",
		`<?xml version?>`:                                       `"=" expected in the XML declaration (line 1, position 14)`,
		`<?xml version "1.0"?>`:                                 `"=" expected in the XML declaration`,
		`<?xml version="1.0" garbage?>`:                         `encoding, standalone or "?>" expected in the XML declaration (line 1, position 21)`,
		`<?xml version="1.0" ?`:                                 `encoding, standalone or "?>" expected in the XML declaration`,
		`<?xml version="1.0"`:                                   "white space expected in the XML declaration",
		`<?xml version="1.0" >`:                                 `encoding, standalone or "?>" expected in the XML declaration`,
		`<?XML version="1.0"?>`:                                 "an XML declaration is only allowed at the start of the text",
		`<?Xml version="1.0"?>`:                                 "an XML declaration is only allowed at the start of the text",
	} {
		_, err := schema.FromXML(declaration+"<S>a</S>", "S", 0)
		var failure *ParseError
		if !errors.As(err, &failure) || !strings.HasPrefix(err.Error(), "Invalid XML: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", declaration, err, want)
		}
	}
	// A text that ends in the declaration.
	for _, text := range []string{"<?xml", "<?xml ", `<?xml version="1.0"`, `<?xml version="1.0" `} {
		_, err := schema.FromXML(text, "S", 0)
		if !isParseError(err) || !strings.HasPrefix(err.Error(), "Invalid XML: XML declaration not closed (line 1, position ") {
			t.Errorf("%s: got %v", text, err)
		}
	}
}

// A type without components, or with none that has a name, is a Go type without fields.
func TestGeneratedGoForTypesWithoutFields(t *testing.T) {
	code, err := GenerateGo([]string{hostileModule("E ::= SEQUENCE {} S ::= SET {} C ::= CHOICE { BOOLEAN } " +
		"W ::= SEQUENCE { e SEQUENCE {}, c CHOICE { INTEGER } }")}, GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	text := code.Files[1].Text
	for _, want := range []string{
		"type E struct{}\n", "type S struct{}\n", "type C struct{}\n", "type WE struct{}\n", "type WC struct{}\n",
		"type W struct {\n\tE WE `miniber:\"e\"`\n\tC WC `miniber:\"c\"`\n}\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in:\n%s", want, text)
		}
	}
	warnings := strings.Join(code.Warnings, "\n")
	for _, want := range []string{"M.C: an alternative without a name is not generated.", "M.WC: an alternative without a name is not generated."} {
		if !strings.Contains(warnings, want) {
			t.Errorf("%q is not in the warnings: %s", want, warnings)
		}
	}
}

// parserCases are bodies of a module, with what reading them gives: the error, and the
// diagnostics with " | " between them.
var parserCases = []struct {
	name, body, failure, diagnostics string
}{
	{"exports not closed", "EXPORTS A",
		"Expected \";\" at the end of EXPORTS. (module M, line 1, column 35)",
		""},
	{"assigned identifier by name", "IMPORTS A FROM N n-id; T ::= INTEGER",
		"",
		"Module N is not given: types imported from it can't be resolved."},
	{"parameters not understood", "T{X Y} ::= INTEGER U ::= BOOLEAN",
		"",
		"Parameterized assignment T is not supported: skipped. | Information object (set) INTEGER is not supported: skipped."},
	{"parameters not closed", "T{X",
		"Module M has no END. (module M, line 1, column 32)",
		""},
	{"parameter given twice", "P{X, X} ::= X U ::= BOOLEAN",
		"",
		"Parameterized assignment P is not supported: skipped. | Information object (set) X is not supported: skipped."},
	{"parameter without a governor", "P{:x} ::= INTEGER U ::= BOOLEAN",
		"",
		"Parameterized assignment P is not supported: skipped. | Information object (set) INTEGER is not supported: skipped."},
	{"parameter with a governor of more words", "P{INTEGER (0..5):max} ::= INTEGER (0..max) U ::= P{3}",
		"",
		""},
	{"parameter with nested braces", "P{A{B}:x} ::= INTEGER U ::= BOOLEAN",
		"",
		""},
	{"macro", "OPERATION MACRO ::= BEGIN x y END T ::= INTEGER",
		"",
		"MACRO OPERATION is not supported: skipped."},
	{"macro without END", "OPERATION MACRO ::= BEGIN x y",
		"Module M has no END. (module M, line 1, column 58)",
		""},
	{"no assignment", "T U V",
		"Expected \"::=\" after \"T\", found \"U\". (module M, line 1, column 27)",
		""},
	{"parameterized value set", "S{INTEGER:max} INTEGER ::= { 1..max } T ::= S{5}",
		"",
		""},
	{"parameterized value set twice", "S{INTEGER:max} INTEGER ::= { 1..max } S{INTEGER:max} INTEGER ::= { 1..max }",
		"S is defined twice. (module M, line 1, column 63)",
		""},
	{"parameterized type twice", "P{X} ::= X P{X} ::= X",
		"P is defined twice. (module M, line 1, column 36)",
		""},
	{"parameterized type not understood", "P{X} ::= SEQUENCE { a } T ::= INTEGER",
		"",
		""},
	{"parameterized class", "C{T} ::= CLASS { &v T } S C{INTEGER} ::= { { &v 1 } }",
		"",
		""},
	{"parameterized class twice", "C{T} ::= CLASS { &v T } C{T} ::= CLASS { &v T }",
		"C is defined twice. (module M, line 1, column 49)",
		""},
	{"parameterized class not understood", "C{T} ::= CLASS { &v } U ::= BOOLEAN",
		"",
		""},
	{"object set of a class of another module", "S N.C ::= { a } T ::= INTEGER",
		"",
		"Module N is not given: N.C can't be resolved. | Information object (set) S is not supported: skipped."},
	{"object set without braces", "C ::= CLASS { &id INTEGER } S C ::= 5 T ::= INTEGER",
		"",
		"Information object (set) S is not supported: skipped."},
	{"object set twice", "C ::= CLASS { &id INTEGER } S C ::= { } S C ::= { }",
		"S is defined twice. (module M, line 1, column 65)",
		""},
	{"class twice", "C ::= CLASS { &id INTEGER } C ::= CLASS { &id INTEGER }",
		"C is defined twice. (module M, line 1, column 53)",
		""},
	{"parameterized value not understood", "v{X Y} INTEGER ::= 1 T ::= INTEGER",
		"",
		"Parameterized assignment v is not supported: skipped."},
	{"value twice", "v INTEGER ::= 1 v INTEGER ::= 2",
		"Value v is defined twice. (module M, line 1, column 41)",
		""},
	{"value set field of the type of a field", "C ::= CLASS { &Type, &Values &Type OPTIONAL, &value &Type OPTIONAL }",
		"",
		""},
	{"word of a syntax in small letters", "C ::= CLASS { &id INTEGER } WITH SYNTAX { id &id } T ::= INTEGER",
		"",
		"Information object class C is not supported (A word of a WITH SYNTAX is in capital letters, found \"id\". (module M, line 1, column 67)): skipped."},
	{"comma in a syntax", "C ::= CLASS { &id INTEGER, &n INTEGER } WITH SYNTAX { ID &id , N &n } o C ::= { ID 1 , N 2 }",
		"",
		""},
	{"symbol in a syntax", "C ::= CLASS { &id INTEGER } WITH SYNTAX { ID ; &id } T ::= INTEGER",
		"",
		"Information object class C is not supported (Unexpected \";\" in a WITH SYNTAX. (module M, line 1, column 70)): skipped."},
	{"empty syntax", "C ::= CLASS { &id INTEGER } WITH SYNTAX { } T ::= INTEGER",
		"",
		"Information object class C is not supported (An empty WITH SYNTAX or optional group. (module M, line 1, column 67)): skipped."},
	{"syntax not closed", "C ::= CLASS { &id INTEGER } WITH SYNTAX { ID &id",
		"Module M has no END. (module M, line 1, column 77)",
		""},
	{"field twice", "C ::= CLASS { &id INTEGER, &id INTEGER } T ::= INTEGER",
		"",
		"Information object class C is not supported (Field &id is defined twice. (module M, line 1, column 64)): skipped."},
	{"syntax with a field that is not there", "C ::= CLASS { &id INTEGER } WITH SYNTAX { ID &other } T ::= INTEGER",
		"",
		"Information object class C is not supported (WITH SYNTAX names &other, which is not a field of the class. (module M, line 1, column 25)): skipped."},
	{"class given for a parameter",
		"C ::= CLASS { &id INTEGER UNIQUE, &Type } o C ::= { &id 1, &Type BOOLEAN } " +
			"P{KIND, KIND:Set, KIND:one} ::= SEQUENCE { id KIND.&id({Set}), value KIND.&Type({Set}{@id}) } " +
			"T ::= P{C, {o}, o} U ::= P{M.C, {o}, {&id 2, &Type NULL}}",
		"",
		""},
	{"object set for a parameter without braces",
		"C ::= CLASS { &id INTEGER UNIQUE } o C ::= { &id 1 } P{KIND, KIND:Set} ::= SEQUENCE { id KIND.&id({Set}) } T ::= P{C, o}",
		"",
		"Parameterized type P{...} is not supported (Expected an object set in braces for Set, found \"o\". (module M, line 1, column 143)): its values are kept as plain nodes."},
	{"more arguments than parameters", "P{X} ::= X T ::= P{INTEGER, BOOLEAN}",
		"",
		"Parameterized type P{...} is not supported (Expected 1 parameter(s), found more. (module M, line 1, column 51)): its values are kept as plain nodes."},
	{"value set for a parameter", "P{INTEGER:Set} ::= INTEGER (Set) T ::= P{{1 | 2}} U ::= P{5}",
		"",
		"Parameterized type P{...} is not supported (Expected a set of values in braces for Set, found \"5\". (module M, line 1, column 83)): its values are kept as plain nodes."},
	{"tag number by name", "n INTEGER ::= 3 T ::= [n] INTEGER",
		"",
		""},
	{"tag number not defined", "T ::= [n] INTEGER",
		"Tag number n must be an INTEGER value defined before it. (module M, line 1, column 32)",
		""},
	{"tag number not a number", "T ::= [(] INTEGER",
		"Expected a tag number, found \"(\". (module M, line 1, column 32)",
		""},
	{"tag classes", "T ::= SEQUENCE { a [UNIVERSAL 30] INTEGER, b [APPLICATION 1] INTEGER, c [PRIVATE 2] INTEGER }",
		"",
		""},
	{"other types", "T ::= SEQUENCE { a EXTERNAL, b OID-IRI, c RELATIVE-OID-IRI, d EMBEDDED PDV, e CHARACTER STRING }",
		"",
		""},
	{"instance of a type", "T ::= INSTANCE OF INTEGER",
		"INSTANCE OF needs an information object class: INTEGER is a type. (module M, line 1, column 31)",
		""},
	{"named number without a number", "T ::= INTEGER { a }",
		"Expected \"(\" and a number after \"a\". (module M, line 1, column 43)",
		""},
	{"value of another module", "v INTEGER ::= N.x",
		"",
		""},
	{"value of a choice", "C ::= CHOICE { a INTEGER } v C ::= a : 5",
		"",
		""},
	{"value given for a parameter", "P{INTEGER:max} ::= INTEGER (0..max) T ::= SEQUENCE { a P{5} DEFAULT 1 }",
		"",
		""},
	{"assignment on the same line after one not understood", "A{X Y} ::= INTEGER b INTEGER ::= 1 C ::= BOOLEAN",
		"",
		"Parameterized assignment A is not supported: skipped."},
	{"brace before an assignment not understood", "A{X Y} ::= INTEGER } ::= 5",
		"Expected an assignment, found \"}\". (module M, line 1, column 44)",
		""},
	{"not a type", "T ::= 5",
		"Expected a type, found \"5\". (module M, line 1, column 31)",
		""},
	{"not a type by name", "T ::= t",
		"Expected a type, found \"t\". (module M, line 1, column 31)",
		""},
	{"selection type", "C ::= CHOICE { a INTEGER, b BOOLEAN } T ::= a < C",
		"",
		""},
	{"extension group with a version", "T ::= SEQUENCE { a INTEGER, ..., [[ 2: b INTEGER, c BOOLEAN ]], ... ! 1, d NULL }",
		"",
		""},
	{"enumeration with an extension", "T ::= ENUMERATED { a, b(5), ... ! 1, c }",
		"",
		""},
	{"object identifier with names", "v OBJECT IDENTIFIER ::= { iso(1) member-body(2) n(n2) 5 } n2 INTEGER ::= 3",
		"",
		""},
	{"components without names", "T ::= SEQUENCE { INTEGER, BOOLEAN, N.Other, BOOLEAN, boolean2 NULL }",
		"",
		"Module N is not given: N.Other can't be resolved."},
	{"binary string not closed", "v BIT STRING ::= '0101",
		"Binary or hexadecimal string not closed. (line 1, column 42)",
		""},
	{"binary string not valid", "v BIT STRING ::= '0102'B",
		"Invalid binary or hexadecimal string. (line 1, column 42)",
		""},
	{"string not closed", `v UTF8String ::= "abc`,
		"String not closed. (line 1, column 42)",
		""},
	{"comment not closed", "T ::= INTEGER /* a /* b */",
		"Comment not closed. (line 1, column 39)",
		""},
	{"object for a parameter",
		"C ::= CLASS { &id INTEGER UNIQUE } o C ::= { &id 1 } P{C:one} ::= SEQUENCE { id C.&id({one}) } " +
			"Q{C:two} ::= P{two} T ::= Q{o} U ::= P{{&id 2}}",
		"",
		""},
	{"parameter of a kind that is not supported", "P{N.C:x} ::= INTEGER T ::= P{5}",
		"",
		""},
	{"table constraint with components",
		"C ::= CLASS { &id INTEGER UNIQUE, &Type } Set C ::= { { &id 1, &Type BOOLEAN } } " +
			"T ::= SEQUENCE { id C.&id({Set}), inner SEQUENCE { value C.&Type({Set}{@.id, @..id}) } }",
		"",
		""},
	{"comments", "T ::= INTEGER -- one -- /* two /* three */ \n */ U ::= BOOLEAN -- four\n v UTF8String ::= \"a\"\"b\nc\" w OCTET STRING ::= 'AB\n cd'H",
		"",
		""},
}

func TestParserCases(t *testing.T) {
	for _, c := range parserCases {
		schema, err := ParseSchema(hostileModule(c.body))
		failure := ""
		if err != nil {
			failure = err.Error()
		}
		var diagnostics []string
		if schema != nil {
			for _, d := range schema.Diagnostics() {
				diagnostics = append(diagnostics, d.Message)
			}
		}
		if failure != c.failure {
			t.Errorf("%s: got the error %q, want %q", c.name, failure, c.failure)
		}
		if got := strings.Join(diagnostics, " | "); got != c.diagnostics {
			t.Errorf("%s: got the diagnostics %q, want %q", c.name, got, c.diagnostics)
		}
	}
}
