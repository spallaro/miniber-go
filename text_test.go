package miniber

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

const shopModule = `
Shop DEFINITIONS AUTOMATIC TAGS ::= BEGIN
  Order ::= SEQUENCE { number INTEGER (1..99999), customer UTF8String, urgent BOOLEAN DEFAULT FALSE,
    state ENUMERATED { open(0), shipped(1) }, pay CHOICE { cash NULL, card UTF8String },
    lines SEQUENCE OF Line, ... }
  Line ::= SEQUENCE { item UTF8String, quantity INTEGER { one(1), dozen(12) } }
  R ::= REAL
  S ::= UTF8String
  Deep ::= SEQUENCE { next Deep OPTIONAL, ... }
END`

func shopOrder() map[string]any {
	return map[string]any{
		"number": 7, "customer": "Ada", "state": "shipped", "pay": map[string]any{"cash": nil},
		"lines": []any{map[string]any{"item": "pen", "quantity": 12}},
	}
}

// elementOf gives the element of a value, or stops the test.
func elementOf(t *testing.T, schema *Schema, typeName string, value any) *Element {
	t.Helper()
	element, err := schema.ElementOf(typeName, value)
	if err != nil {
		t.Fatalf("%s: %v", typeName, err)
	}
	return element
}

func jsonOf(t *testing.T, schema *Schema, element *Element, indented bool) string {
	t.Helper()
	text, err := schema.ToJSON(element, indented)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func xmlOf(t *testing.T, schema *Schema, element *Element, indented bool) string {
	t.Helper()
	text, err := schema.ToXML(element, indented)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestValueIsWrittenAsJSONAndReadBack(t *testing.T) {
	schema := mustSchema(t, shopModule)
	order := elementOf(t, schema, "Order", shopOrder())
	text := jsonOf(t, schema, order, false)
	if want := `{"number":7,"customer":"Ada","state":"shipped","pay":{"cash":null},"lines":[{"item":"pen","quantity":12}]}`; text != want {
		t.Fatalf("got %s", text)
	}
	element, err := schema.FromJSON(text, "Order", 0)
	if err != nil {
		t.Fatal(err)
	}
	if number, _ := element.Field("number").Int64(); number != 7 || !element.Field("urgent").IsDefault() {
		t.Fatal("what was read")
	}
	read, _ := schema.EncodeElement(element, DER)
	given, _ := schema.Encode("Order", shopOrder(), DER)
	if hexOf(read) != hexOf(given) || len(given) == 0 {
		t.Fatalf("got %s, want %s", hexOf(read), hexOf(given))
	}
	if jsonOf(t, schema, element, false) != text || jsonOf(t, schema, element, true) != jsonOf(t, schema, order, true) {
		t.Fatal("written again")
	}
	line := elementOf(t, schema, "Line", map[string]any{"item": "a", "quantity": 1})
	if got := jsonOf(t, schema, line, true); got != "{\n  \"item\": \"a\",\n  \"quantity\": 1\n}" {
		t.Fatalf("got %s", got)
	}
	// What is written is JSON for any other reader.
	var parsed struct {
		Lines []struct{ Item string }
	}
	if err := json.Unmarshal([]byte(jsonOf(t, schema, element, true)), &parsed); err != nil || parsed.Lines[0].Item != "pen" {
		t.Fatal(err)
	}
}

func TestValueIsWrittenAsXMLAndReadBack(t *testing.T) {
	schema := mustSchema(t, shopModule)
	order := elementOf(t, schema, "Order", shopOrder())
	text := xmlOf(t, schema, order, false)
	want := "<Order><number>7</number><customer>Ada</customer><state><shipped/></state><pay><cash/></pay>" +
		"<lines><Line><item>pen</item><quantity><dozen/></quantity></Line></lines></Order>"
	if text != want {
		t.Fatalf("got %s", text)
	}
	element, err := schema.FromXML(text, "Order", 0)
	if err != nil {
		t.Fatal(err)
	}
	if element.Get("lines").Items()[0].Field("quantity").NamedValue() != "dozen" {
		t.Fatal("quantity")
	}
	read, _ := schema.EncodeElement(element, DER)
	given, _ := schema.Encode("Order", shopOrder(), DER)
	if hexOf(read) != hexOf(given) || len(given) == 0 {
		t.Fatalf("got %s, want %s", hexOf(read), hexOf(given))
	}
	if xmlOf(t, schema, element, false) != text || xmlOf(t, schema, element, true) != xmlOf(t, schema, order, true) {
		t.Fatal("written again")
	}
	line := elementOf(t, schema, "Line", map[string]any{"item": "a", "quantity": 2})
	if got := xmlOf(t, schema, line, true); got != "<Line>\n  <item>a</item>\n  <quantity>2</quantity>\n</Line>" {
		t.Fatalf("got %s", got)
	}
}

func TestConstraintsOfTextAreCheckedWhenAsked(t *testing.T) {
	schema := mustSchema(t, shopModule)
	text := `{"number":0,"customer":"Ada","state":"open","pay":{"cash":null},"lines":[]}`
	element, err := schema.FromJSON(text, "Order", 0)
	if err != nil {
		t.Fatal(err)
	}
	if number, _ := element.Field("number").Int64(); number != 0 {
		t.Fatal("number")
	}
	if _, err := schema.FromJSON(text, "Order", CheckConstraints); err == nil || !strings.Contains(err.Error(), "Order.number: the INTEGER is not allowed") {
		t.Fatalf("got %v", err)
	}
	xml := "<Order><number>0</number><customer>Ada</customer><state><open/></state><pay><cash/></pay><lines/></Order>"
	if _, err := schema.FromXML(xml, "Order", CheckConstraints); !isParseError(err) {
		t.Fatalf("got %v", err)
	}
}

func TestTextThatIsNotValidGivesParseError(t *testing.T) {
	schema := mustSchema(t, shopModule)
	if _, err := schema.FromJSON("{", "Order", 0); !isParseError(err) || !strings.HasPrefix(err.Error(), "Invalid JSON: ") {
		t.Fatalf("got %v", err)
	}
	_, err := schema.FromJSON(`{"number":7,"customer":"Ada","state":"closed","pay":{"cash":null},"lines":[]}`, "Order", 0)
	if !isParseError(err) || !strings.HasPrefix(err.Error(), "Invalid JSON value: Order.state: closed is not a named number") {
		t.Fatalf("got %v", err)
	}
	var cause *ValueError
	if !errors.As(err, &cause) {
		t.Fatal("the error has no cause")
	}
	if _, err := schema.FromXML("<Order><state><closed/></state></Order>", "Order", 0); !isParseError(err) || !strings.HasPrefix(err.Error(), "Invalid XML value: ") {
		t.Fatalf("got %v", err)
	}
	var failure *ValueError
	if _, err := schema.FromJSON("1", "Nothing", 0); !errors.As(err, &failure) || isParseError(err) {
		t.Fatalf("got %v", err)
	}
	if _, err := schema.FromXML("<S/>", "Nothing", 0); !errors.As(err, &failure) {
		t.Fatalf("got %v", err)
	}
	if _, err := schema.ElementOf("Order", map[string]any{"number": 1}); !errors.As(err, &failure) {
		t.Fatalf("got %v", err)
	}
	if _, err := schema.ToJSON(nil, false); err == nil {
		t.Fatal("nil element, JSON")
	}
	if _, err := schema.ToXML(nil, false); err == nil {
		t.Fatal("nil element, XML")
	}
	if _, err := (SchemaDecoder{}).FromJSON("1", nil); err == nil {
		t.Fatal("no schema, JSON")
	}
	if _, err := (SchemaDecoder{}).FromXML("<S/>", nil); err == nil {
		t.Fatal("no schema, XML")
	}
}

// realIsWrittenAs checks that the REAL of the shop module is the text in JSON and XML, and is read from it.
func realIsWrittenAs(t *testing.T, schema *Schema, value float64, text string) {
	t.Helper()
	element := elementOf(t, schema, "R", value)
	if got := jsonOf(t, schema, element, false); got != text {
		t.Errorf("%g as JSON: got %s, want %s", value, got, text)
	}
	if got := xmlOf(t, schema, element, false); got != "<R>"+text+"</R>" {
		t.Errorf("%g as XML: got %s", value, got)
	}
	if back, err := schema.FromJSON(text, "R", 0); err != nil {
		t.Error(err)
	} else if number, _ := back.Real(); number != value {
		t.Errorf("%s from JSON: got %g", text, number)
	}
	if back, err := schema.FromXML("<R>"+text+"</R>", "R", 0); err != nil {
		t.Error(err)
	} else if number, _ := back.Real(); number != value {
		t.Errorf("%s from XML: got %g", text, number)
	}
}

func TestRealsAreWrittenAsTheOtherLibrariesWriteThem(t *testing.T) {
	schema := mustSchema(t, shopModule)
	for _, c := range []struct {
		value float64
		text  string
	}{
		{0, "0"}, {1.5, "1.5"}, {-3, "-3"}, {0.1, "0.1"}, {0.0001, "0.0001"}, {0.00001, "1E-05"}, {-2.5e-7, "-2.5E-07"},
		{123456789012345, "123456789012345"}, {1e15, "1000000000000000"}, {1e16, "10000000000000000"},
		{12345678901234568, "12345678901234568"}, {1e17, "1E+17"}, {1.2345678901234568e17, "1.2345678901234568E+17"},
		{1e20, "1E+20"}, {1.7976931348623157e308, "1.7976931348623157E+308"}, {5e-324, "5E-324"}, {-12345600, "-12345600"},
	} {
		realIsWrittenAs(t, schema, c.value, c.text)
	}
	if got := jsonOf(t, schema, elementOf(t, schema, "R", math.Copysign(0, -1)), false); got != `"-0"` {
		t.Errorf("minus zero: got %s", got)
	}
	if got := xmlOf(t, schema, elementOf(t, schema, "R", math.NaN()), false); got != "<R><NOT-A-NUMBER/></R>" {
		t.Errorf("not a number: got %s", got)
	}
	for text, want := range map[string]float64{"<R>Infinity</R>": math.Inf(1), "<R>-Infinity</R>": math.Inf(-1), "<R><MINUS-INFINITY/></R>": math.Inf(-1)} {
		back, err := schema.FromXML(text, "R", 0)
		if err != nil {
			t.Fatal(err)
		}
		if number, _ := back.Real(); number != want {
			t.Errorf("%s: got %g", text, number)
		}
	}
	if back, err := schema.FromJSON(`"NaN"`, "R", 0); err != nil {
		t.Fatal(err)
	} else if number, _ := back.Real(); !math.IsNaN(number) {
		t.Errorf("NaN: got %g", number)
	}
}

func TestStringsInJSONAndXML(t *testing.T) {
	schema := mustSchema(t, shopModule)
	text := "quote \" backslash \\ tab \t line \n return \r bell \u0007 € 𝄞"
	written := jsonOf(t, schema, elementOf(t, schema, "S", text), false)
	if want := `"quote \" backslash \\ tab \t line \n return \r bell \u0007 € 𝄞"`; written != want {
		t.Fatalf("got %s", written)
	}
	var parsed string
	if err := json.Unmarshal([]byte(written), &parsed); err != nil || parsed != text {
		t.Fatal("another reader", err)
	}
	read := func(element *Element, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		value, _ := element.Text()
		return value
	}
	if got := read(schema.FromJSON(written, "S", 0)); got != text {
		t.Fatalf("got %q", got)
	}
	if got := read(schema.FromJSON(`"\b\f\/è 𝄞"`, "S", 0)); got != "\b\f/è 𝄞" {
		t.Fatalf("got %q", got)
	}
	if got := xmlOf(t, schema, elementOf(t, schema, "S", "a<b>&c\r\n"), false); got != "<S>a&lt;b&gt;&amp;c&#13;\n</S>" {
		t.Fatalf("got %q", got)
	}
	if got := read(schema.FromXML(xmlOf(t, schema, elementOf(t, schema, "S", "a<b>&c\r\n d "), false), "S", 0)); got != "a<b>&c\r\n d " {
		t.Fatalf("got %q", got)
	}
	var failure *ValueError
	if _, err := schema.ToXML(elementOf(t, schema, "S", "bell \u0007"), false); !errors.As(err, &failure) ||
		err.Error() != "Character U+0007 can't be written in XML." {
		t.Fatalf("got %v", err)
	}
	// XML 2.11: a line break in the text is one line feed, however it is written.
	if got := read(schema.FromXML("<S>a\r\nb\rc\nd<![CDATA[\r\n<e>]]></S>", "S", 0)); got != "a\nb\nc\nd\n<e>" {
		t.Fatalf("got %q", got)
	}
	if got := read(schema.FromXML("<S>&#x1D11E;&#8364;</S>", "S", 0)); got != "𝄞€" {
		t.Fatalf("got %q", got)
	}
}

func TestXMLReaderRefusesWhatItShould(t *testing.T) {
	schema := mustSchema(t, shopModule)
	for _, xml := range []string{
		`<!DOCTYPE S [<!ENTITY x "y">]><S>&x;</S>`, "<S>&x;</S>", "<S>&#0;</S>", "<S>&#xD800;</S>", "<S>&#x110000;</S>", "<S>&amp</S>",
		"<S>a", "<S>a</T>", "<S>a</S>b", "<S>a</S><S/>", "text", "", "<S", "<S a>x</S>", "<S a=1>x</S>", "<S a='1'b='2'>x</S>",
		"<S a='<'>x</S>", "<S><!-- c </S>", "<S><![CDATA[ c </S>", "<S><?pi </S>", "<S>\u0001</S>", "<S></ S>", "<S></S x>", "</S>",
		"<1/>", "<?xml version='1.0'?>", "<!-- only a comment -->",
	} {
		if _, err := schema.FromXML(xml, "S", 0); !isParseError(err) || !strings.HasPrefix(err.Error(), "Invalid XML: ") {
			t.Errorf("%q: got %v", xml, err)
		}
	}
	if _, err := schema.FromXML("<S>\n  <a>\n</S>", "S", 0); err == nil || err.Error() != "Invalid XML: </a> expected, found </S> (line 3, position 1)." {
		t.Errorf("got %v", err)
	}
	if _, err := schema.FromXML("<T/>", "S", 0); err == nil || err.Error() != "S: element <S> expected, found <T> (line 1, position 2)." {
		t.Errorf("got %v", err)
	}
	element, err := schema.FromXML("<?xml version='1.0'?>\n<!-- c --><?pi x?>\n<p:S xmlns:p='urn:x' a = \"1\">x<!-- c --><?pi?>y</p:S>\n<!-- c -->\n", "S", 0)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := element.Text(); text != "xy" {
		t.Errorf("got %q", text)
	}
}

func TestJSONReaderRefusesWhatItShould(t *testing.T) {
	schema := mustSchema(t, shopModule)
	for text, message := range map[string]string{
		"":              "Invalid JSON: the text ends before a value (position 0).",
		`"a" x`:         "Invalid JSON: text after the value (position 4).",
		`"a`:            "Invalid JSON: string not closed (position 0).",
		`"\x"`:          "Invalid JSON: invalid escape (position 1).",
		`"\u12g4"`:      `Invalid JSON: invalid \u escape (position 1).`,
		"\"a\tb\"":      "Invalid JSON: control character in a string (position 2).",
		"tru":           "Invalid JSON: a value expected (position 0).",
		"01":            "Invalid JSON: invalid number (position 0).",
		"1.":            "Invalid JSON: invalid number (position 0).",
		"1e":            "Invalid JSON: invalid number (position 0).",
		`{"a":1,"a":2}`: `Invalid JSON: member "a" is repeated (position 7).`,
		`{"a" 1}`:       `Invalid JSON: ":" expected (position 5).`,
		`{"a":1 "b"}`:   `Invalid JSON: "," or "}" expected (position 7).`,
		`{a:1}`:         "Invalid JSON: a member name expected (position 1).",
		`[1 2]`:         `Invalid JSON: "," or "]" expected (position 3).`,
		`"€" "`:         "Invalid JSON: text after the value (position 4).",
		"5":             "S: a string expected, found a number (position 0).",
	} {
		if _, err := schema.FromJSON(text, "S", 0); !isParseError(err) || err.Error() != message {
			t.Errorf("%q: got %v", text, err)
		}
	}
}

func TestDeepNestingIsRefusedNotFollowed(t *testing.T) {
	schema := mustSchema(t, shopModule)
	const depth = 200_000
	if _, err := schema.FromJSON(strings.Repeat("[", depth), "Deep", 0); err == nil || !strings.Contains(err.Error(), "more than 64 levels of nesting") {
		t.Fatalf("got %v", err)
	}
	// Elements of a later version are passed over, as deep as elements can go: 64 levels inside
	// the outermost one. Deeper ones are refused where they are found, whatever they are.
	nested := func(levels int) string { return strings.Repeat("<x>", levels) + strings.Repeat("</x>", levels) }
	element, err := schema.FromXML("<Deep>"+nested(maxTextDepth)+"</Deep>", "Deep", 0)
	if err != nil || len(element.Fields()) != 0 {
		t.Fatalf("got %v", err)
	}
	for _, text := range []string{
		"<Deep>" + nested(maxTextDepth+1) + "</Deep>",
		"<Deep>" + strings.Repeat("<x>", depth),
		"<Deep>" + nested(depth) + "</Deep>",
		"<Deep>" + strings.Repeat("<next>", 100) + strings.Repeat("</next>", 100) + "</Deep>",
		"<S>" + nested(depth) + "</S>",
	} {
		_, err = schema.FromXML(text, "Deep", 0)
		if !isParseError(err) || !strings.HasPrefix(err.Error(), "Invalid XML: more than 64 levels of nesting (line 1, position ") {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := schema.FromXML("<S>"+nested(maxTextDepth)+"</S>", "S", 0); err == nil || !strings.Contains(err.Error(), "text expected, found elements") {
		t.Fatalf("got %v", err)
	}
}

func FuzzFromJSON(f *testing.F) {
	schema, err := ParseSchema(shopModule, demoModule, tableModule)
	if err != nil {
		f.Fatal(err)
	}
	var types []*Type
	for _, module := range schema.Modules() {
		types = append(types, module.Types()...)
	}
	f.Add(`{"number":7,"customer":"Ada","state":"shipped","pay":{"cash":null},"lines":[{"item":"pen","quantity":12}]}`, uint8(0))
	f.Add(`{"type":"1.2.3.2","values":[40,41]}`, uint8(20))
	f.Add(`{"value":"A0","length":3}`, uint8(5))
	f.Fuzz(func(t *testing.T, text string, which uint8) {
		one := types[int(which)%len(types)]
		element, err := SchemaDecoder{Schema: schema}.FromJSON(text, one)
		if err != nil {
			if !isParseError(err) {
				t.Fatalf("an error of another kind: %v", err)
			}
			return
		}
		// What was read is written, and read again to the same encoding.
		// What can't be written of what was read is an error of the text.
		written, err := schema.ToJSON(element, false)
		if err != nil {
			if !isParseError(err) {
				t.Fatalf("%s: written, an error of another kind: %T %v", one.Name, err, err)
			}
			return
		}
		if _, err := schema.ToXML(element, false); err != nil && !isParseError(err) {
			t.Fatalf("%s: as XML, an error of another kind: %T %v", one.Name, err, err)
		}
		first, err := schema.EncodeElement(element, DER)
		if err != nil {
			if !isParseError(err) {
				t.Fatalf("%s: encoded, an error of another kind: %T %v", one.Name, err, err)
			}
			return
		}
		back, err := SchemaDecoder{Schema: schema}.FromJSON(written, one)
		if err != nil {
			t.Fatalf("%s: written %s, which is not read: %v", one.Name, written, err)
		}
		if second, err := schema.EncodeElement(back, DER); err != nil || hexOf(second) != hexOf(first) {
			t.Fatalf("%s: %s read again is %s, not %s (%v)", one.Name, written, hexOf(second), hexOf(first), err)
		}
	})
}

func FuzzFromXML(f *testing.F) {
	schema, err := ParseSchema(shopModule, demoModule, tableModule)
	if err != nil {
		f.Fatal(err)
	}
	var types []*Type
	for _, module := range schema.Modules() {
		types = append(types, module.Types()...)
	}
	f.Add("<Order><number>7</number><customer>Ada</customer><state><shipped/></state><pay><cash/></pay><lines><Line><item>pen</item><quantity><dozen/></quantity></Line></lines></Order>", uint8(0))
	f.Add("<Attribute><type>1.2.3.2</type><values><INTEGER>40</INTEGER></values></Attribute>", uint8(20))
	f.Add("<Flags><read/><exec/></Flags>", uint8(5))
	f.Fuzz(func(t *testing.T, text string, which uint8) {
		one := types[int(which)%len(types)]
		element, err := SchemaDecoder{Schema: schema}.FromXML(text, one)
		if err != nil {
			if !isParseError(err) {
				t.Fatalf("an error of another kind: %v", err)
			}
			return
		}
		written, err := schema.ToXML(element, false)
		if err != nil {
			if !isParseError(err) {
				t.Fatalf("%s: written, an error of another kind: %T %v", one.Name, err, err)
			}
			return
		}
		if _, err := schema.ToJSON(element, false); err != nil && !isParseError(err) {
			t.Fatalf("%s: as JSON, an error of another kind: %T %v", one.Name, err, err)
		}
		first, err := schema.EncodeElement(element, DER)
		if err != nil {
			if !isParseError(err) {
				t.Fatalf("%s: encoded, an error of another kind: %T %v", one.Name, err, err)
			}
			return
		}
		back, err := SchemaDecoder{Schema: schema}.FromXML(written, one)
		if err != nil {
			t.Fatalf("%s: written %s, which is not read: %v", one.Name, written, err)
		}
		if second, err := schema.EncodeElement(back, DER); err != nil || hexOf(second) != hexOf(first) {
			t.Fatalf("%s: %s read again is %s, not %s (%v)", one.Name, written, hexOf(second), hexOf(first), err)
		}
	})
}

// The XML that is not read, where each is refused.
func TestXMLThatIsNotRead(t *testing.T) {
	schema := mustSchema(t, hostileModule("S ::= UTF8String  N ::= NULL"))
	for _, c := range []struct {
		xml, typeName, want string
	}{
		{`<S a="1>x</S>`, "S", "Invalid XML: attribute value not closed (line 1, position 6)."},
		{"<S>&#x1G;</S>", "S", "Invalid XML: reference not allowed (line 1, position 4)."},
		{"<S>&#1A;</S>", "S", "Invalid XML: reference not allowed (line 1, position 4)."},
		{"<N><NULL/><other/></N>", "N", "N: an empty element expected (line 1, position 2)."},
	} {
		_, err := schema.FromXML(c.xml, c.typeName, 0)
		parseFails(t, err, c.want)
	}
	// A reference with decimal digits is read.
	element, err := schema.FromXML("<S>&#65;&#x42;</S>", "S", 0)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := element.Text(); err != nil || text != "AB" {
		t.Fatalf("got %q (%v)", text, err)
	}
}
