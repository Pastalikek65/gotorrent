# GoTorrent

Go ile sıfırdan yazılmış, harici bağımlılığı olmayan bir BitTorrent
istemcisi. `.torrent` metainfo dosyalarını parse eder, HTTP tracker'larla
konuşur, peer'larla wire protokolü üzerinden el sıkışır ve dosyaları
parça parça indirip her SHA-1 piece hash'ini metainfo'daki referansla
doğrular.

> **Durum — Faz 1/5 (devam ediyor):**
> bencode ayrıştırıcı + `.torrent` metainfo ayrıştırma tamamlandı ve
> test edildi.

## Şu an yapabildikleri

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

`info hash`, orijinal bencoded `info` dict byte'larının (BEP 3) SHA-1'i;
bağımsız bir Python bencode implementasyonuyla (`python3-bencode`) çapraz
doğrulandı — sonuç birebir aynı: `481b6e3617be4c88f96cb25e47c9d8272130071e`.

## Kullanım

```console
$ go build -o gotorrent ./cmd/gotorrent
$ ./gotorrent info bir-dosya.torrent
$ ./gotorrent info bir-dosya.torrent -files   # çoklu dosya modu: dosya listesi
```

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
| 2 | HTTP tracker iletişimi (compact peer listesi) | ⬜ |
| 3 | Peer wire protokolü + handshake | ⬜ |
| 4 | Piece indirme, SHA-1 doğrulama, dosyaya yazma | ⬜ |
| 5 | İlerleme çubuğu, istatistikler, CLI | ⬜ |

## Lisans

MIT. Bu istemciyi yalnızca yasal ve özgürce dağıtılabilir içerikler için
kullanın (kendi dosyalarınız, kamu malı içerikler, açık kaynak yazılımlar).