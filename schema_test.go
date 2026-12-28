package miniber

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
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
			fuzzSchemaDecodeWith(t, demo, one, data, options)
		}
	})
}

// fuzzSchemaDecodeWith decodes the data as the type with the options, and writes and reads again
// the element found.
func fuzzSchemaDecodeWith(t *testing.T, demo *Schema, one *Type, data []byte, options DecodeOptions) {
	t.Helper()
	element, err := SchemaDecoder{Schema: demo, Options: options}.Decode(data, one)
	if err != nil {
		if !isParseError(err) {
			t.Fatalf("%s: an error of another kind: %T %v", one.Name, err, err)
		}
		return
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
		return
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

const (
	moduleB       = "B DEFINITIONS ::= BEGIN U ::= INTEGER END"
	typeU         = "type U ::= INTEGER | Integer universal=Integer"
	noDiagnostics = "diagnostics: 0"
)

// resolverCases are modules that take the resolver where the shared vectors don't, each with
// what the reading must give: the error, or the diagnostics and what the modules hold.
var resolverCases = []struct {
	name    string
	modules []string
	want    []string
}{
	{"qualified", []string{
		"A DEFINITIONS ::= BEGIN T ::= B.U V ::= C.W END",
		moduleB}, []string{
		"diagnostics: 1",
		"Module C is not given: C.W can't be resolved. (module A, line 1, column 41)",
		"type T ::= B.U | Reference reference=B.U target=U",
		"type V ::= C.W | Reference reference=C.W target=none",
		typeU,
	}},
	{"qualified-missing", []string{
		"A DEFINITIONS ::= BEGIN T ::= B.Nope END",
		moduleB}, []string{
		"error: Type Nope is not defined in module B. (module A, line 1, column 31)",
	}},
	{"imported-builtin", []string{
		"A DEFINITIONS ::= BEGIN IMPORTS UTF8String, TYPE-IDENTIFIER FROM B; T ::= UTF8String X ::= SEQUENCE { a TYPE-IDENTIFIER } END",
		moduleB}, []string{
		noDiagnostics,
		"type T ::= UTF8String | Reference reference=-.UTF8String target=UTF8String",
		"type X ::= SEQUENCE { a TYPE-IDENTIFIER } | Sequence universal=Sequence",
		typeU,
	}},
	{"imported-missing", []string{
		"A DEFINITIONS ::= BEGIN IMPORTS Nope FROM B; T ::= Nope END",
		moduleB}, []string{
		"error: Type Nope is imported from B, but B doesn't define it. (module A, line 1, column 52)",
	}},
	{"components-of-kind", []string{"A DEFINITIONS ::= BEGIN T ::= SEQUENCE { COMPONENTS OF U } U ::= SET { a INTEGER } END"}, []string{
		"error: COMPONENTS OF in a Sequence must refer to a Sequence. (module A, line 1, column 56)",
	}},
	{"components-of-unresolved", []string{"A DEFINITIONS ::= BEGIN T ::= SEQUENCE { b BOOLEAN, COMPONENTS OF C.U } END"}, []string{
		"diagnostics: 2",
		"Module C is not given: C.U can't be resolved. (module A, line 1, column 67)",
		"COMPONENTS OF a type that can't be resolved: no components included. (module A, line 1, column 67)",
		"type T ::= SEQUENCE { b BOOLEAN } | Sequence universal=Sequence",
	}},
	{"automatic-written-tag", []string{"A DEFINITIONS AUTOMATIC TAGS ::= BEGIN T ::= SEQUENCE { a [3] INTEGER, b BOOLEAN } END"}, []string{
		noDiagnostics,
		"type T ::= SEQUENCE { a [3] IMPLICIT INTEGER, b BOOLEAN } | Sequence universal=Sequence",
	}},
	{"named-number-missing-module", []string{"A DEFINITIONS ::= BEGIN IMPORTS v FROM C; T ::= INTEGER { a(v) } END"}, []string{
		"diagnostics: 2",
		"Module C is not given: types imported from it can't be resolved. (module A, line 1, column 40)",
		"a: v comes from a module that is not given: numbered 0. (module A, line 1, column 49)",
		"type T ::= INTEGER { a(0) } | Integer universal=Integer named=a(0)",
	}},
	{"named-number-not-integer", []string{"A DEFINITIONS ::= BEGIN b BOOLEAN ::= TRUE T ::= INTEGER { a(b) } END"}, []string{
		"error: a: b is not an INTEGER value. (module A, line 1, column 50)",
	}},
	{"oid-values", []string{`A DEFINITIONS ::= BEGIN
		base OBJECT IDENTIFIER ::= { iso 2 }
		n INTEGER ::= 5
		a OBJECT IDENTIFIER ::= { base n 7 }
		b OBJECT IDENTIFIER ::= { 1 2 x(n) }
		param{INTEGER:x} OBJECT IDENTIFIER ::= { 1 2 x }
		num{INTEGER:x} INTEGER ::= x
		f OBJECT IDENTIFIER ::= { param{3} 4 }
		g OBJECT IDENTIFIER ::= { 1 2 num{3} }
		h OBJECT IDENTIFIER ::= param{6}
		r RELATIVE-OID ::= { 1 n }
		w OBJECT IDENTIFIER ::= { iso member-body 840 }
		END`}, []string{
		noDiagnostics,
		"value a OBJECT IDENTIFIER ::= { base n 7 } | Braces number=- oid=1.2.5.7 elements=3",
		"value b OBJECT IDENTIFIER ::= { 1 2 x } | Braces number=- oid=1.2.5 elements=3",
		"value base OBJECT IDENTIFIER ::= { iso 2 } | Braces number=- oid=1.2 elements=2",
		"value f OBJECT IDENTIFIER ::= { param { 3 } 4 } | Braces number=- oid=1.2.3.4 elements=3",
		"value g OBJECT IDENTIFIER ::= { 1 2 num { 3 } } | Braces number=- oid=1.2.3 elements=4",
		"value h OBJECT IDENTIFIER ::= param | Identifier number=- oid=1.2.6 elements=0",
		"value n INTEGER ::= 5 | Integer number=5 oid=- elements=0",
		"value r RELATIVE-OID ::= { 1 n } | Braces number=- oid=1.5 elements=2",
		"value w OBJECT IDENTIFIER ::= { iso member-body 840 } | Braces number=- oid=1.2.840 elements=3",
	}},
	{"oid-unknown", []string{"A DEFINITIONS ::= BEGIN c OBJECT IDENTIFIER ::= { 1 2 foo } END"}, []string{
		"error: Unknown OBJECT IDENTIFIER component foo. (module A, line 1, column 55)",
	}},
	{"oid-short", []string{"A DEFINITIONS ::= BEGIN c OBJECT IDENTIFIER ::= { 1 } END"}, []string{
		"error: An OBJECT IDENTIFIER needs at least two components. (module A, line 1, column 49)",
	}},
	{"oid-invalid", []string{`A DEFINITIONS ::= BEGIN c OBJECT IDENTIFIER ::= { 1 "x" } END`}, []string{
		`error: Invalid OBJECT IDENTIFIER component "x". (module A, line 1, column 53)`,
	}},
	{"oid-not-number", []string{"A DEFINITIONS ::= BEGIN b BOOLEAN ::= TRUE c OBJECT IDENTIFIER ::= { 1 2 x(b) } END"}, []string{
		"error: b is not an INTEGER value. (module A, line 1, column 74)",
	}},
	{"oid-missing-module", []string{"A DEFINITIONS ::= BEGIN IMPORTS imp FROM C; c OBJECT IDENTIFIER ::= { 1 2 imp } END"}, []string{
		"diagnostics: 1",
		"Module C is not given: types imported from it can't be resolved. (module A, line 1, column 42)",
		"value c OBJECT IDENTIFIER ::= { 1 2 imp } | Braces number=- oid=- elements=3",
	}},
	{"oid-instance-not-number", []string{`A DEFINITIONS ::= BEGIN
		flag{INTEGER:x} BOOLEAN ::= TRUE
		c OBJECT IDENTIFIER ::= { 1 2 flag{3} } END`}, []string{
		"error: flag{...} is not an INTEGER value. (module A, line 3, column 33)",
	}},
	{"oid-instance-undefined", []string{`A DEFINITIONS ::= BEGIN
		param{INTEGER:x} OBJECT IDENTIFIER ::= { 1 2 nope{x} }
		c OBJECT IDENTIFIER ::= param{3} END`}, []string{
		"error: Unknown OBJECT IDENTIFIER component nope. (module A, line 2, column 48)",
	}},
	{"object-sets", []string{`A DEFINITIONS ::= BEGIN
		ATTR ::= CLASS { &id OBJECT IDENTIFIER UNIQUE, &Type OPTIONAL, &other ATTR OPTIONAL, &Others ATTR OPTIONAL }
		a1 ATTR ::= { &id { 1 2 1 }, &Type INTEGER }
		a2 ATTR ::= { &id { 1 2 2 }, &other a1, &Others Some }
		a3 ATTR ::= { &id { 1 2 3 }, &other nope, &Others Nope }
		Some ATTR ::= { a1 }
		All ATTR ::= { ALL EXCEPT a1 }
		Fields ATTR ::= { a2.&other | a2.&Others | a2.&id | missing{1} }
		made{INTEGER:x} ATTR ::= { &id { 1 3 x } }
		Made{INTEGER:x} ATTR ::= { { &id { 1 4 x } } }
		gen{CLS, INTEGER:x} CLS ::= { &id { 1 5 x } }
		Uses ATTR ::= { made{1} | made{1} | Made{2} | gen{ATTR, 3} | gen{INTEGER, 4} | made{} }
		END`}, []string{
		"diagnostics: 6",
		"nope, given for &other, is not available: the field is left empty. (module A, line 5, column 39)",
		"Nope, given for &Others, is not available: the field is left empty. (module A, line 5, column 53)",
		"a2.&id is not an object or an object set: left out of the object set Fields. (module A, line 8, column 46)",
		"missing{...} is not available: left out of the object set Fields. (module A, line 8, column 55)",
		"object a1 ATTR ::= { &id 1.2.1, &Type INTEGER }",
		"object a2 ATTR ::= { &id 1.2.2, &other a1, &Others Some }",
		"object a3 ATTR ::= { &id 1.2.3, &other nope, &Others Nope }",
		"set All ATTR ::= { a2 | a3, ... } | objects=2 extensible=yes",
		"set Fields ATTR ::= { a1 } | objects=1 extensible=no",
		"set Some ATTR ::= { a1 } | objects=1 extensible=no",
		"set Uses ATTR ::= { { &id 1.3.1 } | { &id 1.4.2 } | { &id 1.5.3 } } | objects=3 extensible=no",
	}},
	{"object-of-another-class", []string{`A DEFINITIONS ::= BEGIN
		ATTR ::= CLASS { &id OBJECT IDENTIFIER UNIQUE }
		OTHER ::= CLASS { &id OBJECT IDENTIFIER UNIQUE }
		a1 ATTR ::= { &id { 1 2 1 } }
		Set OTHER ::= { a1 }
		END`}, []string{
		"error: a1 is of class ATTR, not OTHER. (module A, line 5, column 19)",
	}},
	{"parameterized-values", []string{`A DEFINITIONS ::= BEGIN
		Pair ::= SEQUENCE { a INTEGER, b INTEGER }
		pair{INTEGER:x} Pair ::= { a x, b 2 }
		Small{INTEGER:x} INTEGER ::= { 1 | x }
		other{INTEGER:y} B.Pair ::= { a y, b 3 }
		Other{INTEGER:y} B.Pair ::= { { a y, b 3 } }
		T ::= SEQUENCE { p Pair DEFAULT pair{1}, s Small{4}, o B.Pair DEFAULT other{2} }
		END`, "B DEFINITIONS ::= BEGIN Pair ::= SEQUENCE { a INTEGER, b INTEGER } END"}, []string{
		noDiagnostics,
		"type Pair ::= SEQUENCE { a INTEGER, b INTEGER } | Sequence universal=Sequence",
		"type T ::= SEQUENCE { p Pair DEFAULT pair, s Small, o B.Pair DEFAULT other } | Sequence universal=Sequence",
		"type Pair ::= SEQUENCE { a INTEGER, b INTEGER } | Sequence universal=Sequence",
	}},
	{"parameterized-classes", []string{`A DEFINITIONS ::= BEGIN
		BOX{T} ::= CLASS { &id OBJECT IDENTIFIER UNIQUE, &value T OPTIONAL }
		ATTR ::= CLASS { &id OBJECT IDENTIFIER UNIQUE }
		box BOX{INTEGER} ::= { &id { 1 2 1 }, &value 5 }
		Boxes BOX{INTEGER} ::= { box }
		bad BOX{} ::= { &id { 1 2 2 } }
		Bads BOX{} ::= { bad }
		broken ATTR ::= { &nope 1 }
		Broken ATTR ::= { { &nope 1 } }
		U ::= SEQUENCE { a BOX{}.&id, b BOX{INTEGER}.&id }
		END`}, []string{
		"diagnostics: 5",
		`Information object bad is not supported (Expected a type, found "}". (module A, line 6, column 11)): skipped. (module A, line 6, column 17)`,
		"Information object broken is not supported (Class ATTR has no field &nope. (module A, line 8, column 22)): skipped. (module A, line 8, column 19)",
		`Information object set Bads is not supported (Expected a type, found "}". (module A, line 7, column 12)): skipped. (module A, line 7, column 3)`,
		"Information object set Broken is not supported (Class ATTR has no field &nope. (module A, line 9, column 24)): skipped. (module A, line 9, column 3)",
		"Information object class field BOX{...}.&id is not supported: its values are kept as plain nodes. (module A, line 10, column 22)",
		"type U ::= SEQUENCE { a open type, b BOX{...}.&id } | Sequence universal=Sequence",
		"object box BOX ::= { &id 1.2.1, &value 5 }",
		"set Boxes BOX ::= { box } | objects=1 extensible=no",
	}},
	{"instance-of-type", []string{"A DEFINITIONS ::= BEGIN U ::= INTEGER T ::= INSTANCE OF U END"}, []string{
		"error: INSTANCE OF needs an information object class: U is a type. (module A, line 1, column 45)",
	}},
	{"instance-of-missing", []string{"A DEFINITIONS ::= BEGIN IMPORTS CLS FROM C; T ::= INSTANCE OF CLS X ::= SEQUENCE { a CLS.&id, b BOX{INTEGER}.&id } END"}, []string{
		"diagnostics: 4",
		"Module C is not given: types imported from it can't be resolved. (module A, line 1, column 42)",
		"INSTANCE OF CLS is not supported: its values are kept as plain nodes. (module A, line 1, column 51)",
		"Information object class field BOX{...}.&id is not supported: its values are kept as plain nodes. (module A, line 1, column 97)",
		"Information object class field CLS.&id is not supported: its values are kept as plain nodes. (module A, line 1, column 86)",
		"type X ::= SEQUENCE { a open type, b open type } | Sequence universal=Sequence",
	}},
	{"table-not-supported", []string{`A DEFINITIONS ::= BEGIN
		ATTR ::= CLASS { &id OBJECT IDENTIFIER UNIQUE, &Type }
		T ::= SEQUENCE { type ATTR.&id({Nope{1}}) }
		END`}, []string{
		"diagnostics: 1",
		"Nope{...} is not available: left out of the object set. (module A, line 3, column 35)",
		"type T ::= SEQUENCE { type ATTR.&id } | Sequence universal=Sequence",
	}},
	{"oid-not-a-number", []string{"A DEFINITIONS ::= BEGIN b BOOLEAN ::= TRUE d OBJECT IDENTIFIER ::= { 1 2 b } END"}, []string{
		"error: Unknown OBJECT IDENTIFIER component b. (module A, line 1, column 74)",
	}},
	{"parameterized-uses", []string{`A DEFINITIONS ::= BEGIN
		ATTR ::= CLASS { &id OBJECT IDENTIFIER UNIQUE, &Type OPTIONAL }
		a1 ATTR ::= { &id { 1 2 1 }, &Type INTEGER }
		Gen{CLS} ::= SEQUENCE { a CLS.&id }
		One{ATTR:obj} ::= SEQUENCE { id ATTR.&id ({ obj }) }
		Odd{x} ::= SEQUENCE { a INTEGER }
		Far{C.T:x} ::= SEQUENCE { a INTEGER }
		T ::= SEQUENCE { g Gen{ATTR}, o One{a1}, b B.Box{INTEGER}, d Odd{1}, f Far{1}, n ATTR.&id({ { &nope 1 } }) }
		END`, "B DEFINITIONS ::= BEGIN Box{T} ::= SEQUENCE { a T } END"}, []string{
		"diagnostics: 2",
		"type T ::= SEQUENCE { g Gen, o One, b B.Box, d open type, f Far, n ATTR.&id } | Sequence universal=Sequence",
		"object a1 ATTR ::= { &id 1.2.1, &Type INTEGER }",
	}},
	{"constraints", []string{`A DEFINITIONS ::= BEGIN
		N ::= INTEGER ("a".."z")
		S ::= IA5String (1..5)
		B ::= BOOLEAN (1..5)
		W ::= SEQUENCE { a INTEGER } (WITH COMPONENTS { a ("a".."z") })
		D ::= INTEGER (` + strings.Repeat("(", 300) + "1..2" + strings.Repeat(")", 300) + `)
		END`}, []string{
		noDiagnostics,
		"type B ::= BOOLEAN | Boolean universal=Boolean constraint=(1..5)",
		`type N ::= INTEGER | Integer universal=Integer constraint=("a".."z")`,
		"type S ::= IA5String | Reference constraint=(1..5) reference=-.IA5String target=IA5String",
		`type W ::= SEQUENCE { a INTEGER } | Sequence universal=Sequence constraint=(WITH COMPONENTS { a ("a".."z") })`,
	}},
}

func TestResolverPaths(t *testing.T) {
	for _, c := range resolverCases {
		_, lines := schemaCase(func() ([]string, error) { return c.modules, nil })
		text := strings.Join(lines, "\n")
		for _, want := range c.want {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q is not in\n%s", c.name, want, text)
			}
		}
	}
}

// Constraints that say nothing of a value (bounds of another kind, more levels than are read)
// let it through.
func TestResolverPathsConstraints(t *testing.T) {
	schema := mustSchema(t, resolverCases[len(resolverCases)-1].modules[0])
	for _, c := range [][3]string{
		{"N", "02 01 07", "7"}, {"S", "16 01 41", `"A"`}, {"B", "01 01 FF", "TRUE"},
		{"W", "30 03 02 01 07", "a 7"}, {"D", "02 01 07", "7"},
	} {
		element, err := schema.Decode(octets(t, c[1]), c[0], CheckConstraints)
		if err != nil || !strings.Contains(fmt.Sprint(element), c[2]) {
			t.Errorf("%s: got %v (%v)", c[0], element, err)
		}
	}
}

const coverModule = `
Cover DEFINITIONS IMPLICIT TAGS ::= BEGIN
  N ::= INTEGER  B ::= BOOLEAN  O ::= OCTET STRING  T ::= UTCTime
  C ::= CHOICE { a INTEGER, b BOOLEAN, ... }
  Q ::= SEQUENCE { a INTEGER, ... }
  D ::= SEQUENCE { n NULL DEFAULT NULL, a INTEGER }
  ATTR ::= CLASS { &id OBJECT IDENTIFIER UNIQUE, &Type } WITH SYNTAX { TYPE &Type ID &id }
  at-name ATTR ::= { TYPE UTF8String ID { 1 2 3 1 } }
  at-age ATTR ::= { TYPE INTEGER (0..150) ID { 1 2 3 2 } }
  Known ATTR ::= { at-name | at-age }
  PLAIN ::= CLASS { &id OBJECT IDENTIFIER, &Type } WITH SYNTAX { TYPE &Type ID &id }
  p-age PLAIN ::= { TYPE INTEGER ID { 1 2 3 2 } }
  Plain PLAIN ::= { p-age }
  ByUnique ::= SEQUENCE { type OBJECT IDENTIFIER, value ATTR.&Type({Known}{@type}) }
  ByFlag ::= SEQUENCE { type BOOLEAN, value ATTR.&Type({Known}{@type}) }
  NoKey ::= SEQUENCE { type OBJECT IDENTIFIER, value PLAIN.&Type({Plain}{@type}) }
  Deep ::= SEQUENCE { head SEQUENCE { kind ATTR.&id({Known}) }, value ATTR.&Type({Known}{@head.kind}) }
  Late ::= SEQUENCE { value [0] EXPLICIT ATTR.&Type({Known}{@head.kind}), head SEQUENCE { kind ATTR.&id({Known}) } }
  Many ::= SEQUENCE { type ATTR.&id({Known}), values SET OF ATTR.&Type({Known}{@type}) }
  Boxed ::= OCTET STRING (CONTAINING INTEGER)
  ById ::= SEQUENCE { id INTEGER OPTIONAL, flag BOOLEAN OPTIONAL, v [0] EXPLICIT ANY DEFINED BY id, w [1] EXPLICIT ANY DEFINED BY flag }
END`

// coverFails checks an error by a part of its message.
func coverFails(t *testing.T, what string, err error, message string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), message) {
		t.Errorf("%s: got %v, want %s", what, err, message)
	}
}

