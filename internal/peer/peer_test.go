package peer

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// test helpers -----------------------------------------------------------

// fakePeer runs handler with the raw conn of each dialer that connects.
// It returns the listener address and a cleanup func.
func fakePeer(t *testing.T, handler func(conn net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handler(conn)
		}
	}()
	return ln.Addr().String()
}

func testIDs() (infoHash, peerID [20]byte) {
	for i := range infoHash {
		infoHash[i] = byte(i)
	}
	copy(peerID[:], "GOTORRENTTESTPEERID")
	return
}

// handshakeOn writes the peer side of a handshake onto conn, passing
// through the remote's info_hash, optionally corrupting it.
func handshakeOn(conn net.Conn, infoHash [20]byte, corruptInfoHash bool) error {
	buf := make([]byte, handshakeLen)
	buf[0] = byte(len(protocolName))
	copy(buf[1:20], protocolName)
	ih := infoHash
	if corruptInfoHash {
		for i := range ih {
			ih[i] ^= 0xFF
		}
	}
	copy(buf[28:48], ih[:])
	copy(buf[48:68], "FAKEPEERID00000000000")
	_, err := conn.Write(buf)
	return err
}

// expectHandshake asserts a client handshake arrives and echoes it back.
func expectHandshake(conn net.Conn) error {
	buf := make([]byte, handshakeLen)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return err
	}
	return nil
}

// sendMessage writes a message on the wire.
func sendMessage(conn net.Conn, id byte, payload []byte) error {
	buf := make([]byte, 4+1+len(payload))
	binary.BigEndian.PutUint32(buf, uint32(1+len(payload)))
	buf[4] = id
	copy(buf[5:], payload)
	_, err := conn.Write(buf)
	return err
}

// tests ------------------------------------------------------------------

func TestHandshakeSuccessAndBitfield(t *testing.T) {
	infoHash, peerID := testIDs()
	addr := fakePeer(t, func(conn net.Conn) {
		defer conn.Close()
		if err := expectHandshake(conn); err != nil {
			return
		}
		if err := handshakeOn(conn, infoHash, false); err != nil {
			return
		}
		// Two bytes cover pieces 0..15; own 0, 7 and 15.
		sendMessage(conn, MsgBitfield, []byte{0x81, 0x01})
	})

	c, err := Dial(context.Background(), addr, infoHash, peerID)
	if err != nil {
		t.Fatalf("Dial() error: %v", err)
	}
	defer c.Close()

	if string(c.PeerID[:]) != "FAKEPEERID0000000000" {
		t.Fatalf("PeerID = %q", c.PeerID)
	}
	msg, err := c.ReadMessage(context.Background())
	if err != nil {
		t.Fatalf("ReadMessage() error: %v", err)
	}
	if msg.ID != MsgBitfield {
		t.Fatalf("first message id = %d, want bitfield", msg.ID)
	}
	if !HasPiece(msg.Payload, 0) || !HasPiece(msg.Payload, 7) || !HasPiece(msg.Payload, 15) {
		t.Fatalf("bitfield bits wrong: %x", msg.Payload)
	}
	if HasPiece(msg.Payload, 8) {
		t.Fatal("bitfield claims piece 8")
	}
	if got := CountPieces(msg.Payload, 16); got != 3 {
		t.Fatalf("CountPieces = %d, want 3", got)
	}
}

func TestHandshakeInfoHashMismatch(t *testing.T) {
	infoHash, peerID := testIDs()
	addr := fakePeer(t, func(conn net.Conn) {
		defer conn.Close()
		expectHandshake(conn)
		handshakeOn(conn, infoHash, true)
	})
	_, err := Dial(context.Background(), addr, infoHash, peerID)
	if err == nil || !strings.Contains(err.Error(), "info_hash") {
		t.Fatalf("Dial() error = %v, want info_hash mismatch", err)
	}
}

func TestHandshakeGarbageResponse(t *testing.T) {
	infoHash, peerID := testIDs()
	addr := fakePeer(t, func(conn net.Conn) {
		defer conn.Close()
		expectHandshake(conn)
		// A full 68-byte frame of zeros: wrong pstrlen, so the
		// client must reject it as a non-BitTorrent peer.
		conn.Write(make([]byte, handshakeLen))
	})
	_, err := Dial(context.Background(), addr, infoHash, peerID)
	if err == nil || !strings.Contains(err.Error(), "BitTorrent") {
		t.Fatalf("Dial() error = %v, want protocol error", err)
	}
}

