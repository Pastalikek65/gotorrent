// Command gotorrent is a minimal BitTorrent client. This phase only
// implements metainfo inspection: parsing a .torrent file and printing
// its structure, including the all-important info_hash.
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strings"

	"gotorrent/internal/torrentfile"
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
  gotorrent info <file.torrent>   print metainfo of a .torrent file
  gotorrent version               print the version
  gotorrent help                  show this help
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
