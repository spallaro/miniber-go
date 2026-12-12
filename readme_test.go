package miniber

import (
	"fmt"
	"strings"
	"testing"
)

func TestReadmeExamples(t *testing.T) {
	data := []byte{0x30, 0x09, 0x02, 0x01, 0x05, 0xA0, 0x04, 0x0C, 0x02, 'h', 'i'}
	nodes, err := Decode(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	root := nodes.At(0)
	if got := fmt.Sprint(root.Tag(), root.Length(), root.Nodes().Len()); got != "[UNIVERSAL 16] 9 2" {
		t.Error(got)
	}
	number, err := nodes.SearchPath(0, 0).ReadInt64()
	text, err2 := nodes.SearchPath(0, 1, 0).ReadString()
	if number != 5 || text != "hi" || err != nil || err2 != nil {
		t.Error(number, text, err, err2)
	}
	node := NewSequence(NewObjectIdentifier("1.2.840.113549.1.1.11"), NewInt(5), NewUTF8String("hi").Explicit(ContextTag(0)))
	if _, err := node.Encode(DER); err != nil {
		t.Error(err)
	}
	for _, o := range []DecodeOptions{RequireDER, Lazy, NoCopy} {
		if _, err := Decode(data, o); err != nil {
			t.Error(o, err)
		}
	}
	if _, err := (Decoder{MaxDepth: 16, MaxNodes: 10_000}).Decode(data); err != nil {
		t.Error(err)
	}
}

func TestReadmeSchemaExample(t *testing.T) {
	schema, err := ParseSchema(`
    Shop DEFINITIONS AUTOMATIC TAGS ::= BEGIN
        Order ::= SEQUENCE {
            number   INTEGER (1..MAX),
            customer UTF8String,
            paid     BOOLEAN DEFAULT FALSE,
            items    SEQUENCE OF Item
        }
        Item ::= SEQUENCE { name UTF8String, quantity INTEGER DEFAULT 1 }
    END`)
	if err != nil {
		t.Fatal(err)
	}
	data, err := schema.Encode("Order", map[string]any{
		"number":   7,
		"customer": "Ada",
		"items":    []any{map[string]any{"name": "pen", "quantity": 3}},
	}, DER)
	if err != nil {
		t.Fatal(err)
	}
	order, err := schema.Decode(data, "Order", RequireDER|CheckConstraints)
	if err != nil {
		t.Fatal(err)
	}
	number, err := order.Field("number").Int64()
	name, err2 := order.Field("items").Items()[0].Field("name").Text()
	if number != 7 || name != "pen" || err != nil || err2 != nil || !order.Field("paid").IsDefault() {
		t.Error(number, name, err, err2)
	}
	if got := fmt.Sprint(order); !strings.Contains(got, `customer "Ada"`) || !strings.Contains(got, "paid FALSE") {
		t.Errorf("got %s", got)
	}
	if _, err := schema.Encode("Order", map[string]any{"number": 0, "customer": "Ada", "items": []any{}}, DER); err != nil {
		t.Error(err)
	}
	json, err := schema.ToJSON(order, false)
	if err != nil || json != `{"number":7,"customer":"Ada","items":[{"name":"pen","quantity":3}]}` {
		t.Error(json, err)
	}
	xml, err := schema.ToXML(order, true)
	if err != nil || !strings.HasPrefix(xml, "<Order>\n  <number>7</number>\n") {
		t.Error(xml, err)
	}
	same, err := schema.FromJSON(json, "Order", CheckConstraints)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := schema.EncodeElement(same, DER); err != nil || string(again) != string(data) {
		t.Error("the JSON read back is not the same value", err)
	}
	fromXML, err := schema.FromXML(xml, "Order", CheckConstraints)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := schema.EncodeElement(fromXML, DER); err != nil || string(again) != string(data) {
		t.Error("the XML read back is not the same value", err)
	}
	order2, _ := schema.Type("Order")
	if _, err := (SchemaEncoder{Schema: schema, CheckConstraints: true}).Encode(order2, map[string]any{"number": 0, "customer": "Ada", "items": []any{}}); err == nil {
		t.Error("the constraint was not checked")
	}
}
