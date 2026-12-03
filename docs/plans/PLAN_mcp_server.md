# PLAN — Memo MCP sunucusu (Claude Code / Codex / Antigravity / pi)

> Durum: **taslak, kod yok** (3 Aralık 2026). Kararlar §8'de kullanıcı onayı bekliyor.
> Amaç: Memo backend'ini bir MCP sunucusu olarak açmak. Kullanıcı hangi ajanı kullanırsa
> kullansın (Claude Code, Codex, Antigravity/`agy`, pi, opencode…) Memo'nun web
> araması, hafızası, takvimi, maili, görsel/ses araçları o ajandan çağrılabilsin.
> Önceki fikir notu: `docs/task.md` §9 (uygulanmadı; bu plan onun yerine geçer).

## 0. Neden Memo MCP? (diğer ajanlarda olmayanlar)

Dosya okuma/yazma, shell, git, plan/todo her kodlama ajanında zaten var; MCP'de bunlar **açılmaz** (§4). Satış cümlesi: **dış ajanlar kodu biliyor, Memo seni biliyor.**

| # | Memo'ya özgü yetenek | Örnek kullanım | Grup |
|---|---|---|---|
| 1 | **Kalıcı hafıza**: geçmiş konuşmalarda anlamsal/FTS arama, sabit gerçekler, proje hafızası, `memory_save` ile **ajanlar arası ortak hafıza** | Claude Code'da öğrenilen tercih ertesi gün Codex'te de bilinir | varsayılan açık (yazma opt-in) |
| 2 | **Dijital ikiz**: çok hesaplı mail, WhatsApp, Telegram, kişiler, taahhütler, onay bekleyen yanıtlar, kişi zaman çizelgesi | "Ahmet'in dünkü mailindeki formata göre şu kodu düzelt" | opt-in |
| 3 | **Zaman**: takvim, boş saat kontrolü, rutin/hatırlatıcılar | "Bu PR'ı cuma 10'a hatırlat" → Memo'nun telefon/Telegram bildirimi | okuma açık, yazma onaylı |
| 4 | **Ücretsiz yerel web araması + gerçek Chromium ile JS'li sayfa okuma** (Markdown) | Codex/pi'de yerleşik arama yok veya ücretli | varsayılan açık |
| 5 | **Medya**: görsel üretme/düzenleme, yerel Whisper (çevrimdışı, ücretsiz) STT, TTS | Ses kaydından toplantı notu çıkarmak | opt-in |
| 6 | **`ask_memo`**: yerel GGUF (ücretsiz, veri dışarı çıkmaz) veya abonelik modelleriyle ikinci görüş | Claude Code içinden Gemini'ye danışmak | opt-in |
| 7 | **Skill'ler her yerde**: Memo skill'leri her istemcide slash komutu | Tek yerde yaz, her ajanda kullan | varsayılan açık |
| 8 | **Otonom işler**: görev döngüsü durumu, self-driving görev başlatma, tüm kayıtlı projelerin commit edilmemiş işleri tek bakışta | Uzun işi Memo'ya devredip kendi ajanında devam etmek | okuma açık, başlatma onaylı |

## 1. Taramadan çıkan mevcut durum