// A value that is not of the kind of the Go type is refused, with the error of the read.
func TestTypedValuesOfAnotherKind(t *testing.T) {
	schema := mustSchema(t, coverModule)
	boolean := []byte{0x01, 0x01, 0xFF}
	notInteger := "B is BOOLEAN, not INTEGER or ENUMERATED."
	_, err := NewCodec[int](schema, "B").Decode(boolean, 0)
	coverFails(t, "int", err, notInteger)
	_, err = NewCodec[uint](schema, "B").Decode(boolean, 0)
	coverFails(t, "uint", err, notInteger)
	_, err = NewCodec[*int](schema, "B").Decode(boolean, 0)
	coverFails(t, "*int", err, notInteger)
	_, err = NewCodec[*big.Int](schema, "B").Decode(boolean, 0)
	coverFails(t, "*big.Int", err, notInteger)
	_, err = NewCodec[float64](schema, "B").Decode(boolean, 0)
	coverFails(t, "float64", err, "B is BOOLEAN, not REAL.")
	_, err = NewCodec[time.Time](schema, "B").Decode(boolean, 0)
	coverFails(t, "time.Time", err, "B is BOOLEAN, not UTCTime, GeneralizedTime, DATE or DATE-TIME.")
	_, err = NewCodec[BitString](schema, "B").Decode(boolean, 0)
	coverFails(t, "BitString", err, "B is BOOLEAN, not BIT STRING.")
	_, err = NewCodec[[]byte](schema, "B").Decode(boolean, 0)
	coverFails(t, "[]byte", err, "B is BOOLEAN, not OCTET STRING.")
	_, err = NewCodec[string](schema, "B").Decode(boolean, 0)
	coverFails(t, "string", err, "B is BOOLEAN, not character string.")
	_, err = NewCodec[string](schema, "O").Decode([]byte{0x04, 0x01, 0x41}, 0)
	coverFails(t, "string of octets", err, "O: a value of OctetString can't be given as string.")
	_, err = NewCodec[complex128](schema, "B").Decode(boolean, 0)
	coverFails(t, "complex128", err, "B: a value of Boolean can't be given as complex128.")
	_, err = NewCodec[[]int](schema, "B").Decode(boolean, 0)
	coverFails(t, "[]int", err, "B: a value of Boolean can't be given as []int.")
	_, err = NewCodec[struct{}](schema, "B").Decode(boolean, 0)
	coverFails(t, "struct{}", err, "B: a value of Boolean can't be given as struct {}.")
	_, err = NewCodec[struct{}](schema, "N").Encode(struct{}{}, DER)
	coverFails(t, "struct{} to encode", err, "N: a value of Integer can't be given as struct {}.")
}

