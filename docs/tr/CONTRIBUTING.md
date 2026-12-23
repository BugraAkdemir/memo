# Memo'ya Katkıda Bulunmak

Kılavuzun tamamı deponun kökünde (İngilizce): [CONTRIBUTING.md](../../CONTRIBUTING.md).
Başlamak için gerekenler:

```bash
git clone --depth 1 https://github.com/BugraAkdemir/memo.git && cd memo

# backend — Go 1.26+ ve bir C derleyicisi; sqlite_fts5 etiketi her zaman gerekli
CGO_ENABLED=1 go build -tags "sqlite_fts5" -o memo .
./memo --headless --port 8090

# uygulama — ikinci bir terminalde
cd frontend && flutter run -d linux     # ya da -d windows / -d macos / -d chrome

# PR açmadan önce: CI'ın çalıştırdıkları
CGO_ENABLED=1 go vet  -tags "sqlite_fts5" ./...
CGO_ENABLED=1 go test -tags "sqlite_fts5" ./... -race
cd frontend && flutter analyze lib/ && flutter test
```

- Arayüzde görünen her metin `frontend/lib/core/l10n.dart` içinde Türkçe ve İngilizce olarak bulunmalı.
- Yalnızca değiştirdiğin satırları biçimlendir, bütün ağacı değil.
- Hata bildirirken Memo sürümünü, sistemini ve [günlükleri](TROUBLESHOOTING.md#gunlukler) ekle.
