// The command miniber writes Go for the types of ASN.1 modules.
//
//	go run github.com/spallaro/miniber-go/v4/cmd/miniber generate <modules>... --out <folder>
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	miniber "github.com/spallaro/miniber-go/v4"
)

// nameAndError is the form of a message about a file or a folder.
const nameAndError = "%s: %v"

const usage = `Usage: miniber generate <modules>... --out <folder> [--package <name>] [--import <path>] [--int64]

Writes Go for the types of ASN.1 modules, in one package: a file for each module, and
schema_asn1.go.

  <modules>   Files of ASN.1 modules, or folders: a folder stands for its .asn and .asn1 files.
              Modules that import from each other are given together.
  --out       The folder to write the files in; it is created if it doesn't exist.
  --package   The name of the Go package. Default: the name of the folder.
  --import    The path the library is imported with. Default: github.com/spallaro/miniber-go/v4.
  --int64     Every INTEGER is an int64, whatever its range. Without it, an INTEGER is an int64
              when a range constraint says that it fits one, and a *big.Int otherwise.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// refusal is what is wrong with the command, to say and end with.
type refusal struct{ message string }

func (r *refusal) Error() string { return r.message }

func refuse(format string, args ...any) error { return &refusal{fmt.Sprintf(format, args...)} }

// run is the command: the arguments after its name, where it writes what it says, where it writes
// errors and warnings. It gives the exit code.
func run(args []string, out, errors io.Writer) int {
	if err := generate(args, out, errors); err != nil {
		fmt.Fprintln(errors, err.Error())
		return 1
	}
	return 0
}

// request is what the arguments of generate ask for.
type request struct {
	sources []string
	options miniber.GenerateOptions
	folder  string
}

func generate(args []string, out, warnings io.Writer) error {
	if len(args) == 0 || contains(args, "--help") || contains(args, "-h") {
		fmt.Fprint(out, usage)
		return nil
	}
	if args[0] != "generate" {
		return refuse("Unknown command: %s.\n\n%s", args[0], usage)
	}
	asked, err := readArguments(args)
	if err != nil {
		return err
	}
	if err := asked.check(); err != nil {
		return err
	}
	files, err := moduleFiles(asked.sources)
	if err != nil {
		return err
	}
	texts := make([]string, len(files))
	for i, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			return refuse(nameAndError, file, err)
		}
		texts[i] = string(text)
	}
	code, err := miniber.GenerateGo(texts, asked.options)
	if err != nil {
		var failure *miniber.SchemaError
		if !errors.As(err, &failure) {
			return err
		}
		return refuse("error: %s", err.Error())
	}
	for _, warning := range code.Warnings {
		fmt.Fprintf(warnings, "warning: %s\n", warning)
	}
	if err := os.MkdirAll(asked.folder, 0o755); err != nil {
		return refuse(nameAndError, asked.folder, err)
	}
	for _, file := range code.Files {
		if err := os.WriteFile(filepath.Join(asked.folder, file.Name), []byte(file.Text), 0o644); err != nil {
			return refuse(nameAndError, file.Name, err)
		}
	}
	fmt.Fprintf(out, "%d files written in %s.\n", len(code.Files), asked.folder)
	return nil
}

// readArguments reads the arguments after the name of the command: the modules and the options.
func readArguments(args []string) (*request, error) {
	asked := &request{}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--out" || arg == "--package" || arg == "--import":
			if i+1 >= len(args) {
				return nil, refuse("%s needs a value.", arg)
			}
			i++
			switch arg {
			case "--out":
				asked.folder = args[i]
			case "--package":
				asked.options.Package = args[i]
			default:
				asked.options.Import = args[i]
			}
		case arg == "--int64":
			asked.options.Int64 = true
		case strings.HasPrefix(arg, "--"):
			return nil, refuse("Unknown option: %s.\n\n%s", arg, usage)
		default:
			asked.sources = append(asked.sources, arg)
		}
	}
	return asked, nil
}

// check says what is missing or wrong in what was asked, and gives the package its default name.
func (r *request) check() error {
	if len(r.sources) == 0 {
		return refuse("No modules given.")
	}
	if r.folder == "" {
		return refuse("--out is needed: the folder to write the files in.")
	}
	if r.options.Package == "" {
		absolute, err := filepath.Abs(r.folder)
		if err != nil {
			return refuse(nameAndError, r.folder, err)
		}
		r.options.Package = packageName(filepath.Base(absolute))
	}
	if !isPackageName(r.options.Package) {
		return refuse("%s can't be the name of a Go package.", r.options.Package)
	}
	return nil
}

// moduleFiles gives the files of the modules: those given, and those of the folders given.
func moduleFiles(sources []string) ([]string, error) {
	var files []string
	for _, source := range sources {
		info, err := os.Stat(source)
		if err != nil {
			return nil, refuse("%s: not found.", source)
		}
		if !info.IsDir() {
			files = append(files, source)
			continue
		}
		names, err := moduleNamesIn(source)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			files = append(files, filepath.Join(source, name))
		}
	}
	return files, nil
}

// moduleNamesIn gives the names of the .asn and .asn1 files of a folder, sorted.
func moduleNamesIn(folder string) ([]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, refuse(nameAndError, folder, err)
	}
	var names []string
	for _, entry := range entries {
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if !entry.IsDir() && (extension == ".asn" || extension == ".asn1") {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		return nil, refuse("%s: no .asn or .asn1 files.", folder)
	}
	sort.Strings(names)
	return names, nil
}

func contains(args []string, one string) bool {
	for _, arg := range args {
		if arg == one {
			return true
		}
	}
	return false
}

// packageName makes the name of a folder into the name of a Go package: lower case, letters and
// digits.
func packageName(folder string) string {
	var name strings.Builder
	for _, c := range strings.ToLower(folder) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' && name.Len() > 0 {
			name.WriteRune(c)
		}
	}
	if name.Len() == 0 {
		return "asn1types"
	}
	return name.String()
}

func isPackageName(name string) bool {
	for i, c := range name {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return name != "" && name != "_" && name != "main"
}
