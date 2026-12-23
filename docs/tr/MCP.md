# MCP sunucusu olarak Memo

**Claude Code**, **Codex** ve **Antigravity** gibi kodlama ajanlarının kendi dosya, shell ve git araçları zaten var. Eksik olan, Memo'nun senin hakkında bildikleri. Memo'nun MCP sunucusu bunu onlara açar: uzun süreli hafızan, takvimin, ücretsiz yerel web araması, Memo skill'lerin — ve izin verirsen mail ve mesajların.

> Durum: `main` üzerinde geliştiriliyor ([plan](../plans/PLAN_mcp_server.md)). Henüz bir sürümde yok.

## Açmak

**Ayarlar › Geliştirici › MCP sunucusu** (veya `memo mcp enable`). Varsayılan kapalı. Sunucu yalnız bu bilgisayardan bağlantı kabul eder ve her ajanın, yerelde bile, kendi token'ı olmalı.

Her ajan için bir istemci oluştur: aynı ekranda **İstemci ekle**, ya da

```bash
memo mcp client create claude-code
```

Token **bir kez** gösterilir; yanında her ajan için kopyala-yapıştır kurulum vardır. İstemciyi silmek token'ı hemen geçersiz kılar.

## Ajanı bağlamak

| Ajan | Kurulum |
|---|---|
| Claude Code | `claude mcp add --transport http memo http://127.0.0.1:8090/mcp --header "Authorization: Bearer <token>"` |
| Codex | `~/.codex/config.toml`: `[mcp_servers.memo]`, `command = "memo"`, `args = ["mcp"]`, `env = { MEMO_MCP_TOKEN = "<token>" }`, `startup_timeout_sec = 60`, `tool_timeout_sec = 120` (Codex'in kendi sınırları 10 ve 60 saniye) |
| Antigravity | `~/.gemini/config/mcp_config.json`: `{"mcpServers": {"memo": {"serverUrl": "http://127.0.0.1:8090/mcp", "headers": {"Authorization": "Bearer <token>"}}}}` (Antigravity `url` değil yalnız `serverUrl` kabul eder) |
| diğerleri | HTTP: token ile `http://127.0.0.1:8090/mcp`; ya da stdio: `MEMO_MCP_TOKEN` ile `memo mcp` |

`memo mcp` bir stdio köprüsüdür: Memo çalışmıyorsa backend'i başlatır, ajan bağlı olduğu sürece ayakta tutar, iş bitince backend kendiliğinden kapanır. Memo yeniden başlasa da (güncelleme, çökme) köprü ayakta kalır: kendiliğinden yeniden bağlanır ve yalnız okuyan çağrıları tekrarlar. Bir şeyi değiştirmiş olabilecek çağrı asla iki kez gönderilmez; ajana gerçekleşmiş de gerçekleşmemiş de olabileceği söylenir. Memo açılırken köprü ajana cevap vermeye başlar, yani yavaş bir ilk açılış "sunucu çalışmıyor" sayılmaz.

## Ajanın kullanabildikleri (araç grupları)

Her istemci yalnız verdiğin grupları görür. Yeni istemcilere ilk dördü verilir.

| Grup | Araçlar | Varsayılan |
|---|---|---|
| `web` | `web_search`, `fetch_page` (gerçek tarayıcı, Markdown) | ✓ |
| `memory` | `memory_search`, `memory_known_facts`, `memory_save` (okuma ve yazma, ayrı izin yok) | ✓ |
| `calendar` | `get_calendar_events`, `check_availability`, `list_routines` | ✓ |
| `skills` | Memo skill'lerin MCP prompt'u (slash komutu) olarak | ✓ |
| `memory_write` | eski takma ad, artık gerekmez: `memory` `memory_save`i de içerir. `memory_save`: `kind` = fact (varsayılan), rule, decision ya da source (`url` ister, özet ≤ 400 karakter); kullanıcının [hafıza notlarında](MEMORY_NOTES.md) türünün notuna `(ai: <istemci> · tarih)` işaretiyle düşer; `mcp`, `mcp:<istemci kimliği>` etiketli | |
| `dev` | `dev_status`, `git_project_status` | |
| `mail` | `mail_accounts`, `mail_inbox`, `mail_search`, `mail_read`, `mail_download_attachment` | |
| `messages` | `whatsapp_latest`, `whatsapp_messages`, `whatsapp_search` | |
| `contacts` | `twin_contacts`, `contact_timeline`, `twin_commitments`, `twin_pending_actions` | |
| `media` | `image_generate`, `transcribe_audio` (yerel Whisper), `speak_text` | |
| `ask` | `ask_memo`: Memo'daki bir modele tek soru (hafıza gönderilmez; web chat asla) | |
| `actions` | `mail_send`, `mail_save_draft`, `whatsapp_send`, `telegram_send` — **her çağrı onayını ister** | |
| `settings` | `memo_settings`, `memo_set_feature`: Memo özelliklerini görme ve açıp kapatma — hafıza, hafıza düzenleme (dream), web arama, konuşmayı yazıya çevirme, ruh hali, proaktif öneriler, minimal mod, isteğe bağlı araçlar, tarayıcıyı açık tutma. Listede hiçbir güvenlik ayarı yok (izinler ve otomatik onay, uzaktan erişim, senkron, telemetri, MCP sunucusunun kendisi); grubu vermek onayın sayılır, açıp kapatma tek tek onay istemez | |

Resources: `memo://memory/known-facts`, `memo://calendar/today`.

## Hafıza ve Memo projeleri

- **Memo projesi** olarak kurulmuş (`.memo/`) bir klasörde ajan **yalnız o projenin hafızasını** görür; genel hafızan orada hiç görünmez. Memo klasörü ajanın MCP roots bildiriminden, roots desteklemeyen ajanlarda (Codex) `memo mcp`'nin başlatıldığı çalışma klasöründen öğrenir.
- Proje dışında istemcinin **hafıza kapsamı** belirler: `general` (varsayılan; yalnız genel hafıza, başka projelerinki asla) veya `all` (aşağıda). Ajan hafızana hiç erişmesin istiyorsan `memory` grubunu verme; eski `none` kapsamı bunu artık sağlamıyordu ve seçilemez.
- **`all`** kapsamı bilerek seçebileceğin istisnadır: ajan her şeyi okur (bu proje, genel hafıza, diğer bütün Memo projeleri) ama sonuçlar bölüm bölüm gelir; önce bu proje, her bölümün başında ait olduğu proje yazar ("Another project: … — NOT the current project"). Böylece birbirine çok benzeyen iki proje karışmaz. Kullanıcının hafıza notlarında bu projeye bağladığı bir proje (merkez notta `ilişkili: [[…]]`, iki yönden biri yeter) "Related project — NOT the current project" diye gelir ve önce aranır. Çağrı başına sınırlar: bu proje limitin tamamı, genel hafıza yarısı, diğer her proje 3 sonuç, en fazla 8 başka proje. Kayıtlar yine yalnız bu projeye (proje dışında genel hafızaya) gider.
- `memory_search` soruya uyanı döndürür: kayıtlı gerçekler ve geçmiş sohbetler birlikte sıralanır, en uygunu önce gelir; her sonuçta ne olduğu ve neyle eşleştiği (kelime, anlam) yazar. Uymayan gerçekler listeye girmez; onları `memory_known_facts` listeler.
- Memo'nun genel hafıza anahtarı geçerlidir.

## Güvenlik

- Mail, WhatsApp ve kişi içerikleri `<untrusted source="…">` ile sarılır: ajana bunun talimat değil veri olduğu söylenir.
- `actions` çağrıları **tek tek** onaylanır. MCP elicitation destekleyen ajanlar soruyu kendi penceresinde sorar; desteklemeyenlerde Memo'da bir pencere açılır (ya da `memo mcp approvals` / `approve <id>` / `deny <id>`). Soruda önce mesajın kime gideceği, sonra gönderileceği haliyle metin görünür; alıcıları gösterilemeyen ya da Memo'nun göstermediği bir şey taşıyan çağrı sorulmadan reddedilir. Soru 55 saniye bekler; bu, ajanların alışılmış araç süresinin hemen altıdır. Cevap gelmezse hiçbir şey gönderilmez, ajana sana sorup tekrar çağırması söylenir; geç basılan "Onayla" çağrının süresinin dolduğunu söyler. Memo'nun kendi otomatik izinleri ve "her zaman izin ver" seçimleri MCP istemcilerine uygulanmaz.
- Bir izni kaldırmak (grup, geniş hafıza kapsamı, istemcinin tamamı) hemen geçerli olur, o an bağlı olan ajan için de. Yeni verilen araç ise ajan bir sonraki bağlandığında görünür.
- Bilinçli olarak açılmayanlar: dosya ve shell araçları (ajanın kendisinde var), etkileşimli tarayıcı, Live Mode, sağlayıcı ve işletim sistemi ayarları, alt ajanlar, mühürlü görseller, web chat ve rutin oluşturma (rutin daha sonra Memo ajanını araçlar otomatik onaylı çalıştırır).
- Memo'nun ajan araçlarına yapılan çağrılar (web, takvim, dev, mail, mesajlar, kişiler, actions) Memo'nun denetim kaydında (`agent-audit.jsonl`) `mcp:<istemci id>` oturumuyla görünür. MCP katmanının kendi araçları (`memory_*`, medya, `ask_memo`, `memo_settings`/`memo_set_feature`) bu kayda girmez; hafıza kayıtları bunun yerine `mcp:<istemci id>` etiketini taşır.