| Bulgu | Yer | Sonuç |
|---|---|---|
| Memo'da **MCP sunucusu da istemcisi de yok**. `mcp` yalnız Claude Code slash komut listesinde geçiyor. | `internal/agentcli/commands_reported.go:91` | Sıfırdan paket: `internal/mcpserver` |
| Tüm ajan araçları tek `ToolRegistry`'de, **JSON Schema** parametreleri ve `DangerLevel` (Safe/Medium/High) ile tanımlı (~90 araç). | `internal/agent/tools.go`, `communication.go`, `tools/*.go` | MCP `tools/list` doğrudan buradan üretilebilir; şema dönüşümüne neredeyse gerek yok |
| Araçlar zaten **grup** hâlinde: `files_read`, `files_write`, `shell`, `web`, `calendar`, `mail`, `messaging`, `contacts`, `subagents`, `tasks`, `skills`, `system`, `browser`, `os`. | `internal/agent/compact_tools.go:33-55` | MCP izin profilleri bu gruplarla aynı olur; yeni kavram icat etmeye gerek yok |
| **`Executor.ExecuteToolCall`**: tek araç çağrısını sohbet döngüsü olmadan çalıştırır; rate limit, izin kontrolü, 60 sn otomatik ret, denetim günlüğü (audit log) ve `permission_request` olayı hazır gelir. Live Mode standalone yolu zaten bunu kullanıyor. | `internal/agent/execute_tool_call.go:34` | **MCP `tools/call` = `ExecuteToolCall`**. İzin akışı ve günlük hazır gelir |
| Hafıza bir **araç değil**; her sohbette otomatik enjekte ediliyor. HTTP'de `/api/memory/search`, `/explicit/save`, `/known-facts` var. `FilteredMemorySearch` **proje kapsamı (Scope) almıyor**. | `internal/memory/store.go` (`RetrieveContext(sc Scope…)`, `SaveExplicit(sc…)`), `webserver/bridge.go:101-117` | MCP'ye özel `memory_search` / `memory_save` araçları yazılmalı ve **Scope** zorunlu olmalı (proje izolasyonu kuralı) |
| **Dev Gateway** zaten var: OpenAI/Anthropic uyumlu `/v1/chat/completions`, token, `require_api_key`, `use_memory`, loopback dışı istekte anahtar şartı. | `webserver/devgateway_handlers.go`, `anthropicapi/` | MCP token'ı ve "Ayarlar > Geliştirici" sekmesi bunun yanına oturur; loopback mantığı yeniden kullanılır |
| Hesap/izin sistemi: `AccountPermissions{Models, Memory, Agent, Calendar, WhatsApp…}`, `requirePermissionStrict` (hafıza okumayı da kapatır), `adminOnly`. | `config/config.go:741`, `webserver/handlers_auth.go:229-330` | MCP istemcisi bir "cihaz/hesap" gibi kimliklenir; aynı izin kutuları uygulanır |
| Web araması `websearch.Search(ctx, q, n)`, sayfa okuma `fetch_page` (+ `fetchbudget`, gosearch v0.4.0 Markdown). | `internal/websearch/search.go:40`, `agent/tools/fetchpage.go` | En kolay ve en değerli ilk araç |
| Görsel üretim `/v1/images/generations|edits`, STT `/api/transcribe`, TTS `/api/tts/synthesize`. | `app/imagegen.go`, webserver | Dosya yolu giriş/çıkışlı MCP araçlarına sarılabilir |
| Skill sistemi: `ListSkills/GetSkill`, sohbet başına aktif skill. | `webserver/bridge.go:431-437` | MCP **prompts** olarak açılır (Claude Code'da `/mcp__memo__<skill>` gibi görünür) |

### Son değişiklikler (bağlam)
Son 15 commit: mail ekranı (tablo motoru, görseller, yeniden tasarım), Linux GDK pano uyarı filtresi, `v5.1.0` yayını, `gosearch/browser v0.4.0` ve README destek bölümü. **Hiçbiri MCP ile çakışmıyor.** Tek temas noktası `gosearch v0.4.0` Markdown çıktısı; `fetch_page` MCP üzerinden de Markdown döneceği için işe yarıyor.

## 2. Mimari

```
Claude Code / Codex / agy ──(Streamable HTTP, Bearer token)──┐
                                                              ├─► webserver  /mcp  ─► internal/mcpserver
Codex / stdio isteyenler ──(stdio)── `memo mcp` köprüsü ─────┘                          │
pi (MCP yok) ── `memo tool <ad> --json` CLI + pi skill ──────────► aynı /mcp            │
                                                                                         ▼
                                               profil/izin süzgeci ─► Executor.ExecuteToolCall(sessionID="mcp:<istemci>")
                                                                     └► MCP'ye özel araçlar (memory_*, image_*, stt, tts, ask_memo)
```

- **Tek sahip kuralı:** SQLite hafıza, embedding motoru, IMAP ve WhatsApp oturumu çalışan backend'de yaşar. `memo mcp` stdio köprüsü **veritabanı açmaz**, yalnız yerel backend'e proxy olur (iki süreç aynı DB'ye yazmasın). Backend çalışmıyorsa köprü onu ayrık (detached) başlatır; masaüstü Memo'nun backend'i açıksa ona bağlanır, ikinci backend açmaz (§10).
- **Kod yeri:** MCP kodu **bu repoda** (`internal/mcpserver`, `cmd`'deki `memo mcp` alt komutu). Ayrı `memo-mcp` reposu yalnız dağıtım ve vitrin içindir, kod içermez (§10).
- **Taşıma:** birincil Streamable HTTP (`/mcp`, mevcut port, varsayılan yalnız loopback). İkincil stdio köprüsü (`memo mcp --client codex`).
- **Kimlik:** istemci başına token (`mcp_clients` kaydı: ad, token hash, izinli gruplar, hafıza kapsamı, oluşturma/son kullanım). Uzaktan (Tailscale/ngrok) erişim yalnız mevcut remoteauth ile ve açık seçimle.
- **Oturum:** her MCP bağlantısı `mcp:<istemci-id>` sessionID'si alır. Böylece "her zaman izin ver" kararları, rate limit ve audit log istemci bazında ayrışır.
- **Kütüphane:** resmî `github.com/modelcontextprotocol/go-sdk` (Adım 0'da sürüm, lisans ve Go 1.26 uyumu doğrulanacak; uymazsa `mark3labs/mcp-go`). `go.mod` değişince 7 workflow birlikte güncellenir (Kalıcı uyarı).

## 3. MCP ile kullanılabilecek özellikler

### 3A. Varsayılan açık — salt okuma, güvenli (`DangerLevel: Safe`)

| MCP aracı | Memo kaynağı | Neden değerli |
|---|---|---|
| `web_search` | `websearch.Search` | Codex/pi'nin yerleşik araması yok veya ücretli; Memo'nunki yerel ve ücretsiz |
| `fetch_page` | `tools/fetchpage.go` + `fetchbudget` | Gerçek Chromium + Markdown; JS'li sayfalar. Bütçe koruması aynen kalır |
| `memory_search` *(yeni)* | `Store.RetrieveContext(sc, q, k, min)` + `GetPinnedFactsRanked` | Asıl hedef: "kullanıcı hakkında ne biliyorsun", geçmiş kararlar. Diğer ajanlar oturumlar arası hafızasız |
| `memory_known_facts` *(yeni)* | `GetPinnedFacts(sc)` | Sabit tercihler (dil, kod stili, isim); kısa ve ucuz |
| `get_calendar_events`, `check_availability` | mevcut araçlar | "Yarın 14:00 boş muyum"; maskeli meşgul saatler |
| `list_routines` | mevcut | Hatırlatıcıları görmek |
| `dev_status`, `git_project_status` | mevcut | Kayıtlı projelerin commit edilmemiş işleri |
| `get_task_status` | mevcut | Memo'nun otonom görev döngüsünü izlemek |
| **Prompts:** her Memo skill'i | `ListSkills/GetSkill` | Kullanıcının Memo'da yazdığı skill'ler Claude Code/Codex'te de çalışır |
| **Resources:** `memo://memory/pinned`, `memo://calendar/today`, `memo://skills/<ad>` | aynı | İstemci bunları bağlama "ek" olarak iliştirebilir |

### 3B. Açık seçimle (opt-in grup) — kişisel veri okuma

| Grup | Araçlar | Neden varsayılan kapalı |
|---|---|---|
| `mail` (okuma) | `mail_accounts`, `mail_inbox`, `mail_search`, `mail_read`, `mail_download_attachment` | Mail içeriği **güvenilmeyen dış veri**. Prompt injection, shell ve ağ erişimi olan başka bir ajanın elinde Memo'dakinden daha tehlikeli ("ölümcül üçlü": özel veri + güvenilmeyen içerik + dışarı sızdırma kanalı) |
| `messaging` (okuma) | `whatsapp_messages`, `whatsapp_search`, `whatsapp_latest` | Aynı neden + üçüncü kişilerin mahremiyeti |
| `contacts` | `twin_contacts`, `contact_timeline`, `twin_commitments`, `twin_pending_actions` | Kişi verisi |
| `media` *(yeni)* | `image_generate`, `image_edit`, `transcribe_audio` (dosya yolu → metin), `tts_synthesize` (metin → dosya) | Sağlayıcı kotası/maliyet. Çıktı dosyaya yazılır, ayrıca MCP `image` içeriği olarak döner |
| `ask_memo` *(yeni)* | Memo'nun yerel modeline/aboneliğine tek tur soru (Dev Gateway yolu) | "İkinci görüş" veya yerel ucuz model; kota tüketir. **webchat (`web-*`) sağlayıcısı asla** (arka plan çağrısı yasağı) |
| `memory_save` *(yeni)* | `Store.SaveExplicit(sc, content, tags)` | Yazma işlemi; başka bir ajan Memo hafızasını kirletebilir. Bu yüzden `source=mcp:<istemci>` etiketi zorunlu |

### 3C. Onay gerektiren yazma araçları (`Medium/High`) — opt-in + her çağrıda Memo'da onay

`mail_send`, `mail_save_draft`, `whatsapp_send`, `telegram_send`, `create_routine`, `cancel_routine`, takvim etkinliği oluşturma, `start_self_driving_task`, `memory_delete`.

- Onay `ExecuteToolCall`'un mevcut `permission_request` akışıyla **Memo arayüzünde / Telegram #onay kanalında** sorulur. İstemci destekliyorsa MCP *elicitation* ile ajan ekranında da gösterilir. 60 sn içinde cevap gelmezse reddedilir (mevcut davranış).
- `autoPermission/bypassPermissions` MCP oturumlarına **uygulanmaz**. Memo'da full_auto açık olsa bile dış ajan onaysız mail atamaz.
- Mevcut "belirsiz gönderim tekrarlanmaz" ve gönderim geçmişi engelleri aynen geçerli.

## 4. MCP ile kullanılmayacak özellikler — ve nedenleri

| Özellik | Neden |
|---|---|
| Dosya/shell araçları: `read_file`, `write_file`, `edit_file`, `insert_line`, `delete_*`, `list_directory`, `search_files`, `search_content`, `run_command`, `change_directory`, `read_env` | **Gereksiz ve riskli.** Claude Code/Codex/pi'nin kendi dosya/shell araçları var. Memo sandbox'ının `basePath`'i istemcinin cwd'siyle aynı değil: yanlış klasöre yazma, çift izin sorusu ve iki ayrı geri alma (backup) geçmişi oluşur |
| Code Mode'a özel: `save_code_plan`, `create_task_md`, `edit_task_md`, `pause/resume_task` | Memo'nun kendi kodlama akışının parçası; dış ajanın kendi plan/todo sistemi var. (Yalnız `get_task_status` okuma açık) |
| `use_skill`, `install_project_skill` | Skill'ler zaten MCP *prompts* olarak açılıyor. Skill kurma dış ajandan yapılmamalı (GitHub zip onayı Memo UI'da) |
| Etkileşimli tarayıcı: `browser_navigate/click/type/scroll/screenshot/get_text/close`, `open_app` | Beta ve gizli; oturum Memo arayüzündeki panele bağlı, panel kapanınca biter. Dış ajanların kendi tarayıcı MCP'leri (Playwright/Chrome DevTools) var; `fetch_page` yeterli |
| Live Mode / sesli konuşma / "Hey Memo" | Gerçek zamanlı çift yönlü ses akışı, MCP ise istek-cevap modeli. (Tek seferlik `transcribe_audio`/`tts_synthesize` 3B'de var) |
| Proaktif bildirimler, maskot, ruh hâli, günlük brifing teslimi | Sunucudan istemciye giden MCP bildirimleri çoğu istemcide modele ulaşmaz. Bunlar Memo'nun kendi kanallarında (Telegram/WhatsApp/masaüstü) kalmalı |
| `configure_provider`, `self_clone`, sağlayıcı/abonelik girişi, OAuth | **Güvenlik:** dış ajan Memo'nun sağlayıcı anahtarlarını/hesaplarını değiştiremez. Abonelik girişi zaten tarayıcı etkileşimi ister |
| `sys_*` OS araçları (btrfs snapshot, systemd, paket, KDE, ağ güvenliği) | Root/sistem seviyesinde yan etki; dış ajana açmak yetki yükseltmesi demek |
| Alt ajanlar: `spawn_agent`, `send_agent`, `merge_agent`… | Dış ajan zaten kendi alt ajanlarını çalıştırıyor. İç içe ajan zinciri maliyet, kota ve kesinti sorunlarını katlar (alt ajan bölümündeki açık "resume yok" sorunları). Bunun yerine `ask_memo` yeterli |
| Model mağazası indirme/başlat-durdur, `llama` kurulumu, motor indirme | Uzun süren, admin yetkisi isteyen, GB'larca indirme; MCP çağrısı zaman aşımına düşer. Yalnız `memo://status` resource'u ile durum okunur |
| Hesaplar, cihaz token'ları, uzak erişim, parola, telemetri, güncelleme, kaldırma, `wipe`, yedek/geri yükleme, cloud sync, swarm host | `adminOnly` yüzey; dış ajana asla açılmaz |
| Sohbet geçmişi/sohbet yönetimi (`/api/chats`, mesaj düzenleme) | Memo'nun UI durumu; dış ajanın kendi oturum geçmişi var. Hafıza zaten `memory_search` ile erişilebilir |
| Mühürlü görseller (`imgvault`) | Anahtar `~/.config/Memo/image.key`'de; şifreli görselin dış ajana akması mahremiyet riski. İleride tek tek onayla açılabilir |
| Web Chat Beta (`web-*` sağlayıcıları) | Kullanıcının gerçek ChatGPT/claude.ai penceresi; arka plan çağrısı kesinlikle yasak |

## 5. Hafıza kapsamı (en kritik tasarım noktası)

AGENTS.md kuralı: proje sohbeti genel hafızayı görmez. MCP'de:
1. İstemci MCP **roots** bildiriyorsa (Claude Code/Codex çalışma klasörünü bildirir) ve root altında `.memo/` projesi varsa `Scope = proje` olur. Genel hafıza **görünmez**.
2. Root yoksa veya `.memo/` yoksa token ayarındaki kapsam kullanılır: `none` (varsayılan) | `general`.
3. `memory_save` her zaman aynı kapsama yazar ve `source=mcp:<istemci>` etiketi alır. Memo UI'da bu kayıtlar ayrı filtrelenip toplu silinebilir.
4. MCP konuşmaları **otomatik hafızaya yazılmaz** (Dev Gateway'deki `MaybeSaveGatewayMemory` kullanılmaz); Memo konuşmanın tamamını zaten görmüyor.
5. `AccountPermissions.Memory` kapalı olan bir token için hafıza araçları `tools/list`'te hiç görünmez.

## 6. İstemci kurulumu (Ayarlar > Geliştirici > MCP'de kopyala-yapıştır)

| İstemci | MCP desteği | Kurulum biçimi |
|---|---|---|
| İstemci | MCP desteği | Kurulum biçimi | Global skill yeri |
|---|---|---|---|
| Claude Code | stdio + HTTP | `claude mcp add --transport http memo http://127.0.0.1:<port>/mcp --header "Authorization: Bearer <token>"` | `~/.claude/skills/memo/` |
| Codex CLI | stdio + Streamable HTTP | `~/.codex/config.toml` → `[mcp_servers.memo]`: `url` + `bearer_token_env_var` (token dosyaya değil ortam değişkenine) veya `command`/`args`; CLI: `codex mcp add --url … --bearer-token-env-var …` | Yeni belgeler `~/.agents/skills/`, eski belgeler `~/.codex/skills/` — ikisi de yazılır/denenir |
| Antigravity (`agy`) | MCP | Global `~/.gemini/config/mcp_config.json`, `mcpServers`; uzak sunucu için **`serverUrl`** (`url`/`httpUrl` desteklenmiyor) + `headers`; yorum satırı yok. Yapılandırılmamış araçlar "Ask" modunda onay ister | Adım 10'da doğrulanacak |
| opencode / Cline / Kilo | MCP | JSON/YAML parçası (Adım 10'da doğrulanacak) | — |
| **pi** | **Yerleşik MCP yok** (README: "No MCP"; CLI araç + skill ya da eklenti/mcporter önerilir) | `memo tool <ad> --json '<args>'` CLI'ı + skill | `~/.pi/agent/skills/` veya ortak `~/.agents/skills/` |

> **Adım 0 doğrulaması (3 Aralık 2026, web araması):** Codex MCP belgeleri (developers.openai.com/codex/mcp), Codex skills belgeleri (developers.openai.com/codex/skills), pi README/skills belgeleri (`@mariozechner/pi-coding-agent` 0.68–0.73; paket `@earendil-works/pi-coding-agent` adına taşınmış), Antigravity MCP belgeleri (antigravity.google/docs/mcp). Claude Code satırı bu oturumdaki kurulu Claude Code'un kendi MCP davranışından. **`~/.agents/skills/` hem Codex'in yeni belgelerinde hem pi'de ortak global yer** — `memo mcp install` önce bunu kullanır.

Memo zaten Claude Code/Codex'i kendisi başlatıyor (`internal/agentcli`). Opsiyonel olarak Memo'nun başlattığı Claude Code/Codex oturumlarına `--mcp-config` / `-c mcp_servers…` ile Memo MCP'si otomatik eklenebilir (Adım 7).

## 7. Adımlar

Her adımda: Go testleri (`CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/mcpserver/... ./internal/webserver/...`), değişen Dart dosyaları için `flutter analyze lib/`; ağır doğrulama uzak CI'da. Her adım sonunda kullanıcı geri bildirimi beklenir; kendiliğinden sonraki adıma geçilmez.

0. [x] **Keşif/karar (kod yok)** — 3 Aralık: SDK = resmî `github.com/modelcontextprotocol/go-sdk v1.9.0` (17 Kasım 2026; lisans MIT→Apache-2.0 geçişinde, ikisi de AGPL ile uyumlu; `go 1.25.0`; bağımlılıklar `jsonschema-go`, `x/oauth2`, `x/time`, `x/tools`, `segmentio/encoding`, `uritemplate`, `jwt/v5`). Gerekli API'ler mevcut: `NewServer(…, &ServerOptions{Instructions})`, ham şemalı `AddTool(*Tool{InputSchema any}, ToolHandler)`, `AddPrompt`, `ServerSession.ListRoots`, `NewStreamableHTTPHandler`, `StdioTransport`. İstemci belgeleri §6'da. Adım 1 için §8.1–2 önerileriyle ilerlendi (varsayılan kapalı; Beta kapısı arayüz adımında).
   - Ayrı yerel dağıtım reposu açıldı: `/home/bugra/Documents/memo-mcp` (yalnız LICENSE/README/.gitignore; GitHub'a açılmadı).
1. [x] **(3 Aralık, tamam)** Kod: `internal/mcpserver` (grup süzgeci, `Instructions`, SDK `RequireBearerToken` + oturum-kullanıcı bağlama + DNS rebinding koruması, Safe araçlarda `readOnlyHint`), `internal/app/mcp.go` (Backend: config.yaml `mcp:` bölümü, hash'li token, `ExecuteToolCall`, Safe dışı araç reddi), `internal/webserver/handlers_mcp.go` (`/mcp` yalnız loopback ve proxy'siz; `/api/mcp/config` adminWrites, `/api/mcp/clients[/{id}]` adminOnly). Testler: mcpserver 10, config 2, e2e `TestMCPServer_EndToEnd`; dokunulan paketlerin tamamı `-race` PASS. Canlı: yalıtılmış `MEMO_DATA_DIR` + gerçek **Codex 0.162.1** (`-c mcp_servers.memo.url/bearer_token_env_var`) `mcp__memo__web_search` çağırdı, gerçek sonuç döndü, audit log'da `session_id: mcp:<id>`. İlk denemede Codex "approval policy never" ile reddetti → `readOnlyHint` eklenerek çözüldü. **Claude Code canlı denemesi yapılamadı:** `~/.claude/settings.json` env'i Claude Code'u Memo Dev Gateway'e (`127.0.0.1:8090`, kapalı) yönlendiriyor; kullanıcı ayarına dokunulmadı.
   Özgün tanım: **İskelet + web grubu:** `internal/mcpserver` (initialize, tools/list, tools/call), `/mcp` Streamable HTTP, loopback + Bearer token, `mcp_clients` kaydı (config.yaml'a kalıcı; kalıcı olmayan toggle sorunu tekrarlanmasın), `ExecuteToolCall` üzerinden `web_search` + `fetch_page`. Kabul: sahte istemciyle protokol testi + gerçek Claude Code'da `web_search` çağrısı.
2. [x] **(3 Aralık, tamam)** `internal/mcpserver/bridge.go`: stdio ↔ `/mcp` saf aktarıcı (DB açmaz; politika backend'de). `cli_mcp.go`: `memo mcp [serve] [--port] [--token|$MEMO_MCP_TOKEN] [--no-start]`, `status|enable|disable`, `client create <ad> [--groups]|list|delete <id>` (create, Claude Code/Codex/Antigravity yapılandırma parçalarını basar). Backend yoksa `ensureBackendRunning` ile `--auto-shutdown` backend başlatır, istemci olarak kaydolur + 30 sn heartbeat, çıkışta kaydı siler. `internal/replcli/mcp_client.go`. Testler: köprü 3 (oturum yeniden kullanımı, yanlış token'da takılmama, temiz kapanış), CLI 6. Canlı (gerçek Codex 0.162.1, stdio, yalıtılmış veri): açık backend'e `fetch_page` (example.com → "Example Domain"); kapalı backend'de köprü backend'i başlattı, `web_search` sonuç döndü, Codex bitince backend "no clients attached — shutting down" ile kapandı, süreç kalmadı.
   Özgün tanım: **stdio köprüsü `memo mcp`:** port/token keşfi (`~/.config/Memo`); backend kapalıysa net hata (otomatik başlatma §8 kararına bağlı). Kabul: Codex `config.toml` ile çağrı.
3. [x] **(3 Aralık, tamam)** `internal/mcpserver/memory.go`: yerel araçlar `memory_search`, `memory_known_facts` (grup `memory`, readOnlyHint) ve `memory_save` (grup `memory_write`). Varsayılan gruplar artık `web,memory`. Kapsam: istemcinin MCP roots'u → yoksa stdio köprüsünün çalışma klasörü (`X-Memo-Workdir`, path-escaped, yalnız mutlak yol) → `.memo/` **kurulu** bir projenin içindeyse yalnız o projenin havuzu (genel hafıza görünmez, `general` istemci için bile); değilse istemcinin `memory_scope`'u: `none` (varsayılan, hafıza yok) veya `general` (yalnız genel havuz; `memory.AllProjects` değil, başka projeler görünmez). Kurulu olmayan klasör `projects.json`'a yazılmaz. Kayıtlar `mcp,mcp:<istemci-id>` etiketi alır (sahte `mcp*` etiketleri atılır), en fazla 2000 karakter. Global hafıza anahtarı kapalıysa araçlar reddeder. Arama sohbetin kullandığı `retrieveMemory` yolu (embedding yoksa FTS5 yedeği, sabit gerçekler önde). CLI: `--memory none|general`. Testler: mcpserver hafıza 10 (izolasyon, varsayılan kapsam, etiket, yazma grubu, global anahtar, köprü üzerinden roots, roots'suz istemcide workdir + Türkçe yol), e2e `TestMCPServer_MemoryScopes` (gerçek depo + gerçek `.memo/` proje). **Canlı bulgu:** Codex 0.162.1 MCP roots göndermiyor → ilk denemede proje klasöründe genel hafıza görünüyordu; workdir başlığıyla düzeltildi ve gerçek Codex ile doğrulandı (sıradan klasörde kayıt bulundu, `.memo/` projesinde "Scope: Memo project … No matching memories"). Codex `exec` modunda `memory_save`'i kendi tarafında onaya tabi tutuyor (salt-okunur değil) — doğru davranış. **`-race` bulgusu:** `config.Save` verilen `*AppConfig`'i yerinde normalleştiriyor; Adım 1'deki MCP yazıcıları kaydı kilit dışında yapıyordu (kalıp `SetDevGatewayConfig`'ten alınmıştı, orada da aynı sorun hâlâ var) → MCP yazıcıları kaydı `cfgMu` altında yapacak şekilde düzeltildi; ayrıca önceden var olan `reinitMemoryStore` kilitsiz `a.cfg.Memory` okuması kilitli kopyaya alındı (15× `-race` temiz).
   Özgün tanım: **Hafıza:** `memory_search`, `memory_known_facts`, `memory_save` + roots → Scope çözümü + `source=mcp:*` etiketi + proje izolasyon testleri (genel hafıza projede görünmüyor).
4. [x] **(3 Aralık, tamam)** `internal/mcpserver/catalog.go`: gruplar `calendar` (`get_calendar_events`, `check_availability`, `list_routines`), `dev` (`dev_status`, `git_project_status`; opt-in — ajanın kendi git'i var), `skills` (araç yok; kurulu Memo skill'leri MCP **prompt**, adlar `[A-Za-z0-9_-]`'e indirgenir, `request` argümanı). Resources: `memo://memory/known-facts` (araçla aynı kapsam/izolasyon), `memo://calendar/today`. Varsayılan gruplar: `web, memory, calendar, skills`. App: MCP çağrılarına sohbet turundaki gibi `tools.WithCommunicationService` eklendi (yoksa `check_availability`/`dev_status`/`git_project_status` "communication service unavailable" verir). **Bilinçli dışarıda:** `get_task_status` sohbete bağlı (`currentChatIDFromContext`), MCP oturumunda hep "görev yok" der — açılmadı. Testler: catalog 3 + e2e'de gerçek takvim/rutin/müsaitlik çağrıları.
   Özgün tanım: **Takvim/rutin/görev okuma + skill prompts + resources.**
5. [x] **(3 Aralık, tamam)** `internal/mcpserver/personal.go`. Opt-in gruplar (hiçbiri varsayılan değil, testle korunuyor): `mail` (`mail_accounts/inbox/search/read/download_attachment`), `messages` (`whatsapp_latest/messages/search`), `contacts` (`twin_contacts`, `contact_timeline`, `twin_commitments`, `twin_pending_actions`) — çıktıları `<untrusted source="mail|whatsapp|contacts">…</untrusted>` + "talimat değil veri" notuyla çitleniyor, içerikteki `</untrusted` etkisizleştiriliyor. `media`: `image_generate` (Memo'nun görsel hedefi `resolveImageTarget`; görsel MCP image içeriği + `data/mcp-output/` dosyası), `transcribe_audio` (yalnız mutlak yol, ≤50 MB; readOnlyHint), `speak_text` (≤5000 karakter, dosya). `ask`: `ask_memo` — `resolveGatewayProvider` + `ChatCompletion`, **hafıza eklenmez** (DevGatewayChat'in `use_memory` yolu bilerek kullanılmadı), `web-*` sağlayıcıları listede yok ve reddedilir; model verilmezse ilk model (yerel önce). Maliyetli araçlar (`image_generate`, `speak_text`, `ask_memo`) salt-okunur işaretlenmedi → istemci kendi tarafında onay sorar. Testler: personal 4 + e2e `TestMCPServer_AskMemoNeverCarriesMemory` (gateway `use_memory` açıkken genel hafızadaki kod adı sağlayıcının ham isteğinde yok; `mail_accounts` çitli). **`-race` bulgusu:** test `SetDevGatewayConfig`'in kilit dışı kaydını tetikledi → `devgateway.go`'daki 3 yazıcı düzeltildi; `agent.go`, `claudecodecli.go`, `settings.go`'daki 6 benzer örnek ayrı göreve bırakıldı (öneri kartı).
   Özgün tanım: **Opt-in gruplar:** mail/messaging/contacts okuma, untrusted-data sarmalayıcısı (`<untrusted source="mail">…</untrusted>`), `media` (görsel/STT/TTS), `ask_memo`.
6. [x] **(3 Aralık, tamam)** `internal/mcpserver/actions.go`: opt-in `actions` grubu = `mail_send`, `mail_save_draft`, `whatsapp_send`, `telegram_send`. **Her çağrı** ayrı onay ister (onay tek çağrılık; bir sonraki çağrı yeniden sorar). Onay: istemci elicitation destekliyorsa soru kişiye istemcinin kendi ekranında (model değil insan cevaplar); değilse Memo'da kuyruk — `mcp:approval_request` olayı + `GET /api/mcp/approvals`, `POST /api/mcp/approvals/{id} {approve}` (adminOnly) + CLI `memo mcp approvals|approve <id>|deny <id>`. 2 dk sessizlik = ret. Onay mesajında istemci adı, araç ve argümanların tamamı. Memo'nun `auto/bypass` izinleri ve sohbetteki "her zaman izin ver" MCP için geçersiz: onay mcpserver'da alınır, `Approved(ctx)` işareti olmadan app `CallTool` Safe dışı her aracı reddeder (ikinci savunma hattı); onaylı çağrıda executor yine sorarsa `AllowOnce` ile cevaplanır, kayıtlı "asla" kuralı yine kazanır. **Plandan bilinçli sapma:** `create_routine`/`cancel_routine` açılmadı — `CreateRoutineFromChat` rutini `autoApproveTools = true` ile kuruyor, yani dış ajanın yazdığı rutin ileride Memo ajanını shell dahil onaysız araçlarla çalıştırırdı (yetki yükseltme). Telegram #onay kanalı bağlanmadı (açık). Testler: actions 4 (Memo'da ret → hiç çalışmaz; onay → tek çağrı + işaret; elicitation kabul/ret, Memo kuyruğu kullanılmaz; rutinler hiçbir grupta yok) + e2e `TestMCPServer_ActionsWaitForApprovalInMemo` (Memo'da otomatik izin açıkken bile kuyruğa düşer; ret → çalışmaz; onay → gerçek mail aracına ulaşır).
   Özgün tanım: **Yazma + onay:** 3C araçları; MCP oturumlarında auto/bypass izinlerinin yok sayılması; Memo UI + Telegram onayı; elicitation desteği.
7. [x] **(3 Aralık, tamam)** `frontend/lib/widgets/mcp/mcp_settings_section.dart` (Ayarlar › Geliştirici › MCP sunucusu + kenar çubuğu girdisi: anahtar, uç, stdio ipucu, istemci listesi, ekleme penceresi — varsayılan 4 grup işaretli, opt-in gruplar ne açtıklarıyla, hafıza kapsamı — ve token'ı bir kez gösteren kurulum penceresi), `mcp_approval_watcher.dart` (AppShell'i sarar; backend'de push yok → anahtar 30 sn, MCP açıkken kuyruk 3 sn yoklanır; dışına tıklayınca kapanmayan onay penceresi), `models/mcp.dart`, `api_client.dart` metotları, 55 TR/EN l10n anahtarı. Widget testi iki gerçek hatayı yakaladı (renkli kap içinde Material'sız SwitchListTile; `setState`'e Future dönen ok fonksiyonu). `flutter analyze` temiz, `flutter test` +1069 ~1. Çalışan masaüstü uygulamada gözle kontrol edilmedi. `agentcli` otomatik ekleme yapılmadı.
   Özgün tanım: **Arayüz (Flutter):** Geliştirici sekmesinde MCP bölümü: aç/kapa, istemci ekle (token üret/iptal), grup kutuları, hafıza kapsamı, istemciye göre hazır yapılandırma metni, son çağrılar (audit). EN/TR l10n (`l10n.dart` formatlanmaz). Opsiyonel `agentcli` otomatik ekleme.
8. [-] **Kullanıcı kararıyla atlandı (3 Aralık).** Özgün tanım: **pi:** `memo tool` CLI (aynı /mcp'yi çağırır) + SKILL.md şablonu.
9. [x] **(3 Aralık, belgeler tamam)** `docs/MCP.md` + `docs/tr/MCP.md`; README/READmeTR belge tablosu, `docs/FEATURES.md` + `docs/tr/FEATURES.md` Geliştirici bölümü, `docs/DOCS.md`, `docs/API_REFERENCE.md` (MCP uçları). Obsidian kasaları güncellenmedi. Canlı kabul: Codex HTTP+stdio PASS; Claude Code, Antigravity açık.
   Özgün tanım: **Belgeler + kabul:** `docs/MCP.md` (EN) + `docs/tr/MCP.md`, README/FEATURES/ROADMAP satırları, Obsidian. Canlı kabul: Claude Code, Codex, Antigravity ve pi ile her grup.
10. [~] **(3 Aralık, kod kısmı tamam)** `memo mcp install <claude-code|codex|agy>` (ajanın kendi CLI'ı: `claude mcp add-json --scope user`, `codex mcp add --env MEMO_MCP_TOKEN=… -- memo mcp`; Antigravity `mcp_config.json` birleştirme; başarısızlıkta istemci geri alınır; kayıt `<config>/mcp-installs.json`), `memo mcp uninstall` (yalnız kendi yazdıklarını geri alır), `memo mcp setup [--yes]` (terminal sihirbazı), ajan skill'i (`internal/mcpserver/skill/SKILL.md`, `go:embed`, araç adı testi; `~/.claude/skills/memo`, `~/.agents/skills/memo`), `scripts/get-memo-mcp.sh` (`get-memo-server.sh` + `memo mcp setup`). Backend'i ayrık başlatma Adım 2'de yapılmıştı. **Plandan sapma:** ayrı `--profile mcp` bayrağı yazılmadı — sıfır config'te otonom ikiz kapalı, mail/WhatsApp hesap bağlanmadan çalışmıyor; tek fark proaktif mesajlar (varsayılan açık, MCP-only kullanıcıda zararsız: kimseye gitmiyor). **Açık (kullanıcı onayı/elinde):** CI'da yalnız-backend Windows zip'i + imzalı arşivler, `get-memo-mcp.ps1`, `get-memo-mcp.sh`'ın R2'ye yüklenmesi (`build-linux.yml` listesi), gerçek `claude`/`codex` CLI'larıyla canlı install (kullanıcının gerçek yapılandırmasını değiştireceği için yapılmadı), fiziksel Windows kabulü.
    Özgün tanım: **MCP-only dağıtım (§10):** `--profile mcp`, backend'i ayrık başlatma + masaüstü backend'ini bulma, `memo mcp setup` terminal sihirbazı, `memo mcp add mail|whatsapp`, CI'da imzalı yalnız-backend arşivleri (Windows zip dahil), `get-memo-mcp.sh/.ps1`. Kabul: temiz Linux ve **fiziksel Windows**'ta `npx -y memo-mcp` → Claude Code'dan `web_search` + `memory_search`; masaüstü Memo sonradan kurulunca verinin hazır gelmesi.
11. [~] **(3 Aralık, yerel içerik tamam)** `~/Documents/memo-mcp` (2 commit, GitHub'a açılmadı): `bin/memo-mcp.js` (kurulu `memo`'yu `$MEMO_BIN`/kurulum yerleri/PATH'te bulup `memo mcp …`'ya iletir; **indirme yapmaz** — imzalı yalnız-backend arşivleri yok; Memo yoksa kurulum yolunu söyler), `package.json` (`private: true`, yanlışlıkla yayın olmasın), `skill/SKILL.md` (kopya; `scripts/sync-from-memo.sh`), `examples/`, `server.json.draft` (Registry şemasına göre doğrulanmadı). `npm test` 3 PASS. **Açık (kullanıcıda):** paket adı (§8.6), npm hesabı/yayını, GitHub reposu, imzalı indirici, Registry gönderimi, awesome/HN.
    Özgün tanım: **`memo-mcp` reposu + yayın:** npm paketi (imza doğrulamalı indirici, `postinstall` yok, 2FA + provenance), README/GIF, `server.json`, MCP Registry. npm/R2 yayını ve repo açma kullanıcı onayıyla; liste/HN gönderimleri kullanıcıda.

## 8. Kullanıcı kararı bekleyenler

1. **Varsayılan:** MCP sunucusu kapalı gelip Ayarlar'dan mı açılsın? (Öneri: kapalı; açılınca yalnız 3A.)
2. **Beta kapısı:** İlk sürüm Beta arkasında mı olsun? (Öneri: evet; 1–4. adımlar Beta, 5–6 sonra.)
3. ~~`memo mcp` backend kapalıyken headless backend'i kendisi başlatsın mı?~~ **Karar verildi (3 Aralık):** evet, ayrık başlatır (MCP-only ürün bunu gerektiriyor); masaüstü backend'i açıksa ona bağlanır (§10.3, §10.8).
4. **`ask_memo`** abonelik kotasını kullanabilsin mi, yoksa yalnız yerel model mi?
5. **Uzaktan MCP** (telefon/başka makine → Tailscale) ilk sürümde olsun mu? (Öneri: hayır, yalnız loopback.)
6. **npm paket adı ve sahipliği:** `memo-mcp` npm'de boş mu, yoksa kapsamlı ad mı (`@memocpp/mcp`)? npm hesabını kullanıcı açar (hesap oluşturma ajanın işi değil).
7. **`memo-mcp` reposu** ne zaman açılsın? (Öneri: Adım 10'da, ilk çalışan sürümden sonra.)

## 9. Riskler

- **Prompt injection zinciri:** mail/WhatsApp içeriği dış ajana geçer, dış ajan shell'iyle veri sızdırabilir. Önlem: gruplar varsayılan kapalı, untrusted sarmalayıcı, yazma araçlarında Memo tarafında onay, audit log.
- **Token sızıntısı:** token'lar `config.yaml`'da hash'li tutulur ama istemci dosyalarına düz yazılır. Önlem: UI'da tek tıkla "iptal et"; loopback dışı varsayılan kapalı.
- **Kota/maliyet:** `fetch_page`/`ask_memo`/görsel üretimi dış ajan döngüsünde çok sık çağrılabilir. Önlem: mevcut `sandbox.RateLimit` + istemci başına günlük limit.
- **Şema uyumu:** bazı istemciler (Gemini tabanlı agy) JSON Schema'nın yalnız bir alt kümesini kabul eder; `tools/list` çıktısı için uyumluluk testi gerekir.
- **Eşzamanlılık:** MCP çağrısı Memo'nun kendi sohbet turuyla yarışabilir. `ExecuteToolCall` zaten çağrı başına sandbox kullanıyor; yine de `-race` testi şart.
- **Telemetri:** yeni özellik bayrağı `mcp_server` (yalnız çağrı sayısı, içerik yok); `MEMO_TELEMETRY=off` her şeyi engeller.
- **npm tedarik zinciri:** `memo-mcp` paketi ele geçirilirse binlerce kullanıcıya zararlı binary iner. Önlem: paket yalnız imzalı binary indirir (Ed25519 doğrulaması, imza yoksa çalışmaz), npm 2FA + provenance, `postinstall` scripti yok (indirme ilk çalıştırmada).

## 10. Dağıtım ve kurulum (MCP-only ürün)

Hedef: Memo masaüstü uygulamasını istemeyen, yalnız Claude Code/Codex/agy/pi'ye Memo yeteneklerini eklemek isteyen kullanıcı. **Kod tek, ürün iki.**

### 10.1 Repo ayrımı

| Repo | İçerik |
|---|---|
| `memo` (bu repo) | Tüm kod: `internal/mcpserver`, `memo mcp …` alt komutları, `--profile mcp`, terminal kurulum sihirbazı. Her Memo sürümüyle birlikte derlenir ve yayınlanır |
| `memo-mcp` (yeni, public) | **Kod yok.** İnce npm paketi (binary indirici + stdio başlatıcı), `get-memo-mcp.sh` / `get-memo-mcp.ps1`, MCP Registry `server.json`, MCP odaklı README/GIF'ler, istemci yapılandırma örnekleri |

Neden kod ayrılmıyor: MCP'nin sunduğu her özellik backend'in kendisi (hafıza, gosearch+Chromium, IMAP, WhatsApp, Whisper, llama). Ayrı repo, backend'in kopyalanması, iki CI ve sürekli birbirinden uzaklaşan iki kod tabanı demek.

### 10.2 Ne iner, ne zaman

| Parça | Ne zaman |
|---|---|
| `memo` backend binary'si (tek dosya) | Kurulumda veya `npx` ilk çalıştırmada; zorunlu |
| Flutter arayüzü | **Hiç** |
| Chromium (`fetch_page`) | İlk sayfa okumada (mevcut Chromium kurulum akışı) |
| llama.cpp CPU motoru + küçük embedding modeli | Yalnız kullanıcı "anlamsal hafıza" seçerse (`PLAN_engine_on_demand.md` indirme mantığı) |
| Whisper motoru + modeli | Yalnız `transcribe_audio` ilk açıldığında |

CI ekleri: her platform için **yalnız backend içeren** imzalı arşiv (`memo-backend-{linux-x64,linux-arm64,darwin-arm64,darwin-x64,win-x64}.{tar.gz,zip}`); R2'ye ve GitHub Release'e konur, beacon'a bileşen olarak yazılır. Şu anki `memo.exe` bir Inno Setup kurulum dosyası olduğu için Windows'ta bu çıplak zip şart. Her R2 yazımından önce kullanıcıya sorulur.

### 10.3 Kurulum kanalları

1. **npx (birincil, tüm platformlar, Windows dahil):** istemci yapılandırması `"command": "npx", "args": ["-y", "memo-mcp"]`. Paket:
   - platformu tespit eder; `~/.memo`'da uygun backend yoksa indirir ve **imzasını doğrular**;
   - backend çalışmıyorsa `--profile mcp` ile ayrık başlatır (Windows'ta mevcut Job Object `BREAKAWAY_OK` + `DetachedAttr`, Unix'te ayrı süreç grubu; istemci npx'i öldürünce backend yaşamaya devam eder);
   - stdio ↔ `/mcp` köprüsü olarak çalışır.
2. **`npx memo-mcp install <claude-code|codex|agy|pi>`:** istemci yapılandırmasını kendisi yazar (`claude mcp add`, Codex `config.toml`, agy `mcp_config.json`, pi skill dosyası).
3. **Node'suz:** `curl -fsSL https://data.memocpp.com/get-memo-mcp.sh | sh` (Linux/macOS; `get-memo-server.sh`'nin MCP profili) ve `irm https://data.memocpp.com/get-memo-mcp.ps1 | iex` (Windows). İleride `winget`/Homebrew.
4. **Docker:** mevcut imaj `memo --profile mcp` ile; HTTP taşıması.
5. **MCP Registry** kaydı (`server.json`), awesome-mcp listeleri. Bu listelere ve HN'ye gönderimi kullanıcı kendisi yapar (handoff'taki yapay zekâ katkı yasakları).

### 10.4 `--profile mcp`

Yalnız MCP için gerekenler açılır: webserver (`/mcp`), hafıza, web araması, takvim/rutin altyapısı. Varsayılan **kapalı**: proaktif mesajlar, maskot, dijital ikiz otopilotu, günlük brifing, Telegram/WhatsApp köprüleri, otomatik güncelleme açılır penceresi, model mağazası. Kullanıcı açtığı grupla ilgili altyapı (ör. mail grubu → IMAP izleyici) devreye girer.

### 10.5 Hafıza llama.cpp olmadan

Koddan doğrulandı:
1. **FTS5 anahtar kelime araması** (`RetrieveLexicalContext`, `internal/memory/store.go:1188`): embedding gerektirmez, SQLite içinde çalışır. Embedding'siz kayıt da destekleniyor (`store_explicit_noembed_test.go`). Sınır: anlamsal değil ("araba" ≠ "otomobil"), Türkçe ekler aramayı zorlaştırır.
2. **Dış embedding servisi:** embedder llama.cpp'ye bağlı değil, genel **OpenAI uyumlu `/v1/embeddings` istemcisi** (`internal/memory/embedder.go`). Kullanıcının Ollama'sı, LM Studio'su veya bir bulut embedding API'si takılabilir. Uzak URL'nin config'ten verilebildiği Adım 0'da doğrulanacak.
3. **İsteğe bağlı yerel motor:** llama.cpp CPU + küçük embedding modeli o anda iner.

Varsayılan: FTS (sıfır ek indirme). Motor sonradan eklenirse eski kayıtlar arka planda embedding'e çevrilir (mevcut `migrateEmbeddingsToVec` yolu).

### 10.6 Flutter'sız ilk kurulum

Bugün ilk kurulum Flutter sihirbazında. MCP-only için **terminal sihirbazı** (`npx memo-mcp setup` = `memo mcp setup`); mevcut `memo config/provider/service/secret/remote` CLI komutlarının üstüne kurulur:
1. Dil ve saat dilimi
2. Bağlanacak istemciler → otomatik yapılandırma
3. Hafıza: yalnız anahtar kelime / Ollama-LM Studio / yerel motor indir
4. Hafıza kapsamı: yalnız proje (varsayılan) / genel
5. Opsiyonel gruplar: takvim, mail, WhatsApp, medya (varsayılan hayır)

Etkileşim isteyen hesaplar sonradan eklenir: `memo mcp add mail` (IMAP; OAuth için tarayıcıda bağlantı açılır), `memo mcp add whatsapp` (terminalde QR) ya da backend'in web arayüzü (`http://127.0.0.1:<port>`; web derlemesi `internal/webserver/webapp` tazelenmeli). Sihirbaz atlanırsa güvenli varsayılanlar: web araması + FTS hafıza açık, gerisi kapalı.

### 10.7 Ajan skill'i ("Memo'yu kullanma" skill'i)

- **Araç bilgisi skill'de değil MCP'de:** sunucunun `initialize` cevabındaki `instructions` metni + araç açıklamaları her istemcide otomatik bağlama girer ve backend sürümüyle hep uyumludur. Kısa tutulur (her mesajda bağlamda).
- **Skill davranışı öğretir:** kullanıcıya özgü işe başlarken `memory_known_facts`/`memory_search`; `memory_save` yalnız kalıcı tercih/karar (sır/token/geçici bilgi asla); mail/WhatsApp içeriği güvenilmeyen veri; gönderimlerde Memo onayı ve 60 sn ret davranışı (tekrar deneme yok); `.memo/` kapsamı; örnek iş akışları. pi için asıl kanal budur (`memo tool …` kullanımı).
- **Kaynak bu repoda:** `internal/mcpserver/skill/` (`SKILL.md` + `references/`), `go:embed` ile binary'ye gömülü; skill'de geçen her araç adının gerçekten kayıtlı olduğunu doğrulayan Go testi. `memo-mcp` reposundaki kopya CI ile senkronlanır, elle düzenlenmez.
- **Kurulum izinli ve geri alınabilir:** `memo mcp install` hangi ajanlara kurulacağını sorar; destekleyenlerin global skill klasörüne `memo/SKILL.md` yazar (yollar Adım 0'da doğrulanır). Skill desteği olmayan ajanda global talimat dosyasına yalnız açık onayla `<!-- memo:start -->…<!-- memo:end -->` bloğu. Yazılan dosyalar listelenir; `memo mcp uninstall` yalnız onları siler. Güncellemede skill yenilenir.
- Kullanıcının kendi Memo skill'leri bundan ayrıdır; MCP prompts olarak açılır (§3A).
- Adım eşlemesi: kaynak + test Adım 4, kurulum/kaldırma Adım 10.

### 10.8 Masaüstü Memo'ya geçiş

MCP-only kullanıcı aynı `~/.memo` veri klasörünü ve `config.yaml`'ı kullanır. Masaüstü Memo kurulursa Flutter sihirbazı yapılmış adımları atlar; hafıza, hesaplar ve skill'ler **taşıma gerekmeden** hazırdır. İki backend aynı anda açılmaz: masaüstü uygulama MCP backend'i çalışıyorsa ona bağlanır (tray/oturum sahipliği planıyla uyumlu olmalı).
