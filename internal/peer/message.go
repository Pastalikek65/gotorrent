// Package peer implements the BitTorrent peer wire protocol (BEP 3):
// the 68-byte handshake and the length-prefixed message stream that
// follows it.
//
// A Conn is one established TCP session with a remote peer. Message
// ids, encoding helpers and bitfield parsing live in this package so
// the download phase (piece request/response) can build on them.
package peer

import (
	"encoding/binary"
	"fmt"
)

// BEP 3 message ids, as carried in the first byte of a message payload.
const (
	MsgChoke         byte = 0
	MsgUnchoke       byte = 1
	MsgInterested    byte = 2
	MsgNotInterested byte = 3
	MsgHave          byte = 4
	MsgBitfield      byte = 5
	MsgRequest       byte = 6
	MsgPiece         byte = 7
	MsgCancel        byte = 8
	MsgPort          byte = 9
)

// BlockSize is the request size used by virtually every client:
// 16 KiB blocks per BEP 3.
const BlockSize = 16 * 1024

// MaxMessageSize caps a single wire message payload. A piece message
// holds one 16 KiB block plus a 13-byte header; the headroom covers
// extension messages without letting a hostile peer balloon our
// buffers.
const MaxMessageSize = 256 * 1024

// Message is one decoded wire message. Payload excludes the message
// id byte, which is stored in ID.
type Message struct {
	ID      byte
	Payload []byte
}

// HaveIndex decodes the 4-byte piece index of a have message.
func (m Message) HaveIndex() (int64, error) {
	if m.ID != MsgHave {
		return 0, fmt.Errorf("message id %d is not a have", m.ID)
	}
	if len(m.Payload) != 4 {
		return 0, fmt.Errorf("have payload is %d bytes, want 4", len(m.Payload))
	}
	return int64(binary.BigEndian.Uint32(m.Payload)), nil
}

// Request decodes the 12-byte (index, begin, length) triple of a
// request, piece header or cancel message.
func (m Message) Request() (index, begin, length uint32, err error) {
	if m.ID != MsgRequest && m.ID != MsgPiece && m.ID != MsgCancel {
		return 0, 0, 0, fmt.Errorf("message id %d carries no request triple", m.ID)
	}
	if len(m.Payload) < 12 {
		return 0, 0, 0, fmt.Errorf("payload is %d bytes, want >= 12", len(m.Payload))
	}
	return binary.BigEndian.Uint32(m.Payload[0:4]),
		binary.BigEndian.Uint32(m.Payload[4:8]),
		binary.BigEndian.Uint32(m.Payload[8:12]), nil
}

// PieceBlock decodes a piece message: an 8-byte (index, begin) header
// followed by the block data itself. Unlike request messages, a piece
// message has no length field: the data length is implicit.
func (m Message) PieceBlock() (index, begin uint32, data []byte, err error) {
	if m.ID != MsgPiece {
		return 0, 0, nil, fmt.Errorf("message id %d is not a piece", m.ID)
	}
	if len(m.Payload) < 8 {
		return 0, 0, nil, fmt.Errorf("piece payload is %d bytes, want >= 8", len(m.Payload))
	}
	return binary.BigEndian.Uint32(m.Payload[0:4]),
		binary.BigEndian.Uint32(m.Payload[4:8]),
		m.Payload[8:], nil
}

// havePayload builds the payload of a have message.
func havePayload(index int64) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(index))
	return b
}

// requestPayload builds the 12-byte payload of a request/cancel message.
func requestPayload(index, begin, length uint32) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint32(b[0:4], index)
	binary.BigEndian.PutUint32(b[4:8], begin)
	binary.BigEndian.PutUint32(b[8:12], length)
	return b
}

// HasPiece reports whether a bitfield marks piece index as available.
// Bitfield layout per BEP 3: piece i occupies bit (7 - i%8) of byte
// i/8, so the first piece is the most significant bit of the first
// byte.
func HasPiece(bitfield []byte, index int64) bool {
	if index < 0 {
		return false
	}
	byteIdx := index / 8
	if byteIdx >= int64(len(bitfield)) {
		return false
	}
	bit := uint(7 - index%8)
	return bitfield[byteIdx]&(1<<bit) != 0
}

// CountPieces counts the pieces a bitfield claims, ignoring any bits
// beyond pieceCount.
func CountPieces(bitfield []byte, pieceCount int64) int64 {
	var n int64
	for i := int64(0); i < pieceCount; i++ {
		if HasPiece(bitfield, i) {
			n++
		}
	}
	return n
}

// BuildBitfield constructs the bitfield for a given set of owned piece
// indices.
func BuildBitfield(pieceCount int64, owned ...int64) []byte {
	bf := make([]byte, (pieceCount+7)/8)
	for _, i := range owned {
		if i < 0 || i >= pieceCount {
			continue
		}
		bf[i/8] |= 1 << (7 - i%8)
	}
	return bf
}
