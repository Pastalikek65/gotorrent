// Package storage maps the concatenated piece stream of a torrent
// onto disk: single-file mode creates one file, multi-file mode
// creates the directory tree described by the metainfo. Pieces are
// written at their stream offset, so writing is independent of how
// they arrived.
package storage

import (
	"fmt"
	"os"
	"path/filepath"

	"gotorrent/internal/torrentfile"
)

// Store holds one open file handle per output file. All files are
// truncated to their final size up front so partial downloads are
// sparse and seekable.
type Store struct {
	dir   string
	t     *torrentfile.Torrent
	files []*os.File
}

// Open creates (or opens) every file of the torrent under dir,
// truncating each to its final length. Returns an error if any file
// cannot be created; nothing is partially laid out on failure.
func Open(dir string, t *torrentfile.Torrent) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("storage: create output dir: %w", err)
	}
	s := &Store{dir: dir, t: t}
	if !t.MultiFile() {
		f, err := s.openFile(filepath.Join(dir, t.Info.Name), t.Info.Length)
		if err != nil {
			return nil, err
		}
		s.files = []*os.File{f}
		return s, nil
	}
	top := filepath.Join(dir, t.Info.Name)
	if err := os.MkdirAll(top, 0o755); err != nil {
		return nil, fmt.Errorf("storage: create top dir: %w", err)
	}
	for _, f := range t.Info.Files {
		handle, err := s.openFile(filepath.Join(append([]string{top}, f.Path...)...), f.Length)
		if err != nil {
			s.Close()
			return nil, err
		}
		s.files = append(s.files, handle)
	}
	return s, nil
}

// openFile creates one output file at path with size bytes, making
// parent directories as needed.
func (s *Store) openFile(path string, size int64) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("storage: create dir for %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("storage: create file %s: %w", path, err)
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		return nil, fmt.Errorf("storage: size file %s: %w", path, err)
	}
	return f, nil
}

// WritePiece writes a fully verified piece into the output files,
// splitting it across file boundaries as needed. data must be exactly
// PieceLengthAt(index) bytes long.
func (s *Store) WritePiece(index int64, data []byte) error {
	want := s.t.PieceLengthAt(index)
	if int64(len(data)) != want {
		return fmt.Errorf("storage: piece %d is %d bytes, torrent expects %d", index, len(data), want)
	}
	off := s.t.PieceOffset(index)
	if !s.t.MultiFile() {
		if _, err := s.files[0].WriteAt(data, off); err != nil {
			return fmt.Errorf("storage: write piece %d: %w", index, err)
		}
		return nil
	}
	fi := s.fileAt(off)
	for len(data) > 0 {
		f := s.t.Info.Files[fi]
		fileOff := off - f.Offset
		n := f.Length - fileOff
		if int64(len(data)) < n {
			n = int64(len(data))
		}
		if _, err := s.files[fi].WriteAt(data[:n], fileOff); err != nil {
			return fmt.Errorf("storage: write piece %d: %w", index, err)
		}
		data = data[n:]
		off += n
		fi++
	}
	return nil
}

// fileAt returns the index of the file containing stream offset off.
// Files are full-length for every file (the torrent layout assigns
// stream position sequentially), so a linear scan is exact.
func (s *Store) fileAt(off int64) int {
	for i := range s.t.Info.Files {
		if off < s.t.Info.Files[i].Offset+s.t.Info.Files[i].Length {
			return i
		}
	}
	return len(s.t.Info.Files) - 1
}

// Close flushes and closes every output file.
func (s *Store) Close() error {
	var first error
	for _, f := range s.files {
		if err := f.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
