package miniber

// testdata/NodeVectors.txt holds data to decode and nodes to build, each followed by what the
// MiniBer library for .NET makes of it: nodes, values, encodings, errors. The .NET tests check the
// file against the .NET library, the JavaScript tests against the JavaScript one; here it is
// checked against this one, line by line. So the libraries are proven to behave the same on all
// of it.

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// ---------------------------------------------------------------
// Cases.
// ---------------------------------------------------------------

func decodeCase(data []byte, more DecodeOptions) []string {
	var output []string
	nodes, err := Decode(data, more)
	if err == nil {
		// Every node is read, also those Lazy leaves for later.
		err = nodes.ReadAll()
	}
	if err != nil {
		output = append(output, "none: "+errorText(err))
	} else {
		output = append(output, fmt.Sprintf("none: %d", nodes.Len()))
		output = dump(nodes, 1, true, output)
		output = encodings(nodes.Slice(), output)
	}
	output = append(output, "requireDer: "+strict(data, RequireDER|more))
	output = append(output, "requireCer: "+strict(data, RequireCER|more))
	headers, err := Decode(data, NoData|more)
	if err != nil {
		output = append(output, "noData: "+errorText(err))
	} else {
		output = append(output, fmt.Sprintf("noData: %d", headers.Len()))
		output = dump(headers, 1, false, output)
		output = append(output, "noData.ber: "+encoded(headers.Slice(), BER))
	}
	return output
}

func buildCase(text string) []string {
	pos := 0
	expression, err := parseExpression(text, &pos)
	var node *Node
	if err == nil {
		node, err = build(expression)
	}
	if err == nil {
		err = node.Err()
	}
	if err != nil {
		// Values that can't be nodes: which error says so is not the same in every language.
		return []string{"build: error"}
	}
	output := []string{"node: 1"}
	output = dump(&Nodes{items: []*Node{node}}, 1, true, output)
	return encodings([]*Node{node}, output)
}

func encodings(nodes []*Node, output []string) []string {
	return append(output,
		"ber: "+encoded(nodes, BER),
		"der: "+encoded(nodes, DER),
		"cer: "+encoded(nodes, CER))
}

func encoded(nodes []*Node, rules EncodingRules) string {
	octets, err := Encode(rules, nodes...)
	if err != nil {
		return errorText(err)
	}
	return short(octets)
}

func strict(data []byte, options DecodeOptions) string {
	nodes, err := Decode(data, options)
	if err == nil {
		err = nodes.ReadAll()
	}
	if err != nil {
		return errorText(err)
	}
	return fmt.Sprintf("ok %d", nodes.Len())
}

func errorText(err error) string {
	if errors.Is(err, ErrUnexpectedEnd) {
		return "error end"
	}
	if isParseError(err) {
		return "error parse: " + err.Error()
	}
	return "error other"
}

// ---------------------------------------------------------------
// Nodes, as text.
// ---------------------------------------------------------------

func dump(nodes *Nodes, level int, values bool, output []string) []string {
	for node := range nodes.All() {
		output = append(output, dumpLine(node, level, values))
		if inner := node.Nodes(); inner != nil {
			output = dump(inner, level+1, values, output)
		}
	}
	return output
}

// dumpLine gives the line of a node: where it is and what it is, and its value if asked.
func dumpLine(node *Node, level int, values bool) string {
	var line strings.Builder
	line.WriteString(strings.Repeat(" ", level*2))
	fmt.Fprintf(&line, "@%d %s", node.Offset(), node.Tag())
	if node.IsConstructed() {
		line.WriteString(" C ")
	} else {
		line.WriteString(" P ")
	}
	fmt.Fprintf(&line, "%d", node.Length())
	if node.IndefiniteLength() {
		line.WriteString(" indefinite")
	}
	fmt.Fprintf(&line, " %s/%s [%s]", plain(node.IdentifierOctets()), plain(node.LengthOctets()), node)
	if values {
		line.WriteString(value(node))
		if !node.IsConstructed() && node.Length() > 0 {
			if inner, ok := node.TryParseSubNodes(0); ok {
				fmt.Fprintf(&line, " sub=%d", inner.Len())
			}
		}
	}
	return line.String()
}

