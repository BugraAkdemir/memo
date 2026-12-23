# Sorun Giderme Kılavuzu

Memo için yaygın sorunlar ve çözümleri.

**Önce terminalde `memo doctor` çalıştır:** backend'e, motora, modellere,
sağlayıcı anahtarına, hafızaya, disk alanına ve portlara bakar, her sorun için
ne yapman gerektiğini söyler.

<a id="gunlukler"></a>
### Günlükler nerede

| Memo nasıl çalışıyor | Günlük |
|---|---|
| Masaüstü uygulaması ya da terminalde `memo` | Memo klasöründeki `data/backend.log`: Linux ve macOS'ta `~/.memo/data/`, Windows'ta `%ProgramData%\Memo\data\` |
| Sunucuda servis | `journalctl --user -u memo.service` |
| Docker | `docker logs memo` |

Yazdıkların ve Memo'nun cevapları günlüğe yazılmaz. 5.3.0'dan önceki sürümler
mesajları da yazıyordu; eski bir günlüğü paylaşmadan önce gözden geçir ya da sil.

## 1. Port Çakışmaları (Address already in use)
**Sorun:** Backend, `listen tcp :8090: bind: address already in use` gibi bir hata ile başlatılamıyor.
**Çözüm:**
- Memo'nun başka bir örneği veya farklı bir servis 8090 portunu kullanıyor.
- `memo kill` takılı kalmış bir Memo'yu kapatır ve portlarını boşaltır. Portu başka bir program kullanıyorsa Memo'yu farklı bir portta başlat: `memo --headless --port 8091`.

## 2. VRAM / GPU Sorunları
**Sorun:** Model yüklenemiyor veya CPU üzerinde çok yavaş çalışıyor.
**Çözüm:**
- VRAM kullanımınızı kontrol edin. Eğer `n_gpu_layers` çok yüksek ayarlanmışsa, büyük modeller (örn: 7B+) 4GB-6GB VRAM'e sığmayabilir.
- Doğru `llama.cpp` binary dosyasına sahip olduğunuzdan emin olun (NVIDIA için CUDA, AMD için ROCm).
- VRAM kısıtlıysa, yükün daha fazlasını CPU'ya aktarmak için ayarlardan `n_gpu_layers` değerini düşürün.

## 3. Llama Sunucusu Bulunamadı
**Sorun:** Backend loglarında `llama-server binary not found` hatası görünüyor.
**Çözüm:**
- Motor kurulumla birlikte gelir. `memo update` (ya da kurulum betiğini yeniden çalıştırmak) onu geri getirir; sohbetlerin ve ayarların kalır.
- Kendi `llama-server`'ını kullanmak için kurulumun yanındaki `binaries/<linux|darwin|windows>/<cpu|nvidia|amd>/` klasörüne koy (Linux ve macOS'ta `~/.memo/binaries/...`) ya da yolunu yaz: `memo config set llama.binary_path /yol/llama-server`.

## 4. Boş Ön Yüz Ekranı
**Sorun:** Flutter uygulaması açılıyor ancak beyaz bir ekran gösteriyor veya verileri yüklemiyor.
**Çözüm:**
- Backend'in doğru portta (varsayılan 8090) çalıştığından emin olun.
- [Günlükteki](#gunlukler) hatalara bak.
- Güvenlik duvarınızın 8090 portundaki yerel bağlantıları engellemediğinden emin olun.

## 5. Hafıza Geri Getirme Hataları
**Sorun:** Yapay zeka geçmiş konuşmaları hatırlamıyor gibi görünüyor.
**Çözüm:**
- "Gizli Mod"un aktif olup olmadığını kontrol edin (Hafızayı devre dışı bırakır).
- Bir embedding modelinin yüklü olduğundan emin olun (genellikle port 8082). Model yokken de Memo her konuşmayı kaydeder ve kelimeyle bulur; anlama göre arama için model gerekir. O sırada kaydedilenler model çalışınca arka planda işlenir, Ayarlar › Hafıza kaç tane kaldığını gösterir.
- Hafıza deposunun aktif olup olmadığını kontrol edin. Hafıza, SQLite (sqlite-vec) vektör deposu kullanır.

## 6. macOS: Açılışta "Bağlantı Hatası"
**Sorun:** Masaüstü uygulaması açılıyor ama kendi yerel backend'ine bağlanırken hemen bağlantı hatası veriyor, ya da mikrofon/dosya seçici sessizce çalışmıyor.
**Sebep:** macOS App Sandbox entitlement'larında `network.client` (Dio'nun `localhost:8090`'a çağrılarını engeller), `device.audio-input` (Sesli Mod için `record` paketini engeller) ve `files.user-selected.read-write` (`file_picker`'ı engeller) eksikti; `Info.plist`'te de `NSMicrophoneUsageDescription` yoktu.
**Çözüm:** `420e6a5` commit'inde düzeltildi (`frontend/macos/Runner/Release.entitlements`, `DebugProfile.entitlements`, `Info.plist`). Bu düzeltmeyi içeren bir sürüme güncelleyin.

## 7. Hafızayı Açmak Yerel Üretimi Çok Yavaşlatıyor
**Sorun:** Yerel bir modelde hafıza/RAG'ı açmak üretim hızını ciddi düşürüyor (örn. ~10 tok/sn'den 2-3'e).
**Sebep (v3.3.4'te düzeltildi):** Embedding sunucusu, sanki tek çalışan model kendisiymiş gibi GPU'ya yerleşiyor, sohbet modelinin kendi sunucusuyla VRAM'i aşırı taahhüt edip onu kısmi CPU fallback'ine itiyordu.
**Çözüm:** Düzeltmeyi içeren bir sürüme güncelleyin — embedding sunucusu artık varsayılan olarak sadece-CPU çalışıyor. Gerçekten boş VRAM'iniz varsa config'teki `embedding_gpu_layers` ile tekrar GPU'ya alabilirsiniz.

## 8. Abonelikler: boş model listesi, giriş sayfası, kullanım sınırı
**Sorun:** Ayarlar › Abonelikler'den giriş yaptıktan sonra model listesi boş, tarayıcı sayfası açılmıyor ya da bir sohbet "kullanım sınırına ulaşıldı" kartıyla duruyor.
**Sebep / Çözüm:**
- *Girişten hemen sonra boş liste* — gömülü CLIProxyAPI yardımcısı başladıktan sonra yaklaşık 30 saniye model listelemiyor. Memo bir önceki oturumun modelini hemen kaydeder ve sekme liste gelene kadar yeniden okur; biraz bekle, seçici her açılışta yeniden çeker.
- *Giriş sayfası hiç açılmıyor* — v4.6.0'da düzeltildi (göreli bir veri klasörü ve KDE'de askıda kalan `xdg-open`). Memo tarayıcıyı kendisi açar ve giriş adresini elle kopyalanabilsin diye de döndürür. Eski bir sürümde görüyorsan güncelle.
- *"Kullanım sınırına ulaşıldı" kartı* — hesabın o model için hakkı bitti. Kart yenilenmeye geri sayar ve "sıfırlanınca otomatik devam et" açıkken (varsayılan) sohbete kendiliğinden `continue` yazar — yalnızca Memo açıkken. Hemen devam etmek için sağ üstteki seçiciden başka bir model seç.
- *Kalan-yüzde rozeti yok* — Antigravity ve Codex bildirir; Claude ayrıştırıcısı uç noktanın bilinen biçiminden yazıldı ve canlı bir Claude girişine karşı doğrulanmadı, farklı bir biçim sadece rozetin görünmemesi demektir.
- *Bir görüntü modeli hata veriyor* — Antigravity'nin kendi görüntü modeline denenen hesapta Google şu an 500 dönüyor; Codex'in görüntü modelleri çalışıyor.
- Çıkış yapmak kimlik bilgisi dosyasını siler ama sağlayıcıdaki izni iptal etmez (aynı giriş sağlayıcının kendi CLI'siyle paylaşılıyor olabilir).

## 9. Uzun bir cevapta "sunucudan haber yok" uyarısı
**Sorun:** Sohbetin altındaki ilerleme satırı 30 saniye sonra turuncuya dönüyor.
**Sebep:** 30 saniyedir hiçbir şey (backend'in 10 saniyelik `heartbeat`'i bile) gelmedi — uzak bir Memo'ya bağlantı koptu ya da backend takıldı. Yavaş ama canlı bir model bunu tetiklemez, çünkü heartbeat satırı yeşil tutar.
**Çözüm:** Backend'in çalıştığını ve erişilebilir olduğunu kontrol et. Bir cevap yalnızca 300 saniye gerçek sessizlikten sonra kesilir (en çok toplam 30 dakika); o zaman zaman aşımı olarak işaretlenir ve o ana kadar gelen metin saklanır.

## 10. Tarayıcı paneli boş kalıyor ya da Memo açamıyor
**Sorun:** Canlı tarayıcı paneli hiçbir şey göstermiyor ya da `browser_*` araçları başarısız oluyor.
**Sebep:** Tarayıcı paneli, isteğe bağlı bir indirme olan yalıtılmış bir Chromium'u sürer. `http`, `https` ya da boş sayfa olmayan adresler de reddedilir (`file://` bilerek engellidir).
**Çözüm:** Chromium'u Ayarlar › Genel içindeki Tarayıcı Motoru bölümünden kur (*Chromium'u İndir* düğmesi). Panelin oturum uç noktaları ajan izni ister; hesabının ajan izni varsa Ajan Modu kapalıyken de paneli elle sürebilirsin.

## 11. "Sağlayıcının güvenlik filtresi bu isteği reddetti" / diğer sağlayıcı mesajları
**Sorun:** Sohbette ham bir sağlayıcı hatası yerine "Sağlayıcı şu an yanıt veremiyor (HTTP 500)" ya da "…güvenlik filtresi bu isteği reddetti" gibi bir cümle görünüyor.
**Sebep:** v4.6.0'dan beri Memo sağlayıcı hatalarını senin dilinde sade cümlelere çevirir; parantezdeki sayı sağlayıcının döndürdüğü HTTP durumudur. Sağlayıcının özgün metni backend günlüğündedir (`ERROR shown to the user as` diye ara).
**Çözüm:** Cümleyi izle: reddedilen mesajı farklı yaz; hız sınırında ya da kesintide bekleyip tekrar dene; anahtarı Ayarlar › API Sağlayıcıları'ndan kontrol et (Abonelikler: Ayarlar › Abonelikler'den yeniden giriş yap); model bilinmiyorsa ya da hesaba kapalıysa başka model seç; konuşma artık sığmıyorsa yeni sohbet başlat (Memo normalde pencerenin %90'ında kendisi özetler — sohbetin altındaki bağlam halkasına bak).
