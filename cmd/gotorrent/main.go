// Command gotorrent is a minimal BitTorrent client. This phase only
// implements metainfo inspection: parsing a .torrent file and printing
// its structure, including the all-important info_hash.
package main

import (
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"gotorrent/internal/peer"
	"gotorrent/internal/torrentfile"
	"gotorrent/internal/tracker"
)

const version = "0.1.0"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "gotorrent: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return fmt.Errorf("no command given")
	}
	switch args[0] {
	case "version":
		fmt.Println(version)
		return nil
	case "info":
		return cmdInfo(args[1:])
	case "peers":
		return cmdPeers(args[1:])
	case "handshake":
		return cmdHandshake(args[1:])
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		fmt.Fprintf(os.Stderr, "gotorrent: unknown command %q\n\n", args[0])
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Fprint(os.Stderr, `gotorrent - a BitTorrent client written from scratch in Go

Usage:
  gotorrent info <file.torrent>         print metainfo of a .torrent file
  gotorrent peers <file.torrent>        announce to the tracker and list peers
  gotorrent handshake <file.torrent>    probe peers until a handshake succeeds
  gotorrent version                     print the version
  gotorrent help                        show this help
`)
}

func cmdInfo(args []string) error {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	showFiles := fs.Bool("files", false, "list every file (multi-file torrents)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("info: expected exactly one .torrent file")
	}

	data, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	t, err := torrentfile.Parse(data)
	if err != nil {
		return err
	}

	announce := t.Announce
	if announce == "" && len(t.AnnounceList) > 0 {
		announce = t.AnnounceList[0][0]
	}

	fmt.Printf("name:          %s\n", t.Info.Name)
	fmt.Printf("info hash:     %s\n", hex.EncodeToString(t.InfoHash[:]))
	fmt.Printf("announce:      %s\n", orDash(announce))
	fmt.Printf("tracker tiers: %d\n", len(t.AnnounceList))
	fmt.Printf("size:          %s (%d bytes)\n", humanSize(t.TotalSize()), t.TotalSize())
	fmt.Printf("piece length:  %d bytes\n", t.Info.PieceLength)
	fmt.Printf("pieces:        %d (last piece %d bytes)\n", t.PieceCount(), t.PieceLengthAt(t.PieceCount()-1))
	mode := "single-file"
	if t.MultiFile() {
		mode = "multi-file"
	}
	fmt.Printf("mode:          %s\n", mode)
	if t.Info.Private {
		fmt.Println("private:       yes")
	}

	if *showFiles && t.MultiFile() {
		fmt.Println("files:")
		for _, f := range t.Info.Files {
			fmt.Printf("  %10d  %s\n", f.Length, strings.Join(f.Path, "/"))
		}
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// announceURL picks the tracker to talk to: the primary announce URL,
// or the first URL of the first tier when only announce-list exists.
func announceURL(t *torrentfile.Torrent) string {
	if t.Announce != "" {
		return t.Announce
	}
	if len(t.AnnounceList) > 0 && len(t.AnnounceList[0]) > 0 {
		return t.AnnounceList[0][0]
	}
	return ""
}

func cmdPeers(args []string) error {
	fs := flag.NewFlagSet("peers", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	port := fs.Int("port", 6881, "announced listening port")
	numWant := fs.Int("numwant", 50, "number of peers to request")
	maxPrint := fs.Int("print", 20, "how many peers to print")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("peers: expected exactly one .torrent file")
	}

	t, err := loadTorrentFile(fs.Arg(0))
	if err != nil {
		return err
	}
	url := announceURL(t)
	if url == "" {
		return fmt.Errorf("peers: torrent has no announce URL")
	}
	resp, err := tracker.Announce(context.Background(), url, tracker.AnnounceParams{
		InfoHash: t.InfoHash,
		PeerID:   tracker.NewPeerID(),
		Port:     uint16(*port),
		Left:     t.TotalSize(),
		Event:    "started",
		NumWant:  *numWant,
		Compact:  true,
	})
	if err != nil {
		return err
	}

	fmt.Printf("tracker:       %s\n", url)
	fmt.Printf("info hash:     %s\n", hex.EncodeToString(t.InfoHash[:]))
	fmt.Printf("interval:      %ds\n", resp.Interval)
	fmt.Printf("seeders:       %d\n", resp.Complete)
	fmt.Printf("leechers:      %d\n", resp.Incomplete)
	fmt.Printf("peers:         %d\n", len(resp.Peers))
	for i, p := range resp.Peers {
		if i >= *maxPrint {
			fmt.Printf("  ... and %d more\n", len(resp.Peers)-i)
			break
		}
		fmt.Printf("  %s\n", p.String())
	}
	return nil
}

// cmdHandshake probes peers from the tracker sequentially and shows
// the first successful handshake, along with the peer's piece
// availability. Dead peers are expected in P2P swarms (NAT, offline),
// so per-peer failures are informative, not fatal.
func cmdHandshake(args []string) error {
	fs := flag.NewFlagSet("handshake", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	timeout := fs.Duration("timeout", 8*time.Second, "per-peer dial+handshake timeout")
	numWant := fs.Int("numwant", 50, "peers to request from the tracker")
	maxTries := fs.Int("maxtries", 30, "peer attempts before giving up")
	probe := fs.Duration("probe", 5*time.Second, "how long to collect bitfield/have after handshake")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("handshake: expected exactly one .torrent file")
	}

	t, err := loadTorrentFile(fs.Arg(0))
	if err != nil {
		return err
	}
	resp, err := announcePeers(t, *numWant)
	if err != nil {
		return err
	}
	if len(resp.Peers) == 0 {
		return fmt.Errorf("handshake: tracker returned no peers")
	}

	infoHash := t.InfoHash
	peerID := tracker.NewPeerID()
	attempts := 0
	for _, p := range resp.Peers {
		if attempts >= *maxTries {
			break
		}
		attempts++

		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		c, err := peer.Dial(ctx, p.String(), infoHash, peerID)
		cancel()
		if err != nil {
			fmt.Printf("✗ %-21s %v\n", p, err)
			continue
		}

		pieces := probePeer(c, t.PieceCount(), *probe)
		fmt.Printf("✓ %s handshake ok, peer id: %s\n", p, quotePeerID(c.PeerID))
		fmt.Printf("  pieces:       %d/%d available\n", pieces, t.PieceCount())
		c.Close()
		return nil
	}
	return fmt.Errorf("handshake: no compatible peer in %d attempts (offline/NAT peers are common)", attempts)
}

// probePeer listens for bitfield/have messages until the probe window
// elapses and returns how many distinct pieces the peer advertised.
func probePeer(c *peer.Conn, pieceCount int64, probe time.Duration) int64 {
	if pieceCount == 0 {
		return 0
	}
	seen := make([]byte, (pieceCount+7)/8)
	ctx, cancel := context.WithTimeout(context.Background(), probe)
	defer cancel()
	for {
		m, err := c.ReadMessage(ctx)
		if err != nil {
			return peer.CountPieces(seen, pieceCount)
		}
		switch m.ID {
		case peer.MsgBitfield:
			for i := 0; i < len(seen) && i < len(m.Payload); i++ {
				seen[i] |= m.Payload[i]
			}
		case peer.MsgHave:
			if idx, err := m.HaveIndex(); err == nil && idx < pieceCount {
				seen[idx/8] |= 1 << (7 - idx%8)
			}
		}
	}
}

// quotePeerID renders a peer's 20-byte id readably: the raw string
// when it is printable, hex otherwise.
func quotePeerID(id [20]byte) string {
	quoted := fmt.Sprintf("%q", id[:])
	return quoted
}

// loadTorrentFile reads and parses a .torrent file.
func loadTorrentFile(path string) (*torrentfile.Torrent, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return torrentfile.Parse(data)
}

// announcePeers fetches a peer list from the torrent's primary tracker.
func announcePeers(t *torrentfile.Torrent, numWant int) (*tracker.Response, error) {
	url := announceURL(t)
	if url == "" {
		return nil, fmt.Errorf("torrent has no announce URL")
	}
	return tracker.Announce(context.Background(), url, tracker.AnnounceParams{
		InfoHash: t.InfoHash,
		PeerID:   tracker.NewPeerID(),
		Port:     6881,
		Left:     t.TotalSize(),
		Event:    "started",
		NumWant:  numWant,
		Compact:  true,
	})
}

// humanSize formats a byte count for humans.
func humanSize(n int64) string {
	const (
		kib = 1 << 10
		mib = 1 << 20
		gib = 1 << 30
	)
	switch {
	case n >= gib:
		return fmt.Sprintf("%.2f GiB", float64(n)/gib)
	case n >= mib:
		return fmt.Sprintf("%.2f MiB", float64(n)/mib)
	case n >= kib:
		return fmt.Sprintf("%.2f KiB", float64(n)/kib)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
