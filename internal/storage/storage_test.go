package storage

import (
	"bytes"
	"crypto/sha1"
	"os"
	"path/filepath"
	"testing"

	"gotorrent/internal/torrentfile"
)

// makeSingle builds a single-file torrent of n pieces at pieceSize.
func makeSingle(t *testing.T, name string, pieceSize, size int64, data []byte) *torrentfile.Torrent {
	t.Helper()
	count := int64((size + pieceSize - 1) / pieceSize)
	pieces := make([]byte, 0, count*sha1.Size)
	for i := int64(0); i < count; i++ {
		off := i * pieceSize
		end := off + pieceSize
		if end > size {
			end = size
		}
		sum := sha1.Sum(data[off:end])
		pieces = append(pieces, sum[:]...)
	}
	return &torrentfile.Torrent{
		Info: torrentfile.Info{
			Name:        name,
			PieceLength: pieceSize,
			Length:      size,
			Pieces:      pieces,
		},
	}
}

// makeMulti builds a multi-file torrent spread over three files with
// irregular lengths so piece boundaries fall inside files.
func makeMulti(t *testing.T, name string, pieceSize int64, files []torrentfile.File, data []byte) *torrentfile.Torrent {
	t.Helper()
	var size int64
	for i := range files {
		files[i].Offset = size
		size += files[i].Length
	}
	count := int64((size + pieceSize - 1) / pieceSize)
	pieces := make([]byte, 0, count*sha1.Size)
	for i := int64(0); i < count; i++ {
		off := i * pieceSize
		end := off + pieceSize
		if end > size {
			end = size
		}
		sum := sha1.Sum(data[off:end])
		pieces = append(pieces, sum[:]...)
	}
	return &torrentfile.Torrent{
		Info: torrentfile.Info{
			Name:        name,
			PieceLength: pieceSize,
			Files:       files,
			Pieces:      pieces,
		},
	}
}

// writePieces feeds every piece to the store and returns the stream
// content that was written, for comparison.
func writePieces(t *testing.T, s *Store, tr *torrentfile.Torrent, data []byte) {
	t.Helper()
	for i := int64(0); i < tr.PieceCount(); i++ {
		off := tr.PieceOffset(i)
		end := off + tr.PieceLengthAt(i)
		if err := s.WritePiece(i, data[off:end]); err != nil {
			t.Fatalf("WritePiece(%d): %v", i, err)
		}
	}
}

func readAll(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

func TestSingleFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("storage-single-"), 4096) // 56 KiB
	tr := makeSingle(t, "single.bin", 16*1024, int64(len(data)), data)
	s, err := Open(dir, tr)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	writePieces(t, s, tr, data)
	if got := readAll(t, filepath.Join(dir, "single.bin")); !bytes.Equal(got, data) {
		t.Fatalf("file content mismatch: got %d bytes, want %d", len(got), len(data))
	}
}

func TestMultiFileBoundaries(t *testing.T) {
	dir := t.TempDir()
	pieceSize := int64(32 * 1024)
	data := bytes.Repeat([]byte("storage-multi-"), 15*1024) // 122 KiB, bu top: 115 KiB
	files := []torrentfile.File{
		{Length: 37 * 1024, Path: []string{"a.bin"}},
		{Length: 50 * 1024, Path: []string{"sub", "b.bin"}}, // boundary inside piece 1
		{Length: 28 * 1024, Path: []string{"c.bin"}},
	}
	tr := makeMulti(t, "top", pieceSize, files, data)
	s, err := Open(dir, tr)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	writePieces(t, s, tr, data)
	base := filepath.Join(dir, "top")
	if got := readAll(t, filepath.Join(base, "a.bin")); !bytes.Equal(got, data[:37*1024]) {
		t.Fatal("a.bin mismatch")
	}
	if got := readAll(t, filepath.Join(base, "sub", "b.bin")); !bytes.Equal(got, data[37*1024:87*1024]) {
		t.Fatal("sub/b.bin mismatch")
	}
	if got := readAll(t, filepath.Join(base, "c.bin")); !bytes.Equal(got, data[87*1024:115*1024]) {
		want := data[87*1024 : 115*1024]
		for i := 0; i < len(got) && i < len(want); i++ {
			if got[i] != want[i] {
				t.Fatalf("c.bin mismatch at byte %d: got %02x want %02x (len got=%d want=%d)",
					i, got[i], want[i], len(got), len(want))
			}
		}
		t.Fatalf("c.bin length mismatch: got %d want %d", len(got), len(want))
	}
}

func TestWritePieceSizeMismatch(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("x"), 33*1024)
	tr := makeSingle(t, "m.bin", 16*1024, int64(len(data)), data)
	s, err := Open(dir, tr)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if err := s.WritePiece(0, data[:15*1024]); err == nil {
		t.Fatal("expected size mismatch error")
	}
}

func TestSparseFileIsPreallocated(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte{7}, 20*1024)
	tr := makeSingle(t, "sp.bin", 16*1024, int64(len(data)), data)
	s, err := Open(dir, tr)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	fi, err := os.Stat(filepath.Join(dir, "sp.bin"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Size() != int64(len(data)) {
		t.Fatalf("preallocated size = %d, want %d", fi.Size(), len(data))
	}
	// Writing only the last piece must not disturb the earlier bytes.
	last := tr.PieceCount() - 1
	off := tr.PieceOffset(last)
	if err := s.WritePiece(last, data[off:]); err != nil {
		t.Fatalf("WritePiece(last): %v", err)
	}
	got := readAll(t, filepath.Join(dir, "sp.bin"))
	if !bytes.Equal(got[:off], make([]byte, off)) {
		t.Fatal("sparse region was not left zero")
	}
	if !bytes.Equal(got[off:], data[off:]) {
		t.Fatal("last piece mismatch")
	}
}
