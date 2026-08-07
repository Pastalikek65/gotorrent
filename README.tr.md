# GoTorrent

Go ile sıfırdan yazılmış, harici bağımlılığı olmayan bir BitTorrent
istemcisi. `.torrent` metainfo dosyalarını parse eder, HTTP tracker'larla
konuşur, peer'larla wire protokolü üzerinden el sıkışır ve dosyaları
parça parça indirip her SHA-1 piece hash'ini metainfo'daki referansla
doğrular.

> **Durum — Faz 3/5 (devam ediyor):**
> metainfo ayrıştırma (1), HTTP tracker announce (2) ve peer wire
> protokolü handshake + mesaj akışı (3) tamamlandı ve test edildi.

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
| 3 | Peer wire protokolü + handshake | ⬜ |
| 4 | Piece indirme, SHA-1 doğrulama, dosyaya yazma | ⬜ |
| 5 | İlerleme çubuğu, istatistikler, CLI | ⬜ |

> **Faz 4 test notu:** Gerçek indirme testi WiFi üzerinde yapılacak
> ve/veya daha küçük bir legal torrent (örn. archive.org'da küçük bir
> açık içerik) kullanılacak. Parse/protokol testleri için Debian
> torrent'inin yalnızca `.torrent` dosyası (60 KB) yeterli — ISO'nun
> tamamını indirmek gerekmiyor.

## Lisans

MIT. Bu istemciyi yalnızca yasal ve özgürce dağıtılabilir içerikler için
kullanın (kendi dosyalarınız, kamu malı içerikler, açık kaynak yazılımlar).