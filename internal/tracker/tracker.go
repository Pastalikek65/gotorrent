// Package tracker implements the BitTorrent HTTP tracker protocol
// (BEP 3, announce section). A client announces its presence and
// progress to the tracker's announce URL, and receives back a list of
// peers to connect to, either in compact form (6 bytes per peer:
// 4-byte IP + 2-byte port) or as a list of dictionaries.
package tracker

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"gotorrent/internal/bencode"
)

// CompactPeerSize is the wire size of one compact peer entry.
const CompactPeerSize = 6

// Peer is a remote participant announced by the tracker.
type Peer struct {
	IP   net.IP
	Port uint16
}

// String renders the peer as "ip:port".
func (p Peer) String() string {
	return net.JoinHostPort(p.IP.String(), fmt.Sprint(p.Port))
}

// NewPeerID returns a fresh 20-byte client identifier in the common
// Azureus-style layout: "-GT0100-" plus 12 random alphanumerics.
func NewPeerID() [20]byte {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	var id [20]byte
	copy(id[:], "-GT0100-")
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand failing is unrecoverable; a time-based fallback
		// keeps announcers usable on exotic platforms.
		for i := range buf {
			buf[i] = byte(time.Now().UnixNano() >> (i * 3) & 0xFF)
		}
	}
	for i := range buf {
		id[7+i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return id
}

// AnnounceParams carries the query parameters of one announce request
// (BEP 3). Zero values are simply omitted.
type AnnounceParams struct {
	// InfoHash identifies the torrent (raw 20 bytes).
	InfoHash [20]byte
	// PeerID is the client's self-chosen 20-byte identifier.
	PeerID [20]byte
	// Port is the client's listening port.
	Port uint16
	// Uploaded and Downloaded are cumulative byte counters.
	Uploaded, Downloaded int64
	// Left is the number of bytes the client still has to download.
	Left int64
	// Event is one of "started", "stopped", "completed", or "".
	Event string
	// NumWant caps the requested peer count. <= 0 means omit the
	// parameter and let the tracker decide.
	NumWant int
	// Compact requests the compact peer encoding (6 bytes/peer).
	// Trackers may reply compact regardless; both formats are
	// accepted on the way in.
	Compact bool
}

// Response is a parsed tracker reply.
type Response struct {
	// FailureReason is set when the tracker refuses the announce.
	FailureReason string
	// Interval is the suggested re-announce interval in seconds.
	Interval int
	// Complete and Incomplete are the tracker's count of seeders
	// and leechers, when reported.
	Complete, Incomplete int
	// Peers is the announced peer list.
	Peers []Peer
}

// AnnounceResponse pairs a tracker reply with the URL that produced
// it, so callers can re-announce events to the working tracker.
type AnnounceResponse struct {
	// URL is the tracker that served this response.
	URL string
	// Fallbacks is how many tracker URLs failed before this one
	// answered (0 when the very first URL succeeded).
	Fallbacks int
	// Response is the decoded tracker reply.
	Response *Response
}

// ErrFailure wraps a tracker-provided failure reason.
type ErrFailure struct{ Reason string }

func (e *ErrFailure) Error() string { return "tracker: " + e.Reason }

// AnnounceFailover announces across a BEP 12 tiered tracker list.
// Trackers inside a tier are tried in order; a tier is only skipped
// once every URL in it fails. The first usable response wins. When no
// tiers are given, URL is returned unmodified — letting callers feed
// either a plain announce or announce-list-driven torrents through
// the same code path.
func AnnounceFailover(ctx context.Context, tiers [][]string, p AnnounceParams) (*AnnounceResponse, error) {
	if len(tiers) == 0 {
		return nil, fmt.Errorf("tracker: empty tracker list")
	}
	var errs []error
	var fallbacks int
	for _, tier := range tiers {
		for _, u := range tier {
			resp, err := Announce(ctx, u, p)
			if err == nil {
				return &AnnounceResponse{URL: u, Fallbacks: fallbacks, Response: resp}, nil
			}
			errs = append(errs, err)
			fallbacks++
		}
	}
	return nil, fmt.Errorf("tracker: all %d tracker(s) failed: %w", len(errs), errors.Join(errs...))
}

// Announce performs one HTTP announce against the tracker at
// announceURL and parses the bencoded response. The request is bounded
// by ctx, and every network operation carries its own timeout.
func Announce(ctx context.Context, announceURL string, p AnnounceParams) (*Response, error) {
	u, err := url.Parse(announceURL)
	if err != nil {
		return nil, fmt.Errorf("tracker: invalid announce URL: %w", err)
	}
	q := u.Query()
	q.Set("info_hash", string(p.InfoHash[:]))
	q.Set("peer_id", string(p.PeerID[:]))
	q.Set("port", fmt.Sprint(p.Port))
	if p.Uploaded > 0 {
		q.Set("uploaded", fmt.Sprint(p.Uploaded))
	}
	if p.Downloaded > 0 {
		q.Set("downloaded", fmt.Sprint(p.Downloaded))
	}
	q.Set("left", fmt.Sprint(p.Left))
	if p.Event != "" {
		q.Set("event", p.Event)
	}
	if p.NumWant > 0 {
		q.Set("numwant", fmt.Sprint(p.NumWant))
	}
	if p.Compact {
		q.Set("compact", "1")
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("tracker: build request: %w", err)
	}
	req.Header.Set("User-Agent", "gotorrent/0.1.0")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tracker: announce %s: %w", u.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tracker: announce %s: HTTP %d", u.Host, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("tracker: read response: %w", err)
	}
	return parseResponse(body)
}