// A struct that has no field for what the value holds, or a field of the wrong type.
func TestTypedStructsThatDoNotFit(t *testing.T) {
	schema := mustSchema(t, coverModule)
	type onlyB struct {
		B *bool `miniber:"b"`
	}
	_, err := NewCodec[onlyB](schema, "C").Decode([]byte{0x02, 0x01, 0x05}, 0)
	coverFails(t, "alternative", err, "has no field for the alternative a.")
	_, err = NewCodec[onlyB](schema, "C").Decode([]byte{0x04, 0x00}, 0)
	coverFails(t, "later alternative", err, "has no field for an alternative of a later version.")
	choice := mustType(t, schema, "C")
	err = structFromElement(newElement("C", choice, choice, nil), reflect.ValueOf(&onlyB{}).Elem(), "C")
	coverFails(t, "nothing chosen", err, "C: no alternative chosen.")

	type textExtensions struct {
		A int    `miniber:"a"`
		X string `miniber:",extensions"`
	}
	wrongField := "Q: the field for the components of later versions must be a []*Node."
	_, err = NewCodec[textExtensions](schema, "Q").Decode([]byte{0x30, 0x05, 0x02, 0x01, 0x05, 0x05, 0x00}, 0)
	coverFails(t, "extensions decoded", err, wrongField)
	_, err = NewCodec[textExtensions](schema, "Q").Encode(textExtensions{A: 1}, DER)
	coverFails(t, "extensions encoded", err, wrongField)

	// A DEFAULT that has no value to give is left out.
	type withNull struct {
		N *struct{} `miniber:"n"`
		A int       `miniber:"a"`
	}
	if value, err := NewCodec[withNull](schema, "D").Decode([]byte{0x30, 0x03, 0x02, 0x01, 0x05}, 0); err != nil || value.N != nil || value.A != 5 {
		t.Errorf("got %+v (%v)", value, err)
	}

	// An alternative that is not a pointer is set when it is not zero.
	type plainChoice struct {
		A int `miniber:"a"`
	}
	if data, err := NewCodec[plainChoice](schema, "C").Encode(plainChoice{A: 5}, DER); err != nil || fmt.Sprintf("%X", data) != "020105" {
		t.Errorf("got %X (%v)", data, err)
	}
	type wrongChoice struct {
		Z int `miniber:"z"`
	}
	_, err = NewCodec[wrongChoice](schema, "C").Encode(wrongChoice{Z: 5}, DER)
	coverFails(t, "wrong alternative", err, "C: z is not an alternative of CHOICE { a INTEGER, b BOOLEAN, ... }.")
	type complexChoice struct {
		A complex128 `miniber:"a"`
	}
	_, err = NewCodec[complexChoice](schema, "C").Encode(complexChoice{A: 1}, DER)
	coverFails(t, "complex alternative", err, "C.a: a value of complex128 can't be encoded.")
}

// The object of a table constraint is found by the identifying component: of the field it is
// written with, or of the UNIQUE field of the class; inside another component too.
func TestTableConstraintsByOtherComponents(t *testing.T) {
	schema := mustSchema(t, coverModule)
	encodes := func(name string, value any, want string) {
		t.Helper()
		if data, err := schema.Encode(name, value, DER); err != nil || fmt.Sprintf("%X", data) != want {
			t.Errorf("%s: got %X (%v), want %s", name, data, err, want)
		}
	}
	refuses := func(name string, value any, message string) {
		t.Helper()
		_, err := schema.Encode(name, value, DER)
		var failure *ValueError
		if !errors.As(err, &failure) {
			t.Errorf("%s: got %v", name, err)
		}
		coverFails(t, name, err, message)
	}
	noType := "has no typed representation: give a *Node or its encoded bytes, found int."
	encodes("ByUnique", map[string]any{"type": "1.2.3.2", "value": 7}, "300806032A0302020107")
	refuses("ByFlag", map[string]any{"type": true, "value": 7}, "ByFlag.value: ATTR.&Type "+noType)
	refuses("NoKey", map[string]any{"type": "1.2.3.2", "value": 7}, "NoKey.value: PLAIN.&Type "+noType)
	head := map[string]any{"kind": "1.2.3.2"}
	encodes("Deep", map[string]any{"head": head, "value": 7}, "300A300506032A0302020107")
	encodes("Late", map[string]any{"head": head, "value": 7}, "300CA003020107300506032A0302")
	refuses("Late", map[string]any{"head": 5, "value": 7}, "Late.value: [0] EXPLICIT ATTR.&Type "+noType)
	refuses("Late", map[string]any{"head": map[string]any{}, "value": 7}, "Late.value: [0] EXPLICIT ATTR.&Type "+noType)
	refuses("Many", map[string]any{"type": "1.2.3.2", "values": 7}, "Many.values: expected a slice of values, found int.")
	refuses("T", "\u00e9", "T: Character 'é' (U+00E9) is not allowed in VisibleString.")

	// The identifying component given as a decoded element.
	deep, err := schema.Decode(octets(t, "30 0A 30 05 06 03 2A 03 02 02 01 07"), "Deep", 0)
	if err != nil {
		t.Fatal(err)
	}
	encodes("Late", map[string]any{"head": deep.Field("head"), "value": 7}, "300CA003020107300506032A0302")
}

