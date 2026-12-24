package miniber

import (
	"bytes"
	"errors"
	"io/fs"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustSchema(t *testing.T, text string) *Schema {
	t.Helper()
	schema, err := ParseSchema(text)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

const demoModule = `
Demo DEFINITIONS EXPLICIT TAGS ::= BEGIN
  Flags ::= BIT STRING { read(0), write(1), exec(2) }
  Level ::= ENUMERATED { low(0), high(1) }
  Rec ::= SEQUENCE { id INTEGER { first(1) }, ok BOOLEAN DEFAULT FALSE, flags Flags DEFAULT '1'B, name [0] UTF8String OPTIONAL,
    when [1] IMPLICIT GeneralizedTime OPTIONAL, ..., extra [5] INTEGER OPTIONAL }
  Bag ::= SET { a INTEGER, b [0] IMPLICIT OCTET STRING, ship-to BOOLEAN DEFAULT TRUE }
  Many ::= SET OF INTEGER
  List ::= SEQUENCE OF UTF8String
  Text ::= PrintableString (SIZE (1..4) ^ FROM ("A".."Z"))
  Pick ::= CHOICE { i INTEGER, s IA5String, n NULL, ... }
  Algo ::= SEQUENCE { algorithm OBJECT IDENTIFIER, parameters ANY DEFINED BY algorithm OPTIONAL }
  Times ::= SEQUENCE { u UTCTime, g GeneralizedTime, d DATE OPTIONAL, t TIME-OF-DAY OPTIONAL, dt DATE-TIME OPTIONAL }
  Misc ::= SEQUENCE { level Level, real REAL OPTIONAL, oid OBJECT IDENTIFIER OPTIONAL, rel RELATIVE-OID OPTIONAL,
    data OCTET STRING OPTIONAL, nothing NULL OPTIONAL, pick Pick OPTIONAL }
  Boxed ::= SEQUENCE { inner OCTET STRING (CONTAINING Level) }
  limit INTEGER ::= 42
END`

const tableModule = `
Tab DEFINITIONS IMPLICIT TAGS ::= BEGIN
  ATTR ::= CLASS { &id OBJECT IDENTIFIER UNIQUE, &Type } WITH SYNTAX { TYPE &Type ID &id }
  at-name ATTR ::= { TYPE UTF8String ID { 1 2 3 1 } }
  at-age ATTR ::= { TYPE INTEGER (0..150) ID { 1 2 3 2 } }
  Known ATTR ::= { at-name | at-age }
  Attribute ::= SEQUENCE { type ATTR.&id({Known}), values SET OF ATTR.&Type({Known}{@type}) }
  One ::= SEQUENCE { type ATTR.&id({Known}), value ATTR.&Type({Known}{@type}) }
  Wrapped ::= SEQUENCE { type ATTR.&id({Known}), value OCTET STRING (CONTAINING ATTR.&Type({Known}{@type})) }
  Outer ::= SEQUENCE { kind ATTR.&id({Known}), inner SEQUENCE { value ATTR.&Type({Known}{@kind}) } }
END`

func octets(t *testing.T, text string) []byte {
	t.Helper()
	data, err := hexBytes(strings.Fields(text))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// encodes checks that a value of a type is encoded to the octets given.
func encodes(t *testing.T, schema *Schema, typeName string, value any, want string) []byte {
	t.Helper()
	data, err := schema.Encode(typeName, value, DER)
	if err != nil {
		t.Fatalf("%s: %v", typeName, err)
	}
	if got := hexOf(data); got != want {
		t.Fatalf("%s: got %s, want %s", typeName, got, want)
	}
	return data
}

// refuses checks that a value is not one of the type, and that the error is a *ValueError.
func refuses(t *testing.T, schema *Schema, typeName string, value any, message string) {
	t.Helper()
	_, err := schema.Encode(typeName, value, DER)
	var failure *ValueError
	if !errors.As(err, &failure) {
		t.Fatalf("%s: got %v, want a *ValueError", typeName, err)
	}
	if !strings.Contains(err.Error(), message) {
		t.Fatalf("%s: got %q, want it to say %q", typeName, err.Error(), message)
	}
}

func decodes(t *testing.T, schema *Schema, typeName, data string, options DecodeOptions) *Element {
	t.Helper()
	element, err := schema.Decode(octets(t, data), typeName, options)
	if err != nil {
		t.Fatalf("%s: %v", typeName, err)
	}
	return element
}

func TestSchemaGivesItsModulesTypesAndValues(t *testing.T) {
	demo, table := mustSchema(t, demoModule), mustSchema(t, tableModule)
	if len(demo.Modules()) != 1 || len(demo.Diagnostics()) != 0 || demo.Module("Demo").Name != "Demo" || demo.Module("None") != nil {
		t.Fatal("modules")
	}
	rec, err := demo.Type("Rec")
	if err != nil || rec.Kind != KindSequence {
		t.Fatal("Rec", err)
	}
	if qualified, _ := demo.Type("Demo.Rec"); qualified != rec {
		t.Fatal("Demo.Rec")
	}
	var failure *ValueError
	if _, err := demo.Type("Nothing"); !errors.As(err, &failure) {
		t.Fatalf("Nothing: %v", err)
	}
	if limit, err := demo.Value("limit"); err != nil || limit.Value.Number.Int64() != 42 {
		t.Fatal("limit", err)
	}
	if class, err := table.Class("ATTR"); err != nil || len(class.Fields) != 2 {
		t.Fatal("ATTR", err)
	}
	if age, err := table.Object("at-age"); err != nil || age.Get("id").Value.ObjectIdentifier != "1.2.3.2" {
		t.Fatal("at-age", err)
	}
	if known, err := table.ObjectSet("Known"); err != nil || len(known.Objects) != 2 {
		t.Fatal("Known", err)
	}
	if _, err := table.Class("NONE"); err == nil {
		t.Fatal("NONE")
	}
}

func TestModuleThatIsNotValidGivesSchemaErrorWithThePosition(t *testing.T) {
	_, err := ParseSchema("Bad DEFINITIONS ::= BEGIN A ::= SEQUENCE { a INTEGER, END")
	var failure *SchemaError
	if !errors.As(err, &failure) || failure.Line != 1 || failure.Column <= 1 || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("got %v", err)
	}
	if _, err := ParseSchema(""); !errors.As(err, &failure) {
		t.Fatalf("empty text: %v", err)
	}
	if schema, err := ParseSchema(); err != nil || len(schema.Modules()) != 0 {
		t.Fatal("no texts", err)
	}
}

func TestValuesAreEncodedFromMapsAndDecodedBack(t *testing.T) {
	demo := mustSchema(t, demoModule)
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	data, err := demo.Encode("Rec", map[string]any{"id": 5, "ok": true, "name": "abc", "when": when}, DER)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := demo.Decode(data, "Rec", RequireDER)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := rec.Field("id").Int64(); id != 5 {
		t.Fatal("id")
	}
	if ok, _ := rec.Field("ok").Boolean(); !ok {
		t.Fatal("ok")
	}
	if name, _ := rec.Get("name").Text(); name != "abc" {
		t.Fatal("name")
	}
	if read, _ := rec.Field("when").Time(); !read.Equal(when) {
		t.Fatal("when", read)
	}
	if rec.Field("nothing") != nil || rec.Get("name.inner") != nil {
		t.Fatal("what is not there")
	}
	again, err := demo.EncodeElement(rec, DER)
	if err != nil || hexOf(again) != hexOf(data) {
		t.Fatal("EncodeElement", err)
	}
	refuses(t, demo, "Rec", map[string]any{"ok": true}, "component id is missing")
	refuses(t, demo, "Rec", map[string]any{"id": 1, "none": 2}, "none is not a component")
	refuses(t, demo, "Rec", 7, "expected a map")
	refuses(t, demo, "Rec", map[string]any{"id": "second"}, "second is not a named number")
}

func TestDefaultValuesAreLeftOutAndGivenBackAsDefaults(t *testing.T) {
	demo := mustSchema(t, demoModule)
	data := encodes(t, demo, "Rec", map[string]any{"id": "first", "ok": false, "flags": BitString{[]byte{0x80}, 7}}, "30 03 02 01 01")
	rec, err := demo.Decode(data, "Rec", 0)
	if err != nil {
		t.Fatal(err)
	}
	ok := rec.Field("ok")
	if value, _ := ok.Boolean(); rec.Field("id").NamedValue() != "first" || !ok.IsDefault() || value || ok.Node() != nil {
		t.Fatal("defaults")
	}
	if bits, _ := rec.Field("flags").Bits(); bits.String() != "1" {
		t.Fatal("flags")
	}
	if !strings.Contains(rec.String(), "id first(1)") {
		t.Fatal(rec.String())
	}
	// Strict rules refuse a value equal to the DEFAULT.
	if _, err := demo.Decode(octets(t, "30 06 02 01 01 01 01 00"), "Rec", RequireDER); err == nil || !strings.Contains(err.Error(), "11.5") {
		t.Fatalf("got %v", err)
	}
}

func TestNamesAreMatchedWithoutHyphensAndCase(t *testing.T) {
	demo := mustSchema(t, demoModule)
	// DER: the components of a SET in the order of their tags.
	const want = "31 0A 01 01 00 02 01 01 80 02 AB CD"
	for _, key := range []string{"ship-to", "shipTo", "ship_to", "ShipTo"} {
		encodes(t, demo, "Bag", map[string]any{key: false, "b": []byte{0xab, 0xcd}, "a": 1}, want)
	}
}

func TestListsSetOfInOrderChoices(t *testing.T) {
	demo := mustSchema(t, demoModule)
	encodes(t, demo, "Many", []int{3, 1, 2}, "31 09 02 01 01 02 01 02 02 01 03")
	encodes(t, demo, "Many", []any{big.NewInt(2), int64(1)}, "31 06 02 01 01 02 01 02")
	encodes(t, demo, "List", []string{"a", "b"}, "30 06 0C 01 61 0C 01 62")
	refuses(t, demo, "List", "ab", "expected a slice")
	refuses(t, demo, "List", []any{1}, "List[0]: expected string, found int")
	encodes(t, demo, "Pick", &Choice{"i", 7}, "02 01 07")
	encodes(t, demo, "Pick", Choice{"i", 7}, "02 01 07")
	encodes(t, demo, "Pick", map[string]any{"s": "hi"}, "16 02 68 69")
	encodes(t, demo, "Pick", map[string]any{"n": nil}, "05 00")
	refuses(t, demo, "Pick", map[string]any{"z": 1}, "z is not an alternative")
	refuses(t, demo, "Pick", 7, "expected *Choice")

	unknown := decodes(t, demo, "Pick", "04 01 00", 0)
	if unknown.Choice() != "" || unknown.Chosen().Name() != "?" {
		t.Fatal("unknown alternative")
	}
	if again, err := demo.EncodeElement(unknown, DER); err != nil || hexOf(again) != "04 01 00" {
		t.Fatal("unknown alternative, encoded", err)
	}
	picked := decodes(t, demo, "Pick", "02 01 07", 0)
	if value, _ := picked.Integer(); picked.Choice() != "i" || value.Int64() != 7 || picked.String() != "i : 7" {
		t.Fatal("picked")
	}
	if value, _ := picked.Get("i").Int64(); value != 7 {
		t.Fatal("picked.i")
	}
	if _, err := demo.Decode(octets(t, "04 01 00"), "Level", 0); !isParseError(err) {
		t.Fatalf("got %v", err)
	}
}

func TestTheOtherTypes(t *testing.T) {
	demo := mustSchema(t, demoModule)
	data, err := demo.Encode("Misc", map[string]any{
		"level": "high", "real": 1.5, "oid": "1.2.840", "rel": "5.6", "data": []byte{1, 2}, "nothing": nil,
		"pick": &Choice{"s", "x"},
	}, DER)
	if err != nil {
		t.Fatal(err)
	}
	misc, err := demo.Decode(data, "Misc", RequireDER)
	if err != nil {
		t.Fatal(err)
	}
	if level, _ := misc.Field("level").Int64(); level != 1 || misc.Field("level").NamedValue() != "high" {
		t.Fatal("level")
	}
	if number, _ := misc.Field("real").Real(); number != 1.5 {
		t.Fatal("real")
	}
	if oid, _ := misc.Field("oid").ObjectIdentifier(); oid != "1.2.840" {
		t.Fatal("oid")
	}
	if rel, _ := misc.Field("rel").ObjectIdentifier(); rel != "5.6" {
		t.Fatal("rel")
	}
	if data, _ := misc.Field("data").Bytes(); len(data) != 2 {
		t.Fatal("data")
	}
	if misc.Field("nothing") == nil || misc.Field("nothing").Value() != nil {
		t.Fatal("nothing")
	}
	if text, _ := misc.Get("pick.s").Text(); text != "x" {
		t.Fatal("pick")
	}
	if !strings.Contains(misc.String(), `pick s : "x"`) || !strings.Contains(misc.String(), "nothing NULL") {
		t.Fatal(misc.String())
	}
	// NULL is absent when its key is; it is there when the key is, with nothing for it.
	encodes(t, demo, "Misc", map[string]any{"level": 0}, "30 03 0A 01 00")
	encodes(t, demo, "Misc", map[string]any{"level": 0, "nothing": nil}, "30 05 0A 01 00 05 00")
	encodes(t, demo, "Misc", map[string]any{"level": 0, "real": math.Inf(1)}, "30 06 0A 01 00 09 01 40")
	// An item the type doesn't have is refused in every mode: the type is not extensible.
	if _, err := demo.Decode(octets(t, "30 03 0A 01 07"), "Misc", 0); err == nil || !strings.Contains(err.Error(), "not an item") {
		t.Fatalf("got %v", err)
	}
	// Named bits, by their names; the zero bits at the end are not written.
	encodes(t, demo, "Flags", []string{"write"}, "03 02 06 40")
	encodes(t, demo, "Flags", []byte{0x40}, "03 02 06 40")
	flags := decodes(t, demo, "Flags", "03 02 05 A0", 0)
	if names := strings.Join(flags.NamedBits(), " "); names != "read exec" {
		t.Fatal(names)
	}
	refuses(t, demo, "Flags", []string{"none"}, "none is not a named bit")
}

func TestReadersOfAnotherKindGiveValueError(t *testing.T) {
	demo := mustSchema(t, demoModule)
	rec := decodes(t, demo, "Rec", "30 03 02 01 05", 0)
	var failure *ValueError
	id := rec.Field("id")
	if _, err := id.Boolean(); !errors.As(err, &failure) || err.Error() != "id is INTEGER { first(1) }, not BOOLEAN." {
		t.Fatalf("got %v", err)
	}
	if _, err := id.Text(); !errors.As(err, &failure) {
		t.Fatal("Text")
	}
	if _, err := id.Bytes(); !errors.As(err, &failure) {
		t.Fatal("Bytes")
	}
	if _, err := id.Bits(); !errors.As(err, &failure) {
		t.Fatal("Bits")
	}
	if _, err := id.Real(); !errors.As(err, &failure) {
		t.Fatal("Real")
	}
	if _, err := id.ObjectIdentifier(); !errors.As(err, &failure) {
		t.Fatal("ObjectIdentifier")
	}
	if _, err := id.Time(); !errors.As(err, &failure) {
		t.Fatal("Time")
	}
	if _, err := id.TimeOfDay(); !errors.As(err, &failure) {
		t.Fatal("TimeOfDay")
	}
	if _, err := rec.Integer(); !errors.As(err, &failure) {
		t.Fatal("Integer")
	}
	// Nothing is read from an element that is not there, and nothing stops.
	var none *Element
	if _, err := none.Field("x").Int64(); !errors.As(err, &failure) {
		t.Fatal("nil")
	}
	if none.Get("a.b") != nil || none.Kind() != KindOpenType || none.String() != "" || none.Name() != "" {
		t.Fatal("nil element")
	}
	big := decodes(t, demo, "Many", "31 0B 02 09 01 00 00 00 00 00 00 00 00", 0)
	if _, err := big.Items()[0].Int64(); !isParseError(err) {
		t.Fatalf("got %v", err)
	}
}

func TestTimesWithASchema(t *testing.T) {
	demo := mustSchema(t, demoModule)
	u := time.Date(2026, 12, 12, 10, 30, 0, 0, time.UTC)
	data, err := demo.Encode("Times", map[string]any{
		"u": u, "g": "20261212103000.5Z", "d": "2026-12-12", "t": "10:30:15", "dt": "2026-12-12T10:30:15",
	}, DER)
	if err != nil {
		t.Fatal(err)
	}
	times, err := demo.Decode(data, "Times", 0)
	if err != nil {
		t.Fatal(err)
	}
	if read, _ := times.Field("u").Time(); !read.Equal(u) {
		t.Fatal("u")
	}
	if text, _ := times.Field("u").Text(); text != "261212103000Z" {
		t.Fatal(text)
	}
	if read, _ := times.Field("g").Time(); !read.Equal(u.Add(500 * time.Millisecond)) {
		t.Fatal("g", read)
	}
	if read, _ := times.Field("d").Time(); !read.Equal(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("d", read)
	}
	if read, _ := times.Field("t").TimeOfDay(); read != 10*time.Hour+30*time.Minute+15*time.Second {
		t.Fatal("t", read)
	}
	if read, _ := times.Field("dt").Time(); !read.Equal(time.Date(2026, 12, 12, 10, 30, 15, 0, time.UTC)) {
		t.Fatal("dt", read)
	}
	if again, err := demo.EncodeElement(times, DER); err != nil || hexOf(again) != hexOf(data) {
		t.Fatal("encoded again", err)
	}
	bad, err := demo.Encode("Times", map[string]any{"u": u, "g": u, "d": "2026-13-40"}, DER)
	if err != nil {
		t.Fatal(err)
	}
	read, err := demo.Decode(bad, "Times", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := read.Field("d").Time(); !isParseError(err) {
		t.Fatalf("got %v", err)
	}
	refuses(t, demo, "Times", map[string]any{"u": 5, "g": u}, "expected time.Time")
}

func TestConstraintsAreCheckedWhenAsked(t *testing.T) {
	demo := mustSchema(t, demoModule)
	text, _ := demo.Type("Text")
	checked := SchemaEncoder{Schema: demo, Rules: DER, CheckConstraints: true}
	if data, err := checked.Encode(text, "AB"); err != nil || hexOf(data) != "13 02 41 42" {
		t.Fatal(err)
	}
	encodes(t, demo, "Text", "ABCDE", "13 05 41 42 43 44 45")
	_, err := checked.Encode(text, "ABCDE")
	var failure *ValueError
	if !errors.As(err, &failure) ||
		err.Error() != `Text: the size 5 is not allowed by the constraint (SIZE (1..4) ^ FROM ("A".."Z")).` {
		t.Fatalf("got %v", err)
	}
	if _, err := demo.Decode(octets(t, "13 02 41 62"), "Text", CheckConstraints); err == nil || !strings.Contains(err.Error(), "the character 'b'") {
		t.Fatalf("got %v", err)
	}
	if text, _ := decodes(t, demo, "Text", "13 02 41 62", 0).Text(); text != "Ab" {
		t.Fatal(text)
	}
}

func TestAnyDefinedByWithATableOfTypes(t *testing.T) {
	demo := mustSchema(t, demoModule)
	data := encodes(t, demo, "Algo", map[string]any{"algorithm": "1.2.3", "parameters": NewInt(7)}, "30 07 06 02 2A 03 02 01 07")
	plain, err := demo.Decode(data, "Algo", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, isNode := plain.Field("parameters").Value().(*Node); plain.Field("parameters").DefinedValue() != nil || !isNode {
		t.Fatal("without a table")
	}
	algo, _ := demo.Type("Algo")
	level, _ := demo.Type("Level")
	rec, _ := demo.Type("Rec")
	if _, err := (SchemaDecoder{Schema: demo, DefinedBy: map[string]*Type{"1.2.3": level}}).Decode(data, algo); !isParseError(err) {
		t.Fatalf("got %v", err)
	}
	typed, err := SchemaDecoder{Schema: demo, DefinedBy: map[string]*Type{"1.2.3": rec.Components[0].Type, "9.9": level}}.Decode(data, algo)
	if err != nil {
		t.Fatal(err)
	}
	if value, _ := typed.Field("parameters").DefinedValue().Int64(); value != 7 || !strings.Contains(typed.String(), "-- 7") {
		t.Fatal(typed.String())
	}
	encodes(t, demo, "Algo", map[string]any{"algorithm": "1.2.3", "parameters": []byte{2, 1, 7}}, hexOf(data))
	if again, err := demo.EncodeElement(typed, DER); err != nil || hexOf(again) != hexOf(data) {
		t.Fatal("encoded again", err)
	}
	refuses(t, demo, "Algo", map[string]any{"algorithm": "1.2.3", "parameters": 7}, "give a *Node")
	refuses(t, demo, "Algo", map[string]any{"algorithm": "1.2.3", "parameters": []byte{2, 1, 7, 5, 0}}, "exactly one")
}

func TestOpenTypesWithTheTypeTheObjectSetGives(t *testing.T) {
	table := mustSchema(t, tableModule)
	data := encodes(t, table, "Attribute", map[string]any{"type": "1.2.3.2", "values": []int{40, 41}},
		"30 0D 06 03 2A 03 02 31 06 02 01 28 02 01 29")
	attribute, err := table.Decode(data, "Attribute", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i, item := range attribute.Field("values").Items() {
		if value, _ := item.DefinedValue().Int64(); value != int64(40+i) {
			t.Fatal("values", i)
		}
	}
	if again, err := table.EncodeElement(attribute, DER); err != nil || hexOf(again) != hexOf(data) {
		t.Fatal("encoded again", err)
	}
	one := encodes(t, table, "One", map[string]any{"type": "1.2.3.1", "value": "abc"}, "30 0A 06 03 2A 03 01 0C 03 61 62 63")
	if element, _ := table.Decode(one, "One", 0); element != nil {
		if text, _ := element.Field("value").DefinedValue().Text(); text != "abc" {
			t.Fatal("One")
		}
	}
	encodes(t, table, "One", map[string]any{"type": "1.2.3.1", "value": NewNull()}, "30 07 06 03 2A 03 01 05 00")
	wrapped := encodes(t, table, "Wrapped", map[string]any{"type": "1.2.3.2", "value": 40}, "30 0A 06 03 2A 03 02 04 03 02 01 28")
	if element, err := table.Decode(wrapped, "Wrapped", 0); err != nil {
		t.Fatal(err)
	} else if value, _ := element.Field("value").DefinedValue().Int64(); value != 40 {
		t.Fatal("Wrapped")
	}
	outer := encodes(t, table, "Outer", map[string]any{"kind": "1.2.3.2", "inner": map[string]any{"value": 40}},
		"30 0A 06 03 2A 03 02 30 03 02 01 28")
	if element, err := table.Decode(outer, "Outer", 0); err != nil {
		t.Fatal(err)
	} else if value, _ := element.Get("inner.value").DefinedValue().Int64(); value != 40 {
		t.Fatal("Outer")
	}
	refuses(t, table, "One", map[string]any{"type": "1.2.3.9", "value": "abc"}, "give a *Node")
	_, err = table.Decode(octets(t, "30 07 06 03 2A 03 09 05 00"), "One", CheckConstraints)
	if err == nil || !strings.Contains(err.Error(), "not of an object of the set Known") {
		t.Fatalf("got %v", err)
	}
}

func TestContentsConstraints(t *testing.T) {
	demo := mustSchema(t, demoModule)
	data := encodes(t, demo, "Boxed", map[string]any{"inner": "high"}, "30 05 04 03 0A 01 01")
	boxed, err := demo.Decode(data, "Boxed", 0)
	if err != nil {
		t.Fatal(err)
	}
	if boxed.Field("inner").DefinedValue().NamedValue() != "high" {
		t.Fatal("inner")
	}
	encodes(t, demo, "Boxed", map[string]any{"inner": []byte{0x0a, 0x01, 0x01}}, hexOf(data))
	// Contents that are not a value of the type are refused when the constraints are checked.
	if left := decodes(t, demo, "Boxed", "30 03 04 01 FF", 0); left.Field("inner").DefinedValue() != nil {
		t.Fatal("left as it is")
	}
	if _, err := demo.Decode(octets(t, "30 03 04 01 FF"), "Boxed", CheckConstraints); !isParseError(err) {
		t.Fatalf("got %v", err)
	}
}

func TestDecodedElementsAreMixedWithNewValues(t *testing.T) {
	demo := mustSchema(t, demoModule)
	first, err := demo.Encode("Rec", map[string]any{"id": 5, "name": "abc"}, DER)
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := demo.Decode(first, "Rec", 0)
	encodes(t, demo, "Rec", map[string]any{"id": 6, "name": rec.Field("name")}, "30 0A 02 01 06 A0 05 0C 03 61 62 63")
	withUnknown := decodes(t, demo, "Rec", "30 06 02 01 05 87 01 00", 0)
	if len(withUnknown.UnknownExtensions()) != 1 {
		t.Fatal("unknown extensions")
	}
	if again, err := demo.EncodeElement(withUnknown, DER); err != nil || hexOf(again) != "30 06 02 01 05 87 01 00" {
		t.Fatal("encoded again", err)
	}
	if _, err := demo.EncodeElement(nil, DER); err == nil {
		t.Fatal("nil element")
	}
}

func TestNodesWithASchema(t *testing.T) {
	demo := mustSchema(t, demoModule)
	node, err := demo.ToNode("Rec", map[string]any{"id": 5})
	if err != nil || node.Tag() != TagSequence {
		t.Fatal(err)
	}
	element, err := demo.DecodeNode(node, "Rec", 0)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := element.Field("id").Int64(); id != 5 {
		t.Fatal("id")
	}
	if _, err := demo.DecodeNode(nil, "Rec", 0); err == nil {
		t.Fatal("nil node")
	}
	if _, err := demo.DecodeNode(node, "None", 0); err == nil {
		t.Fatal("no such type")
	}
	if _, err := demo.Decode(nil, "Rec", 0); !isParseError(err) {
		t.Fatalf("no data: %v", err)
	}
	if _, err := demo.Decode(octets(t, "05 00 05 00"), "Rec", 0); !isParseError(err) {
		t.Fatalf("two values: %v", err)
	}
	if _, err := (SchemaDecoder{}).Decode(nil, nil); err == nil {
		t.Fatal("no schema")
	}
	if _, err := (SchemaEncoder{}).Encode(nil, 1); err == nil {
		t.Fatal("no schema")
	}
}

// A schema is read once and used by many goroutines at once.
func TestSchemaIsUsedByManyGoroutines(t *testing.T) {
	table := mustSchema(t, tableModule)
	var wait sync.WaitGroup
	failures := make(chan error, 64)
	for g := 0; g < 16; g++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for i := 0; i < 200; i++ {
				data, err := table.Encode("Attribute", map[string]any{"type": "1.2.3.2", "values": []int{i % 150}}, DER)
				if err == nil {
					_, err = table.Decode(data, "Attribute", RequireDER|CheckConstraints)
				}
				if err != nil {
					failures <- err
					return
				}
			}
		}()
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
}

// The same answers as the other MiniBer libraries, on constraints of every form.
func TestConstraintsOfEveryForm(t *testing.T) {
	schema := mustSchema(t, `C DEFINITIONS ::= BEGIN
 Small ::= INTEGER (0..9)
 Digit ::= INTEGER (Small)
 L ::= SEQUENCE OF INTEGER
 L2 ::= L (WITH COMPONENT (0..5))
 P ::= SEQUENCE { a INTEGER, b BOOLEAN OPTIONAL }
 P2 ::= P (WITH COMPONENTS { ..., a (1..3), b ABSENT })
 E ::= INTEGER (1 | 3 | 10..20, ...)
 X ::= INTEGER (ALL EXCEPT 5)
 S ::= OCTET STRING (SIZE (2))
 Pick ::= CHOICE { i INTEGER, s IA5String }
 Pick2 ::= Pick (WITH COMPONENTS { i })
END`)
	for _, c := range []struct{ typeName, data, want string }{
		{"Digit", "02 01 05", "ok"},
		{"Digit", "02 01 0A", "Digit: the INTEGER is not allowed by the constraint (Small) (offset 0)."},
		{"L2", "30 06 02 01 01 02 01 05", "ok"},
		{"L2", "30 03 02 01 06", "L2: the value is not allowed by the constraint (WITH COMPONENT (0..5)) (offset 0)."},
		{"P2", "30 03 02 01 02", "ok"},
		{"P2", "30 03 02 01 04", "P2: the value of a is not allowed by the constraint (WITH COMPONENTS { ..., a (1..3), b ABSENT }) (offset 0)."},
		{"P2", "30 06 02 01 02 01 01 FF", "P2: the presence of b is not allowed by the constraint (WITH COMPONENTS { ..., a (1..3), b ABSENT }) (offset 0)."},
		{"E", "02 01 03", "ok"},
		{"E", "02 01 04", "ok"},
		{"X", "02 01 05", "X: the INTEGER is not allowed by the constraint (ALL EXCEPT 5) (offset 0)."},
		{"X", "02 01 06", "ok"},
		{"S", "04 02 01 02", "ok"},
		{"S", "04 01 01", "S: the size 1 is not allowed by the constraint (SIZE (2)) (offset 0)."},
		{"Pick2", "02 01 01", "ok"},
		{"Pick2", "16 01 61", "Pick2: the absence of i is not allowed by the constraint (WITH COMPONENTS { i }) (offset 0)."},
	} {
		got := "ok"
		if _, err := schema.Decode(octets(t, c.data), c.typeName, CheckConstraints); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s %s:\n got: %s\nwant: %s", c.typeName, c.data, got, c.want)
		}
		// Without the option nothing is checked.
		if _, err := schema.Decode(octets(t, c.data), c.typeName, 0); err != nil {
			t.Errorf("%s %s: %v", c.typeName, c.data, err)
		}
	}
}

// seedModules gives the modules the tests read, to start fuzzing from: those of testdata, those
// written in SchemaVectors.txt, those of the tests themselves.
func seedModules(f *testing.F) []string {
	f.Helper()
	texts := []string{demoModule, tableModule, shopModule}
	for _, folder := range []string{"testdata", filepath.Join("internal", "gentest", "modules")} {
		err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".asn") {
				return err
			}
			content, err := os.ReadFile(path)
			texts = append(texts, string(content))
			return err
		})
		if err != nil {
			f.Fatal(err)
		}
	}
	vectors, err := os.ReadFile(filepath.Join("testdata", "SchemaVectors.txt"))
	if err != nil {
		f.Fatal(err)
	}
	var module strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(string(vectors), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "|") {
			module.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "|"), " ") + "\n")
		} else if module.Len() > 0 {
			texts = append(texts, module.String())
			module.Reset()
		}
	}
	return texts
}