func value(node *Node) string {
	if node.Class() != ClassUniversal {
		return ""
	}
	text, err := valueText(node)
	if err != nil {
		if !isParseError(err) {
			panic(err)
		}
		return " = ! " + err.Error()
	}
	return text
}

func valueText(node *Node) (string, error) {
	switch UniversalType(node.TagNumber()) {
	case TypeBoolean:
		v, err := node.ReadBoolean()
		return fmt.Sprintf(" = %t", v), err
	case TypeInteger:
		v, err := node.ReadInteger()
		if err != nil {
			return "", err
		}
		small, err := node.ReadInt32()
		if err != nil {
			return " = " + v.String() + " / ! " + err.Error(), nil
		}
		return fmt.Sprintf(" = %s / %d", v, small), nil
	case TypeEnumerated:
		v, err := node.ReadEnumerated()
		return fmt.Sprintf(" = %d", v), err
	case TypeNull:
		return " = null", node.ReadNull()
	case TypeBitString:
		bits, err := node.ReadBitString()
		return fmt.Sprintf(" = %d:%s", bits.UnusedBits, short(bits.Bytes)), err
	case TypeOctetString:
		v, err := node.ReadOctetString()
		return " = " + short(v), err
	case TypeObjectIdentifier:
		v, err := node.ReadObjectIdentifier()
		return " = " + v, err
	case TypeRelativeOID:
		v, err := node.ReadRelativeOID()
		return " = " + v, err
	case TypeReal:
		v, err := node.ReadReal()
		if math.IsNaN(v) {
			return " = NaN", err
		}
		return fmt.Sprintf(" = %016X", math.Float64bits(v)), err
	case TypeUTCTime:
		v, err := node.ReadUTCTime()
		return " = " + timeText(v), err
	case TypeGeneralizedTime:
		v, err := node.ReadGeneralizedTime()
		return " = " + timeText(v), err
	case TypeObjectDescriptor, TypeUTF8String, TypeNumericString, TypePrintableString, TypeT61String,
		TypeVideotexString, TypeIA5String, TypeGraphicString, TypeVisibleString, TypeGeneralString,
		TypeUniversalString, TypeBMPString:
		v, err := node.ReadString()
		return " = " + quote(v), err
	}
	return "", nil
}

// timeText gives a time as its ticks from 1970 and its offset from UTC in minutes.
func timeText(value time.Time) string {
	_, offset := value.Zone()
	return fmt.Sprintf("%d/%d", value.Unix()*ticksPerSecond+int64(value.Nanosecond()/100), offset/60)
}

// quote gives text between quotes, with all but the printable ASCII characters as \uXXXX. The
// text is counted in UTF-16 code units, as the other libraries count it.
func quote(text string) string {
	units := utf16.Encode([]rune(text))
	var ret strings.Builder
	ret.WriteByte('"')
	shown := min(len(units), 64)
	for _, ch := range units[:shown] {
		if ch >= 0x20 && ch <= 0x7e && ch != '"' && ch != '\\' {
			ret.WriteByte(byte(ch))
		} else {
			fmt.Fprintf(&ret, "\\u%04X", ch)
		}
	}
	ret.WriteByte('"')
	if len(units) > shown {
		octets := make([]byte, 0, len(units)*2)
		for _, ch := range units {
			octets = append(octets, byte(ch>>8), byte(ch))
		}
		fmt.Fprintf(&ret, "... %d#%s", len(units), hash(octets))
	}
	return ret.String()
}

func plain(octets []byte) string {
	if octets == nil {
		return "null"
	}
	if len(octets) == 0 {
		return "-"
	}
	return fmt.Sprintf("%X", octets)
}

// short gives octets in hexadecimal; long ones as their beginning, their number and a hash of
// them all.
func short(octets []byte) string {
	if len(octets) == 0 {
		return "-"
	}
	if len(octets) <= 48 {
		return plain(octets)
	}
	return fmt.Sprintf("%s... %d#%s", plain(octets[:16]), len(octets), hash(octets))
}

