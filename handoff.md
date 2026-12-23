# Handoff — güncel durum

> Eski ayrıntılar: `handoff-archive.md`; yalnız hedefli ara. 23 Aralık sıkıştırmasından önceki "Açık işler" metninin tamamı da orada.

## Açık işler

**5.3.0 yayını — 23 Aralık akşamı burada duruldu (yayımlanmadı)**
- **Durum:** `main` hâlâ 5.2.0 kodu (yalnız bu handoff eklendi). 5.3.0'ın tamamı `release/5.3.0` (`27f4340c`); CI yeşil (kod `b12378b3`, koşu `51400025721`), beş platformun paketi derlendi (`check/builds-530`, eski sidecar piniyle). En güncel kod **`fix/last-look`**: üstüne başka web sitelerinden gelen istekleri reddeden güvenlik düzeltmesi (`2b0c6932`, CI `51408426997` yeşil), sürüm notu ve bu handoff. Yayın bunsuz çıkmamalı.
- **Gerçek deneme (bu ARM makine):** 5.3.0 açılıyor; model indirme, kendiliğinden başlama, durdurma, takvim, ağ aç/kapat çalıştı. 5.2.0 → 5.3.0 güncelleme, 5.2.0'a dönüş ve yeniden 5.3.0 veri kaybetmedi (sohbet, hafıza, takvim, rutin, sağlayıcı, MCP).
- **Nereden devam:**
  1. Son inceleme yarım kaldı: 3 alan bitti (yükseltme, birleştirme, güvenlik/kilit; 27 bulgu), "notlardaki iddialar + arayüz" alanı ve bulguları çürütme adımı bitmedi. Bulgular `/home/bugraa/memo-wt/audit/last-look.json`, kararlar `/home/bugraa/memo-wt/packages/last-look.md` (yalnız bu makinede).
  2. Düzeltmeler başlamadı, kod yazılmadı. Hazır boş dallar (yerel, tabanı `fix/last-look`): `fix/ll-privacy`, `fix/ll-app`, `fix/ll-install` (`/home/bugraa/memo-wt/ll-*`). Bunların dışında kalan ağ kısmı: telefon erişiminin yeniden başlatmadan sonra da sürmesi, eşleştirmenin ağ zaten açıkken de kaydedilmesi, kapatıldıktan sonra kalkan ngrok, kapanınca açık kalan akışlar.
  3. Birleştir → CI → beş platform derlemesi → sürüm notu tarihini düzelt.
  4. Yayın sırası: `vendor-cliproxy.yml` dry_run=false (R2'ye v8.1.36) → geçmiş temizliği (`/home/bugraa/memo-wt/hist/rewrite.sh`; provada 502 → 46 MB, tag ağaçları aynı) → `main` ve 33 tag'i zorla it (tag'leri tek seferde, itme sırasında derleme iş akışları kapalı) → birleşmiş iş dallarını uzaktan sil → `main` CI yeşil → tag `v5.3.0` → `scripts/verify_update_manifest.sh` (Go ister) → beacon en son.
- **Onay:** kullanıcı 23 Aralık'ta geçmiş temizliği + zorla itme ve 5.3.0 yayınını (R2, tag, duyuru) onayladı; tag'den hemen önce kural gereği yeniden sorulur.
- Yedek: `/home/bugraa/memo-repo-backup/original.git`. Özel notlar (depoya yazılmaz): `/home/bugraa/memo-wt/NOTES.md`.
- Kullanıcının elinde: özel notlardaki "iptal et" listesi (bekletme), gerçek cihaz kabulü, npm `memo-mcp` yayını, NLnet başvurusu (**son gün 3 Ocak 2027**, metni kendisi yazmalı), FUTO postası, Lemonade başvurusu.

**5.3.0'da bilerek bırakılanlar**
- Aile hesapları yalnız yetkiyle ayrılıyor; sohbet ve hafıza ortak. Ayrı veri klasörü yok. Gizli Mod sunucu geneli tek anahtar.
- Çok dilli embedding modeli ve sorgu/belge öneki (hafıza Türkçede ölçülmedi; `min_similarity` 0,25 tahmin).
- Uzak MCP (ikinci bilgisayardan), ICS aboneliği, uygulama kilidi, Google Live/OpenAI Realtime'ın Windows ve Mac sesi.
- CLI ajanların (Claude Code/Codex) ve kabuk komutlarının değiştirdiği dosyalar "Değişen dosyalar" listesinde yok; geri alma geçmişi toplam boyutla sınırlı değil (klasör başına 100 MB, 200 kayıt).
- Orchestra varsayılan OpenAI/Gemini/Grok model kimlikleri eski. Telegram/WhatsApp görev komutları yalnız Türkçe.
- Motorların kurulumda indirilmesi (`docs/plans/PLAN_engine_on_demand.md`): Adım 1 bitti (ses modeli ilk kullanımda iniyor, paketlerde yok); kalanı yapılmadı. Karar 8'in ("Metal kaldırılır") tersi yapıldı: Mac'te llama.cpp'nin resmî, Metal'li derlemesi kullanılıyor (`scripts/fetch_macos_engines.sh`); kullanıcı isterse yeniden konuşulur.

**Cihazda denenmedi (5.3.0)**
- Pencerenin öne gelmesi ve izin bildirimi (Win/Linux/Mac/telefon), Windows komut kuralları (cmd.exe), Mac başlatıcısı ve `~/Applications`, uygulama içi güncelleme, Docker/CasaOS ARM.
- MCP: Cursor, VS Code, Gemini CLI, opencode, Zed, Antigravity ayarları belgelerden yazıldı, canlı denenmedi.
- Telegram kodla bağlama, WhatsApp duraklat/çıkış/QR yenileme, Yandex/iCloud/şirket Gönderilenler klasörü, gerçek Drive yedek/geri yükleme.
- Küçük yerel modelin Dream ve REPLACE biçimine uyması; büyük PDF'ler; 780 MB NVIDIA motor kurulumu.

**Dijital İkiz / Mail (eski kayıtlar geçerli)**
- a7324752 SMTP ile gönderildi, eski pending kayda rağmen TEKRAR GÖNDERME. 453da7f6 farklı gönderen, pending/Drafts, onay gerekir.
- Kullanıcı kabulü: `docs/DIGITAL_TWIN_DEVICE_ACCEPTANCE.md` A–D. Günlük brifingin gerçek Telegram/WhatsApp/mail teslimi denenmedi.

**Performans / telemetri**
- Benchmark'ı kullanıcı duraklattı (29 Ekim): `docs/PERFORMANCE_BENCHMARK_CHECKPOINT.md`. Runner baştan siler, körlemesine çalıştırma.

**Motorlar**
- R2: llama b12359, whisper 1.9.5, nvidia b9441. `libggml-vulkan.so` yalnız yerel linux/cpu'da. Whisper kendi klasöründeki ggml arka uçlarını yükler: her yükseltmede dene.
- Windows/Mac için `ENGINES.txt` satırı yok; oralarda motor güncellemesi llama.cpp'nin kendi paketinden gelir.

**Küçük işler**
- `#77`–`#82`, `#85` `upstream-notice` ve #42–47 issue'larını kapatmak kullanıcı onayı ister. En az bir issue `good first issue` etiketi taşımalı.
- Kararsız testler: Tailscale Rebinds, livemode SendAudioRoutesToCurrentInner, BootstrapTokenAuth temp, DDG captcha, webchat PressingItAgain, köprünün yeniden başlatma testleri.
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

# Son oturum — 23 Aralık — 5.3.0: her özelliğe yeniden bakış
- **Ne:** 12 alan ve 4 kullanıcı gözüyle yapılan taramada ~190 kanıtlı bulgu çıktı; ayrı dallarda düzeltildi, gözden geçirildi ve `release/5.3.0`'da birleştirildi. Kullanıcıya görünen liste `versinNote/v5.3.0.md` ve `versinNote/tr/v5.3.0.md`.
- **En ağırları:** durdur düğmesi Claude Code/Codex'i durdurmuyordu; uzaktan erişimi kapatmak Tailscale tünelini açık bırakıyordu; web sunucusu yeniden başlayınca kendini kapalı sanıp ağdan çekilemiyordu; Gizli Mod yanıtı kaydedilebiliyordu; Dream ve /forget anı yok edebiliyordu; "yerel" seçiliyken metin buluta gidiyordu; başkasının mesajı takvimi değiştiriyordu; Mac'te yerel model hiç çalışmıyordu; ARM'a x86 motoru iniyordu.
- **Arayüz:** beş tasarım (Klasik, Sayfa, Yumuşak, Stüdyo, Konsol), 8 renk, yazı boyutu. `tool/gallery` gerçek uygulamayı PNG'ye çizer; "UI Gallery" iş akışı README resimlerini de üretir.
- **Mimari notlar:** tur süresi `internal/app/turn_budget.go`; bulut kapısı `internal/localonly`; açık rotalar `admin_gate_test.go` içindeki `openRoutes`; takvimde silinenler `deleted_at` (her sorgu elemeli); ağı oda ya da tünel açtıysa son kalan kapatır (`swarm_network.go`, `remote.go`).
- **Doğrulama:** uzak CI `51400025721` tamamen yeşil (Go `-race`, `govulncheck`, Flutter 1545 test); Linux/Windows/Android paketleri derlendi, macOS motoru CI'da gerçek modelle yanıt verdi. Bu makinede Go/Flutter yok, yerelde hiçbir şey çalıştırılmadı.