// FuzzParseSchema: whatever the text, ParseSchema gives a schema or a *SchemaError, and the types
// of the schema decode and encode without a panic.
func FuzzParseSchema(f *testing.F) {
	for _, text := range seedModules(f) {
		f.Add(text)
	}
	for _, body := range []string{
		"B ::= SEQUENCE { b SEQUENCE { COMPONENTS OF B } }", "A ::= SEQUENCE { a A DEFAULT {} }", "A ::= OCTET STRING (CONTAINING A)",
		"N ::= CLASS { &a CLASS { &b INTEGER } } T ::= BOOLEAN", "T ::= SEQUENCE OF T F ::= SET OF SEQUENCE OF F",
		"B ::= SEQUENCE { b P{B} OPTIONAL } P{T} ::= SEQUENCE { COMPONENTS OF T }",
	} {
		f.Add(hostileModule(body))
	}
	f.Add("M DEFINITIONS AUTOMATIC TAGS ::= BEGIN A{T} ::= SEQUENCE { a T DEFAULT 1, ... } B ::= A{INTEGER (0..MAX)} END")
	f.Fuzz(func(t *testing.T, text string) {
		schema, err := ParseSchema(text)
		if err != nil {
			var failure *SchemaError
			if !errors.As(err, &failure) {
				t.Fatalf("an error of another kind: %v", err)
			}
			return
		}
		for _, module := range schema.Modules() {
			for _, one := range module.Types() {
				_ = one.String()
				// Whatever the type, decoding stops with an error or gives an element.
				if element, err := (SchemaDecoder{Schema: schema, Options: CheckConstraints}).Decode([]byte{0x30, 0x03, 0x02, 0x01, 0x05}, one); err == nil {
					_ = element.String()
					_, _ = schema.EncodeElement(element, DER)
				}
			}
		}
	})
}

