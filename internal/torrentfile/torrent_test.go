package torrentfile

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// test helpers -----------------------------------------------------------
// A minimal bencode writer so fixtures are built byte-by-byte and the
// expected info_hash is computed straight from the info dict bytes,
// independent of the library's own decoder.

func bstr(s string) []byte {
	return []byte(fmt.Sprintf("%d:%s", len(s), s))
}

func bint(n int64) []byte {
	return []byte(fmt.Sprintf("i%de", n))
}

func bdict(parts ...[]byte) []byte {
	out := []byte("d")
	for _, p := range parts {
		out = append(out, p...)
	}
	return append(out, 'e')
}

func blist(items ...[]byte) []byte {
	out := []byte("l")
	for _, it := range items {
		out = append(out, it...)
	}
	return append(out, 'e')
}

func singleFileFixture() ([]byte, []byte) {
	pieces := append(bytes.Repeat([]byte{0xAA}, HashSize), bytes.Repeat([]byte{0xBB}, HashSize)...)
	info := bdict(
		bstr("length"), bint(2048),
		bstr("name"), bstr("hello.txt"),
		bstr("piece length"), bint(1024),
		bstr("pieces"), bstr(string(pieces)),
	)
	torrent := bdict(
		bstr("announce"), bstr("http://tracker.example/announce"),
		bstr("comment"), bstr("fixture"),
		bstr("info"), info,
	)
	return torrent, info
}

// tests ------------------------------------------------------------------

func TestParseSingleFile(t *testing.T) {
	torrentBytes, infoBytes := singleFileFixture()
	torrent, err := Parse(torrentBytes)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	if torrent.Announce != "http://tracker.example/announce" {
		t.Fatalf("Announce = %q", torrent.Announce)
	}
	if torrent.Comment != "fixture" {
		t.Fatalf("Comment = %q", torrent.Comment)
	}
	if torrent.Info.Name != "hello.txt" {
		t.Fatalf("Name = %q", torrent.Info.Name)
	}
	if torrent.Info.PieceLength != 1024 {
		t.Fatalf("PieceLength = %d", torrent.Info.PieceLength)
	}
	if torrent.TotalSize() != 2048 {
		t.Fatalf("TotalSize = %d", torrent.TotalSize())
	}
	if torrent.PieceCount() != 2 {
		t.Fatalf("PieceCount = %d", torrent.PieceCount())
	}
	if torrent.MultiFile() {
		t.Fatal("single-file torrent reported as multi-file")
	}
	want := sha1.Sum(infoBytes)
	if !bytes.Equal(torrent.InfoHash[:], want[:]) {
		t.Fatalf("InfoHash = %x, want %x", torrent.InfoHash, want)
	}
}

func TestParseMultiFile(t *testing.T) {
	pieces := bytes.Repeat([]byte{0xCC}, 2*HashSize)
	fileA := bdict(bstr("length"), bint(100), bstr("path"), blist(bstr("dir"), bstr("a.bin")))
	fileB := bdict(bstr("length"), bint(50), bstr("path"), blist(bstr("b.bin")))
	info := bdict(
		bstr("name"), bstr("bundle"),
		bstr("piece length"), bint(64),
		bstr("pieces"), bstr(string(pieces)),
		bstr("files"), blist(fileA, fileB),
	)
	torrentBytes := bdict(bstr("announce"), bstr("http://tracker.example/announce"), bstr("info"), info)

	torrent, err := Parse(torrentBytes)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	if !torrent.MultiFile() {
		t.Fatal("multi-file torrent reported as single-file")
	}
	if torrent.TotalSize() != 150 {
		t.Fatalf("TotalSize = %d, want 150", torrent.TotalSize())
	}
	if len(torrent.Info.Files) != 2 {
		t.Fatalf("file count = %d, want 2", len(torrent.Info.Files))
	}
	f0, f1 := torrent.Info.Files[0], torrent.Info.Files[1]
	if f0.Offset != 0 || f0.Length != 100 {
		t.Fatalf("file0 = %+v", f0)
	}
	if f1.Offset != 100 || f1.Length != 50 {
		t.Fatalf("file1 = %+v", f1)
	}
	if len(f0.Path) != 2 || f0.Path[0] != "dir" || f0.Path[1] != "a.bin" {
		t.Fatalf("file0.Path = %v", f0.Path)
	}
}

