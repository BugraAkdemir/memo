# Handoff — güncel durum

> Eski ayrıntılar: `handoff-archive.md`; yalnız hedefli ara. 11 Kasım sıkıştırma öncesi açık işler de orada.

## Açık işler

**5.2.0 yayını — 4 Aralık**
- Tag `v5.2.0` (`7c99773f`) + GitHub release; Linux/Windows/Android ve R2 manifestleri doğrulandı (`verify_update_manifest.sh`). Beacon `version.json` V5.2.0 (`version` repo `ab48662`) canlı. Yayınlayan tag koşuları: Linux `47215145020`, Windows `47215145054`, Android `47215145141`, Docker `47215145049` (başarılı); macOS `47215145249`, iOS `47215144859` (başarısız). Yayın kapatıldı, yalnız mac açık.
- Açık: macOS/iOS tag derlemesi ONNX yüzünden düştü (düzeltme `dd265b7e` tag'den sonra); `update/app/5.2.0/darwin-arm64.json` yok, mac zip/ipa release'de yok. Kullanıcı "beacon şimdi, mac atla" dedi; mac kullanıcıları indirme sayfasına düşer. Tag taşıma/elle mac derlemesi kullanıcı onayı ister.

**mmproj / Windows frontend & masaüstü sahipliği — 11–14 Kasım**
- `docs/plans/PLAN_desktop_tray_lifecycle.md` Adım 1–5 `main` üzerinde tamamlandı (`9d9e3d0d`, `635a0cf6`, `d6ea5333`, `b209b35c`): Windows native tray, `StartupTiming`, normalleştirilmiş gömülü motor çözümü, çevrimdışı `Inter`/`SchibstedGrotesk` TTF fontları, `AppShell` `_visitedTabs` tembel sekme önbelleği + `CalendarReminderSync` + `--desktop-session` / `--owned` pipe-EOF oturum gözetmeni (`internal/procjob/session.go`, `EnsureSelf` `BREAKAWAY_OK` Job Object, Unix `-pgid`, `DetachedAttr`, `shutdownPreEngineTimeout`, Windows/Linux/macOS başlatıcıları `pkill`/`taskkill` olmadan).
- Açık kabul: fiziksel Windows (cold/warm `StartupTiming`, Explorer/overflow/mascot, crash/Task-Kill) ve fiziksel macOS (Force Quit + `open_app`/updater) kabulü, artı güncel çalışma için uzak CI koşusu. Linux/mac X-to-tray varsayılanı host doğrulamasına dek eski hâlinde; kayıtlı tercihler korunur.
- `docs/MMPROJ_WINDOWS_STARTUP_REVIEW.md` içindeki mmproj indirme/onarım ve Windows frontend başlangıç bulguları `main` üzerinde karşılandı (gerçek HF “ofical gemma 4ab” canlı kabulü yok). Önceden açık olan 3 sohbet/e2e testi, `internal/updater` testleri ve `GO-2026-6859` için Go `1.26.10`→`1.26.11` güncellemesi 17 Kasım oturumunda tamamlandı.

**Motorları kurulumda indirme (tag sürümleri) — 17 Kasım**
- Plan `docs/plans/PLAN_engine_on_demand.md` (`db8e55e8`), kararlar planda. Henüz kod yok, sıradaki Adım 1 (Whisper modelini motor klasöründen ayırmak). Beta değişmez; R2'ye her yazımdan önce kullanıcıya sor.

**MCP sunucusu (Claude Code/Codex/agy Memo'yu kullansın) — 3 Aralık**
- Plan `docs/plans/PLAN_mcp_server.md`: Adım 0–7, 9 ve 10'un kodu `main`'de (push yok); Adım 8 (pi) kullanıcı kararıyla atlandı. Belgeler `docs/MCP.md` + `docs/tr/MCP.md`.
- Açık (kullanıcı onayı/elinde): Claude Code ve Antigravity canlı kabulü (`~/.claude/settings.json` env'i Claude Code'u kapalı `127.0.0.1:8090` gateway'ine yönlendiriyor); gerçek `claude`/`codex` CLI ile `memo mcp install` (gerçek yapılandırmayı değiştirir); masaüstü uygulamada MCP ekranının gözle kontrolü; Telegram #onay kanalı; CI'da yalnız-backend Windows zip'i + imzalı arşivler, `get-memo-mcp.ps1`, `get-memo-mcp.sh`'ın R2'ye yüklenmesi; plan §8 kararları 1,2,4–7 (npm paket adı dahil).
- `~/Documents/memo-mcp` yerel repo (2 commit, GitHub'a açılmadı): npm başlatıcısı (indirme yapmaz, `private: true`), skill kopyası, örnekler, Registry taslağı.
- Ayrı görev önerisi: `agent.go`, `claudecodecli.go`, `settings.go`'daki 6 kilit-dışı `config.Save` yarışı (devgateway/mcp/reinitMemoryStore düzeltildi).

**Hafıza notları (önemli hafıza Markdown'da) + MCP eklemeleri — 3–4 Aralık**
- Plan `docs/plans/PLAN_memory_markdown.md` uygulandı (P0–P5, P4b; P6 git geçmişi yok, §13 sapmalar). Kod: `internal/memory/pinned_md.go`, `internal/memory/mdmirror/` (not okuma/yazma, üç yönlü senkron `data/memory/mirror-state.json`, 2 sn polling, vault symlink), `internal/app/memory_notes.go`, `cli_notes.go` (`memo notes [sync|vault <dir>]`), `/api/memory/notes{,/sync,/vault}`, Ayarlar › Hafıza › Bilgiler kartı. Belge: `docs/MEMORY_NOTES.md` + `docs/tr/`.
- Aynı oturumda MCP: `settings` grubu (`memo_settings`/`memo_set_feature`), hafıza kapsamı `all` (proje etiketli, ilişkili proje "Related project"), `memory_save` `kind`/`url`, `agent:<ad>` etiketi, install'da `MEMO_DATA_DIR` sabitleme, ayar setter'ları cfgMu altında kaydediyor.
- Canlı kabul (repo `data/`): 5 gerçek sabitlenmiş bilgi `data/memory/notes/General memory · AI notes.md`'ye aktarıldı; notta ekleme/düzenleme/silme birkaç saniyede bilinen bilgilere yansıdı (test satırı silindi, kayıt `pending_deletion=1` duruyor). Claude Code MCP canlı: settings + memory araçları gerçek istekle çalıştı. Bu oturumun MCP köprüsü backend yeniden başlatılınca koptu; yeni MCP araçları için Claude Code'u yeniden başlat.
- Açık: "Memo ilişkili proje önersin" ve sohbet ajanına ayrı "kaynağı kaydet" aracı yapılmadı; `memo mcp setup` sihirbazı yalnız none/general soruyor; Windows'ta junction ve fiziksel Obsidian kabulü yok; hiçbir şey push edilmedi. `~/Documents/memo-mcp` belgeleri (EN/TR, `5a727c2`, `1b563cc`) güncel, push yok.

**AMD Lemonade Developer Challenge başvurusu — 23 Kasım**
- Başvuru metni hazır (git dışı): `build_output/marketing/lemonade-challenge/submission-{en,tr}.md`; bağlantılar 200 döndü. Metin Lemonade desteğini "geliştiriliyor" diye anlatır: depoda Lemonade kodu YOK, Lemonade bu makinede kurulu değil, bağlantı hiç denenmedi. Lemonade `v2026.47.1` belgelerine göre OpenAI uyumlu adres `http://localhost:13305/v1`. Sıradaki (kullanıcı onayıyla): sağlayıcı ön ayarı + canlı deneme, sonra metindeki "Status" paragrafını güncelle. Lisans notu: yarışma MIT'e bağlantı veriyor, Memo AGPL-3.0.

**Sponsor / tanıtım başvuruları — 23 Kasım**
- README + READmeTR'ye "Support Memo / Memo'ya Destek Ol" bölümü eklendi (GitHub Sponsors sayfası açık). FUTO e-posta taslağı git dışında: `build_output/marketing/sponsorship/futo-email-draft.md` (kullanıcı kendi postasından `grantapps@futo.org`'a gönderecek; bütçe paragrafı boş).
- **Ajan bu başvuruları yazamaz/gönderemez, kullanıcı kendi yazmalı:** NLnet (GenAI politikası v2.0: başvuruda çeviri dahil yapay zekâ yasak, fonlanan işte yapay zekâyla kod/belge üretimi yasak, kod tabanındaki yapay zekâ kodu beyan edilir; son tarih 3 Ocak 2027), awesome-selfhosted (LLM katkısı ban sebebi, PR şablonunda "insan yaptı" beyanı), Hacker News (üretilmiş metin yasak). Nesnel şartlar sağlanıyor: ilk sürüm 23 Mayıs 2026, önceki başvuru yok, etiket `generative-ai`, lisans `AGPL-3.0`.

**Tanıtım filmi / Reels**
- 4 Python/Rust Reels ve paket: build_output/marketing/python-rust-reels/; son kareler/altyazı/ZIP doğrulandı, kullanıcı geri bildirimi bekleniyor. Plan docs/plans/PLAN_python_rust_reels.md; önceki oturum ayrıntısı arşivde.
- Memo tanıtım planı 5a6f35ba + tarih süzgeci e68c0482 önceki kayıtta push edilmemiş; bu oturumda kontrol yok. Telefon bölümü çizim, gerçek kayıt kullanıcıda (§6); Whisper/SRT açık.
- Demo #73/#74/#75 (#74 #onay 74), sohbet/hafıza/takvim, iki kutuda mail ve masaüstü fotoğrafları onaysız temizleme. Config önceki hâlinde, akdemirbugra14 full_auto (önceki kayıt).
- Önceki hatalar: izin timeout'u sağlayıcı hatası görünüyor; Phi-3 mini 4k/Türkçe; Gizli Mod alt ajan; çift takvim; boş veride onboarding completed belirsiz. Ayrıntı arşivde.

**Dijital İkiz / Mail**
- Günlük brifing kod/test bitti (7 Kasım), gerçek Telegram/WhatsApp/mail teslimi, model ve native sihirbaz/panel kabulü yok. Temiz veriyle kullanıcı denemesi bekleniyor.
- PLAN_mail_and_autonomous_system.md Adım9 dahil kod+canlı doğrulandı; açık kullanıcı kabulü docs/DIGITAL_TWIN_DEVICE_ACCEPTANCE.md A+B (Adım3–4), C+D (#onay/ses/WhatsApp/Telegram), radarın vade anı.
- Gmail 5↔14 + Subscriptions/gece E2E: docs/plans/PLAN_e2e_overnight.md. Ana ayarlar geri alındı; onay timeout15sn e16125d6. Giriş incelemesi “bak ve söyle”yi bir kez saldırı saydı. Ana TZ UTC; Istanbul önerilir, sihirbaz mail varken sorar.
- a7324752 SMTP gönderildi, eski pending kayda rağmen TEKRAR GÖNDERME; yeni akış geçmişten engeller. 453da7f6 farklı gönderen pending/Drafts; SMTP/skor yok, onay gerekir.
- Adım5 docs/DIGITAL_TWIN_AUTONOMY.md gerçek IMAP/model/Drafts/eski manuel SMTP/teslim PASS; varsayılan kapalı, ayrı model/yerel Whisper/ffmpeg/Telegram sahip.
- Adım6 docs/DIGITAL_TWIN_APPROVAL.md teknik/CI PASS; gerçek kanal/native/ses kabulü açık; iptal uzak Drafts/takvimi silmez, belirsiz gönderim tekrarlanmaz. Adım3–4 contacts/mail security cihaz kabulü açık; isim backfill yok, saldırı engeli PASS. Sonraki kullanıcı geri bildirimi.

**Performans / telemetri**
- Benchmark kullanıcı duraklattı (29 Ekim): docs/PERFORMANCE_BENCHMARK_CHECKPOINT.md + data/performance-benchmark/PAUSED.json. Kayıt aşama1, data aşama2; kalibrasyon/resume/aşama2–3/rapor açık. Runner baştan siler, körlemesine çalıştırma.
- Telemetri sunucusu /v1/install dahil doğrulandı (9 Kasım teyidi); yeniden açık sunma. Demo30cihaz silindi. Kullanıcıda Cloudflare token silme, DB/panel parola ve .env.local temizliği.
- Resmî derlemede paylaşım sorusuz açık, kayıtlı hayır korunur; kaynak kapalı, MEMO_TELEMETRY=off her şeyi engeller. Kimliksiz install paylaşım kapalıyken de gider; ilk gün rapor yok. docs/TELEMETRY.md + PLAN_telemetry.md.
- Eksik: Whisper start/exit, Dart/motor crash, offered/downloaded, needs_newer_app/not_for_this_machine, yerel paketlerin official damgası, site gizlilik. v5.0.0 EN/TR notları 7 Kasım yazıldı, tag tarihinde güncelle; varsayılan açık geçiş açıklanmalı. Canlı tel/native/Windows/macOS/tag damgası/ertesi gün yok; izole fake PASS.

**Yerel motor / alt ajan**
- libggml-vulkan.so yalnız yerel linux/cpu; R2/~/.memo yok. vendor_llama+rclone+publish_component; requires-app yeni kodlu sürüm olmalı (eski CPU/Whisper sessiz GPU'ya geçebilir).
- Linux cpu/amd/arm llama b12359 (v1.0.0 stable), nvidia b9441, cpu whisper 1.9.5, cliproxy v8.0.79; Whisper ggml arka uçlarını yükler, her yükseltmede dene. Statik Whisper eski CPU AVX2/FMA/F16C riski, ROCm10 (~1,2GB), ayrık Vulkan/MoE/CUDA/ROCm spekülasyon/gerçek araç modeli/Whisper konuşması/Windows/macOS probe ölçülmedi; --no-gpu kalır.
- Alt ajan web kısa PASS; uzun/native ve gerçek Antigravity/Waydroid kalite/hız, 300dk geçmişi kanıtsız. docs/CHAT_SUBAGENTS.md + PLAN_chat_subagents.md + TASKLOOP_PERFORMANCE_REVIEW.md. Ana inceleme spinner var Durdur yok; kesinti/sonraki sonuç eksik; kesilen inceleme sonraki sonuç tutmaz, Resume main review gerekir, ana ajan resume yok; çocuk kayıt context canceled olabilir.

**Proje / skill / akış / REPL**
- PLAN_project_folders.md P0–P5 bitti. Açık: Flutter proje skill / menüsü, proje izin UI, provider_policy, skill tasarım kapsamı.
- GitHub skill zip/onay, modelin .memo/AGENTS.md/izin uyumu, kullanıcı DB göçü, Windows/macOS Guard denenmedi; migration yedeği yerel, silinmez. Proje hafıza izolasyon kuralları AGENTS.md'de.
- Birleşik liste web PASS; native/öneri/animasyon yok. LLM sohbet başlığı kullanıcı kararı ister; şimdiki ilk kelimeler.
- Skill: / imleç/IME/cümle ortası, stop, use_skill canlı yok; adsız ≤3 kelime eşleme, model yok. Dosya/resim tespiti yok; prompt'tan düşen kullanılıyor kalabilir, hata/timeout skill_used kaybolabilir, stop TR. Toggle yok; /skill:on|off|add|remove + REPL /skill.
- PLAN_agent_streaming.md + PLAN_cli_coding.md: gerçek sağlayıcı/REPL/skill, Windows/macOS terminal, timeline ve Claude Code/opencode kalite/maliyet ölçülmedi; Gemini thoughtSignature ve CLI skill satır seçimi yok. REPL kullanım kuralları AGENTS.md'de.
- Subscriptions/Gemini streamed=true cached_tok=0 (önce %85), rapor/maliyet belirsiz; anlatım/düşünce yok, nudge etkisi açık; istenen flash-high yerine flash-n nedeni bilinmiyor.

**Güncelleme / saha / küçük işler**
- 4.7.0 yayında: docs/AUTO_UPDATE.md + PLAN_auto_update.md. Gerçek Windows Setup/ShellExecute, macOS, motor sonrası restart/Flutter yok; macOS script launcher yok. Windows/macOS ENGINES kanıtsız, işaret olmadan update yok. #42–47 açık, indirme bitince onaysız kapanır; Docker kapalıydı. İmza ~/.config/memo-release/update-signing.key + Actions; key geçişi eski imzalı sürüm ister.
- PLAN_v4_6_completion.md cihaz/OAuth/kota/model kalitesi belirsiz: mobil/emülatör, MemoRoot yenileme, HTTP, Auto Route kalite/kota/soğuk GGUF, karar/doğrulama hız/maliyet ve sihirbaz/abonelik login açık. Webchat yalnız fake/signed-out; gerçek signed-in yok. Uzak token/clipboard fallback/Telegram/WhatsApp/görsel/kota native yok; Antigravity image500, WA fake yok. Sidecar Windows/macOS/arm CI-only; Claude login/kota yok; Codex yalnız30d,5s/7g yok.
- Pi embedding build/reboot yok; eski embedding_auto_start:false ezilmez. Eski origin token kullanıcıda; satılan alan adındaki eski REPL indirmelerini kaldır/duyur. Yapıştırma Done'a dek açık; login s.tail erken okuma yok; Minimal auto-compact atlar, görsel modeli etiketsiz, ikinci menü ortak liste.
- MEMO_DATA_DIR testlerinde ResetForTests eksikleri sızdırabilir. ngrok NoServer yerel API yüzünden düşebilir, tünele dokunma. wav_player yoğun derlemede 2sn timeout gördü.
- Flaky: Tailscale Rebinds eski8/150 yeni2/150, livemode SendAudioRoutesToCurrentInner, BootstrapTokenAuth temp, DDG captcha, webchat PressingItAgain. Yerel yük testi/yeşile dek tekrar yasak. TamperedDownload 29 Ekim düzeltildi eski36/150 yeni0/150.
- `#77`–`#82` ve `#85` `upstream-notice` issue'larının kapatılması (kullanıcı onayıyla).

## Kalıcı uyarılar
- Alt ajan çalıştırma; açık talep olmadan PR açma. Backend+frontend birlikte doğrulanır, ağır doğrulama uzak CI'da; yerel CPU busy loop/stres yasak. Kullanıcı senaryo geri bildirimi beklenir; sonraki adıma kendiliğinden geçme.
- Görseller için ~/.config/Memo/image.key gerekir; yalnız data kopyası açamaz. Taşınabilir/şifreli bulut yedeği anahtarsız aktarır, eski yedek kurtarabilir; eski sürüm mühürlü görseli bozuk görür.
- Kota auto-continue yalnız Memo açık; CLI ajan/WA/Self-Driving dışı. Görsel niyeti kelime bazlı; negatif test, /image zorlar. Sidecar soğuk liste ~30sn, kapasite/effort tam id, offline snapshot; tahmin yok (SUBSCRIPTION_CAPABILITIES.md).
- Beta: open_app+7 browser_* araç/panel/session gizli, kapanınca session biter; fetch_page fallback/Chromium kurulum kapısız. Native yok; PROJECT_MAP/UI_FEATURES/ROADMAP EN/TR ve Obsidian eski satırlar açık.
- Mobil tag memo.apk/ipa, main memo-beta.apk/ipa; eski memo-android*/ios* R2 güncellenmez. Masaüstü memo.AppImage/memo_beta.AppImage, memo.tar.gz/memo_beta.tar.gz, memo-mac.zip/memo-mac_beta.zip, memo.exe/memo-beta.exe, memo_arm.zip/memo_arm_beta.zip.
- Linux tray_manager appindicator3/ayatana ister; paket değişirse frontend/build/linux CMake önbelleğini silip derle. Go go.mod +7 workflow birlikte; Docker1.26-bookworm kayar. v* tag push her defasında açık kullanıcı talebi ister.

---

# Son oturum — 3 Aralık — MCP sunucusu (Adım 0–7, 9, 10 kodu)
- **Ne:** Memo artık MCP sunucusu: `/mcp` (Streamable HTTP, yalnız loopback, istemci başına hash'li token) + `memo mcp` stdio köprüsü (backend'i gerekirse başlatır, iş bitince kapanır). Gruplar: varsayılan `web, memory, calendar, skills`; opt-in `memory_write, dev, mail, messages, contacts, media, ask, actions`. Hafıza `.memo/` projesinde yalnız proje havuzu (MCP roots ya da köprünün `X-Memo-Workdir`'i; Codex roots göndermiyor). Mail/mesaj çıktısı `<untrusted>` çitli; `actions` her çağrıda onay (elicitation ya da Memo kuyruğu, 2 dk = ret; Memo auto-izinleri geçersiz). `create_routine` bilinçli dışarıda (rutin `autoApproveTools=true`). Ayarlar › Geliştirici › MCP ekranı + onay penceresi; `memo mcp setup|install|uninstall|client|approvals`; gömülü ajan skill'i.
- **Commit'ler:** `a0e358b8` plan, `7864a52c` sunucu, `7723d0c2` köprü, `55dbc8eb` hafıza, `bbe028dc` takvim/skill, `ae4703e9` opt-in gruplar, `82944a9a` onaylı yazma, `fb826638` Flutter, `226246f8` belgeler, `e4f228a5` install/setup/skill, `f29b6543` script + bu handoff. Push yok.
- **Doğrulama:** her adımda `go build/vet ./...` + `-race` (main, mcpserver, config, replcli, webserver, app, e2e) PASS; `flutter analyze` temiz, `flutter test` +1069 ~1. Canlı: gerçek Codex 0.162.1 HTTP ve stdio ile `web_search`/`fetch_page`/`memory_search` (izolasyon dahil) PASS. `-race` iki gerçek yarış buldu (kilit dışı `config.Save`; `reinitMemoryStore`) — düzeltildi. Adım 6 doğrulamasında bilinen kararsız `TestEnsureTailscaleWebServerBind_RebindsFromLoopback` bir kez düştü; yüksüz 100/100 şimdi ve önceki commit'te geçti (MCP ile ilgisiz).