// hash is FNV-1a, 32 bits.
func hash(octets []byte) string {
	h := uint32(2166136261)
	for _, b := range octets {
		h = (h ^ uint32(b)) * 16777619
	}
	return fmt.Sprintf("%08X", h)
}

// ---------------------------------------------------------------
// Cases, read.
// ---------------------------------------------------------------

// hexBytes reads octets written as "0A", as "0A0B0C", as "0A*1000" (the same octet many times)
// or as "-" (none).
func hexBytes(tokens []string) ([]byte, error) {
	octets := []byte{}
	for _, token := range tokens {
		if token == "" || token == "-" {
			continue
		}
		if star := strings.IndexByte(token, '*'); star >= 0 {
			octet, err := strconv.ParseUint(token[:star], 16, 8)
			if err != nil {
				return nil, err
			}
			count, err := strconv.Atoi(token[star+1:])
			if err != nil {
				return nil, err
			}
			octets = append(octets, bytes.Repeat([]byte{byte(octet)}, count)...)
			continue
		}
		if len(token)%2 != 0 {
			return nil, fmt.Errorf("not hexadecimal: %s", token)
		}
		for i := 0; i < len(token); i += 2 {
			octet, err := strconv.ParseUint(token[i:i+2], 16, 8)
			if err != nil {
				return nil, fmt.Errorf("not hexadecimal: %s", token)
			}
			octets = append(octets, byte(octet))
		}
	}
	return octets, nil
}

// An expression is a word (a string), a text between quotes (quoted), or a list between
// parentheses ([]any).
type quoted string

func parseExpression(text string, pos *int) (any, error) {
	skipSpaces(text, pos)
	if *pos < len(text) && text[*pos] == '(' {
		*pos++
		return parseList(text, pos)
	}
	if *pos < len(text) && text[*pos] == '"' {
		*pos++
		return parseQuoted(text, pos)
	}
	start := *pos
	for *pos < len(text) && text[*pos] != ' ' && text[*pos] != ')' {
		*pos++
	}
	return text[start:*pos], nil
}

// skipSpaces moves the position past the spaces.
func skipSpaces(text string, pos *int) {
	for *pos < len(text) && text[*pos] == ' ' {
		*pos++
	}
}

// parseList reads the expressions of a list, after its opening parenthesis.
func parseList(text string, pos *int) (any, error) {
	list := []any{}
	for {
		skipSpaces(text, pos)
		if *pos >= len(text) {
			return nil, errors.New("unfinished expression")
		}
		if text[*pos] == ')' {
			*pos++
			return list, nil
		}
		item, err := parseExpression(text, pos)
		if err != nil {
			return nil, err
		}
		list = append(list, item)
	}
}

// parseQuoted reads a text between quotes, after the opening one.
func parseQuoted(text string, pos *int) (any, error) {
	var units []uint16
	for {
		if *pos >= len(text) {
			return nil, errors.New("unfinished text")
		}
		if text[*pos] == '"' {
			break
		}
		if text[*pos] == '\\' {
			unit, err := strconv.ParseUint(text[*pos+2:*pos+6], 16, 16)
			if err != nil {
				return nil, err
			}
			units = append(units, uint16(unit))
			*pos += 6
		} else {
			units = append(units, uint16(text[*pos]))
			*pos++
		}
	}
	*pos++
	return quoted(textOfUnits(units)), nil
}

// textOfUnits gives the text of UTF-16 code units. A surrogate without its pair, which a Go
// string can't hold, becomes octets that are not UTF-8: text that is not valid either way.
func textOfUnits(units []uint16) string {
	var text strings.Builder
	for i := 0; i < len(units); i++ {
		unit := units[i]
		switch {
		case unit >= 0xd800 && unit <= 0xdbff && i+1 < len(units) && units[i+1] >= 0xdc00 && units[i+1] <= 0xdfff:
			text.WriteRune(utf16.DecodeRune(rune(unit), rune(units[i+1])))
			i++
		case unit >= 0xd800 && unit <= 0xdfff:
			text.WriteByte(0xff)
		default:
			text.WriteRune(rune(unit))
		}
	}
	return text.String()
}