// FuzzSchemaDecode: whatever the data, decoding gives an element or a *ParseError, and so does
// writing the element again.
func FuzzSchemaDecode(f *testing.F) {
	demo, err := ParseSchema(demoModule, tableModule)
	if err != nil {
		f.Fatal(err)
	}
	var types []*Type
	for _, module := range demo.Modules() {
		types = append(types, module.Types()...)
	}
	f.Add([]byte{0x30, 0x03, 0x02, 0x01, 0x05}, uint8(0))
	f.Add([]byte{0x30, 0x0A, 0x06, 0x03, 0x2A, 0x03, 0x02, 0x04, 0x03, 0x02, 0x01, 0x28}, uint8(3))
	f.Fuzz(func(t *testing.T, data []byte, which uint8) {
		one := types[int(which)%len(types)]
		for _, options := range []DecodeOptions{0, RequireDER | CheckConstraints} {
			element, err := SchemaDecoder{Schema: demo, Options: options}.Decode(data, one)
			if err != nil {
				if !isParseError(err) {
					t.Fatalf("%s: an error of another kind: %T %v", one.Name, err, err)
				}
				continue
			}
			_ = element.String()
			// What can't be written of the element is in the data.
			if _, err := demo.ToJSON(element, false); err != nil && !isParseError(err) {
				t.Fatalf("%s: as JSON, an error of another kind: %T %v", one.Name, err, err)
			}
			if _, err := demo.ToXML(element, false); err != nil && !isParseError(err) {
				t.Fatalf("%s: as XML, an error of another kind: %T %v", one.Name, err, err)
			}
			encoded, err := demo.EncodeElement(element, DER)
			if err != nil {
				if !isParseError(err) {
					t.Fatalf("%s: encoding, an error of another kind: %T %v", one.Name, err, err)
				}
				continue
			}
			// What is written is read again, and written the same.
			again, err := SchemaDecoder{Schema: demo}.Decode(encoded, one)
			if err != nil {
				t.Fatalf("%s: written %X, which is not read: %v", one.Name, encoded, err)
			}
			if twice, err := demo.EncodeElement(again, DER); err != nil || !bytes.Equal(twice, encoded) {
				t.Fatalf("%s: %X written again is %X (%v)", one.Name, encoded, twice, err)
			}
		}
	})
}

