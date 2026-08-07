# GoTorrent

A BitTorrent client written from scratch in Go — no external dependencies.
It parses `.torrent` metainfo, talks to HTTP trackers, shakes hands with
peers over the wire protocol, and downloads files piece by piece,
verifying every SHA-1 piece hash against the metainfo.

> **Status — Phase 2 of 5 (in progress):**
> bencode + metainfo parsing (phase 1) and HTTP tracker announce with
> compact peer lists (phase 2) are implemented and tested.

## What works today

### Inspect a torrent

```
$ gotorrent info testdata/debian-13.6.0-amd64-netinst.iso.torrent
name:          debian-13.6.0-amd64-netinst.iso
info hash:     481b6e3617be4c88f96cb25e47c9d8272130071e
announce:      http://bttracker.debian.org:6969/announce
size:          755.00 MiB (791674880 bytes)
piece length:  262144 bytes
pieces:        3020 (last piece 262144 bytes)
mode:          single-file
```

### Announce to a live tracker

```
$ gotorrent peers testdata/debian-13.6.0-amd64-netinst.iso.torrent
tracker:       http://bttracker.debian.org:6969/announce
info hash:     481b6e3617be4c88f96cb25e47c9d8272130071e
interval:      900s
peers:         50
  92.116.121.22:51413
  78.192.44.26:51413
  185.148.0.172:54853
  ... and 47 more
```

The `info hash` is the SHA-1 over the original bencoded `info` dict bytes
(BEP 3), cross-checked against an independent Python bencode
implementation (`python3-bencode`) with an identical result.

## Usage

```console
$ go build -o gotorrent ./cmd/gotorrent
$ ./gotorrent info somefile.torrent
$ ./gotorrent info somefile.torrent -files   # multi-file mode: list files
$ ./gotorrent peers somefile.torrent -numwant 20
```

## Protocol support

| BEP | Feature | Status |
|-----|---------|--------|
| BEP 3 | metainfo parsing, info_hash, HTTP announce, compact peers | ✅ |
| BEP 15 | UDP tracker | ⬜ planned |
| BEP 5 | DHT | ⬜ planned |
| BEP 9 | magnet links | ⬜ planned |
| BEP 27 | private torrents | ✅ info flag parsed |

## Why this project

Binary protocol parsing, P2P networking, and Go concurrency all come
together in one small binary. Full rationale in
[README.tr.md](README.tr.md).

## License

MIT. Use it only with legal, freely distributable content (your own files,
public domain, open-source software).