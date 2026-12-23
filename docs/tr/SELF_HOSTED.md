# Memo'yu Self-Hosted Kurmak

Memo, tek bir bilgisayarın masaüstü oturumuna bağlı kalmak yerine, kendi
başına 7/24 açık çalışan gerçek bir servis olarak da çalışabilir — bir
Raspberry Pi, bir ev sunucusu, bir VPS. Bu sayfa o kuruluma özgü her şeyi
kapsıyor: sadece headless sunucuyu nasıl kurarsın, nasıl güvenli hale
getirirsin, ve sunucunun kendisinde hiç masaüstü penceresi açmadan nasıl
yönetirsin.

Günlük kullanım değişmiyor: normal masaüstü/mobil Memo uygulamanı sunucunun
adresine yönlendir, aynen yerel bir kurulum gibi çalışır — tam özellik
paritesi, istemci tarafında öğrenilecek sunucuya özgü hiçbir şey yok.

---

## 1. Sadece sunucuyu kurmak

Makinenin kendisine Flutter masaüstü uygulaması kurmadan headless backend'i
almanın iki yolu:

### Native kurulum

```bash
curl -fsSL https://data.memocpp.com/get-memo-server.sh | bash
```

Linux x86_64, Linux arm64 (Raspberry Pi ve diğer ARM kartlar) ve macOS'u
otomatik algılıyor. Aynı komutu tekrar çalıştırmak mevcut kurulumu yerinde
günceller (binary'ler yenilenir, config/veri korunur) — istediğin an tekrar
çalıştırman güvenli. Fresh bir Linux kurulumunda, backend'i hemen bir
systemd servisi olarak kurmayı teklif ediyor (bkz. [§3](#3-servis-olarak-çalıştırmak-systemd)).

Bu, `get-memo.sh`'in headless kardeşi — aynı release arşivleri, aynı
`~/.memo` yapısı, aynı PATH wrapper'ı — sadece masaüstü binary'sini,
Flutter asset'lerini ve uygulama menüsü girdisini kopyalamıyor, çünkü bir
sunucunun onları gösterecek bir ekranı yok.

### Beta ve stable kanal farkı

Masaüstü installer'ının kendi `get-memo.sh` / `get-memo-beta.sh` ayrımıyla
birebir aynı mantıkla, iki ayrı script/arşiv çifti var:

| Script | Çektiği arşivler | CI ne zaman günceller |
|---|---|---|
| `get-memo-server.sh` (stable) | `memo.tar.gz` / `memo_arm.zip` / `memo-mac.zip` | Bir `vX.Y.Z` tag'i açıldığında (gerçek, etiketli bir release) |
| `get-memo-server-beta.sh` | `memo_beta.tar.gz` / `memo_arm_beta.zip` / `memo-mac_beta.zip` | **`main`'e yapılan her push'ta** |

Linux x86_64 **AppImage** aynı iki kanalı izler ama bu betiklerin kurduğu bir şey değil, doğrudan indirmedir: `memo.AppImage` (kararlı, etiket push'unda güncellenir) ve `memo_beta.AppImage` (`main`'e her push'ta), ikisi de `data.memocpp.com` altında. ARM64 derlemesinin henüz AppImage'ı yok.

Kararlı olanı al: bu sayfadaki her şey onun içinde. Beta, bir değişikliği
yayımlanmadan denemek içindir ve her push'ta yeniden derlenir. Herhangi
birini daha sonra tekrar
çalıştırmak mevcut kurulumu aynı şekilde yerinde günceller; stable'dan
beta'ya (ya da tersine) geçmek de sadece diğer script'i bir kez
çalıştırmak demek.

### Docker / CasaOS

```bash
docker compose -f docker/docker-compose.yml up -d
```

Her push'ta çoklu mimari (amd64 + arm64) bir imaj otomatik olarak
`ghcr.io/bugraakdemir/memo-backend`'e yayınlanıyor. Tam compose dosyası,
volume yapısı ve CasaOS'a özgü notlar için
[`docker/README.md`](../../docker/README.md)'ye bak.

---

## 2. Güvenli hale getirmek: auth modları

Sadece `127.0.0.1`'e bağlı bir sunucu (masaüstü uygulamasının kendi yerel
backend'i) o bilgisayardaki programlardan kimlik bilgisi istemez. Bir tünelin
ya da kendi ters proxy'nin aktardığı istek bunlardan sayılmaz: 5.3.0'dan beri
Memo yalnızca `127.0.0.1`'i dinlese bile kimlik bilgisi ister (proxy'n zaten
giriş soruyorsa aşağıdaki `none` modunu seç). O bilgisayardaki tarayıcıda açık
web sayfaları da bunlardan sayılmaz: Memo başka bir siteden gelen isteği
reddeder.

> **Kendi ters proxy'n `Host` başlığını MUTLAKA iletmeli, `X-Forwarded-For`'u
> da.** Memo, isteğin sunucudaki bir programdan değil bir ziyaretçiden geldiğini
> yalnızca bu başlıklardan anlar. nginx ikisini de kendiliğinden iletmez: yalın
> bir `proxy_pass http://127.0.0.1:8090;` ile her ziyaretçi sunucunun kendisi
> gibi görünür ve **kimseye giriş sorulmaz** (yalnız tarayıcıdan mesaj göndermek
> "403 forbidden" ile biter). Memo bir IP adresiyle, noktasız bir adla ya da
> sunucunun kendi adıyla açılıyorsa `Host` tek başına yetmez. nginx için:
>
> ```nginx
> proxy_set_header Host $host;
> proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
> ```
>
> Caddy ve Traefik ikisini de kendiliğinden gönderir. Denemek için adresi başka
> bir cihazda gizli pencerede aç: Memo giriş sormalı.

Ağdan erişilebilir hale geldiği an (`--lan`, Docker'ın port yönlendirmesi,
Tailscale, ngrok), dört auth modundan biri devreye giriyor:

| Mod | Ne kontrol eder | Ne zaman kullanılır |
|---|---|---|
| `none` | Hiçbir şey — portu erişebilen herkes girer | Gerçek bir ağda asla. Bu mod açık bir dinleyicide aktifken her yerde (Settings, `--lan` başlangıç logu, `memo remote status`) göz ardı edilemeyecek bir uyarı gösteriliyor. Memo'nun kendi Tailscale ve ngrok tünelleri bu modda açılmaz. |
| `token` (varsayılan) | Cihaz bazlı bir token | Varsayılan ve en basit seçenek — her cihazı bir kez eşleştir, biri kaybolursa tek tek iptal et. |
| `password` | Kullanıcı adı + şifre (argon2id ile hash'lenmiş), giriş başına kısa ömürlü imzalı bir oturum token'ı | Her cihaza token kopyalamak yerine şifre yazmayı tercih edersen. |
| `token_password` | Ya geçerli bir cihaz token'ı **ya da** geçerli bir oturum — ikisinden biri yeterli | İkisini de aynı anda istiyorsan (ör. kendi cihazların için token'lar, başka bir yerden ara sıra erişim için şifre). |

Şifre modundaki girişler, genel API limiter'dan bağımsız olarak
sınırlanıyor: birkaç serbest deneme, sonra üstel bekleme — basit bir
`admin`/`admin` script'i bir düzine denemede dakikalarca beklemeye takılır.

Modu masaüstünde Settings → Remote Access'ten ya da SSH üzerinden ayarla:

```bash
memo remote set-mode token_password --username sen --password 'gerçek bir şifre'
memo remote list-devices
memo remote add-device "Telefonum"     # token'ı bir kez yazdırır — şimdi kopyala
memo remote revoke-device <id>
```

Bu komutlar sunucunun kendisinde, mod ne olursa olsun, token istemez: ilk token'a
`memo remote add-device` ile ulaşılır. `--token` yalnızca istek bir konteyner,
proxy ya da tünelden geçiyorsa gerekir (Docker'da komutu içeride çalıştır:
`docker exec memo /app/memo remote add-device "Telefonum"`).

Birden fazla hesap açılabilir, ama sohbetler ve hafıza ortaktır. Hiçbir izni
olmayan bir hesap yalnızca sohbet edebilir: takvimi, hafızayı, görev listelerini,
rutinleri ve mesajları okuyamaz (Memo da bunları ona verdiği yanıtlara katmaz),
ajan araçlarını kullanamaz, görev başlatamaz, onay sorularını yanıtlayamaz.
Herkesi etkileyen ayarları (sistem promptu, yetenekler, Orchestra, web araması)
yalnızca yönetici değiştirir.

> **İlk hesap:** tarayıcıda `http://<sunucu>:8090` adresini aç ya da adresi
> telefon uygulamasına yaz ve hesabını orada oluştur. Memo bir **kurulum kodu**
> sorar; böylece ağındaki başka biri senden önce davranamaz. Kodu kurulum
> betiği yazar, SSH üzerinden `memo remote status` gösterir; servis günlüğünde
> (`journalctl --user -u memo.service | grep "setup code"`) veya konteyner
> günlüğünde (`docker logs memo`) de vardır. Her yeniden başlatmada değişir,
> hesap oluşunca kaybolur. Memo'nun çalıştığı bilgisayarda kod gerekmez.

Yeni bir şifre en az 10 karakter olmalı; 5.3.0'dan önceki şifreler çalışmaya
devam eder.

---

## 3. Servis olarak çalıştırmak (systemd)

```bash
memo service install --lan     # kurar, etkinleştirir, hemen başlatır
memo service status
memo service uninstall
```

Bu bir **systemd `--user`** servisi kuruyor (`~/.config/systemd/user/
memo.service`) — root/sudo gerekmiyor, tek-kullanıcılı self-hosted kuruluma
uygun. Çökerse otomatik yeniden başlıyor.

Böyle bir servis normalde son oturumunla birlikte biter; yani SSH'ı kapatmak
Memo'yu da durdururdu. Bu yüzden `memo service install` hesabın için
*lingering* özelliğini de açar: oturumu kapatsan da Memo çalışır ve makineyle
birlikte başlar. Sistemin buna izin vermiyorsa bir kez çalıştırman gereken
komutu yazar:

```bash
sudo loginctl enable-linger $(whoami)
```

---

## 4. Tamamen SSH üzerinden yönetmek

Yukarıdakilerin hepsine, sunucuya hiç masaüstü uygulaması kurmadan
ulaşılabilir:

```bash
memo config get llama.port           # herhangi bir config.yaml anahtarını oku
memo config set llama.ctx_size 16384 # birini yaz, Memo çalışırken de olur
memo remote status                   # auth modu, adresler, uyarılar
memo service status                  # çalışıyor mu?
memo doctor                          # her şey yerinde mi, değilse ne yapmalı
```

`memo config set` değişikliği çalışan Memo'ya yaptırır (başka port için
`--port`), böylece kaybolmaz. Yüklü bir model eski ayarıyla devam eder;
`memo service restart` hepsini geçerli kılar.

`memo config`, `remote_access.*` altındaki hiçbir şeye bilinçli olarak izin
vermiyor — o bölümün yukarıdaki kendi komutları var, çünkü birkaç alanı
(şifre hash'i, cihaz listesi) ham bir config düzenlemesinin atlayacağı
gerçek bir doğrulama gerektiriyor.

Hiçbir şeye ulaşılamadığı nadir anlar için, gömülü minimal bir web sayfası
(ayrı bir kurulum gerekmiyor — backend binary'sinin içinde geliyor)
`http://<sunucu-ip>:<port>/` adresinde sunuluyor: sohbet, temel model/
sağlayıcı ayarları, ve mevcut auth durumunu gösteren + yeniden başlatma
butonu olan bir Remote Access paneli. Bilinçli olarak tam bir admin paneli
değil — cihaz/auth-modu yönetimi masaüstü uygulamasında ya da CLI'da
kalıyor, ikisi de zaten bu statik sayfanın tekrarlamak zorunda kalacağı
gerçek doğrulamayı yapıyor.

---

## 5. Bilinen kısıtlar

- **Henüz gömülü TLS yok.** Memo'nun kendi dinleyicisi düz HTTP. LAN'ının
  dışına çıkan trafik için, bunu TLS'i sonlandıran bir şeyin arkasına koy —
  kendi ters proxy'n (2. bölümdeki iki başlıkla, yoksa kimseye giriş
  sorulmaz), ya da Memo'nun gömülü Tailscale/ngrok tünelleri
  (ikisi de taşımayı zaten senin için şifreliyor, ekstra kurulum yok).
- **`memo service` sadece Linux'ta** (systemd). macOS için henüz bir
  launchd unit'i yok.
- **Tailscale yalnızca Ayarlar'dan açılır.** ngrok tünelini terminal
  sohbetinden `/remote` ile açabilirsin; hepsini Ayarlar › Uzaktan erişim'deki
  tek düğme kapatır.
- **Agent ve model izinleri adlarından fazlasını verir.** Agent izni olan bir
  hesap, Memo'nun çalıştığı bilgisayarda komut çalıştırabilir; bir komut da orada
  duran her şeye ulaşır, takvime ve hafızaya da. Model izni olan bir hesap, bütün
  hesapların sohbetlerinin hangi servise gideceğini seçer. Bu ikisini yalnızca
  her şeyini emanet edebileceğin kişilere ver.

---

*Ayrıca bakınız: [Özellikler](FEATURES.md#uzaktan-erişim--self-hosting) ·
[Docker/CasaOS](../../docker/README.md) · [API Referansı](API_REFERENCE.md)*