// parseResponse decodes a bencoded tracker reply. The peers key may be
// a compact binary string or a list of dictionaries; both are handled.
func parseResponse(body []byte) (*Response, error) {
	raw, err := bencode.Decode(body)
	if err != nil {
		return nil, fmt.Errorf("tracker: malformed response: %w", err)
	}
	if raw.Kind != bencode.KindDict {
		return nil, fmt.Errorf("tracker: response root is not a dictionary")
	}

	resp := &Response{
		FailureReason: raw.GetString("failure reason"),
		Interval:      int(raw.GetInt("interval")),
		Complete:      int(raw.GetInt("complete")),
		Incomplete:    int(raw.GetInt("incomplete")),
	}
	if resp.FailureReason != "" {
		return nil, &ErrFailure{Reason: resp.FailureReason}
	}
	if resp.Interval == 0 {
		resp.Interval = int(raw.GetInt("min interval"))
	}

	peers, ok := raw.Get("peers")
	if !ok {
		// Trackers may report zero peers by omitting the key.
		return resp, nil
	}
	switch peers.Kind {
	case bencode.KindString:
		resp.Peers, err = parseCompactPeers(peers.Str)
	case bencode.KindList:
		resp.Peers, err = parsePeerDicts(peers.List)
	default:
		err = fmt.Errorf("tracker: 'peers' has unexpected type")
	}
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// parseCompactPeers decodes the compact peer encoding: a string of
// 6-byte records (4-byte big-endian IPv4 + 2-byte big-endian port).
func parseCompactPeers(data []byte) ([]Peer, error) {
	if len(data)%CompactPeerSize != 0 {
		return nil, fmt.Errorf("tracker: compact peer list length %d is not a multiple of %d", len(data), CompactPeerSize)
	}
	peers := make([]Peer, 0, len(data)/CompactPeerSize)
	for off := 0; off < len(data); off += CompactPeerSize {
		ip := net.IP(data[off : off+4])
		port := binary.BigEndian.Uint16(data[off+4 : off+6])
		peers = append(peers, Peer{IP: ip, Port: port})
	}
	return peers, nil
}

// parsePeerDicts decodes the non-compact peer encoding: a list of
// dictionaries with "ip" (string) and "port" (int) keys.
func parsePeerDicts(items []bencode.Value) ([]Peer, error) {
	peers := make([]Peer, 0, len(items))
	for _, item := range items {
		if item.Kind != bencode.KindDict {
			return nil, fmt.Errorf("tracker: peer entry is not a dictionary")
		}
		ip := net.ParseIP(item.GetString("ip"))
		if ip == nil {
			return nil, fmt.Errorf("tracker: peer entry has invalid 'ip'")
		}
		port := item.GetInt("port")
		if port < 0 || port > 65535 {
			return nil, fmt.Errorf("tracker: peer entry has invalid 'port' %d", port)
		}
		peers = append(peers, Peer{IP: ip, Port: uint16(port)})
	}
	return peers, nil
}
