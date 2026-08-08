#!/bin/sh
# Interactive demo for GoTorrent, run from the repo root:
#
#   script demo.typescript scripts/demo.sh
#
# Requires the compiled binary (go build -o /tmp/gotorrent ./cmd/gotorrent).

GOTORRENT=${GOTORRENT:-/tmp/gotorrent}
DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$DIR"

TORRENT=testdata/debian-13.6.0-amd64-netinst.iso.torrent
MULTI=testdata/debian-multitracker.torrent

say() { printf "\n\033[1;36m---- %s ----\033[0m\n" "$*"; }

say "Build & version"
cd "$DIR" && go build -o "$GOTORRENT" ./cmd/gotorrent
"$GOTORRENT" version

say "Metainfo incl. announce-list tiers"
"$GOTORRENT" info "$MULTI"

say "Multi-tracker failover (first 2 tracker URLs are dead on purpose)"
"$GOTORRENT" peers -numwant 8 "$MULTI"

say "Handshake with a live peer (via the surviving tracker)"
"$GOTORRENT" handshake -timeout 6s -maxtries 20 "$TORRENT"

rm -rf /tmp/demo-out

say "Download a small subset (8 pieces, 2 MiB) with SHA-1 verification"
"$GOTORRENT" download -o /tmp/demo-out -peers 20 -limit 8 "$TORRENT"

say "Resume state file"
cat /tmp/demo-out/debian-13.6.0-amd64-netinst.iso.gotorrent.json

say "Test suite"
(cd "$DIR" && go test ./... -count=1 -timeout 120s)