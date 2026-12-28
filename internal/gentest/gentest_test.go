package gentest

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	miniber "github.com/spallaro/miniber-go/v4"
)

func hexOf(data []byte) string { return strings.ToUpper(hex.EncodeToString(data)) }

func ptr[T any](value T) *T { return &value }

// TestGeneratedCodeIsCurrent: the files of this package are what the generator writes now for the
// modules. To write them again: go generate ./internal/gentest
func TestGeneratedCodeIsCurrent(t *testing.T) {
	entries, err := os.ReadDir("modules")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".asn") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	var texts []string
	for _, name := range names {
		text, err := os.ReadFile(filepath.Join("modules", name))
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, string(text))
	}
	code, err := miniber.GenerateGo(texts, miniber.GenerateOptions{Package: "gentest"})
	if err != nil {
		t.Fatal(err)
	}
	if len(code.Files) != 4 || len(code.Warnings) != 0 {
		t.Fatalf("%d files, warnings %v", len(code.Files), code.Warnings)
	}
	for _, file := range code.Files {
		written, err := os.ReadFile(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.ReplaceAll(string(written), "\r\n", "\n") != file.Text {
			t.Errorf("%s is not what the generator writes now: run go generate ./internal/gentest", file.Name)
		}
	}
}

func fullOrder() Order {
	return Order{
		Number: 7, Customer: "Ada", Urgent: ptr(true), State: OrderStateShipped,
		Pay:    OrderPay{Transfer: &OrderPayTransfer{Iban: "IT60X0542811101000000123456"}},
		Lines:  []Line{{Item: "pen", Quantity: ptr(int64(12))}, {Item: "ink"}},
		Placed: ptr(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)),
		Flags:  &ShopFlags{Bytes: []byte{0x40}, UnusedBits: 6},
		Serial: new(big.Int).Lsh(big.NewInt(1), 100), Note: []byte{1, 2, 3}, Weight: ptr(1.5),
		ShipTo: &Address{Street: "Via Roma 1", City: "Padova", Country: ptr(CountryFr)},
		Tags:   []string{"b", "a"},
	}
}

func TestOrderIsEncodedAsTheSchemaEncodesIt(t *testing.T) {
	data, err := OrderCodec.Encode(fullOrder(), miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Schema().Encode("Shop.Order", map[string]any{
		"number": 7, "customer": "Ada", "urgent": true, "state": "shipped",
		"pay":    &miniber.Choice{Alternative: "transfer", Value: map[string]any{"iban": "IT60X0542811101000000123456"}},
		"lines":  []any{map[string]any{"item": "pen", "quantity": "dozen"}, map[string]any{"item": "ink"}},
		"placed": time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC), "flags": []string{"fragile"},
		"serial": new(big.Int).Lsh(big.NewInt(1), 100), "note": []byte{1, 2, 3}, "weight": 1.5,
		"ship-to": map[string]any{"street": "Via Roma 1", "city": "Padova", "country": "fr"},
		"tags":    []any{"a", "b"},
	}, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("got  %s\nwant %s", hexOf(data), hexOf(want))
	}

	order, err := OrderCodec.Decode(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if order.Number != 7 || order.Customer != "Ada" || !*order.Urgent || order.State != OrderStateShipped ||
		order.Pay.Transfer == nil || order.Pay.Transfer.Iban != "IT60X0542811101000000123456" || order.Pay.Cash != nil || order.Pay.Card != nil ||
		len(order.Lines) != 2 || *order.Lines[0].Quantity != 12 || *order.Lines[1].Quantity != 1 ||
		!order.Placed.Equal(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)) ||
		!order.Flags.Bit(ShopFlagsFragile) || order.Flags.Bit(ShopFlagsGift) ||
		order.Serial.Cmp(new(big.Int).Lsh(big.NewInt(1), 100)) != 0 || !bytes.Equal(order.Note, []byte{1, 2, 3}) || *order.Weight != 1.5 ||
		order.ShipTo.City != "Padova" || *order.ShipTo.Country != CountryFr || !reflect.DeepEqual(order.Tags, []string{"a", "b"}) ||
		order.UnknownExtensions != nil {
		t.Fatalf("decoded %+v", order)
	}
	again, err := OrderCodec.Encode(order, miniber.DER)
	if err != nil || !bytes.Equal(again, data) {
		t.Fatalf("encoded again: %s (%v)", hexOf(again), err)
	}
	if _, err := OrderCodec.EncodeChecked(order, miniber.DER); err != nil {
		t.Fatal(err)
	}
	order.Number = 0
	if _, err := OrderCodec.EncodeChecked(order, miniber.DER); err == nil || !strings.Contains(err.Error(), "Order.number") {
		t.Fatalf("out of the range: %v", err)
	}
}

