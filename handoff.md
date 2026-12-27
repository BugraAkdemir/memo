# Handoff — güncel durum

> Eski ayrıntılar: `handoff-archive.md`; yalnız hedefli ara.

## Açık işler

**5.3.2 yayımlandı ve duyuruldu — 27 Aralık**
- Etiket `v5.3.2` → `50a68fdb`; altı derleme ve `main` CI yeşil (Linux `52127539268`, macOS `52127539214`, Windows `52127539073`, Docker `52127539141`, Android `52127539072`, iOS `52127539079`, CI `52127539155`). 7 R2 dosyası tazelendi, `scripts/verify_update_manifest.sh` üç imzalı manifesti doğruladı. Beacon `version.json` → `V5.3.2` (`BugraAkdemir/version` `45c09c3`); `components` bilerek aynı (`cliproxy` `v8.0.79`).
- Öne çıkanlar: Claude abonelikleri her kurulumda doğrudan CLIProxyAPI üzerinden (`7b234a42`, `subs_claude.go` kaldırıldı), işletim sistemi modu iyileştirmeleri, sohbet/izin/yerel model düzeltmeleri ve daha önce duyurulmamış `5.3.1` görev listesi onarımları.

**5.3.1 yayımlandı (5.3.2 içinde duyuruldu) — 25 Aralık**
- Etiket `v5.3.1` → `50823be2`; altı derleme yeşil, imzalı dosyalar doğrulandı. Ayrı duyurulmadı, `v5.3.2` ile birlikte beacon'a girdi.

**5.3.0 yayımlandı — 24 Aralık**
- Etiket `v5.3.0` → `c9f4adba`; altı derleme yeşil, imzalı dosyalar doğrulandı, duyuru 02:56'da. CLIProxy v8.1.36 paketin içinde ama ayrı bileşen olarak yayımlanmadı; duyurudaki `cliproxy` bilerek v8.0.79 (ne uygulama ne kurulum betiği geriye düşürür, denendi).
- 5.3.1'de gelenler: listeye yazılan mesajın yanıtında yalnız yanıt (`54172a9b`), bekleyen liste nedenini sözle söyler (`cd5d9703`), giden sağlayıcı listeyi hemen bitirir (`d6a4630a`).
- **Depo geçmişi yeniden yazıldı** (kişisel veri ve eski ikili dosyalar çıktı, 502 → 55 MB; `main` ve 33 tag zorla itildi). Eski klonlar, Pi'deki dahil, **yeniden klonlanmalı ve asla itilmemeli**. Arşivdeki 24 Aralık öncesi commit numaraları eski geçmişe ait: eşleme `~/Documents/memo-yedek/commit-map.txt`, eski geçmişin tamamı yanındaki `.bundle` (silme).
- GitHub'ın 24 PR ref'i ve 2 fork eski geçmişi hâlâ tutuyor; yalnız GitHub desteği silebilir. Eski geçmişteki anahtarların iptali kullanıcıda (Google istemci sırrı, Drive jetonları, ngrok jetonu, uzaktan erişim jetonu, Tailscale makine anahtarı, `providers.json` API anahtarları). İnceleme raporları: `~/Documents/memo-yedek/inceleme-5.3.0/`.
- `required_update` 5.3.0 için açılmaz: macOS 13 kullanıcısı ve servis olarak çalışan sunucu kilitlenir.
- Kullanıcının elinde: gerçek cihaz kabulü, npm `memo-mcp` yayını, NLnet başvurusu (**son gün 3 Ocak 2027**, metni kendisi yazmalı), FUTO postası, Lemonade başvurusu.

