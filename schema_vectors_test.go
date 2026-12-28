package miniber

// testdata/SchemaVectors.txt holds ASN.1 modules to read and data to decode with them, each
// followed by what the MiniBer library for .NET makes of it: types, values, classes, objects,
// decoded values, encodings, errors. Here the same is made of them with this library and compared,
// line by line: the libraries are proven to behave the same. That goes for the values as JSON and
// as XML too, written and read.

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestSchemaVectors(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("testdata", "SchemaVectors.txt"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimRight(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	lines := strings.Split(text, "\n")
	cases, compared := 0, 0
	vectors := &schemaVectors{lines: lines}
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "> ") {
			continue
		}
		start := i
		actual, last, found := vectors.run(t, i)
		if !found {
			continue
		}
		i = last
		cases++
		compared += vectors.compare(t, start, i, actual)
	}
	if cases < 200 {
		t.Fatalf("only %d cases were read", cases)
	}
	t.Logf("%d cases, %d lines compared", cases, compared)
}

// schemaVectors is a run of the schema vectors: the lines of the file, and the schema of the last
// case that gave one.
type schemaVectors struct {
	lines  []string
	schema *Schema
}

// run runs the case at the line of the index. It gives what the case gives, the index of the
// last line of the case itself, and whether the line is a case.
func (v *schemaVectors) run(t *testing.T, i int) ([]string, int, bool) {
	t.Helper()
	lines, line := v.lines, v.lines[i]
	var actual []string
	switch {
	case strings.HasPrefix(line, "> schema "):
		v.schema, actual = schemaCase(func() ([]string, error) { return sources(line[9:]) })
	case line == "> text":
		var module strings.Builder
		for ; i+1 < len(lines) && strings.HasPrefix(lines[i+1], "|"); i++ {
			module.WriteString(strings.TrimPrefix(strings.TrimPrefix(lines[i+1], "|"), " "))
			module.WriteString("\n")
		}
		v.schema, actual = schemaCase(func() ([]string, error) { return []string{module.String()}, nil })
	case strings.HasPrefix(line, "> decode "), strings.HasPrefix(line, "> file "):
		actual = v.decode(t, i)
	case strings.HasPrefix(line, "> json "), strings.HasPrefix(line, "> xml "):
		parts := strings.Split(line, " ")
		text := ""
		if len(parts) > 4 {
			text = strings.Join(parts[4:], " ")
		}
		actual = textCase(v.schema, parts[1] == "json", vectorOptions(parts[2]), parts[3], text)
	default:
		return nil, i, false
	}
	return actual, i, true
}

// decode runs a case that decodes data: those of the line, or those of a file.
func (v *schemaVectors) decode(t *testing.T, i int) []string {
	t.Helper()
	parts := strings.Split(v.lines[i], " ")
	var data []byte
	var err error
	if parts[1] == "file" {
		if data, err = os.ReadFile(filepath.Join("testdata", parts[4])); err != nil {
			t.Fatal(err)
		}
	} else if data, err = hex.DecodeString(strings.Join(parts[4:], "")); err != nil {
		t.Fatalf("line %d: %v", i+1, err)
	}
	return decodeSchemaCase(v.schema, vectorOptions(parts[2]), vectorLimit(parts[2], "depth="),
		vectorLimit(parts[2], "nodes="), parts[3], data, parts[1] != "file")
}

// compare compares what the case that starts at start and ends at end gave with what the file
// expects of it, and gives the number of lines compared.
func (v *schemaVectors) compare(t *testing.T, start, end int, actual []string) int {
	t.Helper()
	lines := v.lines
	// What the file expects of the case: the lines up to the next case or comment.
	var expected []string
	for k := end + 1; k < len(lines) && !strings.HasPrefix(lines[k], "> ") && !strings.HasPrefix(lines[k], "#"); k++ {
		expected = append(expected, lines[k])
	}
	compared := 0
	for k := 0; k < len(expected) || k < len(actual); k++ {
		want, got := lineOrNothing(expected, k), lineOrNothing(actual, k)
		compared++
		if want != got {
			t.Fatalf("line %d, case %q (line %d):\n got: %s\nwant: %s", end+2+k, lines[start], start+1, got, want)
		}
	}
	return compared
}