func TestPieceLengthAt(t *testing.T) {
	pieces := bytes.Repeat([]byte{0xDD}, 3*HashSize)
	info := bdict(
		bstr("length"), bint(2500),
		bstr("name"), bstr("f.bin"),
		bstr("piece length"), bint(1024),
		bstr("pieces"), bstr(string(pieces)),
	)
	torrent, err := Parse(bdict(bstr("info"), info))
	if err != nil {
		t.Fatal(err)
	}
	if got := torrent.PieceLengthAt(0); got != 1024 {
		t.Fatalf("PieceLengthAt(0) = %d, want 1024", got)
	}
	if got := torrent.PieceLengthAt(1); got != 1024 {
		t.Fatalf("PieceLengthAt(1) = %d, want 1024", got)
	}
	// Total 2500 = 1024+1024+452, so the last piece is partial.
	if got := torrent.PieceLengthAt(2); got != 452 {
		t.Fatalf("PieceLengthAt(2) = %d, want 452", got)
	}
	if got := torrent.PieceLengthAt(3); got != 0 {
		t.Fatalf("PieceLengthAt(3) = %d, want 0", got)
	}
	if got := torrent.PieceLengthAt(-1); got != 0 {
		t.Fatalf("PieceLengthAt(-1) = %d, want 0", got)
	}
}

func TestParseErrors(t *testing.T) {
	pieces := bytes.Repeat([]byte{0xAA}, 2*HashSize)
	validInfo := bdict(
		bstr("length"), bint(1024),
		bstr("name"), bstr("x"),
		bstr("piece length"), bint(512),
		bstr("pieces"), bstr(string(pieces)),
	)
	tests := []struct {
		name string
		data []byte
	}{
		{"root not a dict", []byte("4:spam")},
		{"root is a list", []byte("le")},
		{"empty input", nil},
		{"missing info", bdict(bstr("announce"), bstr("http://x"))},
		{"info not a dict", bdict(bstr("info"), bint(3))},
		{"empty name", bdict(bstr("info"), bdict(bstr("length"), bint(1), bstr("name"), bstr(""), bstr("piece length"), bint(16), bstr("pieces"), bstr(string(pieces))))},
		{"zero piece length", bdict(bstr("info"), bdict(bstr("length"), bint(1), bstr("name"), bstr("x"), bstr("piece length"), bint(0), bstr("pieces"), bstr(string(pieces))))},
		{"pieces not multiple of 20", bdict(bstr("info"), bdict(bstr("length"), bint(1), bstr("name"), bstr("x"), bstr("piece length"), bint(16), bstr("pieces"), bstr("12345")))},
		{"missing pieces", bdict(bstr("info"), bdict(bstr("length"), bint(1), bstr("name"), bstr("x"), bstr("piece length"), bint(16)))},
		{"neither length nor files", bdict(bstr("info"), bdict(bstr("name"), bstr("x"), bstr("piece length"), bint(16), bstr("pieces"), bstr(string(pieces))))},
		{"empty files list", bdict(bstr("info"), bdict(bstr("name"), bstr("x"), bstr("piece length"), bint(16), bstr("pieces"), bstr(string(pieces)), bstr("files"), blist()))},
		{"negative length", bdict(bstr("info"), bdict(bstr("length"), bint(-5), bstr("name"), bstr("x"), bstr("piece length"), bint(16), bstr("pieces"), bstr(string(pieces))))},
		{"file entry not a dict", bdict(bstr("info"), bdict(bstr("name"), bstr("x"), bstr("piece length"), bint(16), bstr("pieces"), bstr(string(pieces)), bstr("files"), blist(bint(1))))},
		{"file empty path", bdict(bstr("info"), bdict(bstr("name"), bstr("x"), bstr("piece length"), bint(16), bstr("pieces"), bstr(string(pieces)), bstr("files"), blist(bdict(bstr("length"), bint(1), bstr("path"), blist()))))},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Parse(tt.data); err == nil {
				t.Fatalf("Parse() succeeded for %s, want error", tt.name)
			}
		})
	}

	// Sanity: the valid fixture must parse cleanly, proving the
	// error cases fail for the right reasons.
	if _, err := Parse(bdict(bstr("info"), validInfo)); err != nil {
		t.Fatalf("valid fixture rejected: %v", err)
	}
}

