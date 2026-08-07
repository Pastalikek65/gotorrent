package tracker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// test helpers -----------------------------------------------------------

func bstr(s string) []byte { return []byte(fmt.Sprintf("%d:%s", len(s), s)) }

func bint(n int64) []byte { return []byte(fmt.Sprintf("i%de", n)) }

func bencodedDict(parts ...[]byte) []byte {
	var b []byte
	b = append(b, 'd')
	for _, p := range parts {
		b = append(b, p...)
	}
	return append(b, 'e')
}

func compactPeers(ips []string, ports []uint16) string {
	var s []byte
	for i, ip := range ips {
		parts := strings.Split(ip, ".")
		for _, p := range parts {
			var b byte
			fmt.Sscanf(p, "%d", &b)
			s = append(s, b)
		}
		s = append(s, byte(ports[i]>>8), byte(ports[i]))
	}
	return string(s)
}

// announce builds a signed-ish request the same way the package does,
// reusing the exported API, so tests exercise the real query path.
func announce(t *testing.T, base string) (*Response, error) {
	t.Helper()
	infoHash := [20]byte{}
	for i := range infoHash {
		infoHash[i] = byte(i)
	}
	peerID := [20]byte{}
	for i := range peerID {
		peerID[i] = byte(200 + i)
	}
	return Announce(context.Background(), base, AnnounceParams{
		InfoHash: infoHash,
		PeerID:   peerID,
		Port:     6881,
		Left:     1024,
		Event:    "started",
		NumWant:  50,
		Compact:  true,
	})
}

// tests ------------------------------------------------------------------

func TestAnnounceCompactPeers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if got := q.Get("info_hash"); got != string([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}) {
			t.Errorf("info_hash = %q", got)
		}
		if got := q.Get("event"); got != "started" {
			t.Errorf("event = %q", got)
		}
		if got := q.Get("compact"); got != "1" {
			t.Errorf("compact = %q", got)
		}
		if got := q.Get("left"); got != "1024" {
			t.Errorf("left = %q", got)
		}
		if got := q.Get("peer_id"); got != string([]byte{200, 201, 202, 203, 204, 205, 206, 207, 208, 209, 210, 211, 212, 213, 214, 215, 216, 217, 218, 219}) {
			t.Errorf("peer_id = %q", got)
		}
		body := bencodedDict(
			bstr("interval"), bint(1800),
			bstr("complete"), bint(3),
			bstr("incomplete"), bint(1),
			bstr("peers"), bstr(compactPeers([]string{"93.184.216.34", "10.0.0.1", "192.168.1.7"}, []uint16{6881, 51413, 80})),
		)
		w.Write(body)
	}))
	defer srv.Close()

	resp, err := announce(t, srv.URL)
	if err != nil {
		t.Fatalf("Announce() error: %v", err)
	}
	if resp.Interval != 1800 {
		t.Fatalf("Interval = %d, want 1800", resp.Interval)
	}
	if resp.Complete != 3 || resp.Incomplete != 1 {
		t.Fatalf("Complete/Incomplete = %d/%d", resp.Complete, resp.Incomplete)
	}
	want := []Peer{
		{IP: []byte{93, 184, 216, 34}, Port: 6881},
		{IP: []byte{10, 0, 0, 1}, Port: 51413},
		{IP: []byte{192, 168, 1, 7}, Port: 80},
	}
	if len(resp.Peers) != len(want) {
		t.Fatalf("len(peers) = %d, want %d", len(resp.Peers), len(want))
	}
	for i, p := range resp.Peers {
		if !p.IP.Equal(want[i].IP) || p.Port != want[i].Port {
			t.Errorf("peers[%d] = %s:%d, want %s:%d", i, p.IP, p.Port, want[i].IP, want[i].Port)
		}
	}
	if got := resp.Peers[0].String(); got != "93.184.216.34:6881" {
		t.Fatalf("Peer.String() = %q", got)
	}
}

func TestAnnouncePeerDicts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := bencodedDict(
			bstr("interval"), bint(600),
			bstr("peers"), append([]byte("l"),
				append(bencodedDict(bstr("ip"), bstr("198.51.100.23"), bstr("port"), bint(7777)),
					append(bencodedDict(bstr("ip"), bstr("203.0.113.9"), bstr("port"), bint(9000)), 'e')...)...),
		)
		w.Write(body)
	}))
	defer srv.Close()

	resp, err := announce(t, srv.URL)
	if err != nil {
		t.Fatalf("Announce() error: %v", err)
	}
	if len(resp.Peers) != 2 {
		t.Fatalf("len(peers) = %d, want 2", len(resp.Peers))
	}
	if !resp.Peers[1].IP.Equal([]byte{203, 0, 113, 9}) || resp.Peers[1].Port != 9000 {
		t.Fatalf("peers[1] = %s:%d", resp.Peers[1].IP, resp.Peers[1].Port)
	}
}

func TestAnnounceNoPeersKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bencodedDict(bstr("interval"), bint(300)))
	}))
	defer srv.Close()
	resp, err := announce(t, srv.URL)
	if err != nil {
		t.Fatalf("Announce() error: %v", err)
	}
	if len(resp.Peers) != 0 {
		t.Fatalf("len(peers) = %d, want 0", len(resp.Peers))
	}
}

func TestAnnounceFailureReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bencodedDict(bstr("failure reason"), bstr("torrent not registered")))
	}))
	defer srv.Close()
	_, err := announce(t, srv.URL)
	if err == nil {
		t.Fatal("Announce() succeeded, want failure error")
	}
	fail, ok := err.(*ErrFailure)
	if !ok {
		t.Fatalf("error type = %T, want *ErrFailure", err)
	}
	if fail.Reason != "torrent not registered" {
		t.Fatalf("reason = %q", fail.Reason)
	}
}

func TestAnnounceHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := announce(t, srv.URL); err == nil {
		t.Fatal("Announce() succeeded, want HTTP error")
	}
}

func TestAnnounceMalformedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("this is not bencode"))
	}))
	defer srv.Close()
	if _, err := announce(t, srv.URL); err == nil {
		t.Fatal("Announce() succeeded, want parse error")
	}
}

func TestAnnounceContextTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	// LIFO: close(block) must release the handler before srv.Close()
	// waits for it, so register srv.Close first.
	defer srv.Close()
	defer close(block)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Announce(ctx, srv.URL, AnnounceParams{Port: 1}); err == nil {
		t.Fatal("Announce() succeeded, want timeout error")
	}
}

func TestAnnounceInvalidURL(t *testing.T) {
	if _, err := Announce(context.Background(), "://bad url", AnnounceParams{}); err == nil {
		t.Fatal("Announce() succeeded, want URL error")
	}
}

func TestParseCompactPeersErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := bencodedDict(
			bstr("interval"), bint(60),
			bstr("peers"), bstr("short"), // 5 bytes: not a multiple of 6
		)
		w.Write(body)
	}))
	defer srv.Close()
	if _, err := announce(t, srv.URL); err == nil {
		t.Fatal("Announce() succeeded, want compact length error")
	}
}

func TestAnnounceQueryEscaping(t *testing.T) {
	gotQuery := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery <- r.URL.RawQuery
		w.Write(bencodedDict(bstr("interval"), bint(60)))
	}))
	defer srv.Close()

	infoHash := [20]byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x01, 0xff, 0xfe}
	if _, err := Announce(context.Background(), srv.URL, AnnounceParams{InfoHash: infoHash, Port: 1}); err != nil {
		t.Fatal(err)
	}
	raw := <-gotQuery
	q, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatalf("server received invalid query %q: %v", raw, err)
	}
	ih := q.Get("info_hash")
	if len(ih) != 20 || ih[0] != 0xde || ih[7] != 0xfe {
		t.Fatalf("info_hash round-trip corrupted: %v", []byte(ih))
	}
	if q.Get("port") != "1" {
		t.Fatalf("port = %q", q.Get("port"))
	}
}
