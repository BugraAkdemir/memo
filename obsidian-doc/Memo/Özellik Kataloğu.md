# Özellik Kataloğu

Memo'nun özellik-özellik tam listesi. Tam detay: `docs/tr/FEATURES.md`.

---

## 🧠 Zeka ve Hafıza

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Kalıcı RAG | ✅ | Her etkileşimin otomatik vektörleştirilmesi |
| Bağlamsal Hatırlama | ✅ | Her yanıttan önce Top-K benzerlik araması |
| Sonsuz Bağlam | ✅ | Model pencere sınırından bağımsız uzun süreli hafıza |
| Cross-Mode | ✅ | Harici sağlayıcı sohbeti + yerel embedding eşzamanlı |
| Gizli Mod | ✅ | Geçici oturumlar, sıfır kalıcılık |

## 🏭 Model Yönetimi (Fabrika)

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Yerel llama-server | ✅ | Yüksek performanslı GGUF çıkarımı |
| Özel Embedding Sunucusu | ✅ | Ayrı sunucu, sohbet performansı etkilenmez |
| HuggingFace Arama | ✅ | Uygulama içi model tarayıcısı |
| Arka Plan İndirme Yöneticisi | ✅ | Gerçek zamanlı ilerleme, başlat/durdur/güncelle |
| Sistem Tanılama | ✅ | NVIDIA/AMD VRAM algılama, uyumluluk rozetleri |

## 🔌 Harici Sağlayıcılar

