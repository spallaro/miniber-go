package miniber

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"
)

// within runs something that must take a time in proportion to what it is given: the bound is
// many times what it takes, and far below what it took before.
func within(t *testing.T, seconds float64, run func()) {
	t.Helper()
	start := time.Now()
	run()
	took := time.Since(start).Seconds()
	t.Logf("%.3f s, bound %.1f s", took, seconds*slowdown)
	if took > seconds*slowdown {
		t.Errorf("%.1f s, more than %.1f s", took, seconds*slowdown)
	}
}

func schemaFails(t *testing.T, body, message string) {
	t.Helper()
	_, err := ParseSchema(hostileModule(body))
	var failure *SchemaError
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, message) {
		t.Errorf("%.80s: got %v, want %s", body, err, message)
	}
}

func parseFails(t *testing.T, err error, message string) {
	t.Helper()
	if !isParseError(err) || !strings.Contains(err.Error(), message) {
		t.Errorf("got %v, want %s", err, message)
	}
}

// numbered writes a text for each number from first to last, one after the other.
func numbered(first, last int, write func(i int) string) string {
	var text strings.Builder
	step := 1
	if last < first {
		step = -1
	}
	for i := first; ; i += step {
		text.WriteString(write(i))
		if i == last {
			break
		}
	}
	return text.String()
}

// ---------------------------------------------------------------
// The limits of a call, in the contents of a value.
// ---------------------------------------------------------------

func TestContentsReadAsNodesWithLimits(t *testing.T) {
	// OCTET STRING { SEQUENCE { SEQUENCE { NULL } }, NULL }: 4 nodes, 3 levels, in the contents.
	data := octets(t, "04 08 30 04 30 02 05 00 05 00")
	node := mustDecode(t, data, 0).At(0)
	read := func(node *Node, maxDepth, maxNodes int) (*Nodes, error) {
		return Decoder{MaxDepth: maxDepth, MaxNodes: maxNodes}.DecodeContents(node)
	}
	if nodes, err := read(node, 3, 4); err != nil || nodes.Len() != 2 {
		t.Fatalf("got %v", err)
	}
	_, err := read(node, 2, 4)
	parseFails(t, err, "Maximum nesting depth (2) exceeded (offset 4).")
	_, err = read(node, 3, 3)
	parseFails(t, err, "Maximum number of nodes (3) exceeded (offset 8).")
	if nodes, err := (Decoder{}).DecodeContents(node); err != nil || nodes.Len() != 2 {
		t.Fatalf("got %v", err)
	}
	if nodes, ok := node.TryParseSubNodes(0); !ok || nodes.Len() != 2 {
		t.Fatal("the contents are nodes")
	}

	// The same for a node that was built, and for one decoded without a copy of the data.
	built := NewOctetString(data[2:])
	if _, err := read(built, 3, 3); !isParseError(err) {
		t.Errorf("got %v", err)
	}
	if _, err := read(built, 3, 4); err != nil {
		t.Errorf("got %v", err)
	}
	shared := mustDecode(t, data, NoCopy).At(0)
	if _, err := read(shared, 2, 4); !isParseError(err) {
		t.Errorf("got %v", err)
	}
	if _, err := read(shared, 3, 4); err != nil {
		t.Errorf("got %v", err)
	}

	// Limits that are not limits are an error of the caller; so are options that can't be together.
	var value *ValueError
	if _, err := read(node, -1, 4); !errors.As(err, &value) {
		t.Errorf("got %v", err)
	}
	if _, err := read(node, 3, -1); !errors.As(err, &value) {
		t.Errorf("got %v", err)
	}
	if _, err := (Decoder{Options: RequireDER | RequireCER}).DecodeContents(node); !errors.As(err, &value) {
		t.Errorf("got %v", err)
	}
	if _, err := (Decoder{}).DecodeContents(nil); err == nil {
		t.Error("no node is an error")
	}

	// A hundred thousand empty values in the contents: not read beyond the limit.
	many := make([]byte, 200000)
	for i := 0; i < len(many); i += 2 {
		many[i] = 0x05
	}
	within(t, 1, func() {
		_, err := read(NewOctetString(many), 0, 10000)
		parseFails(t, err, "Maximum number of nodes (10000) exceeded")
	})
}

func TestLimitsHoldInTheContentsOfAString(t *testing.T) {
	schema := mustSchema(t, hostileModule(
		"W ::= OCTET STRING (CONTAINING L)  L ::= SEQUENCE OF NULL  "+
			"B ::= BIT STRING (CONTAINING L)  "+
			"Deep ::= SEQUENCE { w [0] EXPLICIT W }  "+
			"Twice ::= SEQUENCE { a W, b W }"))
	for _, options := range []DecodeOptions{0, CheckConstraints, RequireDER} {
		limitsHoldInTheContents(t, schema, options)
	}
}

// limitsHoldInTheContents checks the limits of a decoder on what strings contain, with the options.
func limitsHoldInTheContents(t *testing.T, schema *Schema, options DecodeOptions) {
	t.Helper()
	decode := func(hex, typeName string, maxDepth, maxNodes int) (*Element, error) {
		decoder := SchemaDecoder{Schema: schema, Options: options, MaxDepth: maxDepth, MaxNodes: maxNodes}
		return decoder.Decode(octets(t, hex), mustType(t, schema, typeName))
	}
	items := func(element *Element, err error) int {
		if err != nil || element.DefinedValue() == nil {
			t.Fatalf("options %v: got %v", options, err)
		}
		return len(element.DefinedValue().Items())
	}
	// OCTET STRING { SEQUENCE { NULL, NULL, NULL } }: 1 node and 4 in the contents; 3 levels.
	data := "04 08 30 06 05 00 05 00 05 00"
	if items(decode(data, "W", 3, 5)) != 3 {
		t.Error("three values expected")
	}
	_, err := decode(data, "W", 3, 4)
	parseFails(t, err, "W: Maximum number of nodes (4) exceeded (offset 6).")
	_, err = decode(data, "W", 2, 5)
	parseFails(t, err, "W: Maximum nesting depth (2) exceeded (offset 0).")
	_, err = decode(data, "W", 1, 5)
	parseFails(t, err, "Maximum nesting depth (1) exceeded")

	// BIT STRING: the same, after the octet of the unused bits.
	bits := "03 09 00 30 06 05 00 05 00 05 00"
	if items(decode(bits, "B", 3, 5)) != 3 {
		t.Error("three values expected")
	}
	_, err = decode(bits, "B", 3, 4)
	parseFails(t, err, "Maximum number of nodes (4) exceeded")
	_, err = decode(bits, "B", 2, 5)
	parseFails(t, err, "Maximum nesting depth (2) exceeded")

	// The level goes on from where the string is: SEQUENCE { [0] { OCTET STRING { SEQUENCE { NULL } } } }.
	deep := "30 08 A0 06 04 04 30 02 05 00"
	if element, err := decode(deep, "Deep", 5, 5); err != nil || element.Field("w").DefinedValue() == nil {
		t.Errorf("got %v", err)
	}
	_, err = decode(deep, "Deep", 4, 5)
	parseFails(t, err, "Maximum nesting depth (4) exceeded")
	_, err = decode(deep, "Deep", 5, 4)
	parseFails(t, err, "Maximum number of nodes (4) exceeded")

	// The nodes of every string count together: 3 and 2 in each of the two.
	twice := "30 0C 04 04 30 02 05 00 04 04 30 02 05 00"
	if element, err := decode(twice, "Twice", 4, 7); err != nil || len(element.Fields()) != 2 {
		t.Errorf("got %v", err)
	}
	_, err = decode(twice, "Twice", 4, 6)
	parseFails(t, err, "Maximum number of nodes (6) exceeded")

	// Without limits given, those of Decode: 64 levels, nodes without a limit.
	if items(decode(data, "W", 0, 0)) != 3 {
		t.Error("three values expected")
	}
}