func TestRealIsEncodedFromIntegers(t *testing.T) {
	demo := mustSchema(t, demoModule)
	// A whole number of any Go type is the REAL of the same value.
	for _, three := range []any{3.0, float32(3), 3, int64(3), big.NewInt(3)} {
		encodes(t, demo, "Misc", map[string]any{"level": 0, "real": three}, "30 08 0A 01 00 09 03 80 00 03")
	}
	large := new(big.Int).Lsh(big.NewInt(1), 70)
	encodes(t, demo, "Misc", map[string]any{"level": 0, "real": large}, "30 08 0A 01 00 09 03 80 46 01")
	if number, err := decodes(t, demo, "Misc", "30 08 0A 01 00 09 03 80 46 01", 0).Field("real").Real(); err != nil || number != math.Ldexp(1, 70) {
		t.Fatalf("got %g, %v", number, err)
	}
}

func TestComponentsThatAreNotListedMustBeAbsent(t *testing.T) {
	schema := mustSchema(t, `C DEFINITIONS ::= BEGIN
 P ::= SEQUENCE { a INTEGER, b BOOLEAN OPTIONAL }
 OnlyA ::= P (WITH COMPONENTS { a })
 Pick ::= CHOICE { i INTEGER, s IA5String }
 NotI ::= Pick (WITH COMPONENTS { i ABSENT })
END`)
	for _, c := range []struct{ typeName, data, want string }{
		{"OnlyA", "30 03 02 01 02", "ok"},
		{"OnlyA", "30 06 02 01 02 01 01 FF", "OnlyA: the presence of b is not allowed by the constraint (WITH COMPONENTS { a }) (offset 0)."},
		{"NotI", "16 01 61", "NotI: the presence of s is not allowed by the constraint (WITH COMPONENTS { i ABSENT }) (offset 0)."},
	} {
		got := "ok"
		if _, err := schema.Decode(octets(t, c.data), c.typeName, CheckConstraints); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s %s:\n got: %s\nwant: %s", c.typeName, c.data, got, c.want)
		}
	}
}

func TestNamesDefinedTwice(t *testing.T) {
	const class = "C ::= CLASS { &a INTEGER } "
	for _, c := range []struct{ body, want string }{
		{"A ::= INTEGER A ::= BOOLEAN", "Type A is defined twice."},
		{"a INTEGER ::= 1 a INTEGER ::= 2", "Value a is defined twice."},
		{class + "C ::= CLASS { &b BOOLEAN }", "C is defined twice."},
		{"v{INTEGER:x} INTEGER ::= x v{INTEGER:y} INTEGER ::= y", "v is defined twice."},
		{"v INTEGER ::= 1 v{INTEGER:y} INTEGER ::= y", "v is defined twice."},
		{class + "o{INTEGER:x} C ::= { &a x } o{INTEGER:y} C ::= { &a y }", "o is defined twice."},
		{class + "Set{INTEGER:x} C ::= { { &a x } } Set{INTEGER:y} C ::= { { &a y } }", "Set is defined twice."},
	} {
		_, err := ParseSchema(hostileModule(c.body))
		var failure *SchemaError
		if !errors.As(err, &failure) || !strings.HasPrefix(err.Error(), c.want+" (module M, line 1, column ") {
			t.Errorf("%s: got %v, want %q", c.body, err, c.want)
		}
	}
}

