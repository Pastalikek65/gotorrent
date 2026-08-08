package download

import (
	"encoding/json"
	"fmt"
	"os"

	"gotorrent/internal/torrentfile"
)

// resume is the on-disk state of a partially downloaded torrent.
type resume struct {
	Version  int     `json:"version"`
	Name     string  `json:"name"`
	InfoHash string  `json:"info_hash"`
	Pieces   []int64 `json:"pieces"`
}

const resumeVersion = 1

// saveResume writes the list of verified pieces next to the download
// so an interrupted run can pick up where it left off.
func saveResume(path string, t *torrentfile.Torrent, pieces []int64) error {
	r := resume{
		Version:  resumeVersion,
		Name:     t.Info.Name,
		InfoHash: fmt.Sprintf("%x", t.InfoHash),
		Pieces:   pieces,
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadResume reads a resume file, if present. A missing file is not
// an error, but a file describing a different torrent is rejected.
func loadResume(path string, t *torrentfile.Torrent) ([]int64, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var r resume
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("malformed resume file: %w", err)
	}
	if r.Name != t.Info.Name || r.InfoHash != fmt.Sprintf("%x", t.InfoHash) {
		return nil, fmt.Errorf("resume file is for a different torrent (%q)", r.Name)
	}
	return r.Pieces, nil
}
