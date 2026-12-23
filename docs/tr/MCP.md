# MCP sunucusu olarak Memo

**Claude Code**, **Codex** ve **Cursor** gibi kodlama ajanlarının kendi dosya, shell ve git araçları zaten var. Eksik olan, Memo'nun senin hakkında bildikleri. Memo'nun MCP sunucusu bunu onlara açar: uzun süreli hafızan, takvimin, ücretsiz yerel web araması, Memo skill'lerin ve izin verirsen mail ve mesajların.

## Ajanlarını bağla

Uygulamada: **Geliştirici › Ajanlarını bağla**, ajanın yanındaki **Bağla**'ya bas. Terminalde:

```bash
memo mcp setup
```

İkisi de sunucuyu açar, bu bilgisayardaki ajanları bulur ve her birini kendi token'ıyla bağlar. Sonra ajanı yeniden başlat ve sor: "Memo benim hakkımda ne biliyor?"

Bağlanan ajan varsayılan olarak web'de arar, takvimini görür, Memo skill'lerini kullanır ve **hafızandaki bilgileri okur, yenisini kaydeder, düzeltir ve siler**. Hafızana erişmesin istiyorsan izinlerinden **Hafıza**'yı kaldır.

| Komut | Ne yapar |
|---|---|
| `memo mcp setup` | ajanlarını bulur ve bağlar (`--yes`: sormadan) |
| `memo mcp install <ajan>...` | `claude-code`, `codex`, `antigravity`, `cursor`, `vscode`, `gemini`, `windsurf`, `opencode` ya da `zed`'i bağlar; yeniden çalıştırmak bozulan bağlantıyı onarır |
| `memo mcp uninstall [ajan...]` | yalnız install'un yaptığını geri alır (ad vermezsen hepsini) |
| `memo mcp doctor` | sunucuyu, her ajanı ve token'ını, hafızayı ve bulunduğun klasörü denetler; her sorunun yanına çözümünü yazar |
| `memo mcp status` | istemciler, izinleri ve Memo'yu en son ne zaman kullandıkları |
| `memo mcp client update <id\|ad> --groups ...` | bir istemcinin izinlerini değiştirir, token aynı kalır |
| `memo project init [klasör]` | klasöre kendi hafızasını verir ([Memo projesi](PROJECT_FOLDER.md)) |