const objectsModule = `O DEFINITIONS ::= BEGIN
 F ::= CLASS { &Type DEFAULT INTEGER, &v INTEGER DEFAULT 5, &id OBJECT IDENTIFIER UNIQUE OPTIONAL }
 o F ::= { &Type BOOLEAN, &v 7 }
 G ::= CLASS { &o F }
 H ::= CLASS { &Type, &value &Type OPTIONAL, &o F, &inner &o.&Type OPTIONAL }
 V ::= G.&o.&Type
 t TYPE-IDENTIFIER ::= { BOOLEAN IDENTIFIED BY { 1 2 3 } }
 Ids TYPE-IDENTIFIER ::= { t }
 I ::= INSTANCE OF TYPE-IDENTIFIER ({Ids})
END`

func TestClassesAndTheirFields(t *testing.T) {
	schema := mustSchema(t, objectsModule)
	// A class is written back with the DEFAULT of its fields, a type or a value.
	classes := schema.Modules()[0].Classes()
	if got := classes[0].String(); got != "CLASS { &Type DEFAULT INTEGER, &v INTEGER DEFAULT 5, &id OBJECT IDENTIFIER UNIQUE OPTIONAL }" {
		t.Errorf("F: %s", got)
	}
	if got := classes[0].Field("Type").String(); got != "&Type DEFAULT INTEGER" {
		t.Errorf("&Type: %s", got)
	}
	// A field whose type is the one another field holds: the path to that field is kept.
	for name, want := range map[string]string{"value": "&Type", "inner": "&o.&Type"} {
		if field := classes[2].Field(name); field == nil || field.Kind != FieldVariableTypeValue || field.TypeField != want {
			t.Errorf("&%s: %+v, want the type of %s", name, field, want)
		}
	}
	// A field of an object that is a field of a class.
	if _, err := schema.Type("V"); err != nil {
		t.Error(err)
	}
}