func TestHandshakeTimeout(t *testing.T) {
	infoHash, peerID := testIDs()
	addr := fakePeer(t, func(conn net.Conn) {
		defer conn.Close()
		expectHandshake(conn)
		time.Sleep(5 * time.Second) // never answer
	})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := Dial(ctx, addr, infoHash, peerID)
	if err == nil {
		t.Fatal("Dial() succeeded, want timeout")
	}
}

func TestHandshakeConnectionRefused(t *testing.T) {
	infoHash, peerID := testIDs()
	// Grab a port and release it: nobody listens there.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := Dial(ctx, addr, infoHash, peerID); err == nil {
		t.Fatal("Dial() succeeded against a closed port")
	}
}

func TestReadMessageSkipsKeepAlives(t *testing.T) {
	infoHash, peerID := testIDs()
	addr := fakePeer(t, func(conn net.Conn) {
		defer conn.Close()
		expectHandshake(conn)
		handshakeOn(conn, infoHash, false)
		conn.Write([]byte{0, 0, 0, 0}) // keep-alive
		conn.Write([]byte{0, 0, 0, 5, MsgHave, 0, 0, 0, 2})
	})
	c, err := Dial(context.Background(), addr, infoHash, peerID)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	msg, err := c.ReadMessage(context.Background())
	if err != nil {
		t.Fatalf("ReadMessage() error: %v", err)
	}
	idx, err := msg.HaveIndex()
	if err != nil || idx != 2 {
		t.Fatalf("HaveIndex() = %d, %v; want 2", idx, err)
	}
}

func TestReadMessageSizeLimit(t *testing.T) {
	infoHash, peerID := testIDs()
	addr := fakePeer(t, func(conn net.Conn) {
		defer conn.Close()
		expectHandshake(conn)
		handshakeOn(conn, infoHash, false)
		conn.Write([]byte{0x0F, 0xFF, 0xFF, 0xFF, MsgPiece}) // 256 MiB claim
	})
	c, err := Dial(context.Background(), addr, infoHash, peerID)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.ReadMessage(context.Background()); err == nil {
		t.Fatal("ReadMessage() succeeded, want size limit error")
	}
}

func TestWriteMessages(t *testing.T) {
	infoHash, peerID := testIDs()
	got := make(chan []byte, 1)
	addr := fakePeer(t, func(conn net.Conn) {
		defer conn.Close()
		expectHandshake(conn)
		handshakeOn(conn, infoHash, false)
		// Accumulate until the client has sent all four messages,
		// tolerating TCP frame coalescing.
		var all []byte
		buf := make([]byte, 4096)
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		for len(all) < 36 {
			n, err := conn.Read(buf)
			all = append(all, buf[:n]...)
			if err != nil {
				break
			}
		}
		got <- all
	})

	c, err := Dial(context.Background(), addr, infoHash, peerID)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	c.SendInterested()
	c.SendUnchoke()
	c.SendHave(4)
	c.SendPieceRequest(3, 0, BlockSize)

	var all []byte
	select {
	case all = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for wire bytes")
	}
	// interested: len 1 id 2 | unchoke: len 1 id 1
	// have 4:     len 5 id 4 index 4
	// request:    len 13 id 6 index 3 begin 0 length 16384 (0x4000)
	want := []byte{
		0, 0, 0, 1, MsgInterested,
		0, 0, 0, 1, MsgUnchoke,
		0, 0, 0, 5, MsgHave, 0, 0, 0, 4,
		0, 0, 0, 13, MsgRequest, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0x40, 0,
	}
	if string(all) != string(want) {
		t.Fatalf("wire bytes = % x\nwant        = % x", all, want)
	}
}

func TestMessageRequestDecode(t *testing.T) {
	payload := make([]byte, 12)
	binary.BigEndian.PutUint32(payload[0:4], 7)
	binary.BigEndian.PutUint32(payload[4:8], 1<<20)
	binary.BigEndian.PutUint32(payload[8:12], BlockSize)
	idx, begin, length, err := (Message{ID: MsgRequest, Payload: payload}).Request()
	if err != nil || idx != 7 || begin != 1<<20 || length != BlockSize {
		t.Fatalf("Request() = (%d,%d,%d,%v)", idx, begin, length, err)
	}
	// Request triple on a message that does not carry one must fail.
	if _, _, _, err := (Message{ID: MsgHave, Payload: payload}).Request(); err == nil {
		t.Fatal("Request() on have message succeeded")
	}
	// Truncated payload must fail.
	if _, _, _, err := (Message{ID: MsgRequest, Payload: payload[:8]}).Request(); err == nil {
		t.Fatal("Request() on truncated payload succeeded")
	}
}
