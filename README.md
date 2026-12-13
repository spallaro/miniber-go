# MiniBer for Go

ASN.1 parser and encoder for Go: BER, DER and CER (X.690) as a tree of nodes you can walk, read,
build and write, and, with the ASN.1 modules that describe the data, as values with the names and
the types the modules give, also as JSON (X.697) and as XML (X.693). Go types can be generated
from the modules.

It is the Go version of [MiniBer](https://github.com/spallaro/MiniBer), the library for .NET and
for JavaScript and TypeScript. It has the same version number, and the three are checked against
the same cases: they give the same nodes, the same values, the same encodings and the same errors.

No dependencies beyond the standard library. Go 1.23 or later.

```
go get github.com/spallaro/miniber-go/v4
```

## A quick look

```go
import "github.com/spallaro/miniber-go/v4"

// SEQUENCE { INTEGER 5, [0] { UTF8String "hi" } }
data := []byte{0x30, 0x09, 0x02, 0x01, 0x05, 0xA0, 0x04, 0x0C, 0x02, 'h', 'i'}

nodes, err := miniber.Decode(data, miniber.RequireDER)
number, err := nodes.SearchPath(0, 0).ReadInt64()   // 5
text, err := nodes.SearchPath(0, 1, 0).ReadString() // "hi"
```

With an ASN.1 module:

```go
schema, err := miniber.ParseSchema(`Shop DEFINITIONS AUTOMATIC TAGS ::= BEGIN
    Order ::= SEQUENCE { number INTEGER, customer UTF8String }
END`)

data, err := schema.Encode("Order", map[string]any{"number": 7, "customer": "Ada"}, miniber.DER)
order, err := schema.Decode(data, "Order", miniber.RequireDER)
json, err := schema.ToJSON(order, false) // {"number":7,"customer":"Ada"}
```

## Documentation

The guide is the [wiki of MiniBer](https://github.com/spallaro/MiniBer/wiki), one for the three
libraries: every chapter has its examples in Go, and the
[API Reference](https://github.com/spallaro/MiniBer/wiki/API-Reference) lists the members side by
side. Its page [Go](https://github.com/spallaro/MiniBer/wiki/Go) says how the names of C# become
those of Go.

To report a security problem, see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
