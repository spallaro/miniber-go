# MiniBer for Go

ASN.1 data in BER, DER and CER (X.690) as a tree of nodes you can walk, read, build and write.

It is the Go version of [MiniBer](https://github.com/spallaro/MiniBer), the library for .NET and
for JavaScript and TypeScript. The three are checked against the same cases: they give the same
nodes, the same encodings and the same errors, message for message.

**In development.** What is here: the nodes (decoding, reading values, building, encoding with
BER, DER and CER, the strict rules of DER and CER). What is not here yet: ASN.1 modules and
schemas, JSON and XML, generated code.

No dependencies beyond the standard library. Go 1.23 or later.

## A quick look

```go
import "github.com/spallaro/miniber-go"
```

Decoding gives the nodes; a node says what it is and holds the nodes inside it.

```go
// SEQUENCE { INTEGER 5, [0] { UTF8String "hi" } }
data := []byte{0x30, 0x09, 0x02, 0x01, 0x05, 0xA0, 0x04, 0x0C, 0x02, 'h', 'i'}

nodes, err := miniber.Decode(data, 0)
if err != nil {
    return err
}
root := nodes.At(0)
fmt.Println(root.Tag(), root.Length(), root.Nodes().Len()) // [UNIVERSAL 16] 9 2

number, err := nodes.SearchPath(0, 0).ReadInt64()   // 5
text, err := nodes.SearchPath(0, 1, 0).ReadString() // "hi"
```

A search that finds nothing gives `nil`, and `nil` can be asked what a node is asked: the readers
give an error for it, so a path needs no check at every step.

Building is writing the tree as it is; encoding takes the rules.

```go
node := miniber.NewSequence(
    miniber.NewObjectIdentifier("1.2.840.113549.1.1.11"),
    miniber.NewInt(5),
    miniber.NewUTF8String("hi").Explicit(miniber.ContextTag(0)),
)
der, err := node.Encode(miniber.DER)
```

The functions that build nodes always return a node, so they can be written one inside the other.
A value that can't be a node (an OBJECT IDENTIFIER that is not one, a character its string type
doesn't have) gives a node that holds the error: `node.Err()` tells it, and `Encode` returns it.

## Options and limits

```go
miniber.Decode(data, miniber.RequireDER)             // data that is not valid DER is refused
miniber.Decode(data, miniber.Lazy)                   // inner nodes are read when they are asked for
miniber.Decode(data, miniber.NoCopy)                 // the data is read where it is, not copied
miniber.Decoder{MaxDepth: 16, MaxNodes: 10_000}.Decode(data)
```

With `Lazy`, `Node.ReadNodes` gives the inner nodes and the error of reading them, and
`Nodes.ReadAll` reads all that is left. `Node.Nodes` gives `nil` for inner nodes that are not
valid.

## Errors

- `*miniber.ParseError`: the data is not valid. `miniber.ErrUnexpectedEnd` is the one of data that
  ends before a node does.
- `*miniber.ValueError`: a value can't be made into a node, or the arguments are not valid.

## Testing

```
go test ./...
```

`testdata/NodeVectors.txt` is a copy of the cases of the MiniBer repository. With the two
repositories one beside the other, a test checks that the copy is the same.

## License

[MIT](LICENSE)
