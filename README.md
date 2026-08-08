# GoTorrent

A BitTorrent client written from scratch in Go — no external dependencies.
It parses `.torrent` metainfo, talks to HTTP trackers, shakes hands with
peers over the wire protocol, and downloads files piece by piece,
verifying every SHA-1 piece hash against the metainfo.

> **Status — Phase 5 of 5 (complete):**
> metainfo parsing (1), HTTP tracker announce (2), peer wire protocol (3),
> piece download with SHA-1 verification, a worker pool and resume (4),
> and multi-tracker failover + tracker events (5) are implemented and
> tested against the live Debian swarm.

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
[  0.1%] 2/3020 pieces    0.50 MiB    0.04 MiB/s  peers: 4  corrupt:0
[  0.1%] 6/3020 pieces    1.50 MiB    0.05 MiB/s  peers: 1  corrupt:0
[  0.2%] 8/3020 pieces    2.00 MiB    0.06 MiB/s  peers: 1  corrupt:0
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

### Failover across multiple trackers (BEP 12)

Torrents may declare ranked tracker tiers via `announce-list`. Trackers
inside a tier are tried in order; the next tier is only consulted once
the whole previous one fails — the first usable response wins:

```
$ gotorrent peers -numwant 8 testdata/debian-multitracker.torrent
tracker:       http://bttracker.debian.org:6969/announce
fallbacks:     2 tracker(s) failed first
interval:      900s
peers:         50
```

(The first two URLs in this test torrent are `127.0.0.1:1` and
`:2` — refused connections — so the client visibly lands on the third.)
The same logic feeds the `download` command: it announces to the
surviving tracker and reports `event=completed` back once every piece
is verified, or `event=stopped` on `Ctrl-C` and partial runs.

### Handshake with live peers

```
$ gotorrent handshake -timeout 6s -maxtries 40 testdata/debian-13.6.0-amd64-netinst.iso.torrent
✓ 96.126.110.37:6903 handshake ok, peer id: "-lt0D80-\xed\xa9\xfd\x80q[r˿\x88Ύ"
  pieces:       3020/3020 available
```

Peers are pulled from the tracker, then probed one by one until the
first compatible one accepts our 68-byte handshake (peers offline or
behind NAT are skipped, not counted as failures).

## Project at a glance

| Metric | Value |
|--------|-------|
| Language / deps | Go, standard library only |
| Binary size | ~8.2 MB (static, single file) |
| Source | ~4 300 lines across 6 packages |
| Tests | 100 runnable tests, all green |
| Covered | bencode, metainfo, tracker, wire protocol, storage, download |
| Verified live | 8 pieces (2 MiB) of a 755 MiB Debian ISO, SHA-1 matched |

## A protocol bug caught live

The first live download attempt failed 89 out of 89 pieces: every
assembly produced a SHA-1 mismatch. Diagnostics against a real seeder
showed why — the `piece` message is *not* the `request` triple:

```
request:  index(4) | begin(4) | length(4)     (12-byte header)
piece:    index(4) | begin(4) | data          (8-byte header, NO length)
```

The parser was slicing the payload from offset 12, so block data began
12 bytes into the real data + everything shifted; every hash failed.
This kind of assumption survives unit tests (a fake peer encoding the
same wrong format "agrees"), which is exactly why the swarm verify step
matters. After the fix, a probe against a real Debian seeder fetched
piece 0 and matched the expected hash byte-for-byte
(`a6813911bda3a3efe16ec3b1065f7f20d401b88c`), and the live download
finished with `corrupt: 0`.

## Known limitations (deliberate scope)

| Area | Choice | Why |
|------|--------|-----|
| DHT (BEP 5) | ⬜ out of scope | Tracker-based discovery covers public swarms; DHT adds a big state machine for marginal gain |
| Magnet links (BEP 9) | ⬜ out of scope | `.torrent` parsing is the core; a magnet handler would add metadata-exchange complexity |
| UDP trackers (BEP 15) | ⬜ out of scope | Keep it to the HTTP announce path; the code is small and testable |

The feature set is deliberately bounded so the project stays a readable
proof of the key ideas (bencode → metainfo → announce → wire protocol →
verified download → resume) rather than a race to support every BEP.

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
| BEP 3 | piece download: SHA-1 verification, reject-and-requeue of corrupt pieces | ✅ |
| BEP 3 | announce events (started/completed/stopped) | ✅ |
| BEP 12 | multi-tracker failover (announce-list tiers) | ✅ |
| BEP 15 | UDP tracker | ⬜ out of scope (see limitations) |
| BEP 5 | DHT | ⬜ out of scope (see limitations) |
| BEP 9 | magnet links | ⬜ out of scope (see limitations) |
| BEP 27 | private torrents | ✅ info flag parsed |

## Demo

This is a real interaction captured against the live Debian CD swarm, not a
mock: full-shell recording in
[docs/demo.typescript](docs/demo.typescript) (recorded with `script`).

What you'll see, in order:

1. Multi-tracker failover — the first two tracker URLs point at dead
   ports on purpose, the client keeps trying the remaining tiers and gets
   a peer list from the live tracker.
2. Handshake — connecting to a real peer from that list and exchanging
   peer ids over the wire protocol.
3. Download with SHA-1 verification — re-requests the first 8 pieces
   (2 MiB) of `debian-13.6.0-amd64-netinst.iso`, verifies every block.
   In the recording the swarm stalls halfway; the pieces already
   verified are persisted and the retry finishes the rest — exactly the
   resume flow described above.
4. Resume state file — the JSON of verified piece indices.
5. Test suite.

Everything is reproducible — the swarm in that recording is the live
Debian tracker, so this recording is a snapshot from a real swarm:

```sh
script -q -T docs/demo.timing -c "scripts/demo.sh" docs/demo.typescript
```

To watch the recording with real timing (typescript replay):

```sh
scriptreplay -t docs/demo.timing docs/demo.typescript
```

## Why this project

Binary protocol parsing, P2P networking, and Go concurrency all come
together in one small binary. Full rationale in
[README.tr.md](README.tr.md).

## License

MIT. Use it only with legal, freely distributable content (your own files,
public domain, open-source software).