// The contents of a string with a contents constraint: one value, read with the rules asked for.
func TestContentsOfAStringAreOneValue(t *testing.T) {
	schema := mustSchema(t, coverModule)
	boxed, err := schema.Decode(octets(t, "04 03 02 01 05"), "Boxed", RequireCER)
	if err != nil || boxed.definedValue == nil {
		t.Fatalf("got %v (%v)", boxed, err)
	}
	two := octets(t, "04 06 02 01 05 02 01 05")
	_, err = schema.Decode(two, "Boxed", CheckConstraints)
	parseFails(t, err, "Boxed: the contents must be one value of INTEGER, found 2 (offset 0).")
	if boxed, err = schema.Decode(two, "Boxed", 0); err != nil || boxed.definedValue != nil {
		t.Errorf("got %v (%v)", boxed, err)
	}
}

// ANY DEFINED BY: the type is found by an INTEGER too; not by a component that is absent, or that
// is neither an OBJECT IDENTIFIER nor an INTEGER.
func TestAnyDefinedByAnInteger(t *testing.T) {
	schema := mustSchema(t, coverModule)
	decoder := SchemaDecoder{Schema: schema, DefinedBy: map[string]*Type{"5": mustType(t, schema, "N")}}
	byID := mustType(t, schema, "ById")
	element, err := decoder.Decode(octets(t, "30 0D 02 01 05 A0 03 02 01 07 A1 03 02 01 08"), byID)
	if err != nil || element.Field("v").definedValue == nil || element.Field("w").definedValue != nil {
		t.Errorf("got %v (%v)", element, err)
	}
	element, err = decoder.Decode(octets(t, "30 0D 01 01 FF A0 03 02 01 07 A1 03 02 01 08"), byID)
	if err != nil || element.Field("v").definedValue != nil || element.Field("w").definedValue != nil {
		t.Errorf("got %v (%v)", element, err)
	}
}