**5.3.0'da bilerek bırakılanlar / bilinen eksikler**
- Aile hesapları yalnız yetkiyle ayrılıyor; sohbet ve hafıza ortak, ayrı veri klasörü yok. Gizli Mod sunucu geneli tek anahtar. 5.3 öncesi rutinler sahibin yetkisiyle çalışır; rutinin sınırları sonradan kaldırılamaz. Alt ajandan sonraki devam yanıtı hesabın yetkisini taşımaz. Sistem komutu da ortak. Ajan/Modeller kutuları nereye kadar yetki verdiğini ekranda söylemiyor (yalnız `docs/SELF_HOSTED.md`); izni olmayan hesap reddedilecek bazı düğmeleri görüyor, değişen izin ekrana sonraki girişte yansıyor; `fetch_page` Ajan izni olmayana noktasız adları (`http://nas/`) da kapatır.
- Orchestra rolü olan Claude Code/Codex, "Yalnızca bu bilgisayarda" açılınca o çağrı bitene kadar durmaz. Eski Gizli Mod resimleri ve eski loglar yerinde kalır.
- `r2-memo-push/upload-memo.sh` ÇALIŞTIRMA: dosyaları eski, R2'yi geri alır; yayını yalnız CI yapar.
- Linux x64 paketinde kullanılmayan `binaries/linux/cpu-arm64` var (70 MB), çıkarılabilir.
- Ubuntu **Server**'da `libgomp1` yok, yerel motor açılmaz (5.2.0'da da öyle). Memo'nun "motoru yeniden kur" cümlesi (`local_model.go`, `ReasonLibraryMissing`) işe yaramaz; doğrusu `sudo apt install libgomp1` (denendi), `get-memo-server.sh` da söylemeli.
- Seçili karar modeli yanıt vermezse iş atlanır, yalnız log söyler. Yerel motor çökerse "local" liste beş dakika bekleyip biter.
- `memory.db` kaybolur ama notlar kalırsa not senkronu notları boşaltır (`internal/memory/mdmirror/sync.go`): düzeltilmeli.
- Ağ: açıkken IPv6'yı da dinler; aç/kapat ~3 sn; `--lan` sunucu, geri yüklenen yedekteki "Kapalı" girişi yalnız log uyarısıyla devralır; açık sunucuda bütün cihaz anahtarları silinirse geriye kurulum kodu / `memo remote add-device` kalır; aynı anda iki ngrok başlatma adresi gizleyebilir.
- Servis olarak "Şimdi güncelle" masaüstü penceresini kapatır; `--auto-shutdown` ile açılan Memo, ajan bağlıyken kapanmaz.
- Arayüz: 360 px + %130 yazıda bazı satırlar kesik (Öğrenme, GPU, Yedek, giriş düğmeleri); telefonda tablolar kelimeleri bölüyor (`tableColumnWidth`, sınırlı `IntrinsicColumnWidth`); sohbet adı yazılırken liste sırası değişirse yazılan ad gider (`chat_sidebar.dart:340`, `findChildIndexCallback`); tarayıcı sürümü yazı tipi/emoji için hâlâ fonts.gstatic.com'a gider.
- Çok dilli embedding modeli ve sorgu/belge öneki (`min_similarity` 0,25 tahmin); uzak MCP, ICS aboneliği, uygulama kilidi, Google Live/OpenAI Realtime'ın Windows ve Mac sesi, tarayıcıda ses.
- CLI ajanların ve kabuk komutlarının değiştirdiği dosyalar "Değişen dosyalar"da yok; geri alma geçmişi klasör başına 100 MB / 200 kayıt.
- Orchestra varsayılan OpenAI/Gemini/Grok model kimlikleri eski. Telegram/WhatsApp görev komutları yalnız Türkçe. Inno Setup sürümü iş akışında sabit değil.
- Motorların kurulumda indirilmesi (`docs/plans/PLAN_engine_on_demand.md`): Adım 1 bitti, kalanı yapılmadı. Mac'te llama.cpp'nin resmî Metal'li derlemesi kullanılıyor.

**Cihazda denenmedi (5.3.0)**
- Mac/iPhone'da ses (onnxruntime düzeltmesi yalnız derlemede doğrulandı), Intel Mac, macOS 14; Memo açıkken Windows Kurulum; systemd ile ve Mac/Windows'ta kendi kendine güncelleme (Linux masaüstünde yayımlanmış dosyalarla denendi); telefon eşleştirme + yeniden başlatma; Gizli Mod'da canlı ses.
- Pencerenin öne gelmesi ve izin bildirimi (Win/Linux/Mac/telefon), Windows komut kuralları (cmd.exe), Mac başlatıcısı ve `~/Applications`, Docker/CasaOS ARM.
- MCP: Cursor, VS Code, Gemini CLI, opencode, Zed, Antigravity ayarları belgelerden yazıldı, canlı denenmedi.
- Telegram kodla bağlama, WhatsApp duraklat/çıkış/QR yenileme, Yandex/iCloud/şirket Gönderilenler klasörü, gerçek Drive yedek/geri yükleme.
- Küçük yerel modelin Dream ve REPLACE biçimine uyması; büyük PDF'ler; 780 MB NVIDIA motor kurulumu.

