package miniber

import "fmt"

func positionText(message, moduleName string, line, column int) string {
	if moduleName == "" {
		return fmt.Sprintf("%s (line %d, column %d)", message, line, column)
	}
	return fmt.Sprintf("%s (module %s, line %d, column %d)", message, moduleName, line, column)
}

// SchemaError is an error in the text of an ASN.1 module: syntax errors, unknown references,
// values that are not valid.
type SchemaError struct {
	// Message is the error, without the position.
	Message string
	// ModuleName is the module where the error is; empty if it is not known.
	ModuleName string
	// Line of the error (1 is the first line of the text).
	Line int
	// Column of the error (1 is the first character of the line).
	Column int
}

func (e *SchemaError) Error() string {
	return positionText(e.Message, e.ModuleName, e.Line, e.Column)
}

// Diagnostic is a warning about a module: a construct MiniBer doesn't support, an import from a
// module that was not given. Reading goes on: types that are not supported become open types.
type Diagnostic struct {
	Message    string
	ModuleName string
	Line       int
	Column     int
}

func (d Diagnostic) String() string {
	return positionText(d.Message, d.ModuleName, d.Line, d.Column)
}
