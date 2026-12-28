package miniber

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The guide is the wiki of the MiniBer repository, a repository of its own, one for the libraries
// of the three languages. The Go examples of its pages are compiled and run here, when the wiki
// is cloned beside this repository (or MINIBER_WIKI says where it is), and what their comments
// say is checked.

// guideFolder gives the folder of the wiki; the test is skipped if it is not there.
func guideFolder(t *testing.T) string {
	t.Helper()
	folder := os.Getenv("MINIBER_WIKI")
	if folder == "" {
		folder = filepath.Join("..", "MiniBer.wiki")
	}
	if _, err := os.Stat(filepath.Join(folder, "Home.md")); err != nil {
		t.Skip("the wiki is not cloned beside the repository")
	}
	return folder
}

// guidePage gives the text of a page of the guide.
func guidePage(t *testing.T, name string) string {
	t.Helper()
	page, err := os.ReadFile(filepath.Join(guideFolder(t), name+".md"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(page), "\r\n", "\n")
}

var guideBlock = regexp.MustCompile("(?ms)^```([a-z0-9]*)\n(.*?)^```")

// guideBlocks gives the examples of a page written in a language.
func guideBlocks(text, language string) []string {
	var blocks []string
	for _, m := range guideBlock.FindAllStringSubmatch(text, -1) {
		if m[1] == language {
			blocks = append(blocks, m[2])
		}
	}
	return blocks
}

// guideExamples says, for a page, how many Go examples it has and how they are run. The examples
// of a page are the statements of one function, in the order of the page. An example added to a
// page changes the count, and the test fails until it is looked at.
type guideExamples struct {
	count int
	// before is what an example assumes, after what its comments say, by the position of the
	// example in the page. An error is checked there only where they check it.
	before, after map[int]string
	// values are the examples that list expressions, one on each line.
	values map[int]bool
	// errors are the examples where an error is what is shown: it is not checked to be nil.
	errors map[int]bool
	// declarations are the examples that are declarations of a file, not statements.
	declarations map[int]bool
	// shown are the examples that are not run here: another test checks them.
	shown map[int]bool
}

var (
	guideAssign  = regexp.MustCompile(`^([A-Za-z_]\w*(?:, [A-Za-z_]\w*)*) := `)
	guideVar     = regexp.MustCompile(`^var ([A-Za-z_]\w*) `)
	guideSetsErr = regexp.MustCompile(`^(?:[\w, ]*\b)?err :?= `)
)

// guideRunnable makes the statements of an example into statements of the function of its page:
// a name declared again is assigned, an error is checked where it is given, and the names are
// all used.
func guideRunnable(block string, declared map[string]bool, order *[]string, values, errors bool) string {
	var out []string
	depth, raw, pending := 0, false, false
	for _, line := range strings.Split(strings.TrimRight(block, "\n"), "\n") {
		top := depth == 0 && !raw
		if top && (strings.HasPrefix(line, "import ") || strings.TrimSpace(line) == "") {
			continue
		}
		if top && !strings.HasPrefix(line, "//") {
			line = guideStatement(line, declared, order, values)
			pending = !errors && guideSetsErr.MatchString(line)
		}
		out = append(out, line)
		// The end of the statement: brackets closed, outside a raw string.
		depth, raw = guideBrackets(guideCode(line, raw), depth, raw)
		if depth == 0 && !raw && pending {
			out = append(out, "must(t, err)")
			pending = false
		}
	}
	return strings.Join(out, "\n")
}

// guideStatement makes the first line of a statement one of the function of its page: a list of
// values is assigned to nothing, a name declared again is assigned, and new names are noted.
func guideStatement(line string, declared map[string]bool, order *[]string, values bool) string {
	if values {
		return "_ = " + line
	}
	if m := guideAssign.FindStringSubmatch(line); m != nil {
		if !guideDeclare(strings.Split(m[1], ", "), declared, order) {
			line = strings.Replace(line, " := ", " = ", 1)
		}
		return line
	}
	if m := guideVar.FindStringSubmatch(line); m != nil && !declared[m[1]] {
		declared[m[1]] = true
		*order = append(*order, m[1])
	}
	return line
}

// guideDeclare notes the names that were not declared yet, and reports whether there was one.
func guideDeclare(names []string, declared map[string]bool, order *[]string) bool {
	fresh := false
	for _, name := range names {
		if name != "_" && !declared[name] {
			declared[name], fresh = true, true
			*order = append(*order, name)
		}
	}
	return fresh
}

// guideCode gives a line without the comment at its end, if it has one.
func guideCode(line string, raw bool) string {
	i := strings.Index(line, " // ")
	if i >= 0 && !raw && strings.Count(line[:i], "`")%2 == 0 && strings.Count(line[:i], `"`)%2 == 0 {
		return line[:i]
	}
	return line
}

// guideBrackets goes through the text of a line, and gives the depth of the brackets left open
// and whether a raw string is, starting from those of the lines before.
func guideBrackets(text string, depth int, raw bool) (int, bool) {
	inString := false
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case raw:
			raw = c != '`'
		case inString:
			if c == '\\' {
				i++
			} else if c == '"' {
				inString = false
			}
		case c == '`':
			raw = true
		case c == '"':
			inString = true
		case c == '\'':
			if j := strings.IndexByte(text[i+1:], '\''); j >= 0 {
				i += j + 1
			}
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		}
	}
	return depth, raw
}