// lineOrNothing gives the line of the index, or "(nothing)" when the lines end before it.
func lineOrNothing(lines []string, index int) string {
	if index < len(lines) {
		return lines[index]
	}
	return "(nothing)"
}

// sources gives the texts of files and folders of modules, relative to testdata; a folder stands
// for its .asn files.
func sources(names string) ([]string, error) {
	var texts []string
	for _, name := range strings.Split(names, " ") {
		path := filepath.Join("testdata", filepath.FromSlash(name))
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		files := []string{path}
		if info.IsDir() {
			entries, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			files = nil
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".asn") {
					files = append(files, filepath.Join(path, entry.Name()))
				}
			}
			sort.Strings(files)
		}
		for _, file := range files {
			content, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			texts = append(texts, string(content))
		}
	}
	return texts, nil
}

func schemaCase(texts func() ([]string, error)) (*Schema, []string) {
	given, err := texts()
	if err != nil {
		return nil, []string{"error reading the modules: " + err.Error()}
	}
	schema, err := ParseSchema(given...)
	if err != nil {
		return nil, []string{"error: " + err.Error()}
	}
	diagnostics := schema.Diagnostics()
	output := []string{fmt.Sprintf("diagnostics: %d", len(diagnostics))}
	for _, d := range diagnostics {
		output = append(output, "  "+d.String())
	}
	for _, module := range schema.Modules() {
		output = dumpModule(module, output)
	}
	return schema, output
}

func decodeSchemaCase(schema *Schema, options DecodeOptions, maxDepth, maxNodes int, typeName string, data []byte,
	indented bool) []string {
	if schema == nil {
		return []string{"error: no schema"}
	}
	t, err := schema.Type(typeName)
	var element *Element
	if err == nil {
		element, err = SchemaDecoder{Schema: schema, Options: options, MaxDepth: maxDepth, MaxNodes: maxNodes}.Decode(data, t)
	}
	if err != nil {
		if isParseError(err) {
			return []string{"error: " + err.Error()}
		}
		var value *ValueError
		if errors.As(err, &value) {
			return []string{"error: no such type"}
		}
		return []string{"error of another kind: " + err.Error()}
	}
	return textForms(schema, element, indented, written(schema, element, nil))
}

// textCase reads JSON or XML as a value of a type: the value, and its encodings. In an "xml" case,
// "\n" stands for a line break.
func textCase(schema *Schema, json bool, options DecodeOptions, typeName, text string) []string {
	if schema == nil {
		return []string{"error: no schema"}
	}
	var element *Element
	var err error
	if json {
		element, err = schema.FromJSON(text, typeName, options)
	} else {
		element, err = schema.FromXML(strings.ReplaceAll(text, `\n`, "\n"), typeName, options)
	}
	if err != nil {
		if isParseError(err) {
			return []string{"error: " + textError(err.Error())}
		}
		var value *ValueError
		if errors.As(err, &value) {
			return []string{"error: no such type"}
		}
		return []string{"error of another kind: " + err.Error()}
	}
	return textForms(schema, element, false, written(schema, element, nil))
}

// textError cuts the messages that are not the same in the libraries: those of the XML reader (in
// .NET, the one of the framework) and those about a value that can't be encoded, which name the
// types of each language.
func textError(message string) string {
	for _, prefix := range []string{"Invalid XML: ", "Invalid JSON value: ", "Invalid XML value: "} {
		if strings.HasPrefix(message, prefix) {
			return prefix[:len(prefix)-2]
		}
	}
	return message
}

