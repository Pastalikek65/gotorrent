package download

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gotorrent/internal/peer"
	"gotorrent/internal/torrentfile"
)

// ---------------------------------------------------------------------------
// test fixtures

// pieceContent yields deterministic test bytes for piece i.
func pieceContent(i, size int64) []byte {
	b := make([]byte, size)
	for j := range b {
		b[j] = byte(i*7 + int64(j)*13)
	}
	return b
}

// testTorrent builds a single-file torrent whose pieces are the given
// byte slices.
func testTorrent(t *testing.T, name string, pieces [][]byte) *torrentfile.Torrent {
	t.Helper()
	var total int64
	hashes := make([]byte, 0, len(pieces)*sha1.Size)
	for _, p := range pieces {
		sum := sha1.Sum(p)
		hashes = append(hashes, sum[:]...)
		total += int64(len(p))
	}
	return &torrentfile.Torrent{
		Info: torrentfile.Info{
			Name:        name,
			PieceLength: int64(len(pieces[0])),
			Length:      total,
			Pieces:      hashes,
		},
	}
}

// fakePeer is an in-process BitTorrent seeder. corrupt=true flips the
// first byte of every block it serves, so the client must reject the
// piece and re-request it elsewhere.
type fakePeer struct {
	t      *testing.T
	pieces [][]byte
	bitfld []byte

	corrupt  bool
	serveAll bool // reply to piece requests without a bitfield+unchoke preamble

	servedMu sync.Mutex
	served   []int64 // piece indices, in serve order
}

func (f *fakePeer) listen() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatalf("fake peer listen: %v", err)
	}
	f.t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(c)
		}
	}()
	return ln.Addr().String()
}

func (f *fakePeer) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))

	hs := make([]byte, 68)
	if _, err := io.ReadFull(c, hs); err != nil {
		return
	}
	resp := make([]byte, 68)
	resp[0] = 19
	copy(resp[1:20], []byte("BitTorrent protocol"))
	copy(resp[28:48], hs[28:48]) // echo the info_hash
	copy(resp[48:68], []byte("TESTPEERID0000000000"))
	if _, err := c.Write(resp); err != nil {
		return
	}

	wire := func(id byte, payload []byte) error {
		msg := make([]byte, 5+len(payload))
		binary.BigEndian.PutUint32(msg, uint32(1+len(payload)))
		msg[4] = id
		copy(msg[5:], payload)
		_, err := c.Write(msg)
		return err
	}
	piecePayload := func(idx, begin uint32, block []byte) []byte {
		buf := make([]byte, 8+len(block))
		binary.BigEndian.PutUint32(buf[0:4], idx)
		binary.BigEndian.PutUint32(buf[4:8], begin)
		copy(buf[8:], block)
		return buf
	}

	if f.addrFull() {
		// bitfield of every piece
		bf := make([]byte, (len(f.pieces)+7)/8)
		for i := range f.pieces {
			bf[i/8] |= 1 << (7 - i%8)
		}
		_ = wire(peer.MsgBitfield, bf)
		_ = wire(peer.MsgUnchoke, nil)
	}

	for {
		var lenBuf [4]byte
		if _, err := io.ReadFull(c, lenBuf[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(lenBuf[:])
		if n == 0 {
			continue
		}
		if n > peer.MaxMessageSize {
			return
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(c, payload); err != nil {
			return
		}
		if payload[0] != peer.MsgRequest {
			continue
		}
		i, begin, length := binary.BigEndian.Uint32(payload[1:5]),
			binary.BigEndian.Uint32(payload[5:9]), binary.BigEndian.Uint32(payload[9:13])
		if int(i) >= len(f.pieces) {
			continue
		}
		p := f.pieces[i]
		if int(begin)+int(length) > len(p) {
			continue
		}
		block := make([]byte, length)
		copy(block, p[begin:int(begin)+int(length)])
		if f.corrupt && len(block) > 0 {
			block[0] ^= 0xFF
		}
		f.servedMu.Lock()
		f.served = append(f.served, int64(i))
		f.servedMu.Unlock()
		_ = wire(peer.MsgPiece, piecePayload(i, begin, block))
	}
}

// addrFull reports whether this peer starts with a bitfield/unchoke.
func (f *fakePeer) addrFull() bool { return !f.serveAll }

func (f *fakePeer) servedCount(idx int64) int {
	f.servedMu.Lock()
	defer f.servedMu.Unlock()
	var n int
	for _, s := range f.served {
		if s == idx {
			n++
		}
	}
	return n
}

func (f *fakePeer) totalServed() int {
	f.servedMu.Lock()
	defer f.servedMu.Unlock()
	return len(f.served)
}

// runDownload drives a Downloader to completion and returns it.
func runDownload(t *testing.T, tr *torrentfile.Torrent, addrs []string, resume string) (*Downloader, error) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.StoreDir = t.TempDir()
	cfg.ResumePath = resume
	if cfg.ResumePath == "" {
		cfg.ResumePath = filepath.Join(t.TempDir(), "resume.json")
	}
	cfg.MaxPeers = 4
	cfg.BlockTimeout = 700 * time.Millisecond
	cfg.PieceTimeout = 5 * time.Second
	cfg.MaxRetries = 2
	cfg.Pipelining = 2
	cfg.InfoHash = tr.InfoHash
	cfg.PeerID = [20]byte{}
	copy(cfg.PeerID[:], "TESTCLIENT00000001")

	d, err := New(tr, cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = d.Run(ctx, addrs)
	return d, err
}

func readOutput(t *testing.T, tr *torrentfile.Torrent, dir string) []byte {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, tr.Info.Name))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	return got
}

