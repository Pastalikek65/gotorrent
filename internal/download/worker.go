package download

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"os"
	"time"

	"gotorrent/internal/peer"
)

// errCorruptPiece signals that a peer served data whose SHA-1 did not
// match the metainfo. The piece is released and the peer blacklisted
// for that piece.
var errCorruptPiece = errors.New("piece hash mismatch")

// runPeer is one worker unit of work: hold one peer connection, fetch
// as many pieces as it can serve, then return. A fresh connection
// means a fresh slate for corruption bookkeeping.
func (d *Downloader) runPeer(ctx context.Context, workerID int, addr string) {
	conn, err := peer.Dial(ctx, addr, d.cfg.InfoHash, d.cfg.PeerID)
	if err != nil {
		return
	}
	defer conn.Close()
	// A cancelled ctx (Ctrl-C, timeout) must not wait for a slow
	// peer: close the socket, and the blocked reads fail at once.
	stopCtx := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCtx()
	d.active.Add(1)
	defer d.active.Add(-1)

	d.picker.RejectReset(workerID)
	bitfield, unchoked := d.collectBitfield(ctx, conn, 2*time.Second)
	if err := conn.SendInterested(); err != nil {
		return
	}

	for {
		idx, ok := d.picker.Claim(workerID, bitfield)
		if !ok {
			return // nothing left for this peer
		}

		buf := make([]byte, d.t.PieceLengthAt(idx))
		if err := d.fetchPiece(ctx, conn, idx, &bitfield, buf, unchoked); err != nil {
			if errors.Is(err, errCorruptPiece) {
				// The peer served bad data: blacklist that piece
				// for this worker and have someone else retry it.
				d.corrupt.Add(1)
				d.picker.Reject(workerID, idx)
				continue
			}
			// Peer lost or could not finish: free the piece.
			d.picker.Release(idx)
			return
		}

		if err := d.stop.WritePiece(idx, buf); err != nil {
			d.picker.Release(idx)
			return
		}
		d.picker.Verify(idx)
		d.downloaded.Add(int64(len(buf)))
		_ = conn.SendHave(idx) // best effort, keep the swarm honest
	}
}

// collectBitfield listens to the peer for up to wait to learn which
// pieces it has. It stops early once the peer has told us both what
// it owns and that it unchokes us. Silent or slow peers are treated
// as seeders that choke us.
func (d *Downloader) collectBitfield(ctx context.Context, conn *peer.Conn, wait time.Duration) (bf []byte, unchoked bool) {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		dctx, cancel := context.WithDeadline(ctx, deadline)
		msg, err := conn.ReadMessage(dctx)
		cancel()
		if err != nil {
			break
		}
		switch msg.ID {
		case peer.MsgBitfield:
			bf = append(bf[:0], msg.Payload...)
		case peer.MsgHave:
			if idx, err := msg.HaveIndex(); err == nil {
				bf = markHave(bf, idx, d.t.PieceCount())
			}
		case peer.MsgUnchoke:
			unchoked = true
		}
		if unchoked && bf != nil {
			break // we know enough: pieces and permission
		}
	}
	return bf, unchoked
}

// fetchPiece assembles piece idx from the peer into buf, requesting
// blocks in order with up to Pipelining requests in flight. A peer
// that stalls gets a retry; corrupt data is never accepted and never
// reaches disk. On success the SHA-1 of buf equals the metainfo hash.
func (d *Downloader) fetchPiece(ctx context.Context, conn *peer.Conn, idx int64, bitfield *[]byte, buf []byte, unchoked bool) error {
	size := int64(len(buf))
	pieceCtx, cancel := context.WithTimeout(ctx, d.cfg.PieceTimeout)
	defer cancel()

	blockCount := (size + peer.BlockSize - 1) / peer.BlockSize
	got := make([]bool, blockCount)
	var outstanding int
	var blocksDone int
	var retries int
	choked := !unchoked // peers that did not unchoke us start choked

	for blocksDone < len(got) {
		if !choked && outstanding < d.cfg.Pipelining {
			// Top up in-flight block requests for the next
			// missing blocks, in order.
			for n := outstanding; n < d.cfg.Pipelining; n++ {
				block, ok := dstMissing(got)
				if !ok {
					break
				}
				begin := int64(block) * peer.BlockSize
				length := min(int64(peer.BlockSize), size-begin)
				if err := conn.SendPieceRequest(uint32(idx), uint32(begin), uint32(length)); err != nil {
					return err
				}
				outstanding++
			}
		}

		dctx, dcancel := context.WithTimeout(pieceCtx, d.cfg.BlockTimeout)
		msg, err := conn.ReadMessage(dctx)
		dcancel()
		if err != nil {
			retries++
			if isTimeout(err) && retries <= d.cfg.MaxRetries {
				outstanding = 0 // in-flight requests are gone: re-ask
				continue
			}
			return fmt.Errorf("peer stalled on piece %d: %w", idx, err)
		}

		switch msg.ID {
		case peer.MsgPiece:
			i, begin, data, err := msg.PieceBlock()
			if err != nil || i != uint32(idx) ||
				int64(begin)%peer.BlockSize != 0 ||
				int64(len(data)) > peer.BlockSize ||
				int64(begin)+int64(len(data)) > size {
				return fmt.Errorf("peer sent malformed block for piece %d: %w", idx, errCorruptPiece)
			}
			block := int(begin / peer.BlockSize)
			if !got[block] {
				copy(buf[int64(begin):int64(begin)+int64(len(data))], data)
				got[block] = true
				blocksDone++
				outstanding--
			}
		case peer.MsgChoke:
			choked = true
			outstanding = 0
		case peer.MsgUnchoke:
			choked = false
		case peer.MsgHave:
			if hi, err := msg.HaveIndex(); err == nil {
				*bitfield = markHave(*bitfield, hi, d.t.PieceCount())
			}
		case peer.MsgBitfield:
			*bitfield = msg.Payload
		}
	}

	sum := sha1.Sum(buf)
	want := d.t.Info.Pieces[idx*sha1.Size : (idx+1)*sha1.Size]
	if !bytes.Equal(sum[:], want) {
		return fmt.Errorf("piece %d: %w", idx, errCorruptPiece)
	}
	return nil
}

// dstMissing finds the lowest block index not yet received. This is
// the sequential order every client uses; it keeps writes monotonic
// and simplifies seek-heavy storage.
func dstMissing(got []bool) (int, bool) {
	for i, have := range got {
		if !have {
			return i, true
		}
	}
	return 0, false
}

// markHave sets piece idx in a bitfield, growing it when the peer
// reports a piece beyond the current field, and creating one for
// peers that never sent a bitfield at all.
func markHave(bf []byte, idx, count int64) []byte {
	if idx < 0 || idx >= count {
		return bf
	}
	if bf == nil {
		bf = make([]byte, (count+7)/8)
	} else if int64(len(bf)) <= idx/8 {
		bf = append(bf, make([]byte, idx/8+1-int64(len(bf)))...)
	}
	bf[idx/8] |= 1 << (7 - idx%8)
	return bf
}

func min(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// isTimeout reports whether err is a network read deadline exceeded.
func isTimeout(err error) bool {
	return errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
}
