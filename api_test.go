package miniber

import (
	"bytes"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// What is of this library alone, and the cases shared with the other libraries don't say.

func mustDecode(t *testing.T, data []byte, options DecodeOptions) *Nodes {
	t.Helper()
	nodes, err := Decode(data, options)
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

func TestDecodeSaysWhatANodeIs(t *testing.T) {
	// SEQUENCE { INTEGER 5, [0] { UTF8String "hi" } }
	data := []byte{0x30, 0x09, 0x02, 0x01, 0x05, 0xA0, 0x04, 0x0C, 0x02, 'h', 'i'}
	nodes := mustDecode(t, data, 0)
	if nodes.Len() != 1 {
		t.Fatalf("%d nodes", nodes.Len())
	}
	root := nodes.At(0)
	if root.Tag() != TagSequence || !root.IsConstructed() || root.Length() != 9 || root.Offset() != 0 {
		t.Errorf("root: %v", root)
	}
	if got := root.String(); got != "0x10 (30): Class=Universal, ContentType=Constructed, Length=9" {
		t.Errorf("String: %s", got)
	}
	text := nodes.SearchPath(0, 1, 0)
	if text.Offset() != 7 || text.Tag() != TagUTF8String {
		t.Errorf("text: %v", text)
	}
	if value, err := text.ReadString(); err != nil || value != "hi" {
		t.Errorf("ReadString: %q, %v", value, err)
	}
	if value, err := root.Nodes().At(0).ReadInt64(); err != nil || value != 5 {
		t.Errorf("ReadInt64: %d, %v", value, err)
	}
	if !bytes.Equal(text.IdentifierOctets(), []byte{0x0C}) || !bytes.Equal(text.LengthOctets(), []byte{0x02}) {
		t.Errorf("octets: %X %X", text.IdentifierOctets(), text.LengthOctets())
	}
	// The data is copied: the nodes don't change when it does.
	data[9] = 'X'
	if value, _ := text.ReadString(); value != "hi" {
		t.Errorf("after the data changed: %q", value)
	}
	// Unless NoCopy says not to.
	shared := mustDecode(t, data, NoCopy)
	data[9] = 'Y'
	if value, _ := shared.SearchPath(0, 1, 0).ReadString(); value != "Yi" {
		t.Errorf("NoCopy: %q", value)
	}
}

func TestNothingToDecodeGivesNoNodes(t *testing.T) {
	for _, data := range [][]byte{nil, {}} {
		nodes := mustDecode(t, data, 0)
		if nodes == nil || nodes.Len() != 0 {
			t.Errorf("%v: %v", data, nodes)
		}
	}
}

func TestSearching(t *testing.T) {
	data := []byte{0x30, 0x0B, 0x02, 0x01, 0x05, 0xA0, 0x03, 0x02, 0x01, 0x07, 0x80, 0x01, 0x02}
	nodes := mustDecode(t, data, 0)
	if got := nodes.Search(TagInteger, true).Len(); got != 2 {
		t.Errorf("Search: %d", got)
	}
	if got := nodes.Search(TagInteger, false).Len(); got != 0 {
		t.Errorf("Search, not recursive: %d", got)
	}
	if got := nodes.SearchNumber(0, true).Len(); got != 2 {
		t.Errorf("SearchNumber: %d", got)
	}
	if got := nodes.SearchIdentifier([]byte{0x80}, true).Len(); got != 1 {
		t.Errorf("SearchIdentifier: %d", got)
	}
	if first := nodes.First(TagInteger, true); first == nil || first.Offset() != 2 {
		t.Errorf("First: %v", first)
	}
	if nodes.First(TagNull, true) != nil {
		t.Error("First found a NULL")
	}
	count := 0
	for range nodes.Descendants() {
		count++
	}
	if count != 5 {
		t.Errorf("Descendants: %d", count)
	}
	for node := range nodes.Descendants() {
		if node.Tag() == ContextTag(0) {
			break // stopping in the middle is allowed
		}
	}
	if nodes.SearchPath() != nil || nodes.SearchPath(0, 9) != nil || nodes.SearchPath(0, 0, 0) != nil {
		t.Error("SearchPath found a node that is not there")
	}
}

// A search that finds nothing gives nil, and nil can be asked what a node is asked: no check
// between a step and the next one.
func TestNilIsAccepted(t *testing.T) {
	var none *Nodes
	if none.Len() != 0 || none.At(0) != nil || none.Slice() != nil || none.First(TagNull, true) != nil ||
		none.Search(TagNull, true).Len() != 0 || none.SearchPath(0) != nil || none.ReadAll() != nil {
		t.Error("a nil list is not an empty one")
	}
	for range none.All() {
		t.Error("a nil list has a node")
	}
	var missing *Node
	if missing.Nodes().At(3).Nodes() != nil {
		t.Error("a nil node has inner nodes")
	}
	if _, err := missing.ReadInteger(); err == nil {
		t.Error("a nil node was read as an INTEGER")
	}
	if _, err := missing.ReadString(); err == nil {
		t.Error("a nil node was read as a string")
	}
	if _, err := missing.ReadOctetString(); err == nil {
		t.Error("a nil node was read as an OCTET STRING")
	}
}

func TestLimits(t *testing.T) {
	deep := []byte{0x30, 0x06, 0x30, 0x04, 0x30, 0x02, 0x05, 0x00}
	if _, err := (Decoder{MaxDepth: 3}).Decode(deep); err == nil || err.Error() != "Maximum nesting depth (3) exceeded (offset 4)." {
		t.Errorf("MaxDepth 3: %v", err)
	}
	if _, err := (Decoder{MaxDepth: 4}).Decode(deep); err != nil {
		t.Errorf("MaxDepth 4: %v", err)
	}
	if _, err := (Decoder{MaxNodes: 3}).Decode(deep); err == nil || err.Error() != "Maximum number of nodes (3) exceeded (offset 6)." {
		t.Errorf("MaxNodes 3: %v", err)
	}
	for _, decoder := range []Decoder{{MaxDepth: -1}, {MaxNodes: -1}, {Options: RequireDER | RequireCER}} {
		_, err := decoder.Decode(deep)
		var value *ValueError
		if !errors.As(err, &value) {
			t.Errorf("%+v: %v", decoder, err)
		}
	}
}

func TestErrorsAreOfTheirKinds(t *testing.T) {
	_, err := Decode([]byte{0x30, 0x05, 0x02}, 0)
	var parse *ParseError
	if !errors.Is(err, ErrUnexpectedEnd) || !errors.As(err, &parse) {
		t.Errorf("data that ends early: %v", err)
	}
	_, err = Decode([]byte{0x02, 0xFF}, 0)
	if errors.Is(err, ErrUnexpectedEnd) || !errors.As(err, &parse) {
		t.Errorf("a length that is not one: %v", err)
	}
	_, err = mustDecode(t, []byte{0x01, 0x02, 0x00, 0x00}, 0).At(0).ReadBoolean()
	if !errors.As(err, &parse) || err.Error() != "BOOLEAN must have 1 content octet, found 2 (offset 0)." {
		t.Errorf("a BOOLEAN of two octets: %v", err)
	}
}

func TestLazyReadsWhenAsked(t *testing.T) {
	// SEQUENCE { SEQUENCE { INTEGER 1 }, SEQUENCE { 02 05: an INTEGER that ends early } }
	data := []byte{0x30, 0x09, 0x30, 0x03, 0x02, 0x01, 0x01, 0x30, 0x02, 0x02, 0x05}
	if _, err := Decode(data, 0); !errors.Is(err, ErrUnexpectedEnd) {
		t.Fatalf("at once: %v", err)
	}
	nodes := mustDecode(t, data, Lazy)
	root := nodes.At(0)
	inner, err := root.ReadNodes()
	if err != nil || inner.Len() != 2 {
		t.Fatalf("the first level: %v, %v", inner, err)
	}
	if value, err := nodes.SearchPath(0, 0, 0).ReadInt64(); err != nil || value != 1 {
		t.Errorf("the part that is valid: %d, %v", value, err)
	}
	broken := inner.At(1)
	// Nodes gives nothing; ReadNodes says why, every time it is asked.
	if broken.Nodes() != nil {
		t.Error("inner nodes that are not valid were given")
	}
	for i := 0; i < 2; i++ {
		if _, err := broken.ReadNodes(); !errors.Is(err, ErrUnexpectedEnd) {
			t.Errorf("ReadNodes: %v", err)
		}
	}
	if err := nodes.ReadAll(); !errors.Is(err, ErrUnexpectedEnd) {
		t.Errorf("ReadAll: %v", err)
	}
	if _, err := nodes.Encode(DER); !errors.Is(err, ErrUnexpectedEnd) {
		t.Errorf("Encode: %v", err)
	}
	// The limit on the nodes counts those read later too.
	lazy, err := Decoder{Options: Lazy, MaxNodes: 2}.Decode([]byte{0x30, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x02})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lazy.At(0).ReadNodes(); err == nil || err.Error() != "Maximum number of nodes (2) exceeded (offset 5)." {
		t.Errorf("MaxNodes, lazily: %v", err)
	}
}

func TestBuildingAndEncoding(t *testing.T) {
	big5, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	node := NewSequence(
		NewInt(-129),
		NewInteger(big5),
		NewBoolean(true),
		NewObjectIdentifier("1.2.840.113549.1.1.11"),
		NewUTF8String("città"),
		NewSet(NewPrintableString("b"), NewInt(1)),
		NewOctetString([]byte{1, 2}).Implicit(ContextTag(0)),
		NewNull().Explicit(ContextTag(1)),
	)
	if err := node.Err(); err != nil {
		t.Fatal(err)
	}
	der, err := node.Encode(DER)
	if err != nil {
		t.Fatal(err)
	}
	want := "30 39 02 02 FF 7F 02 0D 01 8E E9 0F F6 C3 73 E0 EE 4E 3F 0A D2 01 01 FF 06 09 2A 86 48 86 F7 0D 01 01 0B " +
		"0C 06 63 69 74 74 C3 A0 31 06 02 01 01 13 01 62 80 02 01 02 A1 02 05 00"
	if got := hexOf(der); got != want {
		t.Errorf("DER:\n got:  %s\n want: %s", got, want)
	}
	// A built node looks like one decoded from DER.
	if !bytes.Equal(node.Contents(), der[2:]) || node.Length() != len(der)-2 {
		t.Error("the contents of the built node are not its DER contents")
	}
	back := mustDecode(t, der, RequireDER)
	if value, err := back.SearchPath(0, 1).ReadInteger(); err != nil || value.Cmp(big5) != 0 {
		t.Errorf("the large INTEGER: %v, %v", value, err)
	}
	if value, err := back.SearchPath(0, 4).ReadString(); err != nil || value != "città" {
		t.Errorf("the string: %q, %v", value, err)
	}
	if value, err := back.SearchPath(0, 6).ReadOctetString(); err != nil || !bytes.Equal(value, []byte{1, 2}) {
		t.Errorf("the implicitly tagged OCTET STRING: %X, %v", value, err)
	}
	// The contents given are copied.
	contents := []byte{1, 2, 3}
	octets := NewOctetString(contents)
	contents[0] = 9
	if octets.Contents()[0] != 1 {
		t.Error("the node changed with the slice it was built from")
	}
	// Changing a tree is building another.
	changed := node.WithNodes(append(node.Nodes().Slice()[:2], NewBoolean(false))...)
	if changed.Nodes().Len() != 3 || node.Nodes().Len() != 8 {
		t.Errorf("WithNodes: %d, %d", changed.Nodes().Len(), node.Nodes().Len())
	}
}

// A value that can't be a node gives a node that holds the error, and so do the nodes built with
// it: the error comes out where the tree is used.
func TestErrorsOfBuildingAreKept(t *testing.T) {
	for name, node := range map[string]*Node{
		"an OBJECT IDENTIFIER that is not one": NewObjectIdentifier("1.x"),
		"a first arc beyond 2":                 NewObjectIdentifier("3.1"),
		"a character of another type":          NewPrintableString("a@b"),
		"text that is not UTF-8":               NewUTF8String("\xff"),
		"a BMPString beyond the plane":         NewString(TypeBMPString, "\U0001F600"),
		"a type that is not a string":          NewString(TypeInteger, "1"),
		"unused bits without octets":           NewBits(nil, 3),
		"a UTCTime of another century":         NewUTCTime(time.Date(2050, 1, 1, 0, 0, 0, 0, time.UTC)),
		"a negative tag number":                NewNode(ContextTag(-1), nil),
		"a tag number too large":               NewNode(ContextTag(beyondTheLimit()), nil),
		"a constructed node, negative number":  NewConstructed(ContextTag(-1), NewNull()),
		"a constructed node, number too large": NewConstructed(ContextTag(beyondTheLimit()), NewNull()),
		"a nil INTEGER":                        NewInteger(nil),
		"a nil inner node":                     NewSequence(NewNull(), nil),
	} {
		var value *ValueError
		if !errors.As(node.Err(), &value) {
			t.Errorf("%s: %v", name, node.Err())
			continue
		}
		outer := NewSequence(NewInt(1), NewSet(node).Explicit(ContextTag(0)))
		if outer.Err() != node.Err() {
			t.Errorf("%s: the outer node has %v", name, outer.Err())
		}
		if _, err := outer.Encode(DER); err != node.Err() {
			t.Errorf("%s: Encode gave %v", name, err)
		}
		if _, err := node.ReadInteger(); err != node.Err() {
			t.Errorf("%s: a reader gave %v", name, err)
		}
		if node.Implicit(ContextTag(0)).Err() == nil || node.WithContents(nil).Err() == nil || node.WithNodes().Err() == nil {
			t.Errorf("%s: a copy lost the error", name)
		}
	}
}

func TestTooDeepToEncode(t *testing.T) {
	node := NewNull()
	for i := 0; i < MaxEncodingDepth-1; i++ {
		node = NewSequence(node)
	}
	if err := node.Err(); err != nil {
		t.Fatalf("%d levels: %v", MaxEncodingDepth, err)
	}
	if NewSequence(node).Err() == nil {
		t.Errorf("%d levels were accepted", MaxEncodingDepth+1)
	}
}

func TestTimes(t *testing.T) {
	zone := time.FixedZone("", 2*3600)
	moment := time.Date(2026, 12, 10, 10, 30, 0, 250_000_000, zone)
	general := NewGeneralizedTime(moment)
	if got := string(general.Contents()); got != "20261210083000.25Z" {
		t.Errorf("GeneralizedTime: %s", got)
	}
	if back, err := general.ReadGeneralizedTime(); err != nil || !back.Equal(moment) || back.Location() != time.UTC {
		t.Errorf("read back: %v, %v", back, err)
	}
	utc := NewUTCTime(moment)
	if got := string(utc.Contents()); got != "261210083000Z" {
		t.Errorf("UTCTime: %s", got)
	}
	// The offset a time was written with is kept.
	written := NewNode(TagGeneralizedTime, []byte("20261210103000.1234567+0200"))
	back, err := written.ReadGeneralizedTime()
	if err != nil {
		t.Fatal(err)
	}
	if _, offset := back.Zone(); offset != 7200 || back.Hour() != 10 || back.Nanosecond() != 123_456_700 {
		t.Errorf("with an offset: %v", back)
	}
	if !back.Equal(time.Date(2026, 12, 10, 8, 30, 0, 123_456_700, time.UTC)) {
		t.Errorf("the instant: %v", back.UTC())
	}
	if _, err := NewNode(TagUTCTime, []byte("2613100830Z")).ReadUTCTime(); err == nil ||
		err.Error() != `Invalid time value "2613100830Z" (offset 0).` {
		t.Errorf("month 13: %v", err)
	}
}

func TestBitString(t *testing.T) {
	bits := BitString{Bytes: []byte{0b1010_0000, 0b1100_0000}, UnusedBits: 6}
	if bits.Len() != 10 || bits.String() != "1010000011" {
		t.Errorf("%d %s", bits.Len(), bits)
	}
	if !bits.Bit(0) || bits.Bit(1) || !bits.Bit(9) || bits.Bit(10) || bits.Bit(-1) {
		t.Error("Bit")
	}
	// Unused bits are written as zeros.
	node := NewBits([]byte{0xFF}, 3)
	if !bytes.Equal(node.Contents(), []byte{0x03, 0xF8}) {
		t.Errorf("contents: %X", node.Contents())
	}
	back, err := node.ReadBitString()
	if err != nil || back.UnusedBits != 3 || !bytes.Equal(back.Bytes, []byte{0xF8}) {
		t.Errorf("read back: %v, %v", back, err)
	}
}

func TestContentsThatAreAnEncoding(t *testing.T) {
	inner, _ := NewSequence(NewInt(7)).Encode(DER)
	data, _ := NewOctetString(inner).Encode(DER)
	node := mustDecode(t, data, 0).At(0)
	found, ok := node.TryParseSubNodes(0)
	if !ok || found.Len() != 1 || found.At(0).Offset() != 2 || found.SearchPath(0, 0).Offset() != 4 {
		t.Errorf("TryParseSubNodes: %v, %v", found, ok)
	}
	if node.Nodes() != nil {
		t.Error("the node was changed")
	}
	if _, ok := NewOctetString([]byte{0xDE, 0xAD}).TryParseSubNodes(0); ok {
		t.Error("octets that are not nodes were read as nodes")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte{0x30, 0x09, 0x02, 0x01, 0x05, 0xA0, 0x04, 0x0C, 0x02, 'h', 'i'})
	f.Add([]byte{0x24, 0x80, 0x04, 0x01, 0x01, 0x04, 0x01, 0x02, 0x00, 0x00})
	f.Add([]byte{0x31, 0x06, 0x02, 0x01, 0x02, 0x02, 0x01, 0x01})
	f.Add([]byte{0x09, 0x03, 0x80, 0xFB, 0x05})
	f.Add([]byte{0x18, 0x0F, '2', '0', '2', '6', '1', '2', '1', '0', '0', '8', '3', '0', '0', '0', 'Z'})
	f.Fuzz(func(t *testing.T, data []byte) {
		// Whatever the data, decoding and what follows end with nodes or with an error.
		for _, options := range []DecodeOptions{0, Lazy, RequireDER, RequireCER | Lazy, NoData} {
			fuzzDecodeWith(t, data, options)
		}
	})
}

// fuzzDecodeWith decodes the data with the options, and writes and reads again what was read.
func fuzzDecodeWith(t *testing.T, data []byte, options DecodeOptions) {
	t.Helper()
	nodes, err := Decode(data, options)
	if err != nil || nodes.ReadAll() != nil {
		return
	}
	dump(nodes, 1, true, nil)
	for _, rules := range []EncodingRules{BER, DER, CER} {
		encoded, err := nodes.Encode(rules)
		if err != nil || options != 0 {
			continue
		}
		// What is written is read again, and written again it is the same.
		again, err := Decode(encoded, 0)
		if err != nil {
			t.Fatalf("%s of %X is not read again: %v", rules, data, err)
		}
		if twice, err := again.Encode(rules); err != nil || !bytes.Equal(twice, encoded) {
			t.Fatalf("%s of %X is %X, and written again %X (%v)", rules, data, encoded, twice, err)
		}
	}
}

// Nodes can be read by several goroutines at once, also those decoded with Lazy, whose inner
// nodes are read the first time they are asked for: every goroutine is given the same ones. The
// race detector (go test -race) is what makes this test say something.
func TestNodesAreReadByManyGoroutines(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "SelfSigned.cer"))
	if err != nil {
		t.Fatal(err)
	}
	expected, err := Decode(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for range expected.Descendants() {
		total++
	}
	for _, options := range []DecodeOptions{0, Lazy, Lazy | RequireDER, Lazy | NoCopy} {
		nodes, err := Decode(data, options)
		if err != nil {
			t.Fatal(err)
		}
		const goroutines = 16
		first := make([]*Nodes, goroutines)
		var wait sync.WaitGroup
		for i := 0; i < goroutines; i++ {
			wait.Add(1)
			go func() {
				defer wait.Done()
				first[i] = readAllOfThem(t, nodes, data, options, total)
			}()
		}
		wait.Wait()
		for i := range first {
			if first[i] != first[0] {
				t.Fatalf("options %d: the goroutines were given different inner nodes", options)
			}
		}
	}
}

// readAllOfThem reads the nodes as one goroutine of many does, checks them against the data they
// were decoded from, and gives the inner nodes of the first one.
func readAllOfThem(t *testing.T, nodes *Nodes, data []byte, options DecodeOptions, total int) *Nodes {
	t.Helper()
	count := 0
	for node := range nodes.Descendants() {
		_ = node.Nodes().Len()
		count++
	}
	if count != total {
		t.Errorf("options %d: %d nodes, expected %d", options, count, total)
	}
	if err := nodes.ReadAll(); err != nil {
		t.Error(err)
	}
	if encoded, err := nodes.Encode(DER); err != nil || !bytes.Equal(encoded, data) {
		t.Errorf("options %d: encoded again: %v", options, err)
	}
	return nodes.At(0).Nodes()
}

// Inner nodes that are not valid give their error to every goroutine that asks for them.
func TestLazyErrorsAreGivenToManyGoroutines(t *testing.T) {
	// SEQUENCE { SEQUENCE { a node that ends after its SEQUENCE does } }
	nodes, err := Decode([]byte{0x30, 0x05, 0x30, 0x03, 0x02, 0x05, 0x01}, Lazy)
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for i := 0; i < 16; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := nodes.ReadAll(); !errors.Is(err, ErrUnexpectedEnd) {
				t.Errorf("got %v", err)
			}
		}()
	}
	wait.Wait()
}