**Dijital İkiz / Mail (eski kayıtlar geçerli)**
- a7324752 SMTP ile gönderildi, eski pending kayda rağmen TEKRAR GÖNDERME. 453da7f6 farklı gönderen, pending/Drafts, onay gerekir.
- Kullanıcı kabulü: `docs/DIGITAL_TWIN_DEVICE_ACCEPTANCE.md` A–D. Günlük brifingin gerçek Telegram/WhatsApp/mail teslimi denenmedi.

**Performans / telemetri**
- Benchmark'ı kullanıcı duraklattı (29 Ekim): `docs/PERFORMANCE_BENCHMARK_CHECKPOINT.md`. Runner baştan siler, körlemesine çalıştırma.

**Motorlar**
- R2: llama b12359, whisper 1.9.5, nvidia b9441. `libggml-vulkan.so` yalnız `linux/cpu`'da (5.3.0 paketinde de var). Whisper kendi klasöründeki ggml arka uçlarını yükler: her yükseltmede dene.
- Windows/Mac için `ENGINES.txt` satırı yok; oralarda motor güncellemesi llama.cpp'nin kendi paketinden gelir.

**Küçük işler**
- `#77`–`#82`, `#85` `upstream-notice` ve #42–47 issue'larını kapatmak kullanıcı onayı ister. En az bir issue `good first issue` etiketi taşımalı.
- Kararsız testler: Tailscale Rebinds, livemode SendAudioRoutesToCurrentInner, BootstrapTokenAuth temp, DDG captcha, webchat PressingItAgain, köprünün yeniden başlatma testleri, `TestSubscriptions_LoginToChat`.
- Obsidian klasörleri (`obsidian-doc*`) 5.3.0'a göre güncellenmedi.
- Demo #73/#74/#75, demo mailleri ve masaüstü fotoğraflarını onaysız temizleme.

## Kalıcı uyarılar
- Alt ajan çalıştırma (kullanıcı o oturumda açıkça istemedikçe); açık talep olmadan PR açma. Backend ve frontend birlikte doğrulanır, ağır doğrulama uzak CI'da; yerel CPU busy loop/stres yasak.
- `v*` tag'i ve R2'ye her yazım, o anda açık kullanıcı onayı ister. `main`'e push beta derlemelerini R2'ye yayımlar; `build-docker`'ı dalda başlatma. Sidecar pini değişince önce `vendor-cliproxy.yml` (dry_run=false), sonra main.
- Üçten fazla tag tek seferde itilirse GitHub tag iş akışlarını başlatmaz; tek tek itmek eski sürümü yeniden yayımlar.
- Görseller için `~/.config/Memo/image.key` gerekir; yalnız data kopyası açamaz.
- Telemetri: resmî derlemede açık başlar, kayıtlı "hayır" korunur; `MEMO_TELEMETRY=off` her şeyi kapatır. Kimliksiz install kaydı paylaşım kapalıyken de gider (`docs/TELEMETRY.md`).
- Sidecar soğuk listesi ~30 sn; kapasite/effort tam kimlikle, tahmin yok (`docs/SUBSCRIPTION_CAPABILITIES.md`). Kota auto-continue yalnız Memo açıkken.
- Beta: tarayıcı araçları/paneli ve Swarm kapalı başlar; `fetch_page` yedeği ve Chromium kurulumu kapısız.
- R2 adları: `memo.apk/ipa`, `memo.tar.gz`, `memo.AppImage`, `memo-mac.zip`, `memo.exe`, `memo_arm.zip` ve beta karşılıkları (`memo-beta.*`, `memo_beta.*`, `memo-mac_beta.zip`, `memo_arm_beta.zip`).
- Go sürümü `go.mod` + 7 iş akışında birlikte değişir. `linux tray_manager` appindicator3/ayatana ister.
- Testler: `authGateProvider` autoDispose'dur, testte `container.listen` ile tut; Dio'lu sağlayıcıyı `testWidgets` içinde `await` etme; ekranda birden çok bildirim kartı `NoticeStack` içine girer.

