package miniber

import "strconv"

// Class is the class of a tag (X.690 8.1.2).
type Class uint8

// The classes of a tag.
const (
	ClassUniversal Class = iota
	ClassApplication
	ClassContextSpecific
	ClassPrivate
)

func (c Class) String() string {
	switch c {
	case ClassUniversal:
		return "Universal"
	case ClassApplication:
		return "Application"
	case ClassContextSpecific:
		return "ContextSpecific"
	case ClassPrivate:
		return "Private"
	}
	return strconv.Itoa(int(c))
}

// ContentType says whether an encoding is primitive or constructed (X.690 8.1.2).
type ContentType uint8

// The forms of an encoding.
const (
	Primitive ContentType = iota
	Constructed
)

func (c ContentType) String() string {
	if c == Primitive {
		return "Primitive"
	}
	return "Constructed"
}

// UniversalType is the number of a tag of the universal class (X.680 8.4).
type UniversalType int

// The universal types.
const (
	TypeEndOfContents    UniversalType = 0
	TypeBoolean          UniversalType = 1
	TypeInteger          UniversalType = 2
	TypeBitString        UniversalType = 3
	TypeOctetString      UniversalType = 4
	TypeNull             UniversalType = 5
	TypeObjectIdentifier UniversalType = 6
	TypeObjectDescriptor UniversalType = 7
	TypeExternal         UniversalType = 8
	TypeReal             UniversalType = 9
	TypeEnumerated       UniversalType = 10
	TypeEmbeddedPDV      UniversalType = 11
	TypeUTF8String       UniversalType = 12
	TypeRelativeOID      UniversalType = 13
	TypeTime             UniversalType = 14
	TypeSequence         UniversalType = 16
	TypeSet              UniversalType = 17
	TypeNumericString    UniversalType = 18
	TypePrintableString  UniversalType = 19
	TypeT61String        UniversalType = 20
	TypeVideotexString   UniversalType = 21
	TypeIA5String        UniversalType = 22
	TypeUTCTime          UniversalType = 23
	TypeGeneralizedTime  UniversalType = 24
	TypeGraphicString    UniversalType = 25
	TypeVisibleString    UniversalType = 26
	TypeGeneralString    UniversalType = 27
	TypeUniversalString  UniversalType = 28
	TypeCharacterString  UniversalType = 29
	TypeBMPString        UniversalType = 30
	TypeDate             UniversalType = 31
	TypeTimeOfDay        UniversalType = 32
	TypeDateTime         UniversalType = 33
	TypeDuration         UniversalType = 34
	TypeOIDIRI           UniversalType = 35
	TypeRelativeOIDIRI   UniversalType = 36
)

// The names are those of the other MiniBer libraries: they are part of the messages of the errors,
// which are the same in every language.
var universalTypeNames = [...]string{
	0: "EndOfContents", 1: "Boolean", 2: "Integer", 3: "BitString", 4: "OctetString", 5: "Null",
	6: "ObjectIdentifier", 7: "ObjectDescriptor", 8: "External", 9: "Real", 10: "Enumerated",
	11: "EmbeddedPdv", 12: "Utf8String", 13: "RelativeOid", 14: "Time", 16: "Sequence", 17: "Set",
	18: "NumericString", 19: "PrintableString", 20: "T61String", 21: "VideotexString", 22: "IA5String",
	23: "UtcTime", 24: "GeneralizedTime", 25: "GraphicString", 26: "VisibleString", 27: "GeneralString",
	28: "UniversalString", 29: "CharacterString", 30: "BmpString", 31: "Date", 32: "TimeOfDay",
	33: "DateTime", 34: "Duration", 35: "OidIri", 36: "RelativeOidIri",
}

func (t UniversalType) String() string {
	if t >= 0 && int(t) < len(universalTypeNames) && universalTypeNames[t] != "" {
		return universalTypeNames[t]
	}
	return strconv.Itoa(int(t))
}

// IsString reports whether the type is a string type: BIT STRING, OCTET STRING, the character
// strings, UTCTime and GeneralizedTime. They are the types BER may write in segments.
func (t UniversalType) IsString() bool {
	switch t {
	case TypeBitString, TypeOctetString, TypeObjectDescriptor, TypeUTF8String, TypeNumericString,
		TypePrintableString, TypeT61String, TypeVideotexString, TypeIA5String, TypeUTCTime,
		TypeGeneralizedTime, TypeGraphicString, TypeVisibleString, TypeGeneralString,
		TypeUniversalString, TypeBMPString:
		return true
	}
	return false
}

// EncodingRules are the rules to encode with (X.690).
type EncodingRules uint8

// The encoding rules.
const (
	BER EncodingRules = iota // Basic Encoding Rules: the data is kept as it is where it can be
	DER                      // Distinguished Encoding Rules: definite lengths, primitive strings
	CER                      // Canonical Encoding Rules: indefinite lengths, strings in segments of 1000 octets
)

func (r EncodingRules) String() string {
	switch r {
	case BER:
		return "Ber"
	case DER:
		return "Der"
	case CER:
		return "Cer"
	}
	return strconv.Itoa(int(r))
}

// DecodeOptions are flags that change how data is decoded.
type DecodeOptions uint

// The options of decoding. They are flags: several can be given together.
const (
	// NoData says that the data holds tags and lengths alone, without contents.
	NoData DecodeOptions = 1 << iota
	// RequireDER refuses data that is not valid DER.
	RequireDER
	// RequireCER refuses data that is not valid CER.
	RequireCER
	// CheckConstraints has the constraints of a schema checked. It has no effect on nodes.
	CheckConstraints
	// NoCopy reads the data where it is, without copying it first: the nodes are valid as long as
	// the data is not changed.
	NoCopy
	// Lazy reads the inner nodes of a node when they are asked for, not all at once.
	Lazy
)

const (
	// DefaultMaxDepth is the nesting depth accepted when none is given.
	DefaultMaxDepth = 64
	// NoNodeLimit is the number of nodes accepted when none is given.
	NoNodeLimit = 0x7fffffff
	// MaxEncodingDepth is the nesting depth the encoder accepts.
	MaxEncodingDepth = 1024
	// MaxOIDSubidentifierOctets is the maximum length of one OBJECT IDENTIFIER subidentifier
	// (64 octets are 448 bits; a 128-bit UUID arc takes 19). Longer ones are refused, so a crafted
	// value can't cost quadratic time.
	MaxOIDSubidentifierOctets = 64
)
