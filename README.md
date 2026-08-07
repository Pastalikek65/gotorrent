# GoTorrent

A BitTorrent client written from scratch in Go — no external dependencies.
It parses `.torrent` metainfo, talks to HTTP trackers, shakes hands with
peers over the wire protocol, and downloads files piece by piece,
verifying every SHA-1 piece hash against the metainfo.

> **Status — Phase 1 of 5 (in progress):**
> bencode parsing + `.torrent` metainfo parsing implemented and tested.

## What works today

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

`info hash` is the SHA-1 over the original bencoded `info` dict bytes
(BEP 3), cross-checked against an independent Python bencode
implementation (`python3-bencode`) — identical result
`481b6e3617be4c88f96cb25e47c9d8272130071e`.

## Usage

```console
$ go build -o gotorrent ./cmd/gotorrent
$ ./gotorrent info somefile.torrent
$ ./gotorrent info somefile.torrent -files   # multi-file mode: list files
```

## Why this project

Binary protocol parsing, P2P networking, and Go concurrency all come
together in one small binary. Full rationale in
[README.tr.md](README.tr.md).

## License

MIT. Use it only with legal, freely distributable content (your own files,
public domain, open-source software).