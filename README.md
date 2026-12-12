# MiniBer for Go

ASN.1 data in BER, DER and CER (X.690) as a tree of nodes you can walk, read, build and write, and,
with the ASN.1 modules that describe it, as values with the names and the types the modules give,
which can be written and read as JSON (X.697) and as XML (X.693) too.

It is the Go version of [MiniBer](https://github.com/spallaro/MiniBer), the library for .NET and
for JavaScript and TypeScript. The three are checked against the same cases: they give the same
nodes, the same types, the same values, the same encodings and the same errors, message for
message.

**In development.** What is here: the nodes (decoding, reading values, building, encoding with
BER, DER and CER, the strict rules of DER and CER), and the ASN.1 modules (types, values, classes,
objects and object sets, parameterized definitions, constraints, decoding and encoding with a
type), JSON and XML. What is not here yet: generated code.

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

## With ASN.1 modules

```go
schema, err := miniber.ParseSchema(`
    Shop DEFINITIONS AUTOMATIC TAGS ::= BEGIN
        Order ::= SEQUENCE {
            number   INTEGER (1..MAX),
            customer UTF8String,
            paid     BOOLEAN DEFAULT FALSE,
            items    SEQUENCE OF Item
        }
        Item ::= SEQUENCE { name UTF8String, quantity INTEGER DEFAULT 1 }
    END`)

data, err := schema.Encode("Order", map[string]any{
    "number":   7,
    "customer": "Ada",
    "items":    []any{map[string]any{"name": "pen", "quantity": 3}},
}, miniber.DER)

order, err := schema.Decode(data, "Order", miniber.RequireDER|miniber.CheckConstraints)
number, err := order.Field("number").Int64()      // 7
name, err := order.Field("items").Items()[0].Field("name").Text() // "pen"
paid := order.Field("paid").IsDefault()           // true: it was not in the data
fmt.Println(order)                                // the value in ASN.1 notation
```

`ParseSchema` takes the texts of one or more modules: the ones a module imports from are given
with it. `schema.Diagnostics()` tells what was read but not understood.

Values to encode are given as plain Go values: `bool`, integers of any size (or the name of a
named number), `string`, `[]byte`, `miniber.BitString` (or the names of the bits), `float64`,
`time.Time`, `map[string]any` for a SEQUENCE or SET, a slice for SEQUENCE OF and SET OF,
`*miniber.Choice` for a CHOICE. A `*miniber.Node`, encoded bytes and a decoded `*miniber.Element`
are accepted wherever a value is, so a decoded value can be written again with some of it changed.

Open types are decoded with the type the object set gives for the value of the identifying
component (`ATTRIBUTE.&Type({Known}{@type})`), and so are the contents of an
`OCTET STRING (CONTAINING Type)`: `Element.DefinedValue` gives the value. For `ANY DEFINED BY`,
`miniber.SchemaDecoder` takes a table of types. A parsed schema can be used by several goroutines
at once.

## JSON and XML

```go
json, err := schema.ToJSON(order, false)
// {"number":7,"customer":"Ada","items":[{"name":"pen","quantity":3}]}
xml, err := schema.ToXML(order, true) // on several lines
// <Order>
//   <number>7</number>
//   ...

same, err := schema.FromJSON(json, "Order", miniber.CheckConstraints)
data, err = schema.EncodeElement(same, miniber.DER) // the bytes it was decoded from
```

JSON is that of the JSON Encoding Rules (X.697), XML that of the basic XML Encoding Rules (X.693).
Components that have their DEFAULT value are not written. `schema.ElementOf` gives the element of
a value given as plain Go values, to write it without encoding it first.

The readers are of the library: numbers of any size are kept exact, an error tells the position
(for XML, the line too), nesting is followed for 64 levels, and XML is read without DTD and
without entities other than the five of XML and the character references.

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

- `*miniber.ParseError`: the data is not valid, or a JSON or XML text is not.
  `miniber.ErrUnexpectedEnd` is the one of data that ends before a node does.
- `*miniber.ValueError`: a value can't be made into a node, or the arguments are not valid.
- `*miniber.SchemaError`: a module is not valid ASN.1; it has the line and the column.

## Testing

```
go test ./...
```

`testdata/NodeVectors.txt` and `testdata/SchemaVectors.txt` are copies of the cases of the MiniBer
repository, and the modules in `testdata` are those it reads. With the two repositories one beside
the other, a test checks that the copies are the same.

## License

[MIT](LICENSE)
