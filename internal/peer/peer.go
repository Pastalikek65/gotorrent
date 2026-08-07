package peer

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// Protocol identifiers for the BEP 3 handshake.
const (
	protocolName = "BitTorrent protocol"
	handshakeLen = 68 // pstrlen(1) + pstr(19) + reserved(8) + infohash(20) + peerid(20)
	handshakeMax = 15 * time.Second
)

// Conn is one established peer wire session.
type Conn struct {
	conn net.Conn
	r    *bufio.Reader

	// PeerID is the 20-byte identifier the remote side announced.
	PeerID [20]byte
}

// Dial opens a TCP connection to addr and performs the BEP 3
// handshake, verifying that the peer speaks the protocol and knows the
// same info_hash. The whole exchange is bounded by ctx.
func Dial(ctx context.Context, addr string, infoHash, peerID [20]byte) (*Conn, error) {
	d := net.Dialer{}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("peer: dial %s: %w", addr, err)
	}
	c := &Conn{conn: raw, r: bufio.NewReader(raw)}

	deadline := time.Now().Add(handshakeMax)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := raw.SetDeadline(deadline); err != nil {
		raw.Close()
		return nil, fmt.Errorf("peer: set deadline: %w", err)
	}
	defer raw.SetDeadline(time.Time{})

	if err := c.writeHandshake(infoHash, peerID); err != nil {
		raw.Close()
		return nil, err
	}
	if err := c.readHandshake(infoHash); err != nil {
		raw.Close()
		return nil, err
	}
	return c, nil
}

// writeHandshake sends our 68-byte handshake. Reserved bytes are all
// zero: no DHT, FAST or extension protocol advertised.
func (c *Conn) writeHandshake(infoHash, peerID [20]byte) error {
	buf := make([]byte, handshakeLen)
	buf[0] = byte(len(protocolName))
	copy(buf[1:20], protocolName)
	// reserved: buf[20:28] stays zero
	copy(buf[28:48], infoHash[:])
	copy(buf[48:68], peerID[:])
	if _, err := c.conn.Write(buf); err != nil {
		return fmt.Errorf("peer: send handshake: %w", err)
	}
	return nil
}

// readHandshake reads the peer's 68-byte handshake and validates the
// protocol string and the info_hash. The peer's own id is captured.
func (c *Conn) readHandshake(infoHash [20]byte) error {
	buf := make([]byte, handshakeLen)
	if _, err := io.ReadFull(c.r, buf); err != nil {
		return fmt.Errorf("peer: read handshake: %w", err)
	}
	if buf[0] != byte(len(protocolName)) || string(buf[1:20]) != protocolName {
		return errors.New("peer: remote is not a BitTorrent peer (bad handshake)")
	}
	if string(buf[28:48]) != string(infoHash[:]) {
		return errors.New("peer: handshake info_hash mismatch")
	}
	copy(c.PeerID[:], buf[48:68])
	return nil
}

// ReadMessage reads the next wire message, transparently skipping
// keep-alives (zero-length messages). The read is bounded by ctx via
// the connection deadline.
func (c *Conn) ReadMessage(ctx context.Context) (Message, error) {
	if err := applyDeadline(c.conn, ctx); err != nil {
		return Message{}, err
	}
	for {
		var lenBuf [4]byte
		if _, err := io.ReadFull(c.r, lenBuf[:]); err != nil {
			return Message{}, fmt.Errorf("peer: read message length: %w", err)
		}
		length := binary.BigEndian.Uint32(lenBuf[:])
		if length == 0 {
			continue // keep-alive
		}
		if length > MaxMessageSize {
			return Message{}, fmt.Errorf("peer: message length %d exceeds limit %d", length, MaxMessageSize)
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(c.r, payload); err != nil {
			return Message{}, fmt.Errorf("peer: read message payload: %w", err)
		}
		return Message{ID: payload[0], Payload: payload[1:]}, nil
	}
}

// WriteMessage sends one wire message: 4-byte length + id + payload.
func (c *Conn) WriteMessage(id byte, payload []byte) error {
	buf := make([]byte, 4+1+len(payload))
	binary.BigEndian.PutUint32(buf, uint32(1+len(payload)))
	buf[4] = id
	copy(buf[5:], payload)
	if _, err := c.conn.Write(buf); err != nil {
		return fmt.Errorf("peer: send message %d: %w", id, err)
	}
	return nil
}

// SendInterested tells the peer we want its pieces.
func (c *Conn) SendInterested() error {
	return c.WriteMessage(MsgInterested, nil)
}

// SendPieceRequest asks the peer for one block of a piece: bytes
// [begin, begin+length) of piece index.
func (c *Conn) SendPieceRequest(index, begin, length uint32) error {
	return c.WriteMessage(MsgRequest, requestPayload(index, begin, length))
}

// SendCancel retracts a previously issued block request.
func (c *Conn) SendCancel(index, begin, length uint32) error {
	return c.WriteMessage(MsgCancel, requestPayload(index, begin, length))
}

// SendUnchoke tells the peer it may request pieces from us.
func (c *Conn) SendUnchoke() error {
	return c.WriteMessage(MsgUnchoke, nil)
}

// SendHave notifies the peer that we now own piece index.
func (c *Conn) SendHave(index int64) error {
	return c.WriteMessage(MsgHave, havePayload(index))
}

// Close terminates the session.
func (c *Conn) Close() error {
	return c.conn.Close()
}

// RemoteAddr returns the peer's network address.
func (c *Conn) RemoteAddr() net.Addr {
	return c.conn.RemoteAddr()
}

// applyDeadline pushes ctx's deadline onto the connection. It is the
// only place connection deadlines are touched after the handshake.
func applyDeadline(conn net.Conn, ctx context.Context) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(handshakeMax)
	}
	return conn.SetReadDeadline(deadline)
}