| Sağlayıcı | Durum | Kimlik Doğrulama |
|-----------|-------|-----------------|
| OpenAI | ✅ | API anahtarı |
| Google Gemini | ✅ | API anahtarı |
| xAI Grok | ✅ | API anahtarı |
| Anthropic Claude | ✅ | API anahtarı |
| OpenRouter | ✅ | API anahtarı |
| Groq | ✅ | API anahtarı |
| Ollama | ✅ | URL |
| Özel (OpenAI uyumlu) | ✅ | Base URL |
| Özel (Anthropic uyumlu) | ✅ (bu branch'te yeni) | Base URL — OpenAI değil Anthropic Messages API formatı konuşan bir proxy için |
| OpenCode Zen (v3.3.3) | ✅ | API anahtarı — pay-as-you-go, bazı modeller ücretsiz; ücretsiz-sıralı model tarayıcı (v3.9.0) |
| OpenCode Go (v3.3.3) | ✅ | API anahtarı — abonelik tabanlı |
| Kilo Code (v3.9.0) | ✅ | API anahtarı — app.kilo.ai, pay-as-you-go, bazı modeller ücretsiz, ücretsiz modeller en üstte canlı model tarayıcı |
| Cline (v4.6.0) | ✅ | API anahtarı — api.cline.bot, OpenAI-uyumlu, model başına ücretsiz/ücretli katalog; Sağlayıcı Ekle ücretsiz katmanı olan sağlayıcıları yeşil rozetle gruplar ve **Ücretsiz model seç** düğmesi sunar (OpenRouter, Kilo Code, OpenCode Zen, Cline) |
| Claude Code CLI (Beta, v3.3.4) | ✅ | Yok — kurulu `claude` CLI'ını subprocess olarak çalıştırır |
| Codex CLI (Beta, v3.3.4) | ✅ | Yok — kurulu `codex` CLI'ını subprocess olarak çalıştırır |
| Abonelikler (v4.6.0) | ✅ | Antigravity, Claude ya da Codex hesabınla bir kez giriş (Memo'nun içindeki CLIProxyAPI yardımcısı); hesabın sunduğu her model model seçicide, `/model`'de ve yerel `/v1` ağ geçidinde görünür — ayrı API anahtarı yok. Beta gemini-sub / claude-sub sağlayıcılarının yerini aldı |

Router özellikleri: fallback zinciri, 3 hatada otomatik devre dışı bırakma, sağlık kontrolü goroutine'i. OpenCode Zen/Go, OpenRouter gibi model adını elle yazmak yerine sağlayıcının canlı model listesinden seçtiriyor. **Claude ve Gemini tool-calling** (öncesinde ikisinde de tamamen yoktu) bu branch'te düzeltildi. Claude Code/Codex CLI mimari olarak bambaşka — bkz. [[Harici Sağlayıcılar]].

## 🔁 Routines — Zamanlanmış Otomasyonlar (v3.3.3)

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Doğal dilde tanım | ✅ | "Her sabah 8'de günü özetle" gibi bir cümle yeterli |
| Masaüstü + Mobil | ✅ | Telefonda takvim hatırlatmaları doğrudan işletim sistemine zamanlanır |
| Cihaz saat dilimi | ✅ | Oluşturulduğu cihazın saat diliminde tetiklenir, her (yeniden) bağlantıda resenkronize olur |
| Basit prompt / tam agent | ✅ | İsteğe bağlı olarak araç kullanan tam bir agent çalışması olarak da tetiklenebilir |
| Dil desteği | ✅ | Routine metinleri (sistem promptu, bildirim başlıkları) artık uygulama dilini takip ediyor |

## 🌱 Proaktif Öğrenme, Ambient Nudge'lar ve Self-Insight (v3.3.3)

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Ambient nudge | ✅ | Varsayılan açık (ince seviye); bir örüntüyü kendiliğinden gündeme getirebilir |
| Öneri banner'ı | ✅ | Masaüstünde gerçek bir UI: Evet / Şimdi değil / Sorma |
| Doğrudan beyan edilen alışkanlık | ✅ | "Her gece 21:00 kodluyorum" gibi bir cümle istatistiksel örüntü beklemeden hemen güvenilir |
| `/insight` | ✅ | Ruh hali/hafıza geçmişinden gerçek bir örüntü varsa açıklar, yoksa uydurmaz |
| Minimal Mod / Gizli Mod etkileşimi | ✅ | Gizli Mod'da tamamen kapalı; Minimal Mod'da parça parça yeniden açılabilir |

## 🧘 Minimal Mod (v3.3.3)

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Ayarlar → Genel | ✅ | Kişilik/ruh hali/web arama talimatlarını tamamen atlar — sadece hafıza (açıksa) modele gider |
| Parça parça yeniden açma | ✅ | Persona/sistem promptu, yetenek duyuruları, pasif-özellik duyuruları, proaktif öğrenme ayrı ayrı yeniden açılabilir |

## 🧑‍💻 Geliştirici Araçları

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Kullanım İstatistikleri | ✅ | Ayarlar → İstatistikler: token/hız/model dağılımı, 30 günlük grafik (fl_chart) |
| Geliştirici API Ağ Geçidi | ✅ | Yan menüde ayrı bir ekran (Ayarlar içinde değil): hem Anthropic-uyumlu (`ANTHROPIC_BASE_URL`, Claude Code için) hem OpenAI-uyumlu (`/v1/models`, `/v1/chat/completions`) endpoint, canlı istek/yanıt günlüğü dahil — bkz. [[Geliştirici API Ağ Geçidi]] |
| İki ağ geçidi endpoint'i de loopback-olmayan çağıranlar için anahtar zorunlu | ✅ (v4.5.0 güvenlik düzeltmesi) | Önceden, uzaktan erişim açıkken ve anahtar gereksinimi kapalıyken OpenAI-uyumlu çift hiçbir kimlik bilgisi olmadan erişilebiliyordu |

## 🎙️ Sesli Mod / Live Mode v2 (v4.3.0 — eski Whisper→LLM→Piper relay'i tamamen değiştirdi)

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Native audio-to-audio model (Google Live / OpenAI Realtime) | ✅ (v4.3.0) | Tam ekran çağrı UI'ı, transkript sohbet baloncuğu olarak kalıyor (geçmişte tutuluyor) |
| Delegate modu (varsayılan) | ✅ | Live model'in tek aracı "bunu ana modele devret" — ana ajan gerçek işi yapar, live model kendi sesiyle anlatır |
| Standalone modu | ✅ | Live model'e Memo'nun tüm ajan araç seti verilir, kendisi çağırır — daha hızlı ama tehlikeli araçlar sesli onay ister |
| Ayarlanabilir barge-in hassasiyeti | ✅ | "Konuşmaya başlayınca dur" (varsayılan) ya da "sadece net konuşmada dur" |
| ElevenLabs / Özel motorlar | ✅ | Klasik ayrık (discrete) yol için |
| Uzun süren delege görevde çağrı düşmüyor | ✅ | "Hâlâ çalışıyorum" + gecikmeli sonuç, tüm çağrı asılı kalmıyor |
| Hafızaya besleme | ✅ | Live Mode konuşmaları da uzun-vadeli hafızaya kaydediliyor |

## 🖥️ Sohbet Sağlayıcısı Olarak Claude Code / Codex CLI (Beta, v3.3.4)

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Gerçek arka plan agent görevi | ✅ Beta | Kurulu `claude`/`codex` CLI'ı subprocess olarak çalıştırır, dosya okur/yazar, komut çalıştırır |
| Sohbet-bazlı | ✅ | Her sohbet kendi CLI sağlayıcısını/oturumunu/çalışma dizinini taşır |
| Sabit zaman aşımı yok | ✅ | Diğer yanıtların 5 dakikalık bütçesine tabi değil |
| CLI'ın kendi `/` komutları | ✅ | `.claude/commands` / `.codex/prompts`, skill'ler ve yerleşik komutlar |
| İnceleme arayüzü | ❌ | Dosya düzenlemelerini/komutları son metnin ötesinde gözden geçirecek UI henüz yok |

Detay: [[Harici Sağlayıcılar]]

## 🐝 Memo Swarm (Beta)

| Özellik | Durum | Açıklama |
|---------|-------|----------|
| Host / Katıl odası | ✅ Beta | Yan menü → Swarm; oda kodu ile birden fazla PC | 
| rpc-server (Join) | ✅ Beta | Katılan makinede model dosyası gerekmez |
| llama-server `--rpc` (Host) | ✅ Beta | Model host’ta; yük katmanları makineler arasında (llama.cpp RPC) |
| Beta anahtarı | ✅ | Ayarlar → **Beta Özellikler** (eski: Uzaktan Erişim altındaydı) |
| macOS | ❌ | UI gizli; RPC binary paketlenmiyor |

Sade dil + kurulum: [[Memo Swarm]].

## 🧰 Ajan Modu (Tool Calling)

| Özellik                       | Durum      |
| ----------------------------- | ---------- |
| Ana registry'de 40 yerleşik araç (`NewRegistry()` sayılarak doğrulandı, eski "27"den büyüdü): dosya/düzenleme/komut/arama/takvim/rutin/web-arama/fetch-page/sağlayıcı-ayarı/self-clone/görev-döngüsü, `save_code_plan`, `open_app`, yedi `browser_*` ve WhatsApp'ın dördü | ✅          |
| `open_app` — "Spotify'ı aç / tarayıcıyı aç" Windows/macOS/Linux'ta masaüstü uygulaması başlatır | ✅ (v4.6.0) — Medium tehlike seviyesi; Linux adları Desktop Entry üzerinden çözülür |
| Canlı etkileşimli tarayıcı paneli — Memo (ya da sen elle) sohbetin yanında yalıtılmış bir Chromium sekmesini sürer | ✅ (v4.6.0) — `browser_*` araçları, `browser_frame` SSE parçaları, ekran görüntüleri sohbet geçmişine girmez, yalnızca `http(s)` kabul edilir |
| Sohbet başına aktif skill'ler | ✅ (v4.6.0) — yeni sohbet hiçbiri olmadan başlar; Ayarlar › Skill'ler yalnızca listeler/kurar/kaldırır |
| WhatsApp'ın 4 aracı | ✅ — ana registry'de ve ayrıca kapsamlandırılmış ayrı bir registry'de |
| `create_routine`/`list_routines`/`cancel_routine` | ✅ (v3.9.0) — normal sohbetten ya da WhatsApp/Telegram kendine-sohbet asistanından kullanılabilir |
| Görev döngüsü kontrolü: `get_task_status`/`pause_task`/`resume_task`/`create_task_md`/`edit_task_md`/`start_self_driving_task` | ✅ (v4.4.0, bkz. aşağıdaki Self-Driving bölümü) |
| 3 seviyeli tehlike            | ✅          |
| 6 izin politikası             | ✅          |
| Yürütme sandbox'ı             | ✅          |
| Hız sınırlaması (30 çağrı/dk) | ✅          |
| Komut kara listesi (43 desen, eski "23"ten büyüdü) | ✅          |
| Denetim izi (1000 kayıt)      | ✅          |
| Ajan frontend UI (izin dialog'u, sohbet üst çubuğunda toggle) | ✅ |

## 🛠️ Code Mode: Plan / Auto / Build (v4.5.0)

| Özellik | Durum |
|---------|-------|
| Ctrl+Tab (ya da durum çubuğu çip'i) ile döngülenen üç alt-mod | ✅ |
| Plan — inceler, kaydedilmiş bir plan yazar, hiçbir dosyaya dokunmaz | ✅ |
| Auto — bugünkü bildik onayla-sonra-düzenle akışı | ✅ |
| Build — düzenlemeler + `run_command` beklemeden çalışır | ✅ |
| Alt-mod başına düzenlenebilir sistem promptu (Ayarlar) | ✅ |
| Auto-permission, biten bir planı aynı yanıt içinde doğrudan Build'e zincirler | ✅ |
| Yerel model + Plan modu + auto-permission zincirleme | ⚠️ — kod incelemesiyle doğru fallback davranışı doğrulandı, gerçek bir yerel modele karşı henüz canlı doğrulanmadı |

Detay: [[Ajan Modu]] §Code Mode.

## 🐾 Masaüstü Maskotu (v4.5.0)

| Özellik | Durum |
|---------|-------|
| Aynı süreci paylaşan her-zaman-üstte ikinci pencere | ✅ |
| Sohbet/WhatsApp/Telegram/görev-döngüsü genelinde canlı aktiviteyi yansıtır | ✅ |
| Sade-dilli durum balonu | ✅ |
| Boşta animasyon (göz kırpma/nefes/sallanma) | ✅ |
| Canlı önizlemeli iki seçilebilir cilt | ✅ |
| Live Mode'da eşlik eder | ✅ |
| Wayland'da gerçekten her-zaman-üstte (XWayland'a zorlama) | ✅ |

Detay: [[Masaüstü Maskotu]].

## 🚗 Self-Driving Görev Döngüsü (v4.4.0)

| Özellik | Durum |
|---------|-------|
| `Task.md` kontrol-kutusu şeması + `# key: value` header'ları (mod, bildirim, sağlayıcı kilidi, hafıza, plan otomatik-onay) | ✅ |
| Planlayıcı/uygulayıcı modu, `Plan.md` + plan-onay kapısı | ✅ |
| Alt-ajan orkestrasyonu (1 yazma-yetkili `coder`, ardından en fazla 3 paralel salt-okunur `analyzer`/`reviewer`/`test-runner`) | ✅ |
| Sohbet/kartta canlı aktivite (araç çağrıları, alt-ajan turları, "model üretiyor") | ✅ |
| Meşgul-sohbet kuyruklama, rate-limit bekle-ve-devam-et, geçici hata için artan retry, auth hatası için kullanıcı için park | ✅ |
| Hiçbir zaman sessizce başarısız olmuyor (her terminal durumda sohbet mesajı + push) | ✅ |
| Plan onayı sohbetten de yapılabiliyor (sadece Görevler sekmesinden değil) | ❌ — `BUG-PLAN9`, açık |
| Sohbet modeli ÇALIŞAN bir görevin canlı durumunu tahmin etmeden okuyabiliyor | ⚠️ — `get_task_status` aracı var ve `BUG-PLAN10`'un çözümü gibi görünüyor, ama canlı doğrulanmadı |
| Escalation sonrası ekranlar arası tutarlı adım/madde sayaçları | ❌ — `BUG-PLAN11`, açık |

Detay: [[Otonom Görev Döngüsü]] ve repo'nun `BUG_REPORT.md`'si.

## 🎵 Orkestra Modu (Multi-Model)

| Özellik | Durum |
|---------|-------|
| 8 uzman rolü | ✅ |
| Planla → Yürüt → Sentezle | ✅ |
| Paralel görev yürütme | ✅ |
| `depends_on` ile sıralı | ✅ |
| SSE ilerleme akışı | ✅ |
| Üstel geri bildirim ile yeniden deneme | ✅ |

## 💬 WhatsApp Entegrasyonu

| Özellik | Durum |
|---------|-------|
| QR eşleştirme | ✅ |
| Çift yönlü mesajlaşma | ✅ |
| Kişi adı çözümleme | ✅ |
| Beyaz liste dosya transferi | ✅ |
| 4 agent aracı | ✅ |
| Yerel SQLite depolama | ✅ |
| Kendine-sohbet asistanı (kendine yaz, tam asistan al) | ✅ (v3.9.0) |
| Sohbetten rutin oluşturma (`create_routine`/`list_routines`/`cancel_routine`) | ✅ (v3.9.0) |
| `/auto-perm` slash komutu | ✅ (v3.9.0) |

## ✈️ Telegram Entegrasyonu (v3.9.0)

| Özellik | Durum |
|---------|-------|
| Bot token eşleştirme (`@BotFather`) | ✅ |
| Sahip kilidi (ilk mesajı atan kalıcı sahip olur) | ✅ |
| Kendine-sohbet asistanı | ✅ |
| Sohbetten rutin oluşturma | ✅ |
| Yerel SQLite depolama, WhatsApp'tan izole | ✅ |
| `/model` ile modelleri listele ve değiştir (WhatsApp'ta da) | ✅ (v4.6.0) |
| Fotoğraf gönder → anlatır / altına değişiklik yaz → düzenler (görselden görsele) | ✅ (v4.6.0) |
| Sözle görsel iste → çizilip fotoğraf olarak döner (metinden görsele); `/image` ile zorla | ✅ (v4.6.0) |
| Hatalar sade cümleyle (400/401/403/404/429/5xx) | ✅ (v4.6.0) |
| `telegram_send` agent aracı | ❌ — WhatsApp'ın send/search/latest/messages araçlarının eşdeğeri henüz yok |

Detay: [[Telegram Entegrasyonu]]

## 🔐 Uzaktan Erişim ve Yedekleme

| Özellik | Durum |
|---------|-------|
| ngrok tüneli | ✅ |
| Tailscale tüneli | ✅ (v3.3.4: artık Beta değil — tek tıkla giriş, varsayılan olarak özel; Funnel (herkese açık adres) v5.3'ten beri bir seçim, otomatik yeniden bağlanma) |
| Token kimlik doğrulama (zorunlu) | ✅ (v3.3.3 güvenlik düzeltmesi — önceden token olmadan da erişilebiliyordu) |
| Çoklu hesap, admin/kullanıcı rolleri | ✅ (v3.5.5, Faz 5.1) — Settings → Accounts ya da `memo remote add-account` |
| Hesap bazlı ayrıntılı izinler (7 checkbox) | ✅ (v3.9.0, Faz 5.1.1) — backend'de zorlanır, sadece arayüzde gizlenmez |
| `.memo` dışa/içe aktarma (eksiksiz) | ✅ (v3.3.3: takvim/rutin/görev/izin/skill + `machine.key` artık dahil) |
| Tam silme (wipe) | ✅ (v3.3.4: Windows'ta dosya kilidi nedeniyle başarısız olma sorunu düzeltildi) |
| Google Drive E2E senkronizasyon | ✅ |
| AES-256-GCM şifreleme | ✅ |

## 🎨 UI ve Kullanıcı Deneyimi

| Özellik | Durum |
|---------|-------|
| Akışlı SSE yanıtları | ✅ — sabit toplam süreyle değil sessizlikle (300 sn) biter; 10 sn'lik `heartbeat` parçaları (v4.6.0) |
| Bağlam halkası + pencere (kullanılan / pencere, oluşum, boş alan, otomatik sıkıştırma payı, Abonelik kullanım limitleri) | ✅ (v4.6.0) — `GET /api/context`; bildirildiyse sağlayıcının gerçek sayısı, yoksa `~` tahmini |
| Pencerenin %90'ında otomatik sıkıştırma, her sağlayıcıda (yerel, API, Abonelikler) | ✅ (v4.6.0) — araç şeması dahil tüm istem; sağlayıcının önceki kendi sayısında da tetiklenir |
| Okunabilir sağlayıcı hataları (güvenlik, hak, hız sınırı, anahtar, model, bağlam, zaman aşımı, kesinti, ağ) | ✅ (v4.6.0) — arayüz dilinde cümle + `(HTTP n)`; ham metin günlükte |
| Geçen süreli canlı ilerleme satırı ve 30 sn'lik "sunucudan haber yok" uyarısı | ✅ (v4.6.0) |
| Hâlâ cevap üreten her sohbette kenar çubuğu döneni (arka plan görevleri, WhatsApp/Telegram, diğer sekmeler) | ✅ (v4.6.0) |
| Model seçici paneli (arama, katlanır sağlayıcı bölümleri, logolar, kalan-hak rozetleri) | ✅ (v4.6.0) |
| Geri sayımlı ve otomatik devam eden kullanım-sınırı kartı | ✅ (v4.6.0) — Abonelikler; yalnızca bellekte, Memo açıkken çalışır |
| Hafıza sekmesi: Bilinen Bilgiler / Sohbet Geçmişi, düzenleme ve seçerek silme | ✅ (v4.6.0) |
| Kullanım İstatistikleri: Prompt Önbelleği paneli | ✅ (v4.6.0) — sağlayıcı önbellek rakamı göndermezse "bildirilmedi" |
| Markdown işleme | ✅ |
| Görsel ekleme (vision) | ✅ |
| Dosya bağlamı ekleme | ✅ |
| Mesaj düzenleme/silme/dışa aktarma | ✅ |
| Gizli mod açma/kapama | ✅ |
| Kurulum sihirbazı (6 kişilik) | ✅ |
| Çoklu dil (TR/EN) | ✅ (924 anahtar) |
| Greige teması, Material 3 | ✅ |
| Telefonda Memo | ✅ — Android/iOS için derlenen aynı `frontend/` istemcisi (ayrı mobil uygulama 2026-09'da emekliye ayrıldı); OS seviyesi takvim hatırlatıcıları |
| Karanlık mod | ✅ |
| Sohbette `@` dosya bahsetme | ✅ (v3.3.4) |
| Aktif model/sağlayıcı pill'i | ✅ (v3.3.4) — sohbet üst çubuğunda tıkla-değiştir |
| Ayarlar aranabilir raf | ✅ (v3.3.4) — 20 düz sekme yerine gruplanmış, aranabilir liste |
| Agent modu toggle'ı (sohbet üst çubuğu) | ✅ (v3.3.3) |

## 🎵 Ses ve Multimodal

| Özellik | Durum |
|---------|-------|
| Yerel STT (sesden metne) | ✅ |
| Görsel yükleme (multimodal GGUF) | ✅ |
| Belge indeksleme | ✅ |

---

## 🆕 v5.0.0 eklemeleri

- **[[Dijital İkiz ve Mail]]** — Gmail, Outlook ya da herhangi bir IMAP hesabı; 3 katmanlı Gatekeeper, injection kalkanı ve giden sır taraması; mail ve WhatsApp'ta kişi başına tek zaman çizelgesi; senin üslubunla yanıtlar; uygulamadan, WhatsApp'tan ya da Telegram'dan 60 saniyelik geri alma süreli onay; takip radarı. **Varsayılan olarak kapalı.**
- **[[Günlük Brifing]]** — sabah kartı ve toplantı öncesi not; günün her yarım saati, altı bölüm, beş özel öğeye kadar, uygulamaya, Telegram'a, WhatsApp'a ve/veya maile teslimat, isteğe bağlı brifing modeli.
- **[[Kurulum Sihirbazı]]** — yeniden yazılmış ilk kurulum akışı; ilerleme gerçek uygulama durumundan okunur.
- **[[Proje Klasörleri]]** — kendi kuralları ve kendi hafızası olan `.memo/`; **[[Sohbet Alt Ajanları]]**; adıyla çağrılan skill'ler; Sohbet | Ajan başlangıç ekranıyla tek sohbet listesi ve canlı akan ajan.
- **[[Uygulama İçi Güncelleme]]** ve **[[Telemetri ve Gizlilik]]** — geri almalı imzalı güncelleme; resmî derlemelerde varsayılan olarak açık, tek anahtarla kapanan anonim günlük özet.
- **Yerel modeller, daha hızlı** — motor Memo'nun gerçekten gördüğü GPU'ya göre seçilir; Linux'ta Vulkan istem işleme ve n-gram spekülatif çözümleme.
