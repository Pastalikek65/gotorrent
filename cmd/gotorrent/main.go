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
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gotorrent/internal/download"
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
	case "download":
		return cmdDownload(args[1:])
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
  gotorrent download <file.torrent>     download the torrent into the output dir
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
	tiers := len(t.AnnounceList)
	if tiers == 0 && t.Announce != "" {
		tiers = 1
	}
	fmt.Printf("tracker tiers: %d\n", tiers)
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
	res, _, err := announcePeers(t, *numWant, *port)
	if err != nil {
		return err
	}
	if len(res.Response.Peers) == 0 {
		return fmt.Errorf("peers: tracker returned no peers")
	}

	fmt.Printf("tracker:       %s\n", res.URL)
	if res.Fallbacks > 0 {
		fmt.Printf("fallbacks:     %d tracker(s) failed first\n", res.Fallbacks)
	}
	fmt.Printf("info hash:     %s\n", hex.EncodeToString(t.InfoHash[:]))
	fmt.Printf("interval:      %ds\n", res.Response.Interval)
	fmt.Printf("seeders:       %d\n", res.Response.Complete)
	fmt.Printf("leechers:      %d\n", res.Response.Incomplete)
	fmt.Printf("peers:         %d\n", len(res.Response.Peers))
	for i, p := range res.Response.Peers {
		if i >= *maxPrint {
			fmt.Printf("  ... and %d more\n", len(res.Response.Peers)-i)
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
	res, _, err := announcePeers(t, *numWant, 6881)
	if err != nil {
		return err
	}
	if len(res.Response.Peers) == 0 {
		return fmt.Errorf("handshake: tracker returned no peers")
	}

	infoHash := t.InfoHash
	peerID := tracker.NewPeerID()
	attempts := 0
	for _, p := range res.Response.Peers {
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

// cmdDownload downloads a torrent. Ctrl-C cancels cleanly: verified
// pieces are persisted to a resume file and the output files are
// closed, so a re-run continues where it stopped.
func cmdDownload(args []string) error {
	fs := flag.NewFlagSet("download", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("o", ".", "output directory")
	limit := fs.Int64("limit", 0, "download only the first N pieces (0 = all); for quick validation runs")
	peers := fs.Int("peers", 30, "max concurrent peer connections")
	pipe := fs.Int("pipelining", 4, "block requests in flight per peer")
	numWant := fs.Int("numwant", 80, "peers to request from the tracker")
	resume := fs.Bool("resume", true, "persist and restore verified pieces")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("download: expected exactly one .torrent file")
	}

	t, err := loadTorrentFile(fs.Arg(0))
	if err != nil {
		return err
	}
	res, params, err := announcePeers(t, *numWant, 6881)
	if err != nil {
		return err
	}
	if len(res.Response.Peers) == 0 {
		return fmt.Errorf("download: tracker returned no peers")
	}
	addrs := make([]string, len(res.Response.Peers))
	for i, p := range res.Response.Peers {
		addrs[i] = p.String()
	}

	cfg := download.DefaultConfig()
	cfg.StoreDir = *dir
	cfg.MaxPeers = *peers
	cfg.Pipelining = *pipe
	cfg.MaxPieces = *limit
	cfg.InfoHash = t.InfoHash
	cfg.PeerID = tracker.NewPeerID()
	if *resume {
		cfg.ResumePath = filepath.Join(*dir, t.Info.Name+".gotorrent.json")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	d, err := download.New(t, cfg)
	if err != nil {
		return err
	}
	defer d.Close()
	printProgress(ctx, d)
	err = d.Run(ctx, addrs)

	if err == download.ErrInterrupted {
		// Tell the tracker we left before distributing the data.
		announceEvent(res, params, "stopped", totalLeft(t, d))
		fmt.Printf("\ninterrupted: %d/%d pieces verified and kept\n",
			d.DoneCount(), d.PieceCount())
		return nil
	}
	if err != nil {
		return err
	}
	if d.DoneCount() >= t.PieceCount() {
		// Every piece is on disk: the tracker can count us a seeder.
		announceEvent(res, params, "completed", 0)
	} else {
		// A limited run stopped short of a complete download.
		announceEvent(res, params, "stopped", totalLeft(t, d))
	}
	fmt.Printf("\ndone: %d/%d pieces (%.2f MiB) in %s\n",
		d.DoneCount(), t.PieceCount(),
		float64(d.DownloadedBytes())/(1<<20), dirOrDot(*dir))
	return nil
}

// totalLeft estimates the bytes still missing: total size minus the
// verified pieces currently on disk.
func totalLeft(t *torrentfile.Torrent, d *download.Downloader) int64 {
	got := int64(d.DoneCount()) * t.Info.PieceLength
	if got > t.TotalSize() {
		got = t.TotalSize()
	}
	return t.TotalSize() - got
}

// printProgress redraws a one-line progress report until ctx ends.
func printProgress(ctx context.Context, d *download.Downloader) {
	go func() {
		start := time.Now()
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				bytes := d.DownloadedBytes()
				elapsed := now.Sub(start)
				// Average over the whole run, and only once it has
				// lasted at least a second: a freshly completed
				// block must not spike the rate to absurd values.
				rate := "  --.-- MiB/s"
				if elapsed >= time.Second {
					rate = fmt.Sprintf("%6.2f MiB/s", float64(bytes)/(1<<20)/elapsed.Seconds())
				}
				done := d.DoneCount()
				total := d.PieceCount()
				pct := 0.0
				if total > 0 {
					pct = float64(done) * 100 / float64(total)
				}
				fmt.Printf("\r[%5.1f%%] %d/%d pieces  %6.2f MiB  %s  peers:%2d  corrupt:%d  ",
					pct, done, total, float64(bytes)/(1<<20), rate, d.ActivePeers(), d.CorruptPieces())
			}
		}
	}()
}

// dirOrDot names an output directory for humans.
func dirOrDot(dir string) string {
	if dir == "" {
		return "."
	}
	return dir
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

// announcePeers fetches a peer list across the torrent's tracker
// tiers (BEP 12): trackers inside a tier are tried in order and the
// next tier is only consulted when the whole previous one fails. The
// winning tracker and the announce parameters are returned so later
// announces (completed/stopped) can go straight back to it.
func announcePeers(t *torrentfile.Torrent, numWant, port int) (*tracker.AnnounceResponse, tracker.AnnounceParams, error) {
	tiers := trackerTiers(t)
	if len(tiers) == 0 {
		return nil, tracker.AnnounceParams{}, fmt.Errorf("torrent has no announce URL")
	}
	p := tracker.AnnounceParams{
		InfoHash: t.InfoHash,
		PeerID:   tracker.NewPeerID(),
		Port:     uint16(port),
		Left:     t.TotalSize(),
		Event:    "started",
		NumWant:  numWant,
		Compact:  true,
	}
	res, err := tracker.AnnounceFailover(context.Background(), tiers, p)
	if err != nil {
		return nil, tracker.AnnounceParams{}, err
	}
	return res, p, nil
}

// trackerTiers is the BEP 12 tiered tracker list, or a single layer
// with the plain announce URL when no announce-list is present.
func trackerTiers(t *torrentfile.Torrent) [][]string {
	if len(t.AnnounceList) > 0 {
		return t.AnnounceList
	}
	if t.Announce != "" {
		return [][]string{{t.Announce}}
	}
	return nil
}

// announceEvent reports an update (completed/stopped) back to the
// tracker that served us, reusing the announce parameters from the
// initial announce. Protocol politeness: never fatal.
func announceEvent(res *tracker.AnnounceResponse, p tracker.AnnounceParams, event string, left int64) {
	p.Event = event
	p.Left = left
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := tracker.Announce(ctx, res.URL, p); err != nil {
		fmt.Fprintf(os.Stderr, "tracker %s: %v\n", res.URL, err)
	}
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