const guidePrelude = `package guide

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	miniber "github.com/spallaro/miniber-go/v4"
	"guide/shop"
)

var (
	_ = shop.IdShop
	_ = bytes.Equal
	_ = errors.Is
	_ = fmt.Sprint
	_ = big.NewInt
	_ = os.ReadFile
	_ = strings.Join
	_ = time.Now
	_ = miniber.Decode
)

// hex writes octets as the guide writes them.
func hex(data []byte) string {
	parts := make([]string, len(data))
	for i, b := range data {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, " ")
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func same(t *testing.T, actual any, expected string) {
	t.Helper()
	if text := fmt.Sprint(actual); text != expected {
		t.Fatalf("got %s, expected %s", text, expected)
	}
}

// list writes values with a space between them.
func list(values ...any) string {
	return strings.TrimSuffix(fmt.Sprintln(values...), "\n")
}

// failed checks an error: its type, and its message.
func failed(t *testing.T, err error, expected string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, expected %s", expected)
	}
	if text := fmt.Sprintf("%T: %v", err, err); text != expected {
		t.Fatalf("got %s, expected %s", text, expected)
	}
}

// orderValue is the order of the examples.
func orderValue() map[string]any {
	return map[string]any{
		"id": 42, "customer": "Mario Rossi", "status": "shipped",
		"items": []any{map[string]any{"code": "A-100", "quantity": 2}, map[string]any{"code": "B-200", "quantity": 1}},
		"payment": &miniber.Choice{Alternative: "cash"},
	}
}

// read gives a file of the data of the tests.
func read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("MINIBER_TESTDATA") + "/" + name)
	must(t, err)
	return data
}
`

