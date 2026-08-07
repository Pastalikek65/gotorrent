// Package torrentfile parses .torrent metainfo files (BEP 3) into a
// typed representation: tracker URL, file list, piece layout, and the
// info_hash used to identify the torrent on the network.
//
// The info_hash is the SHA-1 over the original bencoded info dict
// bytes, as defined by BEP 3. It is computed from the parser's byte
// span, never from a re-encoded copy, so whitespace, key order and any
// other byte-level details of the source file are automatically
// preserved.
package torrentfile

import (
	"crypto/sha1"
	"errors"
	"fmt"

	"gotorrent/internal/bencode"
)

// HashSize is the length of one SHA-1 piece hash in bytes.
const HashSize = 20

// File describes a single file in a torrent. In multi-file mode each
// file belongs flat to the top-level directory named by Info.Name.
type File struct {
	// Length is the file size in bytes.
	Length int64
	// Path is the file's path relative to the top-level directory,
	// split into components.
	Path []string
	// Offset is this file's start offset inside the download's
	// concatenated piece stream. Piece n covers a slice of that
	// stream, so mapping a piece to disk needs these offsets.
	Offset int64
}

// Info is the parsed structure of the info dict.
type Info struct {
	// Name is the single file name (single-file mode) or the top
	// directory name (multi-file mode).
	Name string
	// PieceLength is the nominal size of a piece in bytes. The last
	// piece is usually shorter.
	PieceLength int64
	// Pieces holds every piece hash concatenated: exactly
	// PieceCount()*HashSize bytes.
	Pieces []byte

	// Length is set in single-file mode, and zero otherwise.
	Length int64
	// Files is set in multi-file mode, with offsets computed.
	Files []File

	// Private marks the torrent as private (BEP 27): peers must be
	// obtained only from the tracker, DHT must be disabled.
	Private bool
}

// Torrent is the parsed root of a .torrent file.
type Torrent struct {
	// Announce is the primary tracker announce URL. May be empty if
	// the file only ships an announce-list.
	Announce string
	// AnnounceList holds the ranked tier of tracker URLs from the
	// optional announce-list key, when present.
	AnnounceList [][]string
	// Comment is the free-form comment from the file, when present.
	Comment string
	// CreatedBy names the application that produced the file.
	CreatedBy string

	Info     Info
	InfoHash [sha1.Size]byte

	source []byte
}

// Parse decodes a complete .torrent file and validates its structure.
func Parse(data []byte) (*Torrent, error) {
	raw, err := bencode.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("torrentfile: %w", err)
	}
	if raw.Kind != bencode.KindDict {
		return nil, errors.New("torrentfile: root element is not a dictionary")
	}

	t := &Torrent{
		Comment:      raw.GetString("comment"),
		CreatedBy:    raw.GetString("created by"),
		Announce:     raw.GetString("announce"),
		AnnounceList: parseAnnounceList(raw),
		source:       data,
	}

	infoVal, ok := raw.GetDict("info")
	if !ok {
		return nil, errors.New("torrentfile: missing or non-dictionary 'info' key")
	}
	if err := parseInfo(&t.Info, infoVal); err != nil {
		return nil, err
	}
	// info_hash is the SHA-1 of the original bencoded info dict bytes
	// (BEP 3). The span recorded by the parser guarantees byte-exact
	// fidelity, including key order.
	sum := sha1.Sum(data[infoVal.Begin:infoVal.End])
	copy(t.InfoHash[:], sum[:])
	return t, nil
}

// parseAnnounceList extracts the ranked list of tracker tiers from the
// optional announce-list key, ignoring malformed entries.
func parseAnnounceList(root bencode.Value) [][]string {
	tiers, ok := root.GetList("announce-list")
	if !ok {
		return nil
	}
	var out [][]string
	for _, tier := range tiers {
		if tier.Kind != bencode.KindList {
			continue
		}
		var urls []string
		for _, u := range tier.List {
			if u.Kind == bencode.KindString {
				urls = append(urls, string(u.Str))
			}
		}
		if len(urls) > 0 {
			out = append(out, urls)
		}
	}
	return out
}