// A DEFAULT written in a module is given as the value the encoder takes, if it is one of the type.
func TestDefaultValuesAsTheEncoderTakesThem(t *testing.T) {
	const choice = `C ::= CHOICE { x INTEGER }  S ::= SEQUENCE { a C DEFAULT `
	const holder = `S ::= SEQUENCE { a SEQUENCE { o `
	cases := []struct {
		body string
		want string // empty: not a value of the type
	}{
		{`I ::= INTEGER { one(1) }  five I ::= 5  S ::= SEQUENCE { a I DEFAULT five }`, "5"},
		{`S ::= SEQUENCE { a NULL DEFAULT 5 }`, ""},
		{`S ::= SEQUENCE { a BIT STRING DEFAULT 5 }`, ""},
		{`S ::= SEQUENCE { a REAL DEFAULT { mantissa 1, base 3, exponent 0 } }`, ""},
		{`S ::= SEQUENCE { a REAL DEFAULT { mantissa 1, bass 2, exponent 0 } }`, ""},
		{`S ::= SEQUENCE { a REAL DEFAULT { mantissa 1, base 2 } }`, ""},
		{`S ::= SEQUENCE { a REAL DEFAULT { mantissa 3, base 2, exponent 1 } }`, "6"},
		{`S ::= SEQUENCE { a REAL DEFAULT { mantissa 3, base 10, exponent 1 } }`, "30"},
		{choice + `5 }`, ""},
		{choice + `z : 5 }`, ""},
		{choice + `x : TRUE }`, ""},
		{choice + `x : 5 }`, "&{x 5}"},
		{holder + `OBJECT IDENTIFIER } DEFAULT { o { 1 2 3 } } }`, "map[o:1.2.3]"},
		{holder + `OBJECT IDENTIFIER } DEFAULT { o { 1 } } }`, ""},
		{holder + `RELATIVE-OID } DEFAULT { o { 1 } } }`, "map[o:1]"},
		{holder + `OBJECT IDENTIFIER } DEFAULT { o { TRUE FALSE } } }`, ""},
		{holder + `INTEGER } DEFAULT { o 1, o 2 } }`, ""},
		{holder + `INTEGER } DEFAULT { z 1 } }`, ""},
		{holder + `INTEGER } DEFAULT { o TRUE } }`, ""},
		{`S ::= SEQUENCE { a SEQUENCE OF INTEGER DEFAULT { 1, TRUE } }`, ""},
		{`S ::= SEQUENCE { a SEQUENCE OF INTEGER DEFAULT 5 }`, ""},
		{`S ::= SEQUENCE { a OCTET STRING DEFAULT '00000001'B }`, "[1]"},
		{`S ::= SEQUENCE { a UTCTime DEFAULT "250101000000Z" }`, "250101000000Z"},
	}
	for _, c := range cases {
		component := mustType(t, mustSchema(t, hostileModule(c.body)), "S").Components[0]
		got := defaultInput(component.Type, component.DefaultValue, 0)
		if c.want == "" {
			if got != notAValue {
				t.Errorf("%s: got %v, want no value", c.body, got)
			}
			continue
		}
		if text := fmt.Sprint(got); got == notAValue || text != c.want {
			t.Errorf("%s: got %s, want %s", c.body, text, c.want)
		}
	}
}