func tagOf(item string) Tag {
	number, err := strconv.Atoi(item[1:])
	if err != nil {
		number = -1
	}
	switch item[0] {
	case 'U':
		return Tag{ClassUniversal, number}
	case 'A':
		return ApplicationTag(number)
	case 'C':
		return ContextTag(number)
	}
	return PrivateTag(number)
}

func whole(item any) (*big.Int, error) {
	text, _ := item.(string)
	value, ok := new(big.Int).SetString(text, 10)
	if !ok || strings.HasPrefix(text, "+") {
		return nil, fmt.Errorf("not a number: %v", item)
	}
	return value, nil
}

func small(item any) (int, error) {
	value, err := whole(item)
	if err != nil {
		return 0, err
	}
	if !value.IsInt64() {
		return 0, fmt.Errorf("too large: %v", item)
	}
	return int(value.Int64()), nil
}

func octetsOf(item any) ([]byte, error) {
	text, ok := item.(string)
	if !ok {
		return nil, fmt.Errorf("not octets: %v", item)
	}
	return hexBytes(strings.Split(text, "."))
}

// timeOf gives the time of ticks from 1970: only the years 1 to 9999 are times.
func timeOf(item any) (time.Time, error) {
	ticks, err := whole(item)
	if err != nil {
		return time.Time{}, err
	}
	if !ticks.IsInt64() || ticks.Int64() < minTicks || ticks.Int64() > maxTicks {
		return time.Time{}, errors.New("the time must be in the years 1 to 9999")
	}
	return timeOfTicks(ticks.Int64(), 0), nil
}

// operation is the list of an operation that builds a node: its name, and what it takes.
type operation []any

// arg gives the item of the index, or nil when the list ends before it.
func (list operation) arg(index int) any {
	if index < len(list) {
		return list[index]
	}
	return nil
}

// word gives the item of the index when it is a word, or no text.
func (list operation) word(index int) string {
	text, _ := list.arg(index).(string)
	return text
}