func TestManyValuesInTheContentsOfAStringStopAtTheLimit(t *testing.T) {
	schema := mustSchema(t, hostileModule("W ::= OCTET STRING (CONTAINING L)  L ::= SEQUENCE OF NULL"))
	contents := make([]byte, 5+400000) // SEQUENCE of 400,000 octets
	copy(contents, []byte{0x30, 0x83, 0x06, 0x1a, 0x80})
	for i := 5; i < len(contents); i += 2 {
		contents[i] = 0x05
	}
	data, err := Encode(DER, NewOctetString(contents))
	if err != nil {
		t.Fatal(err)
	}
	element, err := schema.Decode(data, "W", 0)
	if err != nil || len(element.DefinedValue().Items()) != 200000 {
		t.Fatalf("got %v", err)
	}
	within(t, 1, func() {
		_, err := SchemaDecoder{Schema: schema, MaxNodes: 1000}.Decode(data, mustType(t, schema, "W"))
		parseFails(t, err, "Maximum number of nodes (1000) exceeded")
	})
}

// ---------------------------------------------------------------
// Text given for a value: read in a time in proportion.
// ---------------------------------------------------------------

func TestArcWithTooManyDigitsIsRefusedBeforeItIsRead(t *testing.T) {
	// 2^448 - 1 has 135 digits, and is the largest arc: 64 octets of 7 bits.
	limit := new(big.Int).Lsh(big.NewInt(1), 448)
	largest := new(big.Int).Sub(limit, big.NewInt(1)).String()
	if len(largest) != maxOIDArcDigits {
		t.Fatalf("%d digits", len(largest))
	}
	if value, err := NewObjectIdentifier("1.2." + largest).ReadObjectIdentifier(); err != nil || value != "1.2."+largest {
		t.Errorf("got %v", err)
	}
	if value, err := NewRelativeOID(largest).ReadRelativeOID(); err != nil || value != largest {
		t.Errorf("got %v", err)
	}
	tooLarge := func(err error, name string) {
		t.Helper()
		var value *ValueError
		if !errors.As(err, &value) || !strings.Contains(err.Error(), name+" arc too large (maximum 64 octets).") {
			t.Errorf("got %v", err)
		}
	}
	tooLarge(NewObjectIdentifier("1.2."+limit.String()).Err(), "OBJECT IDENTIFIER")
	tooLarge(NewObjectIdentifier("1.2."+strings.Repeat("9", 136)).Err(), "OBJECT IDENTIFIER")

	// A megabyte of digits: refused for its length, before the number is read.
	huge := strings.Repeat("7", 1000000)
	schema := mustSchema(t, hostileModule("O ::= OBJECT IDENTIFIER  R ::= RELATIVE-OID"))
	within(t, 1.5, func() {
		tooLarge(NewObjectIdentifier("1.2."+huge).Err(), "OBJECT IDENTIFIER")
		tooLarge(NewRelativeOID(huge).Err(), "RELATIVE-OID")
		_, err := schema.Encode("O", "1.2."+huge, DER)
		tooLarge(err, "OBJECT IDENTIFIER")
		_, err = schema.FromJSON(`"1.2.`+huge+`"`, "O", 0)
		parseFails(t, err, "arc too large (maximum 64 octets)")
		_, err = schema.FromXML("<R>"+huge+"</R>", "R", 0)
		parseFails(t, err, "arc too large (maximum 64 octets)")
	})

	// In a module too.
	schemaFails(t, "v OBJECT IDENTIFIER ::= { 1 2 "+limit.String()+" }", "OBJECT IDENTIFIER arc too large (maximum 64 octets).")
	schemaFails(t, "v RELATIVE-OID ::= { "+limit.String()+" }", "RELATIVE-OID arc too large (maximum 64 octets).")
	mustSchema(t, hostileModule("v OBJECT IDENTIFIER ::= { 1 2 "+largest+" }"))
}

