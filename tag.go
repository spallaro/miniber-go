package miniber

import "strconv"

// Tag is the tag of a node: class and number. Tags are compared with ==.
type Tag struct {
	Class  Class
	Number int
}

// UniversalTag is the tag of a universal type.
func UniversalTag(t UniversalType) Tag { return Tag{ClassUniversal, int(t)} }

// ApplicationTag is the tag [APPLICATION number].
func ApplicationTag(number int) Tag { return Tag{ClassApplication, number} }

// ContextTag is the context-specific tag [number].
func ContextTag(number int) Tag { return Tag{ClassContextSpecific, number} }

// PrivateTag is the tag [PRIVATE number].
func PrivateTag(number int) Tag { return Tag{ClassPrivate, number} }

// The tags of the most used universal types.
var (
	TagBoolean          = UniversalTag(TypeBoolean)
	TagInteger          = UniversalTag(TypeInteger)
	TagBitString        = UniversalTag(TypeBitString)
	TagOctetString      = UniversalTag(TypeOctetString)
	TagNull             = UniversalTag(TypeNull)
	TagObjectIdentifier = UniversalTag(TypeObjectIdentifier)
	TagEnumerated       = UniversalTag(TypeEnumerated)
	TagUTF8String       = UniversalTag(TypeUTF8String)
	TagSequence         = UniversalTag(TypeSequence)
	TagSet              = UniversalTag(TypeSet)
	TagPrintableString  = UniversalTag(TypePrintableString)
	TagIA5String        = UniversalTag(TypeIA5String)
	TagUTCTime          = UniversalTag(TypeUTCTime)
	TagGeneralizedTime  = UniversalTag(TypeGeneralizedTime)
	TagBMPString        = UniversalTag(TypeBMPString)
)

// String gives the tag as ASN.1 writes it: [UNIVERSAL 16], [APPLICATION 1], [0], [PRIVATE 2].
func (t Tag) String() string {
	n := strconv.Itoa(t.Number)
	switch t.Class {
	case ClassUniversal:
		return "[UNIVERSAL " + n + "]"
	case ClassApplication:
		return "[APPLICATION " + n + "]"
	case ClassContextSpecific:
		return "[" + n + "]"
	}
	return "[PRIVATE " + n + "]"
}

// compareTags is the canonical order of tags (X.680 8.6): universal, application,
// context-specific, private; then by number.
func compareTags(a, b Tag) int {
	if a.Class != b.Class {
		return int(a.Class) - int(b.Class)
	}
	switch {
	case a.Number < b.Number:
		return -1
	case a.Number > b.Number:
		return 1
	}
	return 0
}
