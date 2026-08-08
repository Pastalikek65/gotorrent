// Package download drives the actual transfer: a pool of workers
// each holding one peer connection, a central piece picker, SHA-1
// verification before anything touches disk, and a resume state that
// survives crashes and Ctrl-C.
//
// Nothing is written to disk before a piece's SHA-1 hash matches the
// metainfo. Corrupt blocks are never silently accepted: the piece is
// rejected, the offending peer is blacklisted for that piece, and the
// piece is re-requested from other workers.
package download

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"gotorrent/internal/storage"
	"gotorrent/internal/torrentfile"
)

// ErrInterrupted is returned by Run when the download stopped early
// (context cancelled or signal), not because of a protocol error.
// Everything verified up to that point stays on disk.
var ErrInterrupted = errors.New("download interrupted")

// Config tunes one download.
type Config struct {
	// InfoHash and PeerID identify us to peers.
	InfoHash [20]byte
	PeerID   [20]byte

	// StoreDir is where output files are created.
	StoreDir string
	// ResumePath is where verified piece indices are persisted.
	// Empty disables resume.
	ResumePath string

	// MaxPieces limits the download to the first N pieces only.
	// Zero downloads everything. Useful for validation runs
	// against real swarms without pulling the whole file.
	MaxPieces int64

	// MaxPeers caps concurrent peer connections. A higher value
	// pulls in more seeds but costs memory and connection time.
	MaxPeers int

	// Pipelining is how many block requests may be in flight to one
	// peer at a time (BEP 3 allows 1+; ~4 saturates typical seeds).
	Pipelining int

	// BlockTimeout bounds one read from a peer. A peer that stays
	// silent past it is suspected of being slow or dead.
	BlockTimeout time.Duration
	// PieceTimeout bounds the whole fetch of one piece from one
	// peer, retries included.
	PieceTimeout time.Duration
	// MaxRetries is how many times a stuck piece is re-requested
	// from the same peer before the peer is dropped.
	MaxRetries int
}

// DefaultConfig returns sensible values for a home connection.
func DefaultConfig() Config {
	return Config{
		MaxPeers:     30,
		Pipelining:   4,
		BlockTimeout: 15 * time.Second,
		PieceTimeout: 3 * time.Minute,
		MaxRetries:   4,
	}
}

// Downloader is one torrent download in progress.
type Downloader struct {
	t    *torrentfile.Torrent
	cfg  Config
	stop *storage.Store

	picker *piecePicker
	peers  chan string

	// statistics
	downloaded atomic.Int64 // verified bytes written to disk
	corrupt    atomic.Int64 // pieces rejected after hash mismatch
	active     atomic.Int64 // peers currently connected
}

// New prepares a download for the torrent t without touching the
// network.
func New(t *torrentfile.Torrent, cfg Config) (*Downloader, error) {
	if cfg.MaxPeers <= 0 {
		cfg.MaxPeers = DefaultConfig().MaxPeers
	}
	if cfg.Pipelining <= 0 {
		cfg.Pipelining = 1
	}
	if cfg.BlockTimeout <= 0 {
		cfg.BlockTimeout = DefaultConfig().BlockTimeout
	}
	if cfg.PieceTimeout <= 0 {
		cfg.PieceTimeout = DefaultConfig().PieceTimeout
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = DefaultConfig().MaxRetries
	}
	store, err := storage.Open(cfg.StoreDir, t)
	if err != nil {
		return nil, err
	}
	return &Downloader{t: t, cfg: cfg, stop: store}, nil
}

// Run downloads every piece from the given peer addresses. It returns
// nil once all pieces are verified and written; ErrInterrupted when
// ctx is cancelled before completion. Peer addresses are tried one at
// a time; broken peers are replaced from the list.
func (d *Downloader) Run(ctx context.Context, addrs []string) error {
	done, err := loadResume(d.cfg.ResumePath, d.t)
	if err != nil {
		return fmt.Errorf("download: resume: %w", err)
	}
	count := d.t.PieceCount()
	if d.cfg.MaxPieces > 0 && d.cfg.MaxPieces < count {
		count = d.cfg.MaxPieces
	}
	d.picker = newPiecePicker(count, done)

	workers := len(addrs)
	if workers > d.cfg.MaxPeers {
		workers = d.cfg.MaxPeers
	}
	d.peers = make(chan string, len(addrs))
	for _, a := range addrs {
		d.peers <- a
	}
	close(d.peers)

	var wg sync.WaitGroup
	for id := 0; id < workers; id++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for addr := range d.peers {
				d.runPeer(ctx, id, addr)
				if d.picker.allDone() || ctx.Err() != nil {
					return
				}
			}
		}(id)
	}
	wg.Wait()

	if !d.picker.allDone() {
		// Everything verified so far is already on disk; make sure
		// the resume file reflects it before reporting the failure.
		d.saveState()
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		return errors.New("download: no peer could serve the remaining pieces")
	}
	d.saveState()
	return nil
}

// DoneCount is the number of verified pieces so far.
func (d *Downloader) DoneCount() int64 { return d.picker.doneCount() }

// PieceCount is the total number of pieces.
func (d *Downloader) PieceCount() int64 { return d.t.PieceCount() }

// DownloadedBytes is the number of verified bytes on disk.
func (d *Downloader) DownloadedBytes() int64 { return d.downloaded.Load() }

// CorruptPieces counts pieces that failed SHA-1 verification.
func (d *Downloader) CorruptPieces() int64 { return d.corrupt.Load() }

// ActivePeers counts peers currently connected.
func (d *Downloader) ActivePeers() int64 { return d.active.Load() }

// Close releases the output files. The download is unusable after.
func (d *Downloader) Close() error {
	d.saveState()
	return d.stop.Close()
}

// saveState persists verified pieces unless resume is disabled.
func (d *Downloader) saveState() {
	if d.cfg.ResumePath == "" || d.picker == nil {
		return
	}
	if err := saveResume(d.cfg.ResumePath, d.t, d.picker.Done()); err != nil {
		// best effort: a failed save must not abort a good download
		return
	}
}