// rest builds the nodes of the items from the index on.
func (list operation) rest(from int) ([]*Node, error) {
	nodes := []*Node{}
	for _, item := range list[min(from, len(list)):] {
		node, err := build(item)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

// buildString builds the string of the type named by the first word.
func buildString(list operation) (*Node, error) {
	for universal := UniversalType(0); universal <= 36; universal++ {
		if universal.String() == list.word(1) {
			return NewString(universal, string(list.arg(2).(quoted))), nil
		}
	}
	return nil, fmt.Errorf("not a type: %s", list.word(1))
}

// buildCollection builds the SEQUENCE, SET or SET OF of the nodes.
func buildCollection(name string, nodes []*Node) *Node {
	switch name {
	case "seq":
		return NewSequence(nodes...)
	case "set":
		return NewSet(nodes...)
	}
	return NewSetOf(nodes...)
}

func build(expression any) (*Node, error) {
	items, ok := expression.([]any)
	if !ok || len(items) == 0 {
		return nil, fmt.Errorf("not an operation: %v", expression)
	}
	list := operation(items)
	name, _ := list[0].(string)
	switch name {
	case "bool":
		return NewBoolean(list.word(1) == "true"), nil
	case "int":
		value, err := whole(list.arg(1))
		if err != nil {
			return nil, err
		}
		return NewInteger(value), nil
	case "enum":
		value, err := small(list.arg(1))
		if err != nil {
			return nil, err
		}
		return NewEnumerated(value), nil
	case "null":
		return NewNull(), nil
	case "bits":
		octets, err := octetsOf(list.arg(1))
		if err != nil {
			return nil, err
		}
		unused, err := small(list.arg(2))
		if err != nil {
			return nil, err
		}
		return NewBits(octets, unused), nil
	case "octets":
		octets, err := octetsOf(list.arg(1))
		if err != nil {
			return nil, err
		}
		return NewOctetString(octets), nil
	case "oid":
		return NewObjectIdentifier(string(list.arg(1).(quoted))), nil
	case "reloid":
		return NewRelativeOID(string(list.arg(1).(quoted))), nil
	case "str":
		return buildString(list)
	case "utc":
		value, err := timeOf(list.arg(1))
		if err != nil {
			return nil, err
		}
		return NewUTCTime(value), nil
	case "gentime":
		value, err := timeOf(list.arg(1))
		if err != nil {
			return nil, err
		}
		return NewGeneralizedTime(value), nil
	case "real":
		bits, err := strconv.ParseUint(list.word(1), 16, 64)
		if err != nil {
			return nil, err
		}
		return NewReal(math.Float64frombits(bits)), nil
	case "prim":
		octets, err := octetsOf(list.arg(2))
		if err != nil {
			return nil, err
		}
		return NewNode(tagOf(list.word(1)), octets), nil
	case "cons":
		nodes, err := list.rest(2)
		if err != nil {
			return nil, err
		}
		return NewConstructed(tagOf(list.word(1)), nodes...), nil
	case "seq", "set", "setof":
		nodes, err := list.rest(1)
		if err != nil {
			return nil, err
		}
		return buildCollection(name, nodes), nil
	case "implicit", "explicit":
		node, err := build(list.arg(2))
		if err != nil {
			return nil, err
		}
		if name == "implicit" {
			return node.Implicit(tagOf(list.word(1))), nil
		}
		return node.Explicit(tagOf(list.word(1))), nil
	case "withcontents":
		node, err := build(list.arg(1))
		if err != nil {
			return nil, err
		}
		octets, err := octetsOf(list.arg(2))
		if err != nil {
			return nil, err
		}
		return node.WithContents(octets), nil
	case "withnodes":
		node, err := build(list.arg(1))
		if err != nil {
			return nil, err
		}
		nodes, err := list.rest(2)
		if err != nil {
			return nil, err
		}
		return node.WithNodes(nodes...), nil
	case "decode":
		octets, err := octetsOf(list.arg(1))
		if err != nil {
			return nil, err
		}
		nodes, err := Decode(octets, 0)
		if err != nil {
			return nil, err
		}
		if nodes.Len() == 0 {
			return nil, errors.New("no node")
		}
		return nodes.At(0), nil
	}
	return nil, fmt.Errorf("unknown operation %s", name)
}

// ---------------------------------------------------------------
// The file.
// ---------------------------------------------------------------

type vectorCase struct {
	line     int
	text     string
	expected []string
}

// vectorCases gives the cases of the file: each with its line number and the results that follow
// it.
func vectorCases(t *testing.T) []vectorCase {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "NodeVectors.txt"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimRight(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	var all []vectorCase
	for i, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "> "):
			all = append(all, vectorCase{line: i + 1, text: line})
		case !strings.HasPrefix(line, "#"):
			if len(all) == 0 {
				t.Fatalf("line %d: a result before any case", i+1)
			}
			all[len(all)-1].expected = append(all[len(all)-1].expected, line)
		}
	}
	return all
}

func runVectors(t *testing.T, prefix string, action func(text string) []string) {
	runVectorsOf(t, prefix, 100, action)
}

func runVectorsOf(t *testing.T, prefix string, atLeast int, action func(text string) []string) {
	count := 0
	for _, item := range vectorCases(t) {
		if !strings.HasPrefix(item.text, prefix) {
			continue
		}
		count++
		actual := action(item.text[len(prefix):])
		compareWithExpected(t, item, actual)
		if t.Failed() && count > 2000 {
			return
		}
	}
	if count <= atLeast {
		t.Errorf("only %d cases found", count)
	}
}

// compareWithExpected reports the first result of a case that is not the one the file expects.
func compareWithExpected(t *testing.T, item vectorCase, actual []string) {
	t.Helper()
	for i := 0; i < max(len(actual), len(item.expected)); i++ {
		var got, want string
		if i < len(actual) {
			got = actual[i]
		}
		if i < len(item.expected) {
			want = item.expected[i]
		}
		if got != want {
			t.Errorf("line %d: %.200s\n result %d\n  got:  %s\n  want: %s", item.line, item.text, i+1, got, want)
			break
		}
	}
}

// "> headers" is data decoded without the contents and with the strict rules.
func TestHeadersVectors(t *testing.T) {
	runVectorsOf(t, "> headers ", 40, func(text string) []string {
		data, err := hexBytes(strings.Split(text, " "))
		if err != nil {
			t.Fatal(err)
		}
		return []string{"noData.der: " + strict(data, NoData|RequireDER), "noData.cer: " + strict(data, NoData|RequireCER)}
	})
}