func parseInfo(info *Info, v bencode.Value) error {
	info.Name = v.GetString("name")
	if info.Name == "" {
		return errors.New("torrentfile: info dict has empty 'name'")
	}
	info.PieceLength = v.GetInt("piece length")
	if info.PieceLength <= 0 {
		return fmt.Errorf("torrentfile: invalid 'piece length' %d", info.PieceLength)
	}
	info.Private = v.GetInt("private") == 1

	pieces, ok := v.Get("pieces")
	if !ok || pieces.Kind != bencode.KindString {
		return errors.New("torrentfile: missing or non-string 'pieces' key")
	}
	info.Pieces = pieces.Str
	if len(info.Pieces)%HashSize != 0 {
		return fmt.Errorf("torrentfile: 'pieces' length %d is not a multiple of %d", len(info.Pieces), HashSize)
	}

	if hasKey(v, "length") {
		info.Length = v.GetInt("length")
		if info.Length < 0 {
			return fmt.Errorf("torrentfile: negative 'length' %d", info.Length)
		}
		return nil
	}
	return parseFiles(info, v)
}

// hasKey reports whether a dict contains the key, regardless of the
// value's type.
func hasKey(v bencode.Value, key string) bool {
	_, ok := v.Get(key)
	return ok
}

// parseFiles reads the multi-file layout and computes each file's
// stream offset.
func parseFiles(t *Info, v bencode.Value) error {
	fileVals, ok := v.GetList("files")
	if !ok {
		return errors.New("torrentfile: info dict has neither 'length' nor 'files'")
	}
	var offset int64
	for _, fv := range fileVals {
		if fv.Kind != bencode.KindDict {
			return errors.New("torrentfile: file entry is not a dictionary")
		}
		length := fv.GetInt("length")
		if length < 0 {
			return fmt.Errorf("torrentfile: file has negative length %d", length)
		}
		pathVals, ok := fv.GetList("path")
		if !ok || len(pathVals) == 0 {
			return errors.New("torrentfile: file entry has empty 'path'")
		}
		path := make([]string, 0, len(pathVals))
		for _, p := range pathVals {
			if p.Kind != bencode.KindString {
				return errors.New("torrentfile: path component is not a string")
			}
			path = append(path, string(p.Str))
		}
		t.Files = append(t.Files, File{Length: length, Path: path, Offset: offset})
		offset += length
	}
	if len(t.Files) == 0 {
		return errors.New("torrentfile: 'files' list is empty")
	}
	return nil
}

// PieceCount returns the number of pieces in the torrent.
func (t *Torrent) PieceCount() int64 {
	return int64(len(t.Info.Pieces) / HashSize)
}

// PieceLengthAt returns the size in bytes of piece index, which is
// PieceLength for every piece except the last.
func (t *Torrent) PieceLengthAt(index int64) int64 {
	if index < 0 || index >= t.PieceCount() {
		return 0
	}
	last := t.TotalSize() - int64(index)*t.Info.PieceLength
	if last > t.Info.PieceLength {
		return t.Info.PieceLength
	}
	return last
}

// TotalSize returns the full byte length of the download, computed as
// the sum of file lengths, so it stays correct when the last piece is
// partial.
func (t *Torrent) TotalSize() int64 {
	if t.MultiFile() {
		var total int64
		for _, f := range t.Info.Files {
			total += f.Length
		}
		return total
	}
	return t.Info.Length
}

// PieceOffset returns the byte offset of the first byte of piece
// index inside the download's concatenated byte stream.
func (t *Torrent) PieceOffset(index int64) int64 {
	return int64(index) * t.Info.PieceLength
}

// MultiFile reports whether the torrent is in multi-file mode.
func (t *Torrent) MultiFile() bool {
	return len(t.Info.Files) > 0
}