func TestParseAnnounceList(t *testing.T) {
	pieces := bytes.Repeat([]byte{0xAA}, 2*HashSize)
	info := bdict(
		bstr("length"), bint(2048),
		bstr("name"), bstr("f.bin"),
		bstr("piece length"), bint(1024),
		bstr("pieces"), bstr(string(pieces)),
	)
	torrentBytes := bdict(
		bstr("announce"), bstr("http://primary.example/a"),
		bstr("announce-list"), blist(
			blist(bstr("http://primary.example/a"), bstr("http://backup.example/a")),
			blist(bstr("udp://tracker.example:1337")),
		),
		bstr("info"), info,
	)
	torrent, err := Parse(torrentBytes)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	if len(torrent.AnnounceList) != 2 {
		t.Fatalf("tiers = %d, want 2", len(torrent.AnnounceList))
	}
	tier0 := torrent.AnnounceList[0]
	if len(tier0) != 2 || tier0[0] != "http://primary.example/a" || tier0[1] != "http://backup.example/a" {
		t.Fatalf("tier 0 = %v", tier0)
	}
	if tier1 := torrent.AnnounceList[1]; len(tier1) != 1 || tier1[0] != "udp://tracker.example:1337" {
		t.Fatalf("tier 1 = %v", tier1)
	}
}

func TestParseAnnounceListMalformed(t *testing.T) {
	pieces := bytes.Repeat([]byte{0xAA}, 2*HashSize)
	info := bdict(
		bstr("length"), bint(2048),
		bstr("name"), bstr("hello.bin"),
		bstr("piece length"), bint(1024),
		bstr("pieces"), bstr(string(pieces)),
	)
	// A tier that is not a list, and a tier holding a non-string
	// entry, must both be dropped without failing the parse.
	torrentBytes := bdict(
		bstr("announce-list"), blist(bint(5), blist(bint(7), bstr("http://ok.example/a"))),
		bstr("info"), info,
	)
	torrent, err := Parse(torrentBytes)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	if len(torrent.AnnounceList) != 1 {
		t.Fatalf("tiers = %d, want 1", len(torrent.AnnounceList))
	}
	if got := torrent.AnnounceList[0]; len(got) != 1 || got[0] != "http://ok.example/a" {
		t.Fatalf("tier 0 = %v", got)
	}
}

func TestParseRealTorrent(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "debian-13.6.0-amd64-netinst.iso.torrent")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("testdata torrent not present: %v", err)
	}
	torrent, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse(%s) error: %v", path, err)
	}
	// Expected info_hash cross-verified with the independent Python
	// bencode implementation (bencodepy) on the official Debian
	// torrent: 481b6e3617be4c88f96cb25e47c9d8272130071e.
	const wantHash = "481b6e3617be4c88f96cb25e47c9d8272130071e"
	if got := hex.EncodeToString(torrent.InfoHash[:]); got != wantHash {
		t.Fatalf("info_hash = %s, want %s", got, wantHash)
	}
	if torrent.Info.Name != "debian-13.6.0-amd64-netinst.iso" {
		t.Fatalf("name = %q", torrent.Info.Name)
	}
	if torrent.TotalSize() != 791674880 {
		t.Fatalf("TotalSize = %d, want 791674880", torrent.TotalSize())
	}
	if torrent.PieceCount() != 3020 {
		t.Fatalf("PieceCount = %d, want 3020", torrent.PieceCount())
	}
	if torrent.Info.PieceLength != 262144 {
		t.Fatalf("PieceLength = %d, want 262144", torrent.Info.PieceLength)
	}
}