// textForms gives the value as JSON and as XML, and what comes of reading each again.
func textForms(schema *Schema, element *Element, indented bool, output []string) []string {
	for _, json := range []bool{true, false} {
		name := "xml"
		write, read := schema.ToXML, SchemaDecoder{Schema: schema}.FromXML
		if json {
			name = "json"
			write, read = schema.ToJSON, SchemaDecoder{Schema: schema}.FromJSON
		}
		text, err := write(element, false)
		if err != nil {
			// Data that is read and can't be written. A character that XML can't hold is found by
			// the writer of each language, with its own words.
			var character notInXML
			var value *ValueError
			if isParseError(err) && !errors.As(err, &character) && !errors.As(err, &value) {
				output = append(output, name+": error: "+err.Error())
			} else {
				output = append(output, name+": error")
			}
			continue
		}
		output = append(output, strings.Split(name+": "+text, "\n")...) // a string can hold line breaks
		if indented {
			long, err := write(element, true)
			if err != nil {
				output = append(output, "  error")
			}
			for _, line := range strings.Split(long, "\n") {
				output = append(output, "  "+line)
			}
		}
		back, err := read(text, element.Type())
		if err != nil {
			if isParseError(err) {
				output = append(output, name+".der: error: "+textError(err.Error()))
			} else {
				output = append(output, name+".der: error")
			}
			continue
		}
		encoded, err := schema.EncodeElement(back, DER)
		if err != nil {
			output = append(output, name+".der: error")
			continue
		}
		output = append(output, name+".der: "+strings.ToUpper(hex.EncodeToString(encoded)))
	}
	return output
}

// written gives the value in ASN.1 notation, what the notation doesn't show, and the encodings.
func written(schema *Schema, element *Element, output []string) []string {
	for _, line := range strings.Split(strings.ReplaceAll(element.String(), "\r\n", "\n"), "\n") {
		output = append(output, "  "+line)
	}
	output = details(element, element.Name(), 0, output)
	for _, rules := range []EncodingRules{DER, BER} {
		name := strings.ToLower(rules.String())
		encoded, err := schema.EncodeElement(element, rules)
		if err != nil {
			output = append(output, name+": error")
		} else {
			output = append(output, name+": "+strings.ToUpper(hex.EncodeToString(encoded)))
		}
	}
	return output
}

// details gives what String doesn't show: named bits, DEFAULT values, unknown extensions.
func details(element *Element, path string, depth int, output []string) []string {
	if depth > 40 {
		return output
	}
	if len(element.NamedBits()) > 0 {
		output = append(output, fmt.Sprintf("bits %s: %s", path, strings.Join(element.NamedBits(), " ")))
	}
	if element.IsDefault() {
		output = append(output, "default "+path)
	}
	if unknown := element.UnknownExtensions(); len(unknown) > 0 {
		tags := make([]string, len(unknown))
		for i, n := range unknown {
			tags[i] = n.Tag().String()
		}
		output = append(output, fmt.Sprintf("unknown %s: %s", path, strings.Join(tags, " ")))
	}
	for _, field := range element.Fields() {
		output = details(field, path+"."+field.Name(), depth+1, output)
	}
	for i, item := range element.Items() {
		output = details(item, fmt.Sprintf("%s[%d]", path, i), depth+1, output)
	}
	if chosen := element.Chosen(); chosen != nil {
		output = details(chosen, path+"."+chosen.Name(), depth+1, output)
	}
	if defined := element.DefinedValue(); defined != nil {
		output = details(defined, path+"!", depth+1, output)
	}
	return output
}

// ---------------------------------------------------------------
// What is written of a schema.
// ---------------------------------------------------------------

func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