---

# Son oturum — 27 Aralık — Claude abonelikleri CLIProxyAPI'ye döndürüldü ve v5.3.2 yayımlandı
- **Ne:** `67f51fd2`/`fb736cda` ile sistem kurulumunda (`bysystem.Installed()`) eklenen Claude Code CLI zorlaması (`subs_claude.go`, `throughOwnProgram`, `subs_own_program*`) kaldırıldı (`7b234a42`); bağımsız Claude Code CLI sağlayıcısı, `ProblemCode`, `agentcli.Find`, `askedOnly` ve genel `GetCLIProvider` yönlendirmesi korundu. Ardından `v5.3.2` sürümü yükseltildi (`0ec42044`), EN/TR notları yazıldı (`50a68fdb`), etiketlenip yayımlandı ve `version.json` beacon'ı `V5.3.2`'ye alındı (`BugraAkdemir/version` `45c09c3`).
- **Doğrulama:** `7b234a42`: Go build/vet, `cliproxy`/`models` `-race`, hedefli abonelik/kurulum testleri, `flutter analyze lib/` (0 yeni uyarı/hata), `subscriptions_tab_test.dart` (12/12), L10n grep temiz. Uzak: `v5.3.2` altı platform derlemesi ve `main` CI yeşil; `scripts/verify_update_manifest.sh` 3/3 OK.
- **Not:** Yerelde `:8090` dolu olduğu için `TestSetRemoteAccess_OpenAlready/Tailscale_since_the_start` bağımsız olarak düştü; yeni düzeltmeyi kullanmak için yerel Memo yeniden derlenip başlatılmalı.

---

# Önceki oturum — 24 Aralık — 5.3.0: son incelemenin düzeltmeleri ve yayın
- **Ne:** 23 Aralık incelemesinin ve iki yeni taramanın (sürüm notu iddiaları, arayüz) bulguları düzeltildi (~70 commit). Kullanıcı bu oturumda alt ajanlara ve yerel teste izin verdi, "soru sorma, yayımla" dedi.
- **En ağırları** (tamamı sürüm notunda): log'da mesaj metni vardı; "Yalnızca bu bilgisayarda" CLI ajanını ve MCP'yi durdurmuyordu; izinsiz aile hesabı sahibin rutinini ve hafızasını kullanabiliyordu; servis altında "Şimdi güncelle" Memo'yu kapalı bırakıyordu; Mac/iPhone'da ses kütüphanesi paketlenmiyordu (`87fbfd2a`); eşitleme sürerken nota yazılan kayboluyordu; web izni olan ajan Memo'nun kendi adresinden takvimi okuyabiliyordu.
- **Kurallar (test tutuyor):** dolu düğmede yazı `MemoTheme.of(context).textInverse` (`palettes_contrast_test`); `flutter build web` hep `--no-web-resources-cdn` ile (`webapp_build_test.go`); log'a kullanıcı metni yazılmaz (`log_privacy_test.go`).
- **Doğrulama:** Etiketlenen commit'te GitHub CI yeşil (51463809730). Yerelde `f7fa314c`: 80 Go paketi, 1612 Flutter testi. Yayımlanan Linux paketi boş ortamda penceresiyle açıldı; yayımlanmış 5.2.0, gerçek imzalı dosyalarla "Şimdi güncelle"den 19 saniyede 5.3.0'a geçti, hafıza ve takvim yerindeydi. Temiz Ubuntu 24.04 kabında `get-memo.sh` hem sıfırdan hem çalışan Memo'nun üstüne kurdu (veri kaldı), kurulan pencere ve AppImage açıldı.
- **Yerelde test:** Go ve Flutter bu bilgisayarda kurulu (3.44.6; CI 3.50.4). İki koşu yan yana belleği dolduruyor; Go `-p 2`, Flutter `-j 3` ~10 dk.
