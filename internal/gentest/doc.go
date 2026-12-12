// Package gentest holds the Go that the command miniber writes for the ASN.1 modules in the folder
// "modules": the tests of the library check that it is what the generator writes now, and use it.
package gentest

//go:generate go run ../../cmd/miniber generate modules --out . --package gentest