// "> contents depth nodes" is a value whose contents are read as nodes, with the limits given.
func TestContentsVectors(t *testing.T) {
	runVectorsOf(t, "> contents ", 6, func(text string) []string {
		parts := strings.Split(text, " ")
		maxDepth, _ := strconv.Atoi(parts[0])
		maxNodes, _ := strconv.Atoi(parts[1])
		data, err := hexBytes(parts[2:])
		if err != nil {
			t.Fatal(err)
		}
		nodes, err := Decode(data, 0)
		if err != nil {
			t.Fatal(err)
		}
		inner, err := Decoder{MaxDepth: maxDepth, MaxNodes: maxNodes}.DecodeContents(nodes.At(0))
		if err != nil {
			if !isParseError(err) {
				t.Errorf("%s: %T %v", text, err, err)
			}
			return []string{"contents: no"}
		}
		return []string{fmt.Sprintf("contents: %d", inner.Len())}
	})
}

func TestDecodeVectors(t *testing.T) {
	runVectors(t, "> decode ", func(text string) []string {
		data, err := hexBytes(strings.Split(text, " "))
		if err != nil {
			t.Fatal(err)
		}
		return decodeCase(data, 0)
	})
}

func TestBuildVectors(t *testing.T) {
	runVectors(t, "> build ", buildCase)
}

// With Lazy the nodes are read when they are asked for: once they are all read, they are the
// nodes of decoding without the option, and data that is not valid is refused with the same
// errors.
func TestLazyVectors(t *testing.T) {
	count, otherError := 0, 0
	for _, item := range vectorCases(t) {
		if !strings.HasPrefix(item.text, "> decode ") {
			continue
		}
		count++
		data, err := hexBytes(strings.Split(item.text[len("> decode "):], " "))
		if err != nil {
			t.Fatal(err)
		}
		if !sameWhenLazy(t, item, data) {
			otherError++
		}
	}
	if count <= 500 {
		t.Errorf("only %d cases found", count)
	}
	if otherError != 10 {
		t.Errorf("%d cases with another error, the other libraries have 10", otherError)
	}
}

// sameWhenLazy reports whether the data gives the same results decoded with Lazy; when it does
// not, the results that differ must both be errors.
func sameWhenLazy(t *testing.T, item vectorCase, data []byte) bool {
	t.Helper()
	whole := decodeCase(data, 0)
	lazy := decodeCase(data, Lazy)
	if strings.Join(whole, "\n") == strings.Join(lazy, "\n") {
		return true
	}
	// Data with more than one thing wrong: which one is found first depends on the order the
	// nodes are read in, and reading lazily reads a level before the levels inside it.
	if len(whole) != len(lazy) {
		t.Errorf("line %d: %d results, %d lazily", item.line, len(whole), len(lazy))
		return false
	}
	for i := range whole {
		if whole[i] != lazy[i] && !(strings.Contains(whole[i], ": error") && strings.Contains(lazy[i], ": error")) {
			t.Errorf("line %d: %.200s\n  whole:  %s\n  lazily: %s", item.line, item.text, whole[i], lazy[i])
			break
		}
	}
	return false
}

// The cases are a copy of those of the MiniBer repository: with the two repositories one beside
// the other, the copy is checked to be the same.
func TestVectorsAreThoseOfMiniBer(t *testing.T) {
	source := os.Getenv("MINIBER_VECTORS")
	if source == "" {
		source = filepath.Join("..", "MiniBer", "MiniBer.UnitTests", "TestData")
	}
	theirs, err := os.ReadFile(filepath.Join(source, "NodeVectors.txt"))
	if err != nil {
		t.Skip("the MiniBer repository is not beside this one")
	}
	ours, err := os.ReadFile(filepath.Join("testdata", "NodeVectors.txt"))
	if err != nil {
		t.Fatal(err)
	}
	normal := func(content []byte) []byte { return bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")) }
	if !bytes.Equal(normal(ours), normal(theirs)) {
		t.Error("testdata/NodeVectors.txt is not the file of the MiniBer repository: copy it again")
	}
}