func TestWhatIsAbsentIsNil(t *testing.T) {
	small := Order{Number: 1, Customer: "Bo", Pay: OrderPay{Cash: &struct{}{}}}
	data, err := OrderCodec.Encode(small, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	// number, customer, state, pay and an empty list: nothing else.
	if hexOf(data) != "301080010181024"+"26F830100A402800"+"0A500" {
		t.Fatalf("got %s", hexOf(data))
	}
	order, err := OrderCodec.Decode(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	// A DEFAULT that is absent is given with its value; the rest is nil.
	if order.Urgent == nil || *order.Urgent || order.Pay.Cash == nil || order.Lines == nil || len(order.Lines) != 0 ||
		order.Placed != nil || order.Flags != nil || order.Serial != nil || order.Note != nil || order.Weight != nil ||
		order.ShipTo != nil || order.Tags != nil || order.State != OrderStateOpen {
		t.Fatalf("decoded %+v", order)
	}
	// A value equal to the DEFAULT is not encoded.
	order.Urgent = ptr(false)
	if again, err := OrderCodec.Encode(order, miniber.DER); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("got %s (%v)", hexOf(again), err)
	}
	// An empty list that can be absent is encoded when it is not nil.
	order.Tags = []string{}
	with, err := OrderCodec.Encode(order, miniber.DER)
	if err != nil || len(with) != len(data)+2 {
		t.Fatalf("got %s (%v)", hexOf(with), err)
	}
}

func TestChoiceHasOneAlternative(t *testing.T) {
	var failure *miniber.ValueError
	order := Order{Number: 1, Customer: "Bo"}
	if _, err := OrderCodec.Encode(order, miniber.DER); !errors.As(err, &failure) || err.Error() != "Order.pay: one alternative must be set, found 0." {
		t.Fatalf("none: %v", err)
	}
	order.Pay = OrderPay{Cash: &struct{}{}, Card: ptr("1234")}
	if _, err := OrderCodec.Encode(order, miniber.DER); !errors.As(err, &failure) || err.Error() != "Order.pay: one alternative must be set, found 2." {
		t.Fatalf("two: %v", err)
	}
	for _, pick := range []Pick{{I: big.NewInt(5)}, {S: ptr("x")}, {N: &struct{}{}}} {
		data, err := PickCodec.Encode(pick, miniber.DER)
		if err != nil {
			t.Fatal(err)
		}
		back, err := PickCodec.Decode(data, 0)
		if err != nil || !reflect.DeepEqual(back, pick) {
			t.Fatalf("%s: got %+v (%v)", hexOf(data), back, err)
		}
	}
}

func TestLaterVersionsAreKept(t *testing.T) {
	// An alternative the type doesn't know.
	unknown := []byte{0x9E, 0x01, 0x05}
	pick, err := PickCodec.Decode(unknown, 0)
	if err != nil || pick.UnknownAlternative == nil || pick.I != nil || pick.S != nil || pick.N != nil {
		t.Fatalf("got %+v (%v)", pick, err)
	}
	if again, err := PickCodec.Encode(pick, miniber.DER); err != nil || !bytes.Equal(again, unknown) {
		t.Fatalf("got %s (%v)", hexOf(again), err)
	}
	// A component the type doesn't know, and an item of a later version.
	data, _ := hex.DecodeString("301380010181024" + "26F830105A4028000A5009E0107")
	order, err := OrderCodec.Decode(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(order.UnknownExtensions) != 1 || order.State != 5 || order.State.String() != "5" || OrderStateShipped.String() != "shipped" {
		t.Fatalf("got %+v", order)
	}
	if again, err := OrderCodec.Encode(order, miniber.DER); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("got %s (%v)", hexOf(again), err)
	}
}

func TestJSONAndXML(t *testing.T) {
	order := Order{Number: 7, Customer: "Ada", State: OrderStateShipped, Pay: OrderPay{Card: ptr("1234")}, Lines: []Line{{Item: "pen", Quantity: ptr(int64(12))}}}
	json, err := OrderCodec.ToJSON(order, false)
	if err != nil || json != `{"number":7,"customer":"Ada","state":"shipped","pay":{"card":"1234"},"lines":[{"item":"pen","quantity":12}]}` {
		t.Fatalf("got %s (%v)", json, err)
	}
	xml, err := OrderCodec.ToXML(order, false)
	if err != nil || xml != "<Order><number>7</number><customer>Ada</customer><state><shipped/></state><pay><card>1234</card></pay>"+
		"<lines><Line><item>pen</item><quantity><dozen/></quantity></Line></lines></Order>" {
		t.Fatalf("got %s (%v)", xml, err)
	}
	data, _ := OrderCodec.Encode(order, miniber.DER)
	fromJSON, err := OrderCodec.FromJSON(json, miniber.CheckConstraints)
	if err != nil {
		t.Fatal(err)
	}
	fromXML, err := OrderCodec.FromXML(xml, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, back := range []Order{fromJSON, fromXML} {
		if again, err := OrderCodec.Encode(back, miniber.DER); err != nil || !bytes.Equal(again, data) || *back.Pay.Card != "1234" {
			t.Fatalf("got %s (%v)", hexOf(again), err)
		}
	}
	var parse *miniber.ParseError
	if _, err := OrderCodec.FromJSON("{", 0); !errors.As(err, &parse) {
		t.Fatalf("got %v", err)
	}
	if _, err := OrderCodec.FromXML("<Order>", 0); !errors.As(err, &parse) {
		t.Fatalf("got %v", err)
	}
	if _, err := OrderCodec.Decode([]byte{0x30, 0x05}, 0); !errors.As(err, &parse) {
		t.Fatalf("got %v", err)
	}
}

func TestTypesThatAreNotStructs(t *testing.T) {
	identifiersAndNumbersAreEncoded(t)
	smallNumbersAndNullAreEncoded(t)
	country, err := CountryCodec.Encode(CountryFr, miniber.DER)
	if err != nil || hexOf(country) != "0A0101" {
		t.Fatalf("got %s (%v)", hexOf(country), err)
	}
	if back, err := CountryCodec.Decode(country, 0); err != nil || back != CountryFr || back.String() != "fr" {
		t.Fatalf("got %v (%v)", back, err)
	}
	flags, err := DemoFlagsCodec.Decode([]byte{3, 2, 5, 0xA0}, 0)
	if err != nil || !flags.Bit(DemoFlagsRead) || flags.Bit(DemoFlagsWrite) || !flags.Bit(DemoFlagsExec) {
		t.Fatalf("got %v (%v)", flags, err)
	}
	many, err := ManyCodec.Encode(Many{big.NewInt(3), big.NewInt(1)}, miniber.DER)
	if err != nil || hexOf(many) != "3106020101020103" {
		t.Fatalf("got %s (%v)", hexOf(many), err)
	}
}

// smallNumbersAndNullAreEncoded checks an INTEGER that fits a Go integer, and a NULL.
func smallNumbersAndNullAreEncoded(t *testing.T) {
	t.Helper()
	small, err := SmallCodec.Encode(ShopVersion, miniber.DER)
	if err != nil || hexOf(small) != "020103" {
		t.Fatalf("got %s (%v)", hexOf(small), err)
	}
	if data, err := NothingCodec.Encode(Nothing{}, miniber.DER); err != nil || hexOf(data) != "0500" {
		t.Fatalf("got %s (%v)", hexOf(data), err)
	}
	if _, err := NothingCodec.Decode([]byte{5, 0}, 0); err != nil {
		t.Fatal(err)
	}
}

// identifiersAndNumbersAreEncoded checks a SEQUENCE OF OBJECT IDENTIFIER and an INTEGER of any size.
func identifiersAndNumbersAreEncoded(t *testing.T) {
	t.Helper()
	ids, err := IdsCodec.Encode(Ids{"1.2.3", IdShop}, miniber.DER)
	if err != nil || hexOf(ids) != "300806022A0306022A03" {
		t.Fatalf("got %s (%v)", hexOf(ids), err)
	}
	if back, err := IdsCodec.Decode(ids, 0); err != nil || !reflect.DeepEqual(back, Ids{"1.2.3", "1.2.3"}) {
		t.Fatalf("got %v (%v)", back, err)
	}
	serial, err := SerialCodec.Encode(BigNumber, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := SerialCodec.Decode(serial, 0); err != nil || back.Cmp(BigNumber) != 0 {
		t.Fatalf("got %v (%v)", back, err)
	}
	if _, err := SerialCodec.Encode(nil, miniber.DER); err == nil {
		t.Fatal("a nil *big.Int was encoded")
	}
}

func TestTypesThatHoldThemselves(t *testing.T) {
	tree := Tree{Value: 1, Children: []Tree{{Value: 2}, {Value: 3, Children: []Tree{{Value: 4}}}}}
	data, err := TreeCodec.Encode(tree, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	back, err := TreeCodec.Decode(data, 0)
	if err != nil || back.Children[1].Children[0].Value != 4 || back.Children[0].Children == nil {
		t.Fatalf("got %+v (%v)", back, err)
	}
	// A type with no value that ends: the value that is missing is said.
	if _, err := EndlessCodec.Encode(Endless{Next: &Endless{}}, miniber.DER); err == nil || !strings.Contains(err.Error(), "next is missing") {
		t.Fatalf("got %v", err)
	}
}

func TestParameterizedTypes(t *testing.T) {
	pairs := Pairs{Flags: PairBoolean{First: true}, Names: PairUTF8String{First: "a", Second: "b"}}
	data, err := PairsCodec.Encode(pairs, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	back, err := PairsCodec.Decode(data, 0)
	if err != nil || !reflect.DeepEqual(back, pairs) {
		t.Fatalf("got %+v (%v)", back, err)
	}
}

func TestValuesDecodedWithTheTypeFound(t *testing.T) {
	containedValueIsDecoded(t)
	// A type the object set gives: the node, and the element decoded with that type.
	one, err := OneCodec.Decode([]byte{0x30, 0x09, 0x06, 0x03, 0x2A, 0x03, 0x01, 0x0C, 0x02, 0x68, 0x69}, 0)
	if err != nil || one.Type != "1.2.3.1" || one.Value == nil || one.ValueDecoded == nil {
		t.Fatalf("got %+v (%v)", one, err)
	}
	if text, err := one.ValueDecoded.Text(); err != nil || text != "hi" {
		t.Fatalf("got %q (%v)", text, err)
	}
	attribute, err := AttributeCodec.Decode([]byte{0x30, 0x0D, 0x06, 0x03, 0x2A, 0x03, 0x02, 0x31, 0x06, 0x02, 0x01, 0x28, 0x02, 0x01, 0x29}, 0)
	if err != nil || len(attribute.Values) != 2 || len(attribute.ValuesDecoded) != 2 {
		t.Fatalf("got %+v (%v)", attribute, err)
	}
	if age, err := attribute.ValuesDecoded[1].Int64(); err != nil || age != 41 {
		t.Fatalf("got %d (%v)", age, err)
	}
	again, err := AttributeCodec.Encode(Attribute{Type: attribute.Type, Values: attribute.Values}, miniber.DER)
	if err != nil || hexOf(again) != "300D06032A03023106020128020129" {
		t.Fatalf("got %s (%v)", hexOf(again), err)
	}
	valuesOfNoKnownTypeAreNodes(t)
}

// valuesOfNoKnownTypeAreNodes checks an open type the object set has no type for, and an ENUMERATED that is contained.
func valuesOfNoKnownTypeAreNodes(t *testing.T) {
	t.Helper()
	// Of a type the set doesn't have: no element.
	other, err := OneCodec.Decode([]byte{0x30, 0x08, 0x06, 0x03, 0x2A, 0x03, 0x63, 0x01, 0x01, 0xFF}, 0)
	if err != nil || other.Value == nil || other.ValueDecoded != nil {
		t.Fatalf("got %+v (%v)", other, err)
	}
	boxed, err := BoxedCodec.Decode([]byte{0x30, 0x05, 0x04, 0x03, 0x0A, 0x01, 0x01}, 0)
	if err != nil || boxed.InnerDecoded == nil || *boxed.InnerDecoded != LevelHigh {
		t.Fatalf("got %+v (%v)", boxed, err)
	}
}

// containedValueIsDecoded checks the value an OCTET STRING contains, decoded beside its octets.
func containedValueIsDecoded(t *testing.T) {
	t.Helper()
	// OCTET STRING (CONTAINING Line): the bytes, and the Line in them.
	line, _ := LineCodec.Encode(Line{Item: "pen", Quantity: ptr(int64(2))}, miniber.DER)
	data, err := EnvelopeCodec.Encode(Envelope{Inner: line}, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := EnvelopeCodec.Decode(data, 0)
	if err != nil || !bytes.Equal(envelope.Inner, line) || envelope.InnerDecoded == nil || envelope.InnerDecoded.Item != "pen" || *envelope.InnerDecoded.Quantity != 2 {
		t.Fatalf("got %+v (%v)", envelope, err)
	}
	// What was decoded is not used to encode.
	envelope.InnerDecoded.Item = "other"
	if again, err := EnvelopeCodec.Encode(envelope, miniber.DER); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("got %s (%v)", hexOf(again), err)
	}
}

func TestTheOtherTypes(t *testing.T) {
	timesAreEncoded(t)
	miscIsEncoded(t)
	// A SET, in the order DER gives it; a component that must be there and is nil is missing.
	bag, err := BagCodec.Encode(Bag{A: big.NewInt(1), B: []byte{0xAB, 0xCD}, ShipTo: ptr(false)}, miniber.DER)
	if err != nil || hexOf(bag) != "310A0101000201018002ABCD" {
		t.Fatalf("got %s (%v)", hexOf(bag), err)
	}
	if _, err := BagCodec.Encode(Bag{}, miniber.DER); err == nil || !strings.Contains(err.Error(), "component a is missing") {
		t.Fatalf("got %v", err)
	}
	algo, err := AlgoCodec.Decode([]byte{0x30, 0x07, 0x06, 0x03, 0x2A, 0x03, 0x04, 0x05, 0x00}, 0)
	if err != nil || algo.Algorithm != "1.2.3.4" || algo.Parameters == nil || algo.Parameters.Tag() != miniber.TagNull {
		t.Fatalf("got %+v (%v)", algo, err)
	}
	if again, err := AlgoCodec.Encode(algo, miniber.DER); err != nil || hexOf(again) != "300706032A03040500" {
		t.Fatalf("got %s (%v)", hexOf(again), err)
	}
	rec, err := RecCodec.Decode([]byte{0x30, 0x03, 0x02, 0x01, 0x01}, 0)
	if err != nil || rec.Id.Int64() != 1 || *rec.Ok || rec.Flags == nil || !rec.Flags.Bit(DemoFlagsRead) || rec.Name != nil {
		t.Fatalf("got %+v (%v)", rec, err)
	}
}

// miscIsEncoded checks a SEQUENCE of the types that are not in the other tests, with and without its values.
func miscIsEncoded(t *testing.T) {
	t.Helper()
	misc := Misc{
		Level: LevelHigh, Real: ptr(-2.5), Oid: ptr("1.2.840"), Rel: ptr("5.6"), Data: []byte{}, Nothing: &struct{}{},
		Pick: &Pick{S: ptr("x")},
	}
	data, err := MiscCodec.Encode(misc, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := MiscCodec.Decode(data, 0); err != nil || !reflect.DeepEqual(got, misc) {
		t.Fatalf("got %+v (%v)", got, err)
	}
	if got, err := MiscCodec.Decode([]byte{0x30, 0x03, 0x0A, 0x01, 0x00}, 0); err != nil || !reflect.DeepEqual(got, Misc{}) {
		t.Fatalf("got %+v (%v)", got, err)
	}
}

// timesAreEncoded checks the time types.
func timesAreEncoded(t *testing.T) {
	t.Helper()
	times := Times{
		U: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), G: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		D: ptr("2026-01-02"), T: ptr("03:04:05"),
	}
	data, err := TimesCodec.Encode(times, miniber.DER)
	if err != nil {
		t.Fatal(err)
	}
	back, err := TimesCodec.Decode(data, 0)
	if err != nil || !back.U.Equal(times.U) || !back.G.Equal(times.G) || *back.D != "2026-01-02" || *back.T != "03:04:05" || back.Dt != nil {
		t.Fatalf("got %+v (%v)", back, err)
	}
}

// Types written by hand work as the generated ones do.
// writtenLine is a type written by hand for the Line of the Shop module.
type writtenLine struct {
	Item     string `miniber:"item"`
	Quantity uint8  `miniber:"quantity"`
	Ignored  int
}

func TestTypesWrittenByHand(t *testing.T) {
	codec := miniber.NewCodec[writtenLine](Schema(), "Shop.Line")
	data, err := codec.Encode(writtenLine{Item: "pen", Quantity: 200}, miniber.DER)
	if err != nil || hexOf(data) != "3009800370656E810200C8" {
		t.Fatalf("got %s (%v)", hexOf(data), err)
	}
	if back, err := codec.Decode(data, 0); err != nil || back != (writtenLine{Item: "pen", Quantity: 200}) {
		t.Fatalf("got %+v (%v)", back, err)
	}
	// A number the Go type can't hold is an error of the data.
	var parse *miniber.ParseError
	if _, err := codec.Decode([]byte{0x30, 0x09, 0x80, 0x03, 0x70, 0x65, 0x6E, 0x81, 0x02, 0x01, 0x2C}, 0); !errors.As(err, &parse) ||
		err.Error() != "Line.quantity: 300 is out of the range of its type, and doesn't fit uint8." {
		t.Fatalf("got %v", err)
	}
	if _, err := miniber.NewCodec[int8](Schema(), "Shop.Small").Decode([]byte{2, 2, 0, 200}, 0); !errors.As(err, &parse) {
		t.Fatalf("got %v", err)
	}
	typesThatDoNotFitAreRefused(t, data)
	writtenTypeHasTheOtherMethods(t, codec, data)
}

// typesThatDoNotFitAreRefused checks the errors of codecs whose Go type, ASN.1 type or schema is not right.
func typesThatDoNotFitAreRefused(t *testing.T, data []byte) {
	t.Helper()
	// A Go type that is not the one of the ASN.1 type, a field that is not a component, a type
	// that is not there, no schema.
	var failure *miniber.ValueError
	if _, err := miniber.NewCodec[bool](Schema(), "Shop.Line").Decode(data, 0); !errors.As(err, &failure) {
		t.Fatalf("got %v", err)
	}
	if _, err := miniber.NewCodec[struct {
		Other string `miniber:"other"`
	}](Schema(), "Shop.Line").Encode(struct {
		Other string `miniber:"other"`
	}{}, miniber.DER); !errors.As(err, &failure) || !strings.Contains(err.Error(), "other is not a component") {
		t.Fatalf("got %v", err)
	}
	missing := miniber.NewCodec[writtenLine](Schema(), "Shop.Missing")
	if _, err := missing.Decode(data, 0); err == nil {
		t.Fatal("a type that is not there")
	}
	if _, err := missing.Encode(writtenLine{}, miniber.DER); err == nil {
		t.Fatal("a type that is not there")
	}
	if _, err := missing.Type(); err == nil {
		t.Fatal("a type that is not there")
	}
	if _, err := miniber.NewCodec[writtenLine](nil, "Shop.Line").Schema(); !errors.As(err, &failure) {
		t.Fatalf("got %v", err)
	}
}

// writtenTypeHasTheOtherMethods checks what a codec of a type written by hand gives besides encoding and decoding.
func writtenTypeHasTheOtherMethods(t *testing.T, codec *miniber.Codec[writtenLine], data []byte) {
	t.Helper()
	if found, err := codec.Type(); err != nil || found.Name != "Line" {
		t.Fatalf("got %v (%v)", found, err)
	}
	element, err := Schema().Decode(data, "Shop.Line", 0)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := codec.FromElement(element); err != nil || back.Quantity != 200 {
		t.Fatalf("got %+v (%v)", back, err)
	}
	if _, err := codec.FromElement(nil); err == nil {
		t.Fatal("no element")
	}
	if value, err := codec.Value(writtenLine{Item: "a", Quantity: 1}); err != nil || value == nil {
		t.Fatalf("got %v (%v)", value, err)
	}
}

func TestCodecsAreUsedByManyGoroutines(t *testing.T) {
	data, _ := OrderCodec.Encode(fullOrder(), miniber.DER)
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			for k := 0; k < 100; k++ {
				order, err := OrderCodec.Decode(data, 0)
				if err == nil {
					_, err = OrderCodec.Encode(order, miniber.DER)
				}
				if err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// What is decoded is encoded again, and decoded to the same value.
func FuzzOrder(f *testing.F) {
	data, _ := OrderCodec.Encode(fullOrder(), miniber.DER)
	f.Add(data)
	f.Add([]byte{0x30, 0x10, 0x80, 0x01, 0x01, 0x81, 0x02, 0x42, 0x6F, 0x83, 0x01, 0x00, 0xA4, 0x02, 0x80, 0x00, 0xA5, 0x00})
	f.Fuzz(func(t *testing.T, data []byte) {
		order, err := OrderCodec.Decode(data, 0)
		if err != nil {
			var parse *miniber.ParseError
			if !errors.As(err, &parse) {
				t.Fatalf("an error of another kind: %v", err)
			}
			return
		}
		first, err := OrderCodec.Encode(order, miniber.DER)
		if err != nil {
			return // a value DER can't write, such as a time that is not valid
		}
		// Not with RequireDER: a node of a later version is kept as it is, and need not be DER.
		back, err := OrderCodec.Decode(first, 0)
		if err != nil {
			t.Fatalf("%s is not decoded: %v", hexOf(first), err)
		}
		if second, err := OrderCodec.Encode(back, miniber.DER); err != nil || !bytes.Equal(second, first) {
			t.Fatalf("%s is encoded again as %s (%v)", hexOf(first), hexOf(second), err)
		}
	})
}