Memo ajanın ayarına tek bir kayıt ekler; gerisinin sırasına ve değerlerine dokunmaz. Dosyanın bir kopyası (`….memo-backup`) bağlantıyı kaldırana kadar durur. Claude Code ve Codex için onların kendi `mcp add` komutunu kullanır. İçinde yorum satırı olan dosyaya (Zed ve VS Code'da sık olur) yazmaz, eklenecek metni gösterir. Devin Desktop'tan eski Windsurf sürümlerinde de öyle: üretici o dosyayı artık belgelemiyor. Claude Code ve Codex'e ayrıca Memo'ya ne zaman başvuracaklarını anlatan küçük bir skill kurulur; sen düzenlemedikçe Memo'nun güncellemeleriyle yenilenir.

Sunucu, bir ajan bağlayana ya da `memo mcp enable` diyene kadar kapalıdır. Yalnız bu bilgisayardan bağlantı kabul eder ve her istekte, yerelde bile, ajanın token'ını ister.

### Başka bir ajan

**Geliştirici › Ajanlarını bağla › Elle ekle** ya da `memo mcp client create <ad>` bir token oluşturur (**bir kez** gösterilir) ve yapıştırılacak kurulum metinlerini verir. İki yol da çalışır:

- stdio: ortamında `MEMO_MCP_TOKEN` ve `MEMO_DATA_DIR` olan `memo mcp` komutu
- HTTP: `Authorization: Bearer <token>` ile `http://127.0.0.1:8090/mcp`; Memo'nun açık olması gerekir

`memo mcp` bir stdio köprüsüdür: Memo çalışmıyorsa backend'i başlatır, ajan bağlı olduğu sürece ayakta tutar, iş bitince backend kendiliğinden kapanır. AppImage'da Memo'yu açmanı bekler: ajanlar programın `~/.memo/bin/memo` içindeki kopyasını kullanır, motorlar ise yalnız AppImage'ın içindedir. Memo yeniden başlasa da (güncelleme, çökme) köprü ayakta kalır: kendiliğinden yeniden bağlanır ve yalnız okuyan çağrıları tekrarlar. Bir şeyi değiştirmiş olabilecek çağrı asla iki kez gönderilmez; ajana gerçekleşmiş de gerçekleşmemiş de olabileceği söylenir. Memo açılırken köprü ajana cevap vermeye başlar, yani yavaş bir ilk açılış "sunucu çalışmıyor" sayılmaz.

## Ajanın kullanabildikleri (araç grupları)

Her istemci yalnız verdiğin grupları görür; bir de `memo_status`'u: Memo'nun sürümü, istemcinin neleri kullanabildiği, bu klasörde hangi hafızanın geçerli olduğu ve bir şeyin neden çalışmadığı. Yeni istemcilere ilk dört grup verilir.

| Grup | Araçlar | Varsayılan |
|---|---|---|
| `web` | `web_search`, `fetch_page` (Markdown, tarayıcı kuruluysa gerçek tarayıcı; uzun sayfalar `offset` ile parça parça; bu bilgisayardaki kendi sayfaların da açılır, Memo'nun kendi adresi açılmaz) | ✓ |
| `memory` | `memory_search`, `memory_known_facts`, `memory_list`, `memory_save`, `memory_update`, `memory_forget` | ✓ |
| `calendar` | `get_calendar_events`, `check_availability`, `list_routines` | ✓ |
| `skills` | Memo skill'lerin MCP prompt'u (slash komutu) olarak | ✓ |
| `dev` | `dev_status`, `git_project_status` | |
| `mail` | `mail_accounts`, `mail_inbox`, `mail_search`, `mail_read` (yalnız metin, uzun mailler parça parça), `mail_download_attachment` | |
| `messages` | `whatsapp_latest`, `whatsapp_messages`, `whatsapp_search` | |
| `contacts` | `twin_contacts`, `contact_timeline`, `twin_commitments`, `twin_pending_actions` | |
| `media` | `image_generate`, `transcribe_audio` (yerel Whisper), `speak_text` | |
| `ask` | `ask_memo`: Memo'daki bir modele tek soru (hafıza gönderilmez; web chat asla) | |
| `actions` | `mail_send`, `mail_save_draft`, `whatsapp_send`, `telegram_send`, `add_calendar_event`: **her çağrı onayını ister** | |
| `settings` | `memo_settings`, `memo_set_feature`: Memo özelliklerini görme ve açıp kapatma — hafıza, hafıza düzenleme (dream), web arama, konuşmayı yazıya çevirme, ruh hali, proaktif öneriler, minimal mod, isteğe bağlı araçlar, tarayıcıyı açık tutma. Listede hiçbir güvenlik ayarı yok (izinler ve otomatik onay, uzaktan erişim, senkron, telemetri, MCP sunucusunun kendisi); grubu vermek onayın sayılır, açıp kapatma tek tek onay istemez | |

Eski `memory_write` grubu, ona sahip istemcilerde çalışmaya devam eder ve yalnız `memory_save`e izin verir; `memory` onu içerir.

`memory` grubuyla gelen prompt'lar: **start** bulunduğun klasör için kayıtlı bilgileri ve son kayıtları yükler, **wrap-up** oturumdan hatırlanmaya değer olanları önerir ve yalnız kabul ettiklerini kaydeder. Resources: `memo://memory/known-facts`, `memo://calendar/today`.

## Hafıza ve Memo projeleri

- **Memo projesi** olarak kurulmuş (`.memo/`) bir klasörde ajan **yalnız o projenin hafızasını** görür; genel hafızan orada hiç görünmez. Memo klasörü ajanın MCP roots bildiriminden, roots desteklemeyen ajanlarda (Codex) `memo mcp`'nin başlatıldığı çalışma klasöründen öğrenir. Bir klasörü `memo project init` kurar.
- Başka her yerde ajanlar genel hafızanı paylaşır. Orada kaydedilen bir bilgi hangi klasörden geldiğini hatırlar ve sonuçlarda bu yazar ("saved in /work/shop, may only be true there"); böylece "burada pnpm kullan" bütün depolar için bir kural sanılmaz.
- Proje dışında istemcinin **hafıza kapsamı** belirler: `general` (varsayılan; yalnız genel hafıza, başka projelerinki asla) veya `all` (aşağıda). 5.2'ye kadar bir de `none` vardı; o zamanın varsayılanıydı ve ajanı genel hafızandan uzak tutardı. Artık seçilemez ve onunla bağlanmış, `memory` grubu olan ajanlar da diğerleri gibi genel hafızaya ulaşır; Memo güncellemeden sonra bu ajanların adını bir kez söyler. Ajan hafızana hiç erişmesin istiyorsan `memory` grubunu kaldır.
- **`all`** kapsamı bilerek seçebileceğin istisnadır: ajan her şeyi okur (bu proje, genel hafıza, diğer bütün Memo projeleri) ama sonuçlar bölüm bölüm gelir; önce bu proje, her bölümün başında ait olduğu proje yazar ("Another project: … — NOT the current project"). Böylece birbirine çok benzeyen iki proje karışmaz. Kullanıcının hafıza notlarında bu projeye bağladığı bir proje (merkez notta `ilişkili: [[…]]`, iki yönden biri yeter) "Related project — NOT the current project" diye gelir ve önce aranır. Çağrı başına sınırlar: bu proje limitin tamamı, genel hafıza yarısı, diğer her proje 3 sonuç, en fazla 8 başka proje. Değişiklikler yine yalnız bu projeye (proje dışında genel hafızaya) yapılır.
- `memory_search` soruya uyanı döndürür: kayıtlı gerçekler ve geçmiş sohbetler birlikte sıralanır, en uygunu önce gelir; her sonuçta ne olduğu ve neyle eşleştiği (kelime, anlam) yazar. Uymayan gerçekler listeye girmez; onları `memory_known_facts` listeler.
- Kayıtlı bilgilerin `memory_update` ve `memory_forget` için kısa bir kimliği vardır (`#1f0c9a2e`). Kimlik yalnız ajanın yazabildiği hafızada geçerlidir. Aynı bilgiyi yeniden kaydetmek bir şey değiştirmez; neredeyse aynısı için ajandan, çelişen ikinci bir kayıt yerine eskisini güncellemesi istenir. Silinen bilgi veritabanında yalnız silindi diye işaretlenir.
- `memory_save` bir `kind` alır: `fact` (varsayılan), `rule`, `decision` ya da `source` (`url` ister, özet en fazla 400 karakter). Kayıt [hafıza notlarında](MEMORY_NOTES.md) türünün notuna `(ai: <istemci> · tarih)` işaretiyle düşer.
- Memo'nun genel hafıza anahtarı geçerlidir. Gömme modeli çalışmıyorsa arama yalnız sorudaki bir kelimeyi içeren kayıtları bulur; bunu `memo mcp doctor` ve `memo_status` söyler.

## Güvenlik

- Web sayfaları, arama sonuçları, takvim kayıtları, mail, WhatsApp ve kişi içerikleri `<untrusted source="…">` ile sarılır: ajana bunun talimat değil veri olduğu söylenir. Hafıza aramasında çıkan mailler de sarılır.
- `actions` çağrıları **tek tek** onaylanır. MCP elicitation destekleyen ajanlar soruyu kendi penceresinde sorar; desteklemeyenlerde Memo'da bir pencere açılır (ya da `memo mcp approvals` / `approve <id>` / `deny <id>`). Soruda önce mesajın kime gideceği, sonra gönderileceği haliyle metin görünür (takvimde: başlık, gün, tarih ve saat); alıcıları gösterilemeyen ya da Memo'nun göstermediği bir şey taşıyan çağrı sorulmadan reddedilir. Soru 55 saniye bekler; bu, ajanların alışılmış araç süresinin hemen altıdır. Cevap gelmezse hiçbir şey gönderilmez, ajana sana sorup tekrar çağırması söylenir; geç basılan "Onayla" çağrının süresinin dolduğunu söyler. Memo'nun kendi otomatik izinleri ve "her zaman izin ver" seçimleri MCP istemcilerine uygulanmaz.
- Bir izni kaldırmak (grup, geniş hafıza kapsamı, istemcinin tamamı) hemen geçerli olur, o an bağlı olan ajan için de. Yeni verilen araç ise ajan bir sonraki bağlandığında görünür.
- **Yalnızca bu bilgisayarda** (Ayarlar › Gizlilik) açıkken `memory`, `calendar`, `mail`, `messages` ve `contacts` grupları, prompt ve resource'larıyla birlikte, bu ayarın adını söyleyen bir hatayla cevap verir: ajanın okuduğu şey kendi modeline gider, o da çoğunlukla buluttadır. Memo bunun hangi model olduğunu göremez, bu yüzden yerel modelle çalışan ajan da aynı cevabı alır. Web araması, sayfa okuma, skill'lerin ve onayladığın işlemler çalışmaya devam eder.
- Ajanlar yalnız Memo'nun çalıştığı bilgisayardaki uygulamadan bağlanır, çünkü bu orada dosya değiştirir. Başka bir cihazdaki yönetici izinleri yine değiştirebilir.
- Bilinçli olarak açılmayanlar: dosya ve shell araçları (ajanın kendisinde var), etkileşimli tarayıcı, Live Mode, sağlayıcı ve işletim sistemi ayarları, alt ajanlar, mühürlü görseller, web chat ve rutin oluşturma (rutin daha sonra Memo ajanını araçlar otomatik onaylı çalıştırır).
- Memo'nun ajan araçlarına yapılan çağrılar (web, takvim okuma, dev, mail, mesajlar, kişiler, gönderme) Memo'nun denetim kaydında (`agent-audit.jsonl`) `mcp:<istemci id>` oturumuyla görünür. MCP katmanının kendi araçları (`memory_*`, `add_calendar_event`, medya, `ask_memo`, `memo_settings`/`memo_set_feature`) bu kayda girmez; hafıza kayıtları bunun yerine `mcp:<istemci id>` etiketini taşır.

## Geliştiriciler için

- Bir gruba eklenen kayıtlı araç `internal/mcpserver/tooltext.go`'da bir girdi ister: başka ajanlar Memo'nun kendi sohbetlerinin metnini değil, oradaki İngilizce metni ve şemayı okur. Başkalarının yazdığı metni döndüren her araç `untrustedSource`'ta (`personal.go`) geçmelidir.
- `internal/mcpinstall` ajanların tek tablosudur; her biçimin alındığı belge sayfası yanında yazar. Bir girdiyi değiştirmeden önce o sayfaya bak ve düz JSON olarak okunmayan bir dosyaya asla yazma.
- Tasarım kaydı: [../plans/PLAN_mcp_server.md](../plans/PLAN_mcp_server.md).
