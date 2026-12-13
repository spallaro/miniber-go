package miniber

// guideData is the data of the first example of the guide, which the examples after it use.
const guideData = "nodes, err := miniber.Decode([]byte{0x01, 0x01, 0xFF, 0x9F, 0x1A, 0x02, 0x12, 0x34, 0x5C, 0x00, 0xDF, 0x02, 0x81, 0x02, 0xAB, 0xCD, 0xE1, 0x05, 0x30, 0x03, 0x02, 0x01, 0x01}, 0)"

// guidePages are the pages of the guide that have Go examples.
var guidePages = map[string]guideExamples{
	"Tags,-classes-and-nodes": {
		count:  1,
		values: map[int]bool{0: true},
		after:  map[int]string{0: `same(t, list(miniber.ContextTag(0), miniber.ApplicationTag(1), miniber.PrivateTag(2), miniber.UniversalTag(miniber.TypeUTF8String), miniber.Tag{Class: miniber.ClassContextSpecific, Number: 3}, miniber.UniversalTag(miniber.TypeUTF8String) == miniber.TagUTF8String), "[0] [APPLICATION 1] [PRIVATE 2] [UNIVERSAL 12] [3] true")`},
	},
	"Decoding": {
		count: 4,
		before: map[int]string{
			2: `file := append([]byte{0x30, 0x7E}, bytes.Repeat([]byte{5, 0}, 4)...)
file = append(append(file, 0x30, 0x74), bytes.Repeat([]byte{5, 0}, 58+2048)...)`,
		},
		after: map[int]string{
			0: `same(t, nodes.Len(), "5")
same(t, nodes.At(1), "0x1A (9F 1A): Class=ContextSpecific, ContentType=Primitive, Length=2")
same(t, nodes.At(9) == nil, "true")`,
			1: `whole, err := miniber.Decode(der, miniber.RequireDER|miniber.NoCopy)
limited, err := miniber.Decoder{Options: miniber.RequireDER, MaxDepth: 16, MaxNodes: 10_000}.Decode(der)
parts, err := miniber.Decode(der[2:5], 0)
number, err := parts.At(0).ReadInt32()
same(t, list(whole.At(0).Nodes().Len(), limited.Len(), number, parts.At(0).Offset()), "2 1 5 0")
_, refused := miniber.Decode(data, miniber.RequireDER)
failed(t, refused, "*miniber.ParseError: Not valid DER: tag numbers below 31 must use a single identifier octet (8.1.2.2) (offset 3).")`,
			2: `same(t, list(nodes.Len(), part.Len()), "2049 2048")`,
			3: `same(t, fields.Len(), "58")`,
		},
	},
	"Navigating-nodes": {
		count:  2,
		before: map[int]string{0: guideData},
		after: map[int]string{
			0: `one, err := integer.ReadInt32()
same(t, list(integer == again, one, nodes.SearchPath(4, 9) == nil), "true 1 true")`,
			1: `count := 0
for range nodes.Descendants() {
	count++
}
same(t, list(ones.Len(), private2.Len(), integers.Len(), private1.Len(), first.Tag(), count), "2 1 1 1 [26] 7")`,
		},
	},
	"Encodings-inside-OCTET-STRINGs": {
		count: 2,
		after: map[int]string{
			0: `same(t, list(parsed, value, extnValue.Nodes() == nil), "true 7 true")`,
			1: `encoded, err := changed.Encode(miniber.DER)
same(t, hex(encoded), "04 05 30 03 02 01 08")`,
		},
	},
	"Reading-values": {
		count: 2,
		after: map[int]string{
			0: `same(t, list(oid, name, number, flag), "2.5.4.3 MiniBer 5 true")`,
			1: `same(t, list(bits.Len(), bits.Bit(0), bits.Bit(1), bits, four), "3 true false 101 1011")`,
		},
	},
	"Strict-DER-and-CER": {
		count:  1,
		errors: map[int]bool{0: true},
		after: map[int]string{0: `failed(t, err, "*miniber.ParseError: Not valid CER: constructed encodings must use the indefinite length form (9.1) (offset 0).")
_, err = miniber.Decode([]byte{0x01, 0x01, 0x01}, miniber.RequireDER)
failed(t, err, "*miniber.ParseError: Not valid DER: BOOLEAN TRUE must be 0xFF, found 0x01 (11.1) (offset 0).")
_, err = miniber.Decode([]byte{0x30, 0x80, 0x05, 0x00, 0x00, 0x00}, miniber.RequireDER)
failed(t, err, "*miniber.ParseError: Not valid DER: lengths must use the definite form (10.1) (offset 0).")
_, err = miniber.Decode(nil, miniber.RequireDER|miniber.RequireCER)
failed(t, err, "*miniber.ValueError: RequireDER and RequireCER can't be used together.")`},
	},
	"Data-without-contents": {
		count: 1,
		after: map[int]string{0: `same(t, hex(again)+" "+list(dol.At(0).Length(), len(dol.At(0).Contents())), "9F 02 06 9F 1A 02 95 05 6 0")`},
	},
	"Untrusted-data-and-errors": {
		count:  1,
		before: map[int]string{0: `input := []byte{0x01, 0x01, 0x01}`},
		errors: map[int]bool{0: true},
		after: map[int]string{0: `same(t, parseError != nil, "true")
_, err = miniber.Decode([]byte{0x30, 0x05}, 0)
same(t, errors.Is(err, miniber.ErrUnexpectedEnd) && errors.As(err, &parseError), "true")
_, err = miniber.Decoder{MaxNodes: 1}.Decode([]byte{5, 0, 5, 0})
failed(t, err, "*miniber.ParseError: Maximum number of nodes (1) exceeded (offset 2).")`},
	},
	"Building-nodes": {
		count:  4,
		before: map[int]string{2: `data := []byte{0x30, 0x0A, 0xA0, 0x03, 0x02, 0x01, 0x05, 0x31, 0x03, 0x02, 0x01, 0x07}`},
		after: map[int]string{
			1: `built := []string{}
for _, n := range []*miniber.Node{miniber.NewInt(5).Implicit(miniber.ContextTag(0)), miniber.NewInt(5).Explicit(miniber.ContextTag(1)), miniber.NewNode(miniber.ApplicationTag(5), []byte{0x01, 0x02}), miniber.NewConstructed(miniber.PrivateTag(3), miniber.NewNull(), miniber.NewBoolean(false)), miniber.NewSetOf(miniber.NewInt(300), miniber.NewInt(2)), miniber.NewSet(miniber.NewUTF8String("a"), miniber.NewBoolean(true))} {
	encoded, err := n.Encode(miniber.DER)
	must(t, err)
	built = append(built, hex(encoded))
}
same(t, strings.Join(built, "|"), "80 01 05|A1 03 02 01 05|45 02 01 02|E3 05 05 00 01 01 00|31 07 02 01 02 02 02 01 2C|31 06 01 01 FF 0C 01 61")
wrong := miniber.NewPrintableString("a@b")
_, err = wrong.Encode(miniber.DER)
same(t, wrong.Err() != nil && err == wrong.Err(), "true")
same(t, fmt.Sprintf("%T", err), "*miniber.ValueError")`,
			2: `same(t, hex(der), "30 0E A0 03 02 01 05 31 07 02 01 09 02 02 01 2C")`,
		},
	},
	"Encoding": {
		count:  2,
		before: map[int]string{0: `node := miniber.NewSequence(miniber.NewSequence(miniber.NewObjectIdentifier("1.2.840.113549.1.1.1"), miniber.NewNull()), miniber.NewInt(5).Implicit(miniber.ContextTag(0)))`},
		after: map[int]string{
			0: `same(t, hex(der)+"|"+hex(several)+"|"+hex(cer)[:17], "30 12 30 0D 06 09 2A 86 48 86 F7 0D 01 01 01 05 00 80 01 05|05 00 01 01 FF|30 80 30 80 06 09")`,
			1: `asBER, err := ber.Encode(miniber.BER)
asDER, err := ber.Encode(miniber.DER)
same(t, hex(asBER)+"|"+hex(asDER), "30 80 01 01 01 04 81 01 AA 00 00|30 06 01 01 01 04 01 AA")`,
		},
	},
	"ASN.1-modules": {
		count:  6,
		before: map[int]string{4: `schema, err := miniber.ParseSchema("M DEFINITIONS ::= BEGIN IMPORTS X FROM Other; T ::= INTEGER END")`},
		errors: map[int]bool{5: true},
		after: map[int]string{
			0: `same(t, list(oid, order.Components[0], order.Components[1], order.Components[2]), "1.2.380.1 id [0] IMPLICIT INTEGER customer [1] IMPLICIT UTF8String express [2] IMPLICIT BOOLEAN DEFAULT FALSE")`,
			1: `kinds := []string{}
for _, field := range extension.Fields {
	kinds = append(kinds, field.Name+": "+field.Kind.String())
}
same(t, list(unique, strings.Join(kinds, ", ")), "true id: FixedTypeValue, ExtnType: Type, Critical: ValueSet")`,
			2: `same(t, list(oid, bitString.Kind, given, extensions, found.Name, valueType), "2.5.29.15 BitString false { ext-KeyUsage | ext-BasicConstraints, ... } ext-BasicConstraints BasicConstraints")`,
			3: `same(t, list(sequence.Name, items, constraint), "SIGNED SEQUENCE OF UTF8String SIZE (1..3)")`,
			4: `same(t, len(schema.Diagnostics()) > 0, "true")`,
			5: `failed(t, err, "*miniber.SchemaError: Type Unknown is not defined. (module M, line 2, column 22)")`,
		},
	},
	"Decoding-with-a-schema": {
		count: 6,
		before: map[int]string{
			0: `shop, err := miniber.ParseSchema(shopText)
must(t, err)
data, err := shop.Encode("Order", orderValue(), miniber.DER)
must(t, err)`,
			1: `schema, err := miniber.ParseSchema("M DEFINITIONS AUTOMATIC TAGS ::= BEGIN S ::= SEQUENCE { a INTEGER, b BOOLEAN DEFAULT FALSE } Key ::= OCTET STRING (SIZE (16)) END")
must(t, err)`,
			2: `data = []byte{0x04, 0x02, 0x01, 0x02}`,
			3: `data = []byte{0x30, 0x13, 0x06, 0x07, 0x2A, 0x86, 0x48, 0xCE, 0x3D, 0x02, 0x01, 0x06, 0x08, 0x2A, 0x86, 0x48, 0xCE, 0x3D, 0x03, 0x01, 0x07}`,
			4: `data = []byte{0x30, 0x0C, 0x06, 0x03, 0x55, 0x1D, 0x13, 0x04, 0x05, 0x30, 0x03, 0x01, 0x01, 0xFF}`,
			5: `explicit88, implicit88, der := string(read(t, "Asn1Modules/PKIX1Explicit88.asn")), string(read(t, "Asn1Modules/PKIX1Implicit88.asn")), read(t, "SelfSigned.cer")`,
		},
		errors: map[int]bool{1: true, 2: true},
		after: map[int]string{
			0: `number, err := order.Field("status").Int64()
_, wrong := order.Field("customer").Boolean()
same(t, list(id, customer, express, order.Field("express").IsDefault(), status, number, paidWith, code, order.Get("payment.cash") != nil, order.Field("nothing") == nil), "42 Mario Rossi false true shipped 1 cash B-200 true true")
failed(t, wrong, "*miniber.ValueError: customer is UTF8String, not BOOLEAN.")`,
			1: `failed(t, err, "*miniber.ParseError: S.b: Not valid DER: a value equal to the DEFAULT must not be encoded (11.5) (offset 5).")`,
			2: `failed(t, err, "*miniber.ParseError: Key: the size 2 is not allowed by the constraint (SIZE (16)) (offset 0).")`,
			3: `same(t, curve, "1.2.840.10045.3.1.7")`,
			4: `same(t, list(extnID, hex(octets), ca), "2.5.29.19 30 03 01 01 FF true")`,
			5: `same(t, list(version, notAfter.IsZero(), certificate.Get("tbsCertificate.version").NamedValue()), "2 false v3")`,
		},
	},
	"Encoding-with-a-schema": {
		count: 5,
		before: map[int]string{
			0: `shop, err := miniber.ParseSchema(shopText)
must(t, err)`,
		},
		after: map[int]string{
			0: `same(t, hex(der)[:110], "30 31 80 01 2A 81 0B 4D 61 72 69 6F 20 52 6F 73 73 69 83 01 01 A4 18 30 0A 80 05 41 2D 31 30 30 81 01 02 30 0A")
value := orderValue()
value["status"] = 1
byNumber, err := shop.Encode("Order", value, miniber.DER)
same(t, hex(byNumber), hex(der))`,
			1: "same(t, json, `{\"id\":42,\"customer\":\"Mario Rossi\",\"status\":\"shipped\",\"items\":[{\"code\":\"A-100\",\"quantity\":2},{\"code\":\"B-200\",\"quantity\":1}],\"payment\":{\"cash\":null}}`)\nsame(t, hex(again), hex(der))\nsame(t, strings.Contains(fromValues, \"\\n\"), \"true\")",
			2: `same(t, xml, "<Order><id>42</id><customer>Mario Rossi</customer><status><shipped/></status><items><Item><code>A-100</code><quantity>2</quantity></Item><Item><code>B-200</code><quantity>1</quantity></Item></items><payment><cash/></payment></Order>")
fromXML, err := shop.EncodeElement(back, miniber.DER)
same(t, hex(fromXML), hex(der))`,
			3: `decoded, err := shop.Decode(changed, "Order", 0)
must(t, err)
customer, err := decoded.Field("customer").Text()
same(t, list(hex(unchanged) == hex(der), customer), "true Anna Bianchi")
// A decoded element given as it is keeps the components that are not known.
newer, err := miniber.ParseSchema(strings.Replace(shopText, "...", "..., note UTF8String", 1))
must(t, err)
withNote := orderValue()
withNote["note"] = "fragile"
fromNewer, err := newer.Encode("Order", withNote, miniber.DER)
must(t, err)
old, err := shop.Decode(fromNewer, "Order", 0)
must(t, err)
kept, err := shop.EncodeElement(old, miniber.DER)
must(t, err)
readAgain, err := newer.Decode(kept, "Order", 0)
must(t, err)
note, err := readAgain.Field("note").Text()
same(t, list(len(old.UnknownExtensions()), note), "1 fragile")`,
			4: `same(t, hex(both), "30 0C 30 08 80 03 43 2D 31 81 01 03 05 00")`,
		},
	},
	"Generated-code": {
		count: 3,
		// The types the generator writes: TestGuideGeneratedTypes checks them.
		shown: map[int]bool{0: true, 1: true},
		after: map[int]string{
			2: `schema, err := miniber.ParseSchema(shopText)
must(t, err)
bySchema, err := schema.Encode("Order", orderValue(), miniber.DER)
must(t, err)
same(t, list(hex(der) == hex(bySchema), *back.Express, back.Payment.Cash != nil, back.Items[1].Code, back.Status, hex(delivered)), "true false true B-200 shipped 0A 01 02")
same(t, json, ` + "`" + `{"id":42,"customer":"Mario Rossi","status":"shipped","items":[{"code":"A-100","quantity":2},{"code":"B-200","quantity":1}],"payment":{"cash":null}}` + "`" + `)`,
		},
	},
	// The line that imports the library.
	"Go": {count: 1},
}
