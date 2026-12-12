package miniber

import "strings"

// BitString is the value of a BIT STRING: its octets, and how many bits of the last one are not
// part of the string (0 to 7).
type BitString struct {
	Bytes      []byte
	UnusedBits int
}

// Len is the number of bits of the string.
func (b BitString) Len() int {
	return len(b.Bytes)*8 - b.UnusedBits
}

// Bit reports whether the bit at index is set; the first bit is the most significant one of the
// first octet. False for an index that is not a bit of the string.
func (b BitString) Bit(index int) bool {
	if index < 0 || index >= b.Len() {
		return false
	}
	return b.Bytes[index>>3]&(0x80>>(index&7)) != 0
}

// String gives the bits as zeros and ones.
func (b BitString) String() string {
	var text strings.Builder
	for i, n := 0, b.Len(); i < n; i++ {
		if b.Bytes[i>>3]&(0x80>>(i&7)) != 0 {
			text.WriteByte('1')
		} else {
			text.WriteByte('0')
		}
	}
	return text.String()
}

func (b BitString) valid() bool {
	return b.UnusedBits >= 0 && b.UnusedBits <= 7 && (len(b.Bytes) > 0 || b.UnusedBits == 0)
}