func TestIntegerOfMoreThan4096CharactersIsNotWritten(t *testing.T) {
	schema := mustSchema(t, hostileModule("I ::= INTEGER  E ::= ENUMERATED { a(0), ... }  S ::= SEQUENCE { n I }"))
	const message = "the integer is too long to be written as text (more than 4096 characters)."
	write := func(typeName string, value *big.Int) (string, string, error, error) {
		data, err := schema.Encode(typeName, value, DER)
		if err != nil {
			t.Fatal(err)
		}
		element, err := schema.Decode(data, typeName, 0)
		if err != nil {
			t.Fatal(err)
		}
		json, jsonError := schema.ToJSON(element, false)
		xml, xmlError := schema.ToXML(element, false)
		return json, xml, jsonError, xmlError
	}
	// The largest numbers that are written, and read again: 4096 characters, the sign among them.
	positive, _ := new(big.Int).SetString(strings.Repeat("9", 4096), 10)
	negative, _ := new(big.Int).SetString("-"+strings.Repeat("9", 4095), 10)
	for _, number := range []*big.Int{positive, negative} {
		json, xml, jsonError, xmlError := write("I", number)
		if jsonError != nil || xmlError != nil || json != number.String() || xml != "<I>"+number.String()+"</I>" {
			t.Fatalf("got %v, %v", jsonError, xmlError)
		}
		if back, err := schema.FromJSON(json, "I", 0); err != nil || read2(back.Integer()).Cmp(number) != 0 {
			t.Errorf("got %v", err)
		}
		if back, err := schema.FromXML(xml, "I", 0); err != nil || read2(back.Integer()).Cmp(number) != 0 {
			t.Errorf("got %v", err)
		}
	}
	// One character more.
	one := big.NewInt(1)
	for _, number := range []*big.Int{new(big.Int).Add(positive, one), new(big.Int).Sub(negative, one)} {
		_, _, jsonError, xmlError := write("I", number)
		parseFails(t, jsonError, "I: "+message)
		parseFails(t, xmlError, "I: "+message)
	}
	_, _, jsonError, xmlError := write("E", new(big.Int).Add(positive, one))
	parseFails(t, jsonError, "E: "+message)
	parseFails(t, xmlError, "E: "+message)
	// The name is of the component the number is in.
	data, err := schema.Encode("S", map[string]any{"n": new(big.Int).Add(positive, one)}, DER)
	if err != nil {
		t.Fatal(err)
	}
	element, err := schema.Decode(data, "S", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = schema.ToJSON(element, false)
	parseFails(t, err, "n: "+message)

	// Megabytes of INTEGER: minutes to write its digits, when they were written.
	huge := make([]byte, 4<<20)
	huge[0] = 0x7f
	data, err = Encode(DER, NewNode(UniversalTag(TypeInteger), huge))
	if err != nil {
		t.Fatal(err)
	}
	element, err = schema.Decode(data, "I", 0)
	if err != nil {
		t.Fatal(err)
	}
	within(t, 1, func() {
		_, err := schema.ToJSON(element, false)
		parseFails(t, err, message)
		_, err = schema.ToXML(element, true)
		parseFails(t, err, message)
		if text := element.String(); len(text) > 100 {
			t.Errorf("%d characters", len(text))
		}
	})
}

func read2[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func TestMoreThanAMillionValuesInAText(t *testing.T) {
	schema := mustSchema(t, hostileModule("L ::= SEQUENCE OF INTEGER  X ::= SEQUENCE OF NULL"))
	// A text of many values is read.
	if element, err := schema.FromJSON("["+strings.Repeat("1,", 99999)+"1]", "L", 0); err != nil || len(element.Items()) != 100000 {
		t.Fatalf("got %v", err)
	}
	if element, err := schema.FromXML("<X>"+strings.Repeat("<NULL/>", 100000)+"</X>", "X", 0); err != nil || len(element.Items()) != 100000 {
		t.Fatalf("got %v", err)
	}
	millionValuesOfJSON(t, schema)
	millionElementsOfXML(t, schema)
}

// millionValuesOfJSON checks that JSON of a million values is read, and not of one more.
func millionValuesOfJSON(t *testing.T, schema *Schema) {
	t.Helper()
	// The array and 999,999 numbers are a million values: the reader takes them, and not one more.
	// (The values are not made into elements here: a million of them take seconds.)
	json := "[" + strings.Repeat("1,", maxTextValues-2) + "1"
	within(t, 10, func() {
		if failure := catchParse(func() {
			if count := len(parseJSON(json + "]").items); count != maxTextValues-1 {
				t.Errorf("%d values", count)
			}
		}); failure != nil {
			t.Fatal(failure)
		}
		_, err := schema.FromJSON(json+",1]", "L", 0)
		parseFails(t, err, fmt.Sprintf("Invalid JSON: more than 1000000 values (position %d).", len(json)+1))
		// Counted while the text is read, whatever the type is.
		_, err = schema.FromJSON(json+",1", "X", 0)
		parseFails(t, err, "Invalid JSON: more than 1000000 values")
	})
}

// millionElementsOfXML checks that XML of a million elements is read, and not of one more.
func millionElementsOfXML(t *testing.T, schema *Schema) {
	t.Helper()
	xml := "<X>" + strings.Repeat("<NULL/>", maxTextValues-1)
	within(t, 15, func() {
		if failure := catchParse(func() {
			if count := len(parseXML(xml + "</X>").children); count != maxTextValues-1 {
				t.Errorf("%d elements", count)
			}
		}); failure != nil {
			t.Fatal(failure)
		}
		_, err := schema.FromXML(xml+"<NULL/></X>", "X", 0)
		parseFails(t, err, fmt.Sprintf("Invalid XML: more than 1000000 elements (line 1, position %d).", len(xml)+2))
		_, err = schema.FromXML(xml+"<NULL/>", "L", 0)
		parseFails(t, err, "Invalid XML: more than 1000000 elements")
	})
}

func TestDeepOrLargeXMLIsRefusedWhileItIsRead(t *testing.T) {
	schema := mustSchema(t, hostileModule("T ::= SEQUENCE { t T OPTIONAL }  O ::= OCTET STRING"))
	// 700 KB of elements one inside the other.
	within(t, 1, func() {
		_, err := schema.FromXML(strings.Repeat("<T>", 100000)+strings.Repeat("</T>", 100000), "T", 0)
		parseFails(t, err, "Invalid XML: more than 64 levels of nesting (line 1, position 197).")
		_, err = schema.FromXML(strings.Repeat("<t>", 233000), "T", 0)
		parseFails(t, err, "Invalid XML: more than 64 levels of nesting")
	})
	// 2 MB of hexadecimal digits, with white space among them.
	digits := strings.Repeat("0A 1b\n", 2<<20/6)
	within(t, 5, func() {
		element, err := schema.FromXML("<O>"+digits+"</O>", "O", 0)
		if err != nil || len(read2(element.Bytes())) != 2*(2<<20/6) {
			t.Fatalf("got %v", err)
		}
		_, err = schema.FromXML("<O>"+digits+"0</O>", "O", 0)
		parseFails(t, err, "an even number of hexadecimal digits expected")
		_, err = schema.FromXML("<O>"+digits+"0g</O>", "O", 0)
		parseFails(t, err, "hexadecimal digits expected")
	})
}

// ---------------------------------------------------------------
// Modules that take a time, or a memory, out of proportion to their text.
// ---------------------------------------------------------------

func TestComponentsOfThatDoubleHaveALimit(t *testing.T) {
	// Each type includes the one before twice: a million components at the twentieth.
	doubling := func(count int) string {
		return "A0 ::= SEQUENCE { a INTEGER OPTIONAL } " + numbered(1, count, func(i int) string {
			return fmt.Sprintf("A%d ::= SEQUENCE { COMPONENTS OF A%d, COMPONENTS OF A%d } ", i, i-1, i-1)
		})
	}
	within(t, 1, func() {
		schemaFails(t, doubling(40), "A type with COMPONENTS OF can't have more than 10000 components.")
	})
	// Within the limit: 8192 components.
	if count := len(mustType(t, mustSchema(t, hostileModule(doubling(13))), "A13").Components); count != 8192 {
		t.Errorf("%d components", count)
	}
	// 10,000 are read, one more is not; a type without COMPONENTS OF has no limit.
	many := func(count int, second string) string {
		return "A ::= SEQUENCE { " + strings.TrimSuffix(numbered(0, count-1, func(i int) string { return fmt.Sprintf("a%d NULL, ", i) }), ", ") +
			" } B ::= SEQUENCE { " + second + " }"
	}
	if count := len(mustType(t, mustSchema(t, hostileModule(many(10000, "COMPONENTS OF A"))), "B").Components); count != 10000 {
		t.Errorf("%d components", count)
	}
	schemaFails(t, many(10001, "COMPONENTS OF A"), "can't have more than 10000 components")
	if count := len(mustType(t, mustSchema(t, hostileModule(many(10001, "b NULL"))), "A").Components); count != 10001 {
		t.Errorf("%d components", count)
	}
}

func TestParameterizedTypesThatNeverEndAreRefusedSoon(t *testing.T) {
	// Each use gives a longer type for the parameter.
	within(t, 1, func() {
		schemaFails(t, "P{X} ::= SEQUENCE { a P{SEQUENCE OF X} OPTIONAL } T ::= P{INTEGER}",
			"Parameterized types used one in the other for more than 16 levels: P{...} never ends.")
	})
	// Each type gives the next one the parameter twice: 2^24 times in the last.
	chain := func(count int) string {
		return "P0{T} ::= SEQUENCE { a T } " + numbered(1, count, func(i int) string {
			return fmt.Sprintf("P%d{T} ::= P%d{SEQUENCE { a T, b T }} ", i, i-1)
		}) + fmt.Sprintf("U ::= P%d{INTEGER}", count)
	}
	within(t, 1, func() {
		schemaFails(t, chain(24), "Parameterized types used one in the other for more than 16 levels")
	})
	// Fifteen levels are read.
	within(t, 1, func() { mustSchema(t, hostileModule(chain(15))) })
}

func TestManyComponentsWithoutANameTakeATimeInProportion(t *testing.T) {
	within(t, 1, func() {
		components := mustType(t, mustSchema(t, hostileModule("T ::= SEQUENCE { "+strings.Repeat("INTEGER, ", 4999)+"INTEGER }")), "T").Components
		if len(components) != 5000 || components[0].Name != "" || components[1].Name != "integer" ||
			components[2].Name != "integer2" || components[4999].Name != "integer4999" {
			t.Errorf("%d components", len(components))
		}
	})
	// A name written is not given again.
	mixed := mustType(t, mustSchema(t, hostileModule("T ::= SEQUENCE { integer2 NULL, INTEGER, INTEGER, INTEGER, integer BOOLEAN, INTEGER }")), "T")
	var names []string
	for _, c := range mixed.Components {
		names = append(names, c.Name)
	}
	if got := strings.Join(names, ","); got != "integer2,,integer3,integer4,integer,integer5" {
		t.Errorf("got %s", got)
	}
}

const identifiedClass = "C ::= CLASS { &id INTEGER UNIQUE, &Type } WITH SYNTAX { &Type IDENTIFIED BY &id } "

func objectsOf(t *testing.T, schema *Schema, name string) int {
	t.Helper()
	set, err := schema.ObjectSet(name)
	if err != nil {
		t.Fatal(err)
	}
	return len(set.Objects)
}

func TestLongChainsOfSetsAndValuesTakeATimeInProportion(t *testing.T) {
	// Each object set includes the one before, and lists all its objects: the sets of a chain hold
	// a number of objects that grows with the square of its length.
	sets := func(count int) string {
		return identifiedClass + "S0 C ::= { { NULL IDENTIFIED BY 0 } } " + numbered(1, count, func(i int) string {
			return fmt.Sprintf("S%d C ::= { S%d | { NULL IDENTIFIED BY %d } } ", i, i-1, i)
		})
	}
	within(t, 2, func() {
		if count := objectsOf(t, mustSchema(t, hostileModule(sets(400))), "S400"); count != 401 {
			t.Errorf("%d objects", count)
		}
	})
	listed := func(first, last int) string {
		return strings.TrimSuffix(numbered(first, last, func(i int) string { return fmt.Sprintf("{ NULL IDENTIFIED BY %d } | ", i) }), " | ")
	}
	// The objects are counted in each set that lists them: a set of 10,000 objects and 99 sets
	// that are the same hold a million objects, and one set more is refused.
	same := func(count int) string {
		return identifiedClass + "S0 C ::= { " + listed(1, 10000) + " } " + numbered(1, count, func(i int) string {
			return fmt.Sprintf("S%d C ::= { S0 } ", i)
		})
	}
	within(t, 6, func() {
		if count := objectsOf(t, mustSchema(t, hostileModule(same(99))), "S99"); count != 10000 {
			t.Errorf("%d objects", count)
		}
		schemaFails(t, same(100), "The object sets hold more than 1000000 objects in all.")
	})

	// The same object written twice is one object in the set, however many the others are.
	within(t, 8, func() {
		twice := mustSchema(t, hostileModule(identifiedClass+
			"A C ::= { "+listed(0, 29999)+" } B C ::= { "+listed(10000, 39999)+" } "+
			"U C ::= { A | B }  I C ::= { A ^ B }  E C ::= { A EXCEPT B }"))
		if u, i, e := objectsOf(t, twice, "U"), objectsOf(t, twice, "I"), objectsOf(t, twice, "E"); u != 40000 || i != 20000 || e != 10000 {
			t.Errorf("got %d, %d, %d objects", u, i, e)
		}
	})

	// Each OBJECT IDENTIFIER value starts with the one before, and is written whole.
	values := func(count int) string {
		return "v0 OBJECT IDENTIFIER ::= { 1 2 } " + numbered(1, count, func(i int) string {
			return fmt.Sprintf("v%d OBJECT IDENTIFIER ::= { v%d 1 } ", i, i-1)
		})
	}
	within(t, 3, func() {
		value, err := mustSchema(t, hostileModule(values(254))).Value("v254")
		if err != nil || strings.Count(value.Value.ObjectIdentifier, ".") != 255 {
			t.Errorf("got %v", err)
		}
		schemaFails(t, values(32000), "An OBJECT IDENTIFIER value of more than 256 components is not supported.")
	})
}

func TestSetsAndValuesWrittenBeforeWhatTheyIncludeDoNotEndTheProcess(t *testing.T) {
	// The last one first: each is read inside the one that includes it.
	sets := func(count int) string {
		return identifiedClass + numbered(count, 1, func(i int) string {
			return fmt.Sprintf("S%d C ::= { S%d | { NULL IDENTIFIED BY %d } } ", i, i-1, i)
		}) + "S0 C ::= { { NULL IDENTIFIED BY 0 } } "
	}
	within(t, 1, func() {
		schemaFails(t, sets(5000), "Object sets that include other object sets, more than 100 levels")
	})
	// A hundred levels are read.
	if count := objectsOf(t, mustSchema(t, hostileModule(sets(99))), "S99"); count != 100 {
		t.Errorf("%d objects", count)
	}
	// Values have the same limit.
	values := numbered(5000, 1, func(i int) string { return fmt.Sprintf("v%d OBJECT IDENTIFIER ::= { v%d 1 } ", i, i-1) }) +
		"v0 OBJECT IDENTIFIER ::= { 1 2 }"
	within(t, 1, func() { schemaFails(t, values, "more than 100 levels") })
}

func TestDigitsOfOtherScriptsAreNotDigits(t *testing.T) {
	// An Arabic-Indic three.
	for _, body := range []string{
		"a INTEGER ::= \u0663",
		"a INTEGER ::= 1\u0663",
		"T ::= [\u0663] INTEGER",
		"T ::= INTEGER { a(\u0663) }",
		"T ::= INTEGER (0..\u0663)  a T ::= 1",
		"a OBJECT IDENTIFIER ::= { 1 \u0663 }",
	} {
		schemaFails(t, body, "Unexpected character '\u0663'.")
	}
	// A name can have the letters of every script, and the digits of ASCII.
	mustSchema(t, hostileModule("T\u00e99 ::= INTEGER"))
	schemaFails(t, "T\u0663 ::= INTEGER", "Unexpected character '\u0663'.")

	// In XML too: the number of an item of a later version.
	schema := mustSchema(t, hostileModule("E ::= ENUMERATED { a(1), ... }"))
	if element, err := schema.FromXML("<E>7</E>", "E", 0); err != nil || read2(element.Integer()).Int64() != 7 {
		t.Errorf("got %v", err)
	}
	if _, err := schema.FromXML("<E>\u0663</E>", "E", 0); !isParseError(err) {
		t.Errorf("got %v", err)
	}
}

func TestNumbersWithTooManyDigits(t *testing.T) {
	// 4096 digits are read, in a time in proportion; megabytes of digits took a long time.
	value, err := mustSchema(t, hostileModule("a INTEGER ::= "+strings.Repeat("7", 4096))).Value("a")
	if err != nil || len(value.Value.Number.String()) != 4096 {
		t.Fatalf("got %v", err)
	}
	within(t, 1, func() {
		schemaFails(t, "a INTEGER ::= "+strings.Repeat("7", 4097), "A number of more than 4096 digits is not supported.")
		schemaFails(t, "a INTEGER ::= "+strings.Repeat("7", 2000000), "A number of more than 4096 digits is not supported.")
	})
}

func TestNamedBitWithAHugeNumber(t *testing.T) {
	// The number is the place of the bit: a value with it set has all the octets before it.
	for _, number := range []string{"1048576", "2000000000", "99999999999", "-1"} {
		schemaFails(t, "T ::= BIT STRING { a("+number+") }", "a: the number of a named bit must be from 0 to 1048575.")
	}
	schemaFails(t, "n INTEGER ::= 1048576 T ::= BIT STRING { a(n) }", "a: the number of a named bit must be from 0 to 1048575.")

	// The last bit allowed: 131,072 octets. The named numbers of an INTEGER have no limit.
	schema := mustSchema(t, hostileModule("T ::= BIT STRING { a(1048575) }  N ::= INTEGER { big(2000000000) }"))
	if element, err := schema.FromXML("<T><a/></T>", "T", 0); err != nil || len(read2(element.Bits()).Bytes) != 131072 {
		t.Errorf("got %v", err)
	}
	if element, err := schema.FromXML("<N><big/></N>", "N", 0); err != nil || read2(element.Integer()).Int64() != 2000000000 {
		t.Errorf("got %v", err)
	}
}

func TestConstraintThatIncludesItsOwnType(t *testing.T) {
	for _, body := range []string{
		"D ::= INTEGER (D)",
		"D ::= INTEGER (D) (D)",
		"D ::= INTEGER (0..5 | D)",
		"D ::= INTEGER (INCLUDES D)",
		"D ::= INTEGER (E)  E ::= D",
		"D ::= E (D)  E ::= INTEGER",
		"T ::= SEQUENCE { a INTEGER (1..3) (A) }  A ::= B  B ::= INTEGER (A)",
	} {
		schemaFails(t, body, "includes the type it is written for.")
	}
	// The text of the constraint is quoted in part.
	schemaFails(t, "D ::= INTEGER (0"+strings.Repeat(" | 0", 100000)+" | D)",
		"The constraint (0"+strings.Repeat(" | 0", 15)+" |... includes the type it is written for.")

	// Another type is included, or the type is in the constraint for something else.
	schema := mustSchema(t, hostileModule(
		"Small ::= INTEGER (0..9)  D ::= INTEGER (Small)  L ::= SEQUENCE (SIZE (0..2)) OF L  "+
			"S ::= SEQUENCE { a INTEGER, b S OPTIONAL } (WITH COMPONENTS { a (0..5) })"))
	decodes(t, schema, "D", "02 01 05", CheckConstraints)
	if _, err := schema.Decode(octets(t, "02 01 0A"), "D", CheckConstraints); !isParseError(err) {
		t.Errorf("got %v", err)
	}
}

func TestConstraintsThatIncludeTheSameTypeManyTimesAreTestedOnce(t *testing.T) {
	// Each type includes the next one twice: 2^60 tests, when every one was made again.
	schema := mustSchema(t, hostileModule(
		numbered(0, 59, func(i int) string { return fmt.Sprintf("A%d ::= INTEGER (A%d | A%d) ", i, i+1, i+1) })+"A60 ::= INTEGER (0..5)  "+
			numbered(0, 59, func(i int) string { return fmt.Sprintf("B%d ::= INTEGER (B%d) (B%d) ", i, i+1, i+1) })+"B60 ::= INTEGER (0..5)  "+
			"Loop ::= INTEGER (Loop2 | Loop2)  Loop2 ::= INTEGER (Loop | Loop)"))
	within(t, 1, func() {
		// 50 levels are followed: beyond them the constraint is not decided, and the value is taken.
		decodes(t, schema, "A20", "02 01 05", CheckConstraints)
		for _, typeName := range []string{"A20", "B20"} {
			_, err := schema.Decode(octets(t, "02 01 06"), typeName, CheckConstraints)
			parseFails(t, err, "the INTEGER is not allowed by the constraint")
		}
		for _, typeName := range []string{"A0", "B0", "Loop"} {
			decodes(t, schema, typeName, "02 01 06", CheckConstraints)
		}
	})
}

func TestChoicesOfTheSameChoiceManyTimesFindTheirTagsOnce(t *testing.T) {
	// Each CHOICE has the next one twice: its first tags were found again for each.
	text := hostileModule(
		numbered(0, 39, func(i int) string { return fmt.Sprintf("C%d ::= CHOICE { a C%d, b C%d } ", i, i+1, i+1) }) +
			"C40 ::= CHOICE { a INTEGER, b BOOLEAN }  T ::= SEQUENCE { c C0 OPTIONAL, n NULL }")
	schema := mustSchema(t, text)
	within(t, 1, func() {
		if decodes(t, schema, "T", "30 02 05 00", 0).Field("c") != nil {
			t.Error("the component is not there")
		}
		if decodes(t, schema, "T", "30 05 02 01 05 05 00", 0).Field("c") == nil {
			t.Error("the component is there")
		}
	})
	// A schema is used by many goroutines at once: each finds the same tags.
	shared := mustSchema(t, text)
	var all sync.WaitGroup
	failures := make(chan string, 64)
	for i := 0; i < 64; i++ {
		all.Add(1)
		go func(i int) {
			defer all.Done()
			data, there := "30 02 05 00", false
			if i%2 != 0 {
				data, there = "30 05 01 01 FF 05 00", true
			}
			element, err := shared.Decode(octets(t, data), "T", 0)
			if err != nil || (element.Field("c") != nil) != there {
				failures <- fmt.Sprintf("%s: %v", data, err)
			}
		}(i)
	}
	all.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}

// ---------------------------------------------------------------
// DER and CER.
// ---------------------------------------------------------------

func strictFails(t *testing.T, hex string, options DecodeOptions, message string) {
	t.Helper()
	nodes, err := Decode(octets(t, hex), options)
	if err == nil {
		err = nodes.ReadAll()
	}
	if !isParseError(err) || err.Error() != message {
		t.Errorf("%s: got %v, want %s", hex, err, message)
	}
}

// decimalReal gives a REAL with the text as its decimal form NR3, whatever the text is.
func decimalReal(text string) *Node {
	return NewNode(UniversalTag(TypeReal), append([]byte{0x03}, text...))
}

// decodedStrictly gives the error of decoding the node, written as BER, with the options.
func decodedStrictly(t *testing.T, node *Node, options DecodeOptions) error {
	t.Helper()
	data, err := Encode(BER, node)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Decode(data, options)
	return err
}

func TestDecimalRealInDERAndCER(t *testing.T) {
	decimalRealsWithTheStrictRules(t)
	// Without the strict rules, the numbers of ISO 6093 are read, and nothing else.
	for text, value := range map[string]float64{
		"1": 1, "+1": 1, "-1": -1, "  12": 12, "1.5": 1.5, "1,5": 1.5, ".5": 0.5, "5.": 5, "1E3": 1000, "1e-3": 0.001, "+1.5E+2": 150, "007": 7,
	} {
		if read, err := decimalReal(text).ReadReal(); err != nil || read != value {
			t.Errorf("%q: got %v, %v", text, read, err)
		}
	}
	for _, text := range []string{
		"", " ", "1 ", "\t1", "1\n", "NaN", "Infinity", "-Infinity", "0x10", "1_0", "1,000.5", "1.5.2", "E5", "1E", "1E+", ".", "+", "1 2",
		"\u00a01", strings.Repeat("1", 401),
	} {
		_, err := decimalReal(text).ReadReal()
		parseFails(t, err, "Invalid decimal REAL value (offset 0).")
	}
}

// decimalRealsWithTheStrictRules checks the one decimal form of a REAL that DER and CER take.
func decimalRealsWithTheStrictRules(t *testing.T) {
	t.Helper()
	canonicalDecimalRealsAreRead(t)
	const message = `a decimal REAL must be written as mantissa, ".E" and exponent, with no digit, sign or space that can be left out (11.3.2)`
	for _, text := range []string{
		"", "1", "1.5", "1.5E0", "1.E0", "1.E+1", "1.E-0", "+1.E+0", "10.E+0", "01.E+0", "0.E+0", "1.E01", "1.e+0", " 1.E+0", "1.E+0 ",
		"1,E+0", "1.E", ".E+0", "-.E+0", "1.E+", "1.E--1", "NaN", "0x1.E+0",
	} {
		for _, options := range []DecodeOptions{RequireDER, RequireCER} {
			if err := decodedStrictly(t, decimalReal(text), options); !isParseError(err) || !strings.Contains(err.Error(), message) {
				t.Errorf("%q: got %v", text, err)
			}
		}
	}
	// NR1 and NR2 are not DER.
	for _, form := range []byte{1, 2} {
		node := NewNode(UniversalTag(TypeReal), append([]byte{form}, "1.E+0"...))
		if err := decodedStrictly(t, node, RequireDER); !isParseError(err) || !strings.Contains(err.Error(), "a decimal REAL must use the NR3 form (11.3.2)") {
			t.Errorf("got %v", err)
		}
	}
}

// canonicalDecimalRealsAreRead checks that a REAL in the one decimal form is read, in DER and CER.
func canonicalDecimalRealsAreRead(t *testing.T) {
	t.Helper()
	// The one form: mantissa, ".E", exponent, with nothing that can be left out.
	for text, value := range map[string]float64{"1.E+0": 1, "-1.E+0": -1, "15.E-1": 1.5, "1.E1": 10, "25.E-2": 0.25, "-123.E10": -123e10} {
		node := decimalReal(text)
		if read, err := node.ReadReal(); err != nil || read != value {
			t.Errorf("%s: got %v, %v", text, read, err)
		}
		for _, options := range []DecodeOptions{RequireDER, RequireCER} {
			if err := decodedStrictly(t, node, options); err != nil {
				t.Errorf("%s: %v", text, err)
			}
		}
	}
}

func TestUniversalTypesWithoutAReaderAreCheckedInDER(t *testing.T) {
	for hex, message := range map[string]string{
		"08 01 00":       "External must use the constructed form (8.18.1)",
		"0B 01 00":       "EmbeddedPdv must use the constructed form (8.17.1)",
		"1D 01 00":       "CharacterString must use the constructed form (8.24.1)",
		"2E 03 04 01 41": "Time must use the primitive form (8.26)",
		"3F 1F 00":       "Date must use the primitive form (8.26)",
		"0E 00":          "the contents are not a valid Time (X.690 8.26)",
		"1F 20 01 20":    "the contents are not a valid TimeOfDay (X.690 8.26)",
		"1F 21 01 7F":    "the contents are not a valid DateTime (X.690 8.26)",
		"1F 22 02 50 00": "the contents are not a valid Duration (X.690 8.26)",
		"3F 23 00":       "OidIri must use the primitive form (8.21.1)",
		"3F 24 00":       "RelativeOidIri must use the primitive form (8.22.1)",
		"1F 23 01 FF":    "the contents are not a valid OidIri (X.690 8.21)",
		"1F 24 02 C0 80": "the contents are not a valid RelativeOidIri (X.690 8.22)",
		"0F 00":          "universal tag number 15 is not assigned (X.680, table 1)",
		"1F 25 00":       "universal tag number 37 is not assigned (X.680, table 1)",
		"3F 81 00 00":    "universal tag number 128 is not assigned (X.680, table 1)",
	} {
		strictFails(t, hex, RequireDER, "Not valid DER: "+message+" (offset 0).")
	}
	for _, hex := range []string{"28 00", "2B 00", "3D 00", "0E 01 50", "1F 1F 0A 32 30 32 36 2D 30 31 2D 33 31", "1F 23 00", "1F 24 03 2F 61 62"} {
		if _, err := Decode(octets(t, hex), RequireDER); err != nil {
			t.Errorf("%s: %v", hex, err)
		}
	}
}

func TestEmptyLastSegmentIsNotCER(t *testing.T) {
	segment := func(tag byte, first []byte, length int) []byte {
		contents := append(append([]byte{}, first...), make([]byte, length-len(first))...)
		return append([]byte{tag, 0x82, byte(length >> 8), byte(length)}, contents...)
	}
	join := func(parts ...[]byte) []byte {
		var all []byte
		for _, part := range parts {
			all = append(all, part...)
		}
		return all
	}
	// OCTET STRING: two segments of 1000 octets and an empty one.
	data := join([]byte{0x24, 0x80}, segment(0x04, nil, 1000), segment(0x04, nil, 1000), []byte{0x04, 0x00}, []byte{0x00, 0x00})
	_, err := Decode(data, RequireCER)
	parseFails(t, err, "Not valid CER: the last segment must not be empty (9.2) (offset 2010).")
	if _, err := Decode(data, 0); err != nil {
		t.Errorf("got %v", err)
	}
	// Without the empty segment it is CER.
	if _, err := Decode(join(data[:2010], []byte{0x00, 0x00}), RequireCER); err != nil {
		t.Errorf("got %v", err)
	}
	// BIT STRING: the last segment has the octet of the unused bits alone.
	bits := join([]byte{0x23, 0x80}, segment(0x03, []byte{0}, 1000), segment(0x03, []byte{0}, 1000), []byte{0x03, 0x01, 0x00}, []byte{0x00, 0x00})
	_, err = Decode(bits, RequireCER)
	parseFails(t, err, "Not valid CER: the last segment must not be empty (9.2) (offset 2010).")
}

func TestHeadersAloneAreCheckedInDERAndCER(t *testing.T) {
	for hex, message := range map[string]string{
		"01 02":       "Not valid DER: BOOLEAN must have one contents octet (8.2.1) (offset 0).",
		"21 01":       "Not valid DER: Boolean must use the primitive form (8.2.1) (offset 0).",
		"02 00":       "Not valid DER: INTEGER must have at least one contents octet (8.3.1) (offset 0).",
		"0A 00":       "Not valid DER: INTEGER must have at least one contents octet (8.3.1) (offset 0).",
		"05 01":       "Not valid DER: NULL must have no contents (8.8.2) (offset 0).",
		"06 00":       "OBJECT IDENTIFIER must have at least 1 content octet (offset 0).",
		"0D 00":       "RELATIVE-OID must have at least 1 content octet (offset 0).",
		"29 01":       "Not valid DER: Real must use the primitive form (8.5.1) (offset 0).",
		"00 00":       "Not valid DER: end-of-contents octets out of an indefinite-length encoding (8.1.5) (offset 0).",
		"10 00":       "Not valid DER: Sequence must use the constructed form (8.9.1) (offset 0).",
		"11 00":       "Not valid DER: Set must use the constructed form (8.11.1) (offset 0).",
		"08 01":       "Not valid DER: External must use the constructed form (8.18.1) (offset 0).",
		"0E 00":       "Not valid DER: the contents are not a valid Time (X.690 8.26) (offset 0).",
		"3F 23 01":    "Not valid DER: OidIri must use the primitive form (8.21.1) (offset 0).",
		"0F 00":       "Not valid DER: universal tag number 15 is not assigned (X.680, table 1) (offset 0).",
		"24 03":       "Not valid DER: strings must use the primitive form (10.2) (offset 0).",
		"03 00":       "Not valid DER: BIT STRING must have the unused bits octet (8.6.2) (offset 0).",
		"30 02 05 01": "Not valid DER: NULL must have no contents (8.8.2) (offset 2).",
	} {
		strictFails(t, hex, NoData|RequireDER, message)
	}
	for hex, message := range map[string]string{
		"04 80":             "Indefinite length is not allowed for a primitive encoding (offset 0).",
		"04 82 03 E9":       "Not valid CER: strings longer than 1000 octets must be constructed (9.2) (offset 0).",
		"30 80 00 00 00 00": "Not valid CER: end-of-contents octets out of an indefinite-length encoding (8.1.5) (offset 4).",
		"30 80 00 01":       "Not valid CER: end-of-contents octets out of an indefinite-length encoding (8.1.5) (offset 2).",
		"A0 80 20 00":       "Not valid CER: constructed encodings must use the indefinite length form (9.1) (offset 2).",
	} {
		strictFails(t, hex, NoData|RequireCER, message)
	}
	// Headers that are valid are still read: a node inside another comes after it.
	for hex, count := range map[string]int{
		"30 06 02 01 01 01 05 00": 4, "04 82 03 E8": 1, "06 03": 1, "31 00": 1, "A0 03 0C 01": 2, "1F 1F 0A": 1,
	} {
		if nodes, err := Decode(octets(t, hex), NoData|RequireDER); err != nil || nodes.Len() != count {
			t.Errorf("%s: got %v", hex, err)
		}
	}
	if nodes, err := Decode(octets(t, "30 80 24 80 04 03 00 00 A0 80 05 00 00 00 00 00"), NoData|RequireCER); err != nil || nodes.Len() != 8 {
		t.Errorf("got %v", err)
	}
}

func TestValueEqualToTheDefaultIsNotDER(t *testing.T) {
	schema := mustSchema(t, "M DEFINITIONS IMPLICIT TAGS ::= BEGIN "+
		"T ::= SEQUENCE { "+
		"n [0] NULL DEFAULT NULL, "+
		"u [1] UTCTime DEFAULT \"2601311200Z\", "+
		"g [2] GeneralizedTime DEFAULT \"20260131130000+0100\", "+
		"r [3] RELATIVE-OID DEFAULT { 8571 3 2 }, "+
		"o [4] OCTET STRING DEFAULT '0000000111111111'B, "+
		"s [5] SEQUENCE { id OBJECT IDENTIFIER, part RELATIVE-OID } DEFAULT { id { 1 2 3 }, part { 4 5 } } } END")
	for component, data := range map[string]string{
		"n": "30 02 80 00",
		"u": "30 0F 81 0D 32 36 30 31 33 31 31 32 30 30 30 30 5A",
		"g": "30 11 82 0F 32 30 32 36 30 31 33 31 31 32 30 30 30 30 5A",
		"r": "30 06 83 04 C2 7B 03 02",
		"o": "30 04 84 02 01 FF",
		"s": "30 0A A5 08 06 02 2A 03 0D 02 04 05",
	} {
		_, err := schema.Decode(octets(t, data), "T", RequireDER)
		parseFails(t, err, "T."+component+": Not valid DER: a value equal to the DEFAULT must not be encoded (11.5)")
		// Without the strict rules the value is read.
		if element, err := schema.Decode(octets(t, data), "T", 0); err != nil || element.Field(component).IsDefault() {
			t.Errorf("%s: %v", component, err)
		}
	}
	// CER: the same, with its lengths.
	_, err := schema.Decode(octets(t, "30 80 83 04 C2 7B 03 02 00 00"), "T", RequireCER)
	parseFails(t, err, "T.r: Not valid CER: a value equal to the DEFAULT must not be encoded (11.5)")
	// A value that is not the DEFAULT is DER.
	decodes(t, schema, "T", "30 06 83 04 C2 7B 03 03", RequireDER)
	// The encoder leaves out a value equal to the DEFAULT, written in any way.
	when := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	encodes(t, schema, "T", map[string]any{
		"n": nil, "u": when, "g": when.In(time.FixedZone("", 3600)), "r": "8571.3.2", "o": []byte{0x01, 0xff},
		"s": map[string]any{"id": "1.2.3", "part": "4.5"},
	}, "30 00")
	encodes(t, schema, "T", map[string]any{"u": "260131120000Z", "g": "20260131120000Z"}, "30 00")
	encodes(t, schema, "T", map[string]any{"u": when.Add(time.Second), "o": []byte{0x01}}, "30 12 81 0D 32 36 30 31 33 31 31 32 30 30 30 31 5A 84 01 01")
}

func TestComponentsOfASetInTheOrderOfTheirTags(t *testing.T) {
	schema := mustSchema(t, "M DEFINITIONS IMPLICIT TAGS ::= BEGIN S ::= SET { a [1] INTEGER, b [0] INTEGER, c BOOLEAN, d [APPLICATION 0] NULL } END")
	inOrder := "31 0B 01 01 FF 40 00 80 01 02 81 01 01"
	for _, data := range []string{inOrder, "31 0B 81 01 01 80 01 02 01 01 FF 40 00"} {
		if element := decodes(t, schema, "S", data, 0); read2(element.Field("a").Integer()).Int64() != 1 {
			t.Errorf("%s: a is 1", data)
		}
	}
	decodes(t, schema, "S", inOrder, RequireDER)
	for _, data := range []string{"31 0B 81 01 01 80 01 02 01 01 FF 40 00", "31 0B 01 01 FF 80 01 02 40 00 81 01 01"} {
		_, err := schema.Decode(octets(t, data), "S", RequireDER)
		parseFails(t, err, "Not valid DER: SET components must be in tag order, SET OF components in encoding order (10.3, 11.6) (offset 0).")
	}
}

func TestMessagesQuoteTheStartOfTheText(t *testing.T) {
	// 64 characters, as the other MiniBer libraries count them: one that takes two there is not cut.
	long := strings.Repeat("x", 63) + "\U0001F600" + "yyy"
	if got := shortText(long); got != strings.Repeat("x", 63)+"..." {
		t.Errorf("got %s", got)
	}
	if got := shortText("\U0001F600" + strings.Repeat("x", 100)); got != "\U0001F600"+strings.Repeat("x", 62)+"..." {
		t.Errorf("got %s", got)
	}
	if got := shortText(strings.Repeat("\u00e9", 64)); got != strings.Repeat("\u00e9", 64) {
		t.Errorf("got %s", got)
	}
	if got := shortText(strings.Repeat("\u00e9", 65)); got != strings.Repeat("\u00e9", 64)+"..." {
		t.Errorf("got %s", got)
	}
}