// guideShopPackage gives the Go the generator writes for the module of the guide.
func guideShopPackage(t *testing.T) *GeneratedCode {
	t.Helper()
	text := guideBlocks(guidePage(t, "ASN.1-modules"), "asn1")[0]
	code, err := GenerateGo([]string{text}, GenerateOptions{Package: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// The Go types the chapter on generated code shows are what the generator writes: every line of
// them, in that order.
func TestGuideGeneratedTypes(t *testing.T) {
	var generated []string
	for _, file := range guideShopPackage(t).Files {
		if file.Name == "shop_asn1.go" {
			generated = strings.Split(file.Text, "\n")
		}
	}
	if generated == nil {
		t.Fatal("no shop_asn1.go")
	}
	blocks := guideBlocks(guidePage(t, "Generated-code"), "go")
	if len(blocks) < 2 {
		t.Fatal("the types are not shown")
	}
	next := 0
	for _, line := range strings.Split(blocks[0]+blocks[1], "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		for next < len(generated) && generated[next] != line {
			next++
		}
		if next == len(generated) {
			t.Fatalf("the generator doesn't write, or not there:\n%s", line)
		}
	}
}

func TestGuidePagesWithExamples(t *testing.T) {
	folder := guideFolder(t)
	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, file := range files {
		if name, ok := strings.CutSuffix(file.Name(), ".md"); ok {
			if count := len(guideBlocks(guidePage(t, name), "go")); count > 0 {
				found[name] = count
			}
		}
	}
	expected := map[string]int{}
	for name, page := range guidePages {
		expected[name] = page.count
	}
	if fmt.Sprint(found) != fmt.Sprint(expected) {
		t.Fatalf("the pages with Go examples are\n%v\nand those looked at here\n%v", found, expected)
	}
}

// The Go examples of the guide compile, and give what their comments say. It needs the go
// command, and takes some time: not with -short.
func TestGuideExamples(t *testing.T) {
	folder := guideFolder(t)
	if testing.Short() {
		t.Skip("not with -short")
	}
	goCommand, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go command is not there")
	}
	library, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	_ = folder

	names := make([]string, 0, len(guidePages))
	for name := range guidePages {
		names = append(names, name)
	}
	sort.Strings(names)
	var source strings.Builder
	source.WriteString(guidePrelude)
	source.WriteString("\nconst shopText = `" + guideBlocks(guidePage(t, "ASN.1-modules"), "asn1")[0] + "`\n")
	for i, name := range names {
		source.WriteString(guidePageSource(t, name, i))
	}
	work := guideWorkFolder(t, library, source.String())
	for _, args := range [][]string{{"vet", "./..."}, {"test", "-count=1", "./..."}} {
		run := exec.Command(goCommand, args...)
		run.Dir = work
		run.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off",
			"MINIBER_TESTDATA="+filepath.ToSlash(filepath.Join(library, "testdata")))
		if output, err := run.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
}

// guidePageSource gives the declarations of a page and the test function that runs its examples.
func guidePageSource(t *testing.T, name string, index int) string {
	t.Helper()
	page := guidePages[name]
	blocks := guideBlocks(guidePage(t, name), "go")
	if len(blocks) != page.count {
		t.Fatalf("%s has %d Go examples, not %d", name, len(blocks), page.count)
	}
	declared, order := map[string]bool{"err": true}, []string{}
	var body, declarations []string
	for j, block := range blocks {
		if page.shown[j] {
			continue
		}
		if page.declarations[j] {
			declarations = append(declarations, block)
			continue
		}
		body = append(body, fmt.Sprintf("// %s, example %d", name, j))
		if before := page.before[j]; before != "" {
			body = append(body, guideRunnable(before, declared, &order, false, true))
		}
		body = append(body, guideRunnable(block, declared, &order, page.values[j], page.errors[j]))
		if after := page.after[j]; after != "" {
			body = append(body, guideRunnable(after, declared, &order, false, true))
		}
	}
	for _, name := range order {
		body = append(body, "_ = "+name)
	}
	return fmt.Sprintf("\n%s\n\n// %s\nfunc TestPage%d(t *testing.T) {\nvar err error\n_ = err\n%s\n}\n",
		strings.Join(declarations, "\n"), name, index, strings.Join(body, "\n"))
}

// guideWorkFolder writes the module that runs the examples (the test file of the given source,
// and the package of the generated types), and gives its folder.
func guideWorkFolder(t *testing.T, library, source string) string {
	t.Helper()
	work := t.TempDir()
	if keep := os.Getenv("MINIBER_GUIDE_KEEP"); keep != "" {
		work = keep
	}
	// The package the chapter on generated code uses: the types of the module of the guide.
	if err := os.MkdirAll(filepath.Join(work, "shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range guideShopPackage(t).Files {
		if err := os.WriteFile(filepath.Join(work, "shop", file.Name), []byte(file.Text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	module := "module guide\n\ngo 1.23\n\nrequire github.com/spallaro/miniber-go/v4 v4.0.0\n\nreplace github.com/spallaro/miniber-go/v4 => " +
		filepath.ToSlash(library) + "\n"
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte(module), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "guide_test.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return work
}