// ---------------------------------------------------------------------------
// tests

func TestDownloadFromSeeder(t *testing.T) {
	pieces := [][]byte{pieceContent(0, 32*1024), pieceContent(1, 32*1024), pieceContent(2, 32*1024)}
	tr := testTorrent(t, "out.bin", pieces)
	fake := &fakePeer{t: t, pieces: pieces}
	addr := fake.listen()

	d, err := runDownload(t, tr, []string{addr}, "")
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	defer d.Close()

	if d.DoneCount() != int64(len(pieces)) {
		t.Fatalf("done = %d, want %d", d.DoneCount(), len(pieces))
	}
	if got := readOutput(t, tr, d.cfg.StoreDir); !bytes.Equal(got, bytes.Join(pieces, nil)) {
		t.Fatal("downloaded file content mismatch")
	}
	if fake.totalServed() == 0 {
		t.Fatal("fake peer never served a block")
	}
}

func TestCorruptPieceIsRedownloaded(t *testing.T) {
	pieces := [][]byte{pieceContent(0, 32*1024), pieceContent(1, 32*1024), pieceContent(2, 32*1024), pieceContent(3, 32*1024)}
	tr := testTorrent(t, "out.bin", pieces)

	good := &fakePeer{t: t, pieces: pieces}
	bad := &fakePeer{t: t, pieces: pieces, corrupt: true}
	addrs := []string{bad.listen(), good.listen()}

	d, err := runDownload(t, tr, addrs, "")
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	defer d.Close()

	if d.CorruptPieces() < 1 {
		t.Fatalf("corrupt counter = %d, want >= 1 (the bad peer must be provoked)", d.CorruptPieces())
	}
	// The order is not deterministic, but the bad peer must have
	// served at least one block that was then rejected.
	if bad.totalServed() == 0 {
		t.Fatal("bad peer never served; the rejection path was not exercised")
	}
	// Whatever the bad peer touched, the final file must be right.
	if got := readOutput(t, tr, d.cfg.StoreDir); !bytes.Equal(got, bytes.Join(pieces, nil)) {
		t.Fatalf("file corrupted despite hash rejection: got %d bytes", len(got))
	}
	// And every piece must have been served cleanly at least once.
	for i := range pieces {
		if good.servedCount(int64(i)) == 0 {
			t.Fatalf("piece %d never served by the good peer", i)
		}
	}
}

// TestClientRetriesStalledBlocks makes sure a peer that goes silent
// does not kill the download: the worker retries the blocks, gives up
// on the peer, and the piece is recovered elsewhere.
func TestStalledPeerIsRetried(t *testing.T) {
	pieces := [][]byte{pieceContent(0, 32*1024), pieceContent(1, 32*1024)}
	tr := testTorrent(t, "out.bin", pieces)

	good := &fakePeer{t: t, pieces: pieces}
	stalled := &stalledPeer{t: t, pieces: pieces}
	addrs := []string{good.listen(), stalled.listen()}

	d, err := runDownload(t, tr, addrs, "")
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	defer d.Close()
	if d.DoneCount() != 2 {
		t.Fatalf("done = %d, want 2", d.DoneCount())
	}
}

// stalledPeer accepts the handshake and the bitfield, then never
// answers requests.
type stalledPeer struct {
	t      *testing.T
	pieces [][]byte
}

func (s *stalledPeer) listen() string {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	s.t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handle(c)
		}
	}()
	return ln.Addr().String()
}

func (s *stalledPeer) handle(c net.Conn) {
	defer c.Close()
	hs := make([]byte, 68)
	if _, err := io.ReadFull(c, hs); err != nil {
		return
	}
	resp := make([]byte, 68)
	resp[0] = 19
	copy(resp[1:20], []byte("BitTorrent protocol"))
	copy(resp[48:68], []byte("FAKESTALLED000000"))
	if _, err := c.Write(resp); err != nil {
		return
	}
	bf := make([]byte, (len(s.pieces)+7)/8)
	for i := range s.pieces {
		bf[i/8] |= 1 << (7 - i%8)
	}
	msgs := [][]byte{msgBytes(peer.MsgBitfield, bf)}
	for _, m := range msgs {
		if _, err := c.Write(m); err != nil {
			return
		}
	}
	time.Sleep(10 * time.Second) // never reply
}

