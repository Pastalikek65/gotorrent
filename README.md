# GoTorrent

A BitTorrent client written from scratch in Go — no external dependencies.
It parses `.torrent` metainfo, talks to HTTP trackers, shakes hands with
peers over the wire protocol, and downloads files piece by piece,
verifying every SHA-1 piece hash against the metainfo.

> **Status — Phase 4 of 5 (complete):**
> metainfo parsing (1), HTTP tracker announce (2), peer wire protocol (3),
> and piece download with SHA-1 verification, a worker pool, and resume
> support (4) are implemented and tested against the live Debian swarm.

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

### Download pieces from live peers

```
$ gotorrent download -o /tmp/debian -limit 8 -resume testdata/debian-13.6.0-amd64-netinst.iso.torrent
[  0.2%] 7/3020 pieces    1.75 MiB    0.00 MiB/s  peers: 1  corrupt:0
[  0.2%] 8/3020 pieces    2.00 MiB    0.00 MiB/s  peers: 1  corrupt:0
done: 8/3020 pieces (2.00 MiB) in /tmp/debian
```

* Blocks of 16 KiB are pipelined per peer, every piece is SHA-1
  verified, and a piece that fails (or a silent peer) is rejected and
  re-requested from others — 0 corrupt in the run above.
* `-limit N` stops after N verified pieces (use it to fetch a small
  subset of a large file).
* Press `Ctrl-C`: the client shuts down cleanly and keeps every
  verified piece in `$dir/$name.gotorrent.json`; the next run skips
  what is already on disk and resumes.

### Handshake with live peers

```
$ gotorrent handshake -timeout 6s -maxtries 40 testdata/debian-13.6.0-amd64-netinst.iso.torrent
✓ 96.126.110.37:6903 handshake ok, peer id: "-lt0D80-\xed\xa9\xfd\x80q[r˿\x88Ύ"
  pieces:       3020/3020 available
```

Peers are pulled from the tracker, then probed one by one until the
first compatible one accepts our 68-byte handshake (peers offline or
behind NAT are skipped, not counted as failures).

## Usage

```console
$ go build -o gotorrent ./cmd/gotorrent
$ ./gotorrent info somefile.torrent
$ ./gotorrent info somefile.torrent -files   # multi-file mode: list files
$ ./gotorrent peers somefile.torrent -numwant 20
$ ./gotorrent handshake somefile.torrent     # flags must precede the file
$ ./gotorrent download -o out/ -limit 5 -peers 30 somefile.torrent
#   -o dir         output directory (default ".")
#   -limit N       download at most N verified pieces, then stop
#   -peers N       concurrent peer connections (default 30)
#   -pipelining N  in-flight block requests per peer (default 4)
#   -numwant N     peers requested from the tracker (default 80)
#   -resume        save/load state on interruption (default on)
```

## Protocol support

| BEP | Feature | Status |
|-----|---------|--------|
| BEP 3 | metainfo parsing, info_hash, HTTP announce, compact peers | ✅ |
| BEP 3 | peer wire protocol: handshake, choke/unchoke, interested, have, bitfield, request, piece, cancel | ✅ |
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