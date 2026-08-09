package download

import (
	"sync"

	"gotorrent/internal/peer"
)

// piecePicker hands out pieces to workers. Claimed pieces are
// exclusive: no two workers ask for the same piece, so a download
// never wastes bandwidth on duplicates. Pieces known to be bad for a
// particular worker can be rejected at claim time.
type piecePicker struct {
	mu sync.Mutex
	// wake notifies workers waiting for a piece to become claimable
	// after a Reject/Release/Verify changes the picker state.
	wake *sync.Cond

	// over indexes 0..count-1
	total    int64
	claimed  []bool // in flight or verified
	verified []bool // verified by sha1 and written to disk
	next     int64  // next piece to try, scans forward and wraps

	reject map[int][]int64 // per worker id: pieces that failed verification
}

// newPiecePicker builds a picker over count pieces. alreadyDone marks
// pieces restored from a resume file: they are verified from the
// start and never claimed again.
func newPiecePicker(count int64, alreadyDone []int64) *piecePicker {
	p := &piecePicker{total: count, claimed: make([]bool, count), verified: make([]bool, count), reject: make(map[int][]int64)}
	p.wake = sync.NewCond(&p.mu)
	for _, i := range alreadyDone {
		if i >= 0 && i < count {
			p.claimed[i] = true
			p.verified[i] = true
		}
	}
	return p
}

// Downloader gets the number of verified pieces.
func (p *piecePicker) doneCount() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var n int64
	for _, v := range p.verified {
		if v {
			n++
		}
	}
	return n
}

// allDone reports whether every piece is verified.
func (p *piecePicker) allDone() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, v := range p.verified {
		if !v {
			return false
		}
	}
	return true
}

// Claim hands out the next unclaimed piece available in bitfield, or
// false when every piece a worker could take is already claimed. The
// scan restarts at 0 after wrapping so peers that join late can still
// find work.
//
// A worker that finds nothing immediately available does not bail out:
// another worker may still hold a piece in flight that it will later
// Reject or Release, making it claimable again. We wait for that event
// instead of returning, so a piece freed by a corrupt peer is never
// stranded after the last worker that could take it has already gone.
func (p *piecePicker) Claim(workerID int, bitfield []byte) (int64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		for i := int64(0); i < p.total; i++ {
			idx := (p.next + i) % p.total
			if p.claimed[idx] || p.verified[idx] {
				continue
			}
			if workerID >= 0 && bitfield != nil && !peer.HasPiece(bitfield, idx) {
				continue
			}
			if p.isRejected(workerID, idx) {
				continue
			}
			p.next = idx + 1
			p.claimed[idx] = true
			return idx, true
		}
		if !p.hasInFlight() {
			return 0, false // no work now and none coming
		}
		p.wake.Wait()
	}
}

// hasInFlight reports whether any piece is claimed but not yet
// verified, i.e. some worker may still Reject or Release it.
func (p *piecePicker) hasInFlight() bool {
	for i := range p.claimed {
		if p.claimed[i] && !p.verified[i] {
			return true
		}
	}
	return false
}

// Reject marks a piece as untouchable for one worker after it served
// corrupt data. The piece stays claimable for every other worker.
func (p *piecePicker) Reject(workerID int, index int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reject[workerID] = append(p.reject[workerID], index)
	p.claimed[index] = false
	p.wake.Broadcast()
}

// RejectReset clears the reject list for a worker, for example when
// it opens a fresh connection to a different peer.
func (p *piecePicker) RejectReset(workerID int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.reject, workerID)
}

func (p *piecePicker) isRejected(workerID int, index int64) bool {
	for _, i := range p.reject[workerID] {
		if i == index {
			return true
		}
	}
	return false
}

// Release returns a claimed piece so another worker can take it.
// Used when a worker drops an in-flight piece without verifying it.
func (p *piecePicker) Release(index int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.claimed[index] = false
	p.wake.Broadcast()
}

// Verify marks a piece as complete and unclaimable forever. It may be
// called at most once per piece.
func (p *piecePicker) Verify(index int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.claimed[index] = true
	p.verified[index] = true
	p.wake.Broadcast()
}

// Done collects the verified piece indices.
func (p *piecePicker) Done() []int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int64
	for i, v := range p.verified {
		if v {
			out = append(out, int64(i))
		}
	}
	return out
}