func flag(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

// sorted gives the names of a table, in order: a name can stand for something that has another
// name (a class that is another class).
func sorted(names []string) []string {
	result := append([]string(nil), names...)
	sort.Strings(result)
	return result
}

func dumpModule(module *Module, output []string) []string {
	output = append(output, fmt.Sprintf("module %s oid=%s tags=%v extensible=%s",
		module.Name, orDash(module.ObjectIdentifier), module.TagDefault, flag(module.ExtensibilityImplied)))
	for _, name := range sorted(module.imports.keys) {
		from, _ := module.ImportedFrom(name)
		output = append(output, fmt.Sprintf("  import %s from %s", name, from))
	}
	for _, name := range sorted(module.types.keys) {
		t := module.types.at(name)
		output = append(output, fmt.Sprintf("  type %s ::= %s", name, describeType(t)))
		output = inside(t, 2, output)
	}
	output = dumpValues(module, output)
	output = dumpClasses(module, output)
	for _, name := range sorted(module.objects.keys) {
		o := module.objects.at(name)
		output = append(output, fmt.Sprintf("  object %s %s ::= %v", name, o.Class.Name, o))
	}
	for _, name := range sorted(module.objectSets.keys) {
		set := module.objectSets.at(name)
		output = append(output, fmt.Sprintf("  set %s %s ::= %v | objects=%d extensible=%s",
			name, set.Class.Name, set, len(set.Objects), flag(set.IsExtensible)))
	}
	return output
}

// dumpValues adds the values of a module.
func dumpValues(module *Module, output []string) []string {
	for _, name := range sorted(module.values.keys) {
		value := module.values.at(name)
		number := "-"
		if value.Value.Number != nil {
			number = value.Value.Number.String()
		}
		output = append(output, fmt.Sprintf("  value %v | %v number=%s oid=%s elements=%d",
			value, value.Value.Kind, number, orDash(value.Value.ObjectIdentifier), len(value.Value.Elements)))
	}
	return output
}

// dumpClasses adds the classes of a module, with their fields and their syntax.
func dumpClasses(module *Module, output []string) []string {
	for _, name := range sorted(module.classes.keys) {
		c := module.classes.at(name)
		output = append(output, fmt.Sprintf("  class %s ::= %v", name, c))
		for _, field := range c.Fields {
			fieldType := "-"
			if field.Type != nil {
				fieldType = field.Type.String()
			}
			output = append(output, fmt.Sprintf("    %v | %v unique=%s optional=%s default=%s type=%s typeField=%s class=%s",
				field, field.Kind, flag(field.IsUnique), flag(field.IsOptional), flag(field.HasDefault), fieldType,
				orDash(field.TypeField), orDash(field.ClassName)))
		}
		if c.Syntax != nil {
			items := make([]string, len(c.Syntax))
			for i, item := range c.Syntax {
				items[i] = item.String()
			}
			output = append(output, "    syntax "+strings.Join(items, " "))
		}
	}
	return output
}

func describeType(t *Type) string {
	text := fmt.Sprintf("%v | %v", t, t.Kind) + describeTagging(t)
	if t.IsExtensible {
		text += " extensible"
	}
	if t.Constraint != "" {
		text += " constraint=" + t.Constraint
	}
	if t.DefinedBy != "" {
		text += " definedBy=" + t.DefinedBy
	}
	text += describeReference(t) + describeClassUse(t)
	if t.Contained != nil {
		text += " contained=" + t.Contained.String()
	}
	if t.ElementName != "" {
		text += " elementName=" + t.ElementName
	}
	if len(t.NamedNumbers) > 0 {
		names := make([]string, len(t.NamedNumbers))
		for i, n := range t.NamedNumbers {
			names[i] = n.String()
		}
		text += " named=" + strings.Join(names, ",")
	}
	return text
}

// describeTagging gives the universal type and the tag of a type, where it has them.
func describeTagging(t *Type) string {
	text := ""
	if t.UniversalType != NoUniversalType {
		text += fmt.Sprintf(" universal=%v", t.UniversalType)
	}
	if t.Tag != nil {
		mode := "-"
		if t.TagMode != NoTagMode {
			mode = t.TagMode.String()
		}
		text += fmt.Sprintf(" tag=%v %s", *t.Tag, mode)
	}
	return text
}

// describeReference gives the name a type refers to and the type found for it, where it has them.
func describeReference(t *Type) string {
	text := ""
	if t.ReferenceName != "" {
		text += fmt.Sprintf(" reference=%s.%s", orDash(t.ReferenceModule), t.ReferenceName)
	}
	if t.Kind == KindReference {
		switch {
		case t.Target == nil:
			text += " target=none"
		case t.Target.Name == "":
			text += " target=(unnamed)"
		default:
			text += " target=" + t.Target.Name
		}
	}
	return text
}

// describeClassUse gives the field of a class and the object set of a type, where it has them.
func describeClassUse(t *Type) string {
	text := ""
	if t.ClassField != nil {
		text += " field=" + t.ClassField.Name
	}
	if t.ObjectSet != nil {
		if t.ObjectSet.Name != "" {
			text += " set=" + t.ObjectSet.Name
		} else {
			text += " set=" + t.ObjectSet.String()
		}
	}
	return text
}

func inside(t *Type, depth int, output []string) []string {
	if depth > 12 {
		return output
	}
	indent := strings.Repeat(" ", depth*2)
	for _, c := range t.Components {
		line := fmt.Sprintf("%s%s: %s", indent, c.Name, describeType(c.Type))
		if c.IsOptional {
			line += " OPTIONAL"
		}
		if c.DefaultValue != nil {
			line += " DEFAULT " + c.DefaultValue.String()
		}
		if c.IsExtensionAddition {
			line += " addition"
		}
		output = append(output, line)
		if c.Type.Kind != KindReference {
			output = inside(c.Type, depth+1, output)
		}
	}
	if t.ElementType != nil {
		output = append(output, fmt.Sprintf("%sof: %s", indent, describeType(t.ElementType)))
		if t.ElementType.Kind != KindReference {
			output = inside(t.ElementType, depth+1, output)
		}
	}
	return output
}

// vectorLimit gives "depth=3" or "nodes=100" among the options, a limit of the call: 0, the
// default, without it.
func vectorLimit(options, name string) int {
	for _, part := range strings.Split(options, "+") {
		if strings.HasPrefix(part, name) {
			limit, err := strconv.Atoi(part[len(name):])
			if err != nil {
				panic(err)
			}
			return limit
		}
	}
	return 0
}

func vectorOptions(text string) DecodeOptions {
	var result DecodeOptions
	for _, part := range strings.Split(text, "+") {
		switch part {
		case "der":
			result |= RequireDER
		case "cer":
			result |= RequireCER
		case "check":
			result |= CheckConstraints
		}
	}
	return result
}

// The copies of the modules and of the data in testdata are those of the MiniBer repository, when
// it is beside this one.
func TestSchemaVectorsAreThoseOfMiniBer(t *testing.T) {
	source := os.Getenv("MINIBER_TESTS")
	if source == "" {
		source = filepath.Join("..", "MiniBer", "MiniBer.UnitTests")
	}
	if _, err := os.Stat(filepath.Join(source, "TestData", "SchemaVectors.txt")); err != nil {
		t.Skip("the MiniBer repository is not beside this one")
	}
	normal := func(content []byte) []byte { return bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")) }
	same := func(ours, theirs string) {
		mine, err := os.ReadFile(ours)
		if err != nil {
			t.Errorf("%s is missing: copy it again", ours)
			return
		}
		other, err := os.ReadFile(theirs)
		if err != nil {
			t.Errorf("%s is not in the MiniBer repository any more", ours)
			return
		}
		if !bytes.Equal(normal(mine), normal(other)) {
			t.Errorf("%s is not the file of the MiniBer repository: copy it again", ours)
		}
	}
	for _, name := range []string{"SchemaVectors.txt", "SelfSigned.cer", "SignedCms.der"} {
		same(filepath.Join("testdata", name), filepath.Join(source, "TestData", name))
	}
	for _, folder := range []string{"Asn1Modules", "TestModules"} {
		count := 0
		err := filepath.WalkDir(filepath.Join(source, folder), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".asn") {
				return err
			}
			relative, err := filepath.Rel(source, path)
			if err != nil {
				return err
			}
			count++
			same(filepath.Join("testdata", relative), path)
			return nil
		})
		if err != nil || count == 0 {
			t.Errorf("%s: no modules compared (%v)", folder, err)
		}
	}
}