func TestTagNumbersThatAreRefused(t *testing.T) {
	const negative = "Tag number can't be negative."
	tooLarge := "Tag number too large."
	if beyondTheLimit() < 0 {
		tooLarge = negative // an int of 32 bits
	}
	for _, c := range []struct {
		name string
		node *Node
		want string
	}{
		{"NewNode, negative", NewNode(ContextTag(-1), nil), negative},
		{"NewNode, too large", NewNode(ContextTag(beyondTheLimit()), nil), tooLarge},
		{"NewConstructed, negative", NewConstructed(ApplicationTag(-1), NewNull()), negative},
		{"NewConstructed, too large", NewConstructed(ApplicationTag(beyondTheLimit()), NewNull()), tooLarge},
		{"Implicit, negative", NewInt(1).Implicit(ContextTag(-1)), negative},
		{"Implicit, too large", NewInt(1).Implicit(ContextTag(beyondTheLimit())), tooLarge},
	} {
		var value *ValueError
		if err := c.node.Err(); !errors.As(err, &value) || err.Error() != c.want {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
	// The largest number is accepted.
	if node := NewInt(1).Implicit(ContextTag(NoNodeLimit)); node.Err() != nil || node.Tag().Number != NoNodeLimit {
		t.Errorf("the largest number: %v", node.Err())
	}
}

// The first subidentifier of an OBJECT IDENTIFIER holds two arcs also when it doesn't fit 64 bits.
func TestFirstSubidentifierOfMoreThan64Bits(t *testing.T) {
	node := NewNode(TagObjectIdentifier, []byte{0x81, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x00, 0x05})
	if text, err := node.ReadObjectIdentifier(); err != nil || text != "2.9223372036854775728.5" {
		t.Errorf("got %q, %v", text, err)
	}
}

// A binary REAL that says its exponent has no octets is not valid.
func TestRealWithAnExponentOfNoOctets(t *testing.T) {
	_, err := NewNode(UniversalTag(TypeReal), []byte{0x83, 0x00, 0x01}).ReadReal()
	parseFails(t, err, "REAL exponent of no octets")
}

// beyondTheLimit gives a tag number beyond the largest one. Where an int has 32 bits there is
// none: the sum goes around, to a negative number, which is refused as well.
func beyondTheLimit() int {
	number := NoNodeLimit
	return number + 1
}
