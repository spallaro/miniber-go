// Package miniber reads and writes ASN.1 data in BER, DER and CER (X.690) as a tree of nodes.
//
// Decode gives the nodes of the data; a node says what it is (tag, length, contents, offset) and
// holds the nodes inside it. The readers of Node give its value (ReadInteger, ReadString,
// ReadObjectIdentifier...), the functions NewSequence, NewInt, NewUTF8String... build nodes, and
// Encode writes them with the rules asked for.
//
//	nodes, err := miniber.Decode(data, 0)
//	if err != nil {
//		return err
//	}
//	serial, err := nodes.SearchPath(0, 0, 1).ReadInteger()
//
// It is the Go version of the MiniBer library for .NET and for JavaScript: the same cases are
// run against the three of them, and they give the same nodes, the same encodings and the same
// errors, message for message.
package miniber