// An object that can't be read is passed over, with a diagnostic.
func TestObjectsThatCantBeReadArePassedOver(t *testing.T) {
	for body, want := range map[string]string{
		"F ::= CLASS { &a INTEGER } o F ::= { & 1 }":  `Expected a field name, found "1".`,
		"F ::= CLASS { &a INTEGER } o F ::= { &b 1 }": "Class F has no field &b.",
	} {
		passed := mustSchema(t, hostileModule(body))
		if diagnostics := passed.Diagnostics(); len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, want) {
			t.Errorf("%s: got %v, want %q", body, diagnostics, want)
		}
	}
}

// INSTANCE OF is a SEQUENCE of type-id and value, the value of the type that type-id gives.
func TestInstanceOfWithATable(t *testing.T) {
	schema := mustSchema(t, objectsModule)
	instance := mustType(t, schema, "I")
	if len(instance.Components) != 2 || instance.Components[0].Name != "type-id" || instance.Components[1].Type.DefinedBy != "type-id" {
		t.Fatalf("I: %v", instance)
	}
	element := decodes(t, schema, "I", "28 09 06 02 2A 03 A0 03 01 01 FF", 0)
	if id, err := element.Field("type-id").ObjectIdentifier(); err != nil || id != "1.2.3" {
		t.Errorf("type-id: %q, %v", id, err)
	}
	if value, err := element.Field("value").DefinedValue().Boolean(); err != nil || !value {
		t.Errorf("value: %v, %v", value, err)
	}
}

func TestSchemaDecoderNeedsTheSchemaAndTheType(t *testing.T) {
	demo := mustSchema(t, demoModule)
	level := mustType(t, demo, "Level")
	for name, decode := range map[string]func() (*Element, error){
		"DecodeNode without a schema": func() (*Element, error) { return SchemaDecoder{}.DecodeNode(NewInt(1), level) },
		"DecodeNode without a type":   func() (*Element, error) { return SchemaDecoder{Schema: demo}.DecodeNode(NewInt(1), nil) },
		"Decode without a type":       func() (*Element, error) { return SchemaDecoder{Schema: demo}.Decode([]byte{2, 1, 1}, nil) },
	} {
		element, err := decode()
		var value *ValueError
		if element != nil || !errors.As(err, &value) || err.Error() != "The schema and the type must be given." {
			t.Errorf("%s: got %v, %v", name, element, err)
		}
	}
}
