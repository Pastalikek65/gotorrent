#!/bin/sh
# Interactive demo for GoTorrent, run from the project root:
#
#   script -q -T docs/demo.timing -c "scripts/demo.sh" docs/demo.typescript
#
# Requires the compiled binary (go build -o /tmp/gotorrent ./cmd/gotorrent).

GOTORRENT=${GOTORRENT:-/tmp/gotorrent}

M="$(cd "$(dirname "$0")/.." && pwd)"
cd "$M"

TORRENT=testdata/debian-13.6.0-amd64-netinst.iso.torrent
MULTI=testdata/debian-multitracker.torrent

say() { printf "\n\033[1;36m---- %s ----\033[0m\n" "$*"; }

say "Build & version"
go build -o "$GOTORRENT" ./cmd/gotorrent
"$GOTORRENT" version

say "Metainfo incl. announce-list tiers"
"$GOTORRENT" info "$MULTI"

say "Multi-tracker failover (first 2 tracker URLs are dead on purpose)"
"$GOTORRENT" peers -numwant 8 "$MULTI"

say "Handshake with a live peer (via the surviving tracker)"
"$GOTORRENT" handshake -timeout 6s -maxtries 20 "$TORRENT"

say "Download a small subset (first 8 pieces, 2 MiB) with SHA-1 verification"
rm -rf /tmp/demo-out
# The swarm is live and slow peers are normal: the downloader persists
# verified pieces to a resume file, and retrying finishes the rest.
STATE=/tmp/demo-out/debian-13.6.0-amd64-netinst.iso.gotorrent.json
i=0
while [ "$i" -lt 4 ]; do
	"$GOTORRENT" download -o /tmp/demo-out -peers 24 -limit 8 "$TORRENT" \
		2>&1 | grep -a "done:\|no peer\|Interrupted"
	if grep -q '"pieces":\[0,1,2,3,4,5,6,7\]' "$STATE" 2>/dev/null; then
		break
	fi
	i=$((i + 1))
done

say "Resume state file"
cat /tmp/demo-out/debian-13.6.0-amd64-netinst.iso.gotorrent.json

say "Test suite"
go test ./... -count=1 -timeout 120s