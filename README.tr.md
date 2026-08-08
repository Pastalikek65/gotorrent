# GoTorrent

Go ile sıfırdan yazılmış, harici bağımlılığı olmayan bir BitTorrent
istemcisi. `.torrent` metainfo dosyalarını parse eder, HTTP tracker'larla
konuşur, peer'larla wire protokolü üzerinden el sıkışır ve dosyaları
parça parça indirip her SHA-1 piece hash'ini metainfo'daki referansla
doğrular.

> **Durum — Faz 4/5 (tamamlandı):**
> metainfo ayrıştırma (1), HTTP tracker announce (2), peer wire
> protokolü (3) ve SHA-1 doğrulamalı piece indirme, worker havuzu ve
> devam (resume) desteği (4) tamamlandı; canlı Debian swarm üzerinde
> test edildi.

## Şu an yapabildikleri

### Torrent'i incele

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

### Canlı tracker'a announce et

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

`info hash`, orijinal bencoded `info` dict byte'larının (BEP 3) SHA-1'i;
bağımsız bir Python bencode implementasyonuyla (`python3-bencode`) çapraz
doğrulandı — sonuç birebir aynı: `481b6e3617be4c88f96cb25e47c9d8272130071e`.

### Canlı peer'lardan piece indir

```
$ gotorrent download -limit 8 -resume testdata/debian-13.6.0-amd64-netinst.iso.torrent
[  0.2%] 7/3020 pieces    1.75 MiB    0.00 MiB/s  peers: 1  corrupt:0
[  0.2%] 8/3020 pieces    2.00 MiB    0.00 MiB/s  peers: 1  corrupt:0
done: 8/3020 pieces (2.00 MiB) in /tmp/debian
```

* Her peer'a 16 KiB'lık bloklar pipelined gönderilir, her piece SHA-1
  doğrulanır; hash'i tutmayan (veya sessiz kalan) peer'ın parçası
  reddedilip başka worker'dan yeniden istenir — yukarıdaki koşuda 0
  corrupt.
* `-limit N` doğrulanmış N piece'ten sonra durur (büyük dosyanın küçük
  bir alt kümesini indirmek için).
* `Ctrl-C` basıldığında istemci temiz kapanır; doğrulanmış her piece
  `$dir/$name.gotorrent.json` içinde saklanır; bir sonraki koşu diskte
  olanı atlayıp kaldığı yerden devam eder.

### Canlı peer'larla handshake

```
$ gotorrent handshake testdata/debian-13.6.0-amd64-netinst.iso.torrent
✓ 96.126.110.37:6903 handshake ok, peer id: "-lt0D80-\xed\xa9\xfd\x80q[r˿\x88Ύ"
  pieces:       3020/3020 available
```

Peer'lar tracker'dan çekilir ve tek tek denenir; ilk kabul eden peer ile
68 baytlık handshake tamamlanır (NAT arkasında/offline peer'lar başarısızlık
sayılmaz, atlanır).

## Kullanım

```console
$ go build -o gotorrent ./cmd/gotorrent
$ ./gotorrent info bir-dosya.torrent
$ ./gotorrent info bir-dosya.torrent -files   # çoklu dosya modu: dosya listesi
$ ./gotorrent peers bir-dosya.torrent -numwant 20
$ ./gotorrent handshake bir-dosya.torrent     # bayraklar dosyadan önce yazılır
$ ./gotorrent download -o cikti/ -limit 5 -peers 30 bir-dosya.torrent
#   -o dizin       çıktı dizini (varsayılan ".")
#   -limit N       en fazla N doğrulanmış piece indir, sonra dur
#   -peers N       eşzamanlı peer bağlantısı (varsayılan 30)
#   -pipelining N  peer başına bekleyen blok isteği (varsayılan 4)
#   -numwant N     tracker'dan istenen peer sayısı (varsayılan 80)
#   -resume        kesinti de devam durumu kaydet/yükle (varsayılan açık)
```

## Protokol desteği

| BEP | Özellik | Durum |
|-----|---------|-------|
| BEP 3 | metainfo ayrıştırma, info_hash, HTTP announce, compact peer'lar | ✅ |
| BEP 3 | peer wire protokolü: handshake, choke/unchoke, interested, have, bitfield, request, piece, cancel | ✅ |
| BEP 15 | UDP tracker | ⬜ planlandı |
| BEP 5 | DHT | ⬜ planlandı |
| BEP 9 | magnet link | ⬜ planlandı |
| BEP 27 | private torrent | ✅ info bayrağı ayrıştırılıyor |

## Neden bu proje

BitTorrent protokolü üç şeyi aynı anda öğretir:

- **Binary protokol parsing** — bencode ve peer wire protokolü
  (big-endian uzunluklar, sabit boyutlu mesaj tipleri, 20 baytlık SHA-1
  hash'leri) tamamen elle ayrıştırılıyor; tek bir harici kütüphane yok.
- **P2P ağ programlama** — tracker announce istekleri, compact peer
  listeleri, TCP handshake ve piece akışı uçtan uca gerçek ağ üzerinde
  çalışıyor.
- **Go concurrency** — onlarca peer goroutine'i aynı anda piece indirir;
  goroutine sızıntısını önlemek için `context` tabanlı iptal, her ağ
  işleminde timeout ve worker pool pattern kullanılıyor.

## Yol haritası

| Faz | İçerik | Durum |
|-----|--------|-------|
| 1 | Bencode parser + `.torrent` okuma + info_hash | ✅ |
| 2 | HTTP tracker iletişimi (compact peer listesi) | ✅ |
| 3 | Peer wire protokolü + handshake | ✅ |
| 4 | Piece indirme, SHA-1 doğrulama, dosyaya yazma | ✅ |
| 5 | İlerleme çubuğu, istatistikler, CLI | ⬜ |

> **Faz 4 test notu (tamamlandı):** Debian ISO'sunun tamamı indirilmedi;
> yalnızca ilk 8 piece (2 MiB) canlı swarm'dan indirildi ve her birinin
> SHA-1'i metainfo'daki hash ile bağımsız bir Python scriptiyle birebir
> doğrulandı. Parse/protokol testleri için `.torrent` dosyasının kendisi
> (60 KB) yeterli.

## Lisans

MIT. Bu istemciyi yalnızca yasal ve özgürce dağıtılabilir içerikler için
kullanın (kendi dosyalarınız, kamu malı içerikler, açık kaynak yazılımlar).