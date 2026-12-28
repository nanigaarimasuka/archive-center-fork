package httpapi

import "strings"

// textPieceIndex answers whether a text contains a needle. It keeps a table of
// the text's three-byte pieces: a needle with a piece the table does not know is
// not in the text, and only the others are searched for.
type textPieceIndex struct {
	text   string
	pieces [1 << 10]uint64
}

func newTextPieceIndex(text string) *textPieceIndex {
	index := &textPieceIndex{text: text}
	for i := 0; i+2 < len(text); i++ {
		slot, bit := textPieceSlot(text[i], text[i+1], text[i+2])
		index.pieces[slot] |= bit
	}
	return index
}

func (index *textPieceIndex) contains(needle string) bool {
	for i := 0; i+2 < len(needle); i++ {
		slot, bit := textPieceSlot(needle[i], needle[i+1], needle[i+2])
		if index.pieces[slot]&bit == 0 {
			return false
		}
	}
	return strings.Contains(index.text, needle)
}

func textPieceSlot(a, b, c byte) (slot uint32, bit uint64) {
	hash := (uint32(a)<<16 | uint32(b)<<8 | uint32(c)) * 0x9E3779B1 >> 16
	return hash >> 6, 1 << (hash & 63)
}
