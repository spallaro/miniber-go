package miniber

import (
	"errors"
	"fmt"
)

// ParseError is the error of data that is not valid: every error the decoder and the readers
// give for the data they are given is one (errors.As finds it).
//
// The messages are the same as those of the other MiniBer libraries, capital letter and full stop
// included.
type ParseError struct {
	msg   string
	cause error
}

func (e *ParseError) Error() string { return e.msg }

// Unwrap gives the error this one comes from, if any.
func (e *ParseError) Unwrap() error { return e.cause }

// limitError marks the error of data beyond a limit of the call (nesting depth, number of nodes):
// not something to take as contents that are not nodes.
type limitError struct{}

func (limitError) Error() string { return "limit" }

func limitErrorf(format string, args ...any) error {
	return &ParseError{msg: fmt.Sprintf(format, args...), cause: limitError{}}
}

// isLimitError reports the error of data beyond a limit of the call.
func isLimitError(err error) bool {
	var limit limitError
	return errors.As(err, &limit)
}

// ErrUnexpectedEnd is the error of data that ends before a node does. It is a *ParseError.
var ErrUnexpectedEnd error = &ParseError{msg: "Unexpected end of stream."}

func parseErrorf(format string, args ...any) error {
	return &ParseError{msg: fmt.Sprintf(format, args...)}
}

// ValueError is the error of a value that can't be made into a node, or of arguments that are not
// valid: an OBJECT IDENTIFIER that is not one, a character its string type doesn't have, a depth
// below 1.
type ValueError struct {
	msg string
}

func (e *ValueError) Error() string { return e.msg }

// errNoNode is the error of reading the value of a nil node.
var errNoNode error = &ValueError{msg: "There is no node to read."}

func valueErrorf(format string, args ...any) error {
	return &ValueError{msg: fmt.Sprintf(format, args...)}
}