func msgBytes(id byte, payload []byte) []byte {
	b := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(b, uint32(1+len(payload)))
	b[4] = id
	copy(b[5:], payload)
	return b
}

func TestMaxPiecesLimit(t *testing.T) {
	pieces := [][]byte{pieceContent(0, 32*1024), pieceContent(1, 32*1024), pieceContent(2, 32*1024)}
	tr := testTorrent(t, "out.bin", pieces)
	fake := &fakePeer{t: t, pieces: pieces}
	addr := fake.listen()

	cfg := DefaultConfig()
	cfg.StoreDir = t.TempDir()
	cfg.MaxPieces = 2
	cfg.InfoHash = tr.InfoHash
	cfg.PeerID = [20]byte{}
	copy(cfg.PeerID[:], "TESTCLIENT00000001")
	d, err := New(tr, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer d.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Run(ctx, []string{addr}); err != nil {
		t.Fatalf("download failed: %v", err)
	}

	if d.DoneCount() != 2 {
		t.Fatalf("done = %d, want 2 (limited run)", d.DoneCount())
	}
	if fake.servedCount(2) != 0 {
		t.Fatalf("piece 2 was requested despite the limit")
	}
}

func TestResumeStatePersistsAndSkips(t *testing.T) {
	pieces := [][]byte{pieceContent(0, 32*1024), pieceContent(1, 32*1024), pieceContent(2, 32*1024)}
	tr := testTorrent(t, "out.bin", pieces)
	fake := &fakePeer{t: t, pieces: pieces}
	addr := fake.listen()

	resumePath := filepath.Join(t.TempDir(), "state.json")

	// First run completes fully; the state file must exist and list
	// every piece.
	d1, err := runDownload(t, tr, []string{addr}, resumePath)
	if err != nil {
		t.Fatalf("first download: %v", err)
	}
	_ = d1.Close()
	st, err := os.Stat(resumePath)
	if err != nil {
		t.Fatalf("resume file missing: %v", err)
	}
	if st.Size() == 0 {
		t.Fatal("empty resume file")
	}
	if _, err := loadResume(resumePath, tr); err != nil {
		t.Fatalf("resume file unreadable: %v", err)
	}

	// A second download restores the state and must not request
	// anything: every piece is already verified.
	before := fake.totalServed()
	d2, err := runDownload(t, tr, []string{addr}, resumePath)
	if err != nil {
		t.Fatalf("second download: %v", err)
	}
	if d2.DoneCount() != 3 {
		t.Fatalf("resumed done = %d, want 3", d2.DoneCount())
	}
	if fake.totalServed() != before {
		t.Fatalf("resumed run served blocks again (%d -> %d); resume did not skip", before, fake.totalServed())
	}
	_ = d2.Close()
}

func TestResumeRejectsWrongTorrent(t *testing.T) {
	tr := testTorrent(t, "a.bin", [][]byte{pieceContent(0, 1024)})
	resumePath := filepath.Join(t.TempDir(), "state.json")
	if err := saveResume(resumePath, tr, []int64{0}); err != nil {
		t.Fatalf("saveResume: %v", err)
	}
	other := testTorrent(t, "b.bin", [][]byte{pieceContent(1, 1024)})
	if _, err := loadResume(resumePath, other); err == nil {
		t.Fatal("resume accepted for the wrong torrent")
	}
}

func TestPiecePickerConcurrentClaims(t *testing.T) {
	const pieces = 64
	p := newPiecePicker(pieces, nil)
	seen := make([]bool, pieces)
	var mu sync.Mutex
	var wg sync.WaitGroup
	errors := make(chan error, pieces)

	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			bf := make([]byte, (pieces+7)/8)
			for i := range bf {
				bf[i] = 0xFF // everything available
			}
			for {
				idx, ok := p.Claim(wid, bf)
				if !ok {
					return
				}
				mu.Lock()
				if seen[idx] {
					mu.Unlock()
					errors <- fmt.Errorf("piece %d claimed twice", idx)
					return
				}
				seen[idx] = true
				mu.Unlock()
				p.Verify(idx)
			}
		}(w)
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	for i, got := range seen {
		if !got {
			t.Fatalf("piece %d never claimed", i)
		}
	}
}

func TestMarkHaveGrowsBitfield(t *testing.T) {
	bf := markHave(nil, 9, 10)
	if !peer.HasPiece(bf, 9) {
		t.Fatal("markHave did not set piece 9")
	}
	bf2 := markHave(bf, 3, 10)
	if !peer.HasPiece(bf2, 3) || !peer.HasPiece(bf2, 9) {
		t.Fatal("markHave lost a previously set piece")
	}
	if len(bf2) != (10+7)/8 {
		t.Fatalf("bitfield length = %d, want %d", len(bf2), (10+7)/8)
	}
}
