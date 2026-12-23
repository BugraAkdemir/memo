# API Referansı

Memo Backend, varsayılan olarak `localhost:8090` üzerinde bir REST API çalıştırır.

## Kimlik Doğrulama
Yerel (`localhost`) bağlantılar token gerektirmeden açıktır. **Uzaktan erişim (LAN, ngrok veya Tailscale) her istekte Settings'te gösterilen erişim token'ını zorunlu kılar.** Bir tünelin ya da ters proxy'nin aktardığı istek (`X-Forwarded-For` veya benzeri bir başlık taşır), Memo yalnızca `localhost`'u dinlerken bile uzak sayılır.

## Proje klasörleri (`.memo/`) — bkz. [`PROJECT_FOLDER.md`](PROJECT_FOLDER.md)
| Yöntem | Uç nokta | Açıklama |
| :--- | :--- | :--- |
| `POST` | `/api/projects/status` | `{path}` → `{root, id, name, set_up, declined, allowed, reason, enabled, should_ask}`. Hiçbir şey yazmaz. İzin: `/api/agent/chat` ile aynı |
| `POST` | `/api/projects/setup` | `{path}` → `.memo/` ve başlangıç dosyalarını oluşturur (asla üzerine yazmaz). Ev klasörü, Memo'nun kendi klasörleri, yabancı `.memo` için 403 |
| `POST` | `/api/projects/decline` | `{path, declined?}` → "bu klasöre asla Memo kurma"yı hatırlar (`declined:false` geri alır) |

## Developer API Gateway (Anthropic- ve OpenAI-uyumlu)
`POST /v1/messages`, Claude Code gibi sadece Anthropic'in Messages API formatını konuşan araçların (`ANTHROPIC_BASE_URL` ile) Memo'ya bağlanmasını sağlar. `GET /v1/models` + `POST /v1/chat/completions` aynı gateway'in OpenAI-uyumlu ikizidir. Model seçimi her ikisinde de `type/model-id` formatında (`local/qwen2.5`, `openai/gpt-4o`, ...). **Her iki endpoint de artık loopback-olmayan her çağıran için API anahtarını zorunlu kılıyor** (v4.5.0 güvenlik düzeltmesi). Bkz. Sidebar → Developer.

Aşağıdaki liste kapsayıcı değildir — v4.6.0 itibarıyla 180+ kayıtlı endpoint var: Abonelikler ve model seçici (`/api/subscriptions`, `/api/providers/model`), canlı tarayıcı paneli (`/api/browser/session/*`), hafıza listeleri ve toplu silme, rutinler, proaktif öğrenme, Live Mode v2 (native sesten-sese), Memo Swarm, Kullanım İstatistikleri, CLI sağlayıcıları, skill'ler, Self-Driving görev döngüsü (`/api/tasklists`, `/api/tasks/*`), Code Mode alt-mod promptları (`/api/code-mode/prompt`), masaüstü maskotu aktivite sinyali (`/api/mascot/activity`), ve yedekleme dahil. Tam ve güncel liste için İngilizce [`API_REFERENCE.md`](../API_REFERENCE.md) ya da `internal/webserver/server.go`'daki `route(...)` çağrılarına bakın.

## Endpointler

### 💬 Sohbet (Chat)
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/send` | `POST` | Standart bir JSON mesajı gönderin. İsteğe bağlı `chat_id`. |
| `/api/send/stream` | `POST` | SSE (Server-Sent Events) akışlı yanıt. |
| `/api/send_file/stream` | `POST` | Dosya ya da resimli mesaj (Multipart: `file`, `message`, isteğe bağlı `chat_id`), en çok 50 MB, SSE akışlı. Resim modele resim olarak gider; PDF, .docx ve metin dosyalarının metni okunur, diğerleri açıklamayla reddedilir. Claude Code/Codex sohbetinde dosya o CLI'ye verilir. |
| `/api/messages` | `GET` | Bir sohbetin geçmişini getir. `chat_id` gönder — göndermezsen çağrı, başka bir istemcinin her an değiştirebileceği genel aktif sohbete işler. `/api/messages/update` ve `/api/messages/delete` de `chat_id` alır. |
| `/api/messages/truncate` | `POST` | `{chat_id, index}` → `{removed, attachment}` — kişinin `index` sırasındaki mesajını ve sonrasını siler; soru yeniden sorulabilsin diye. Mesaj bir resim ya da belgeyle gönderildiyse `attachment` `{name, data}` olur (base64; belgenin metni), yoksa `null`. Sohbet cevap verirken 409; Claude Code/Codex sohbetinde reddedilir. |
| `/api/messages/memories?chat_id=&index=` | `GET` | `[{id, kind, text, date, state}]` — bir cevapta kullanılan hafızalar, şu anki hâlleriyle. `kind`: `fact`, `conversation`, `mail`; `state`: boş, `changed`, `gone` (silinmiş ya da birleştirilmiş) ya da `unknown` (hafıza okunamıyor). Hafıza izni gerekir. 5.3 öncesi cevaplarda boştur; onlarda yalnız `memory_used` vardır. |
| `/api/context?chat_id=` | `GET` | Bağlam göstergesi (v4.6.0): `{provider, model, window, used, used_real, percent, categories:[{key,tokens}], auto_compact_enabled, auto_compact_pct, summarized_messages, limits:[{label,remaining_percent,reset_at}], limits_vendor}`. `used`, sağlayıcı bildirdiyse onun istem + cevap token sayısıdır (`used_real`), yoksa len/3 tahmini; `categories` (`messages`, `summary`, `system`, `memory`, `skills`, `tools`, `current`) Memo'nun kurduğu son istemden gelir ve gerçek sayıya oranlanır. `limits`, bir Abonelikler modeli için hesabın hak pencerelerini listeler (`5h`, `7d` ya da etiketsiz tek bir model rakamı), aksi halde `[]`. Salt okunur; bellekten ve kota önbelleğinden cevap verir, model çağırmaz. |
| `/api/chats/streaming` | `GET` | `{"chat_ids": [...]}` — şu anda cevap üreten her sohbet (kenar çubuğundaki "hâlâ çalışıyor" göstergesi; arka plan görevlerini, WhatsApp/Telegram cevaplarını ve başka tarayıcı sekmelerini kapsar). |
| `/api/chats/stop` | `POST` | `{chat_id}` → `{stopped}` — o sohbette ne çalışıyorsa bitirir (cevap, ajan, sırada bekleyen mesaj, Claude Code/Codex işi). Akışı kapatmak bitirmez: istemci ayrılınca tur sürer ve cevabı kaydedilir. Gizli Mod turları istisnadır, bağlantılarıyla birlikte biterler. |
| `/api/chats/turn?chat_id=` | `GET` | `{running, permission?}` — bu sohbet hâlâ bir cevap üzerinde çalışıyor mu ve beklediği izin sorusu (kalan süresi `wait_secs` olan bir `agent_event`). |
| `/api/notices` | `GET` | Kendi verinle ilgili, hâlâ çözülmemiş ya da okunmamış sorunlar: `[{id, kind, path?, count?, detail?, names?}]`. `kind`: `config_reset` (config.yaml okunamadı; `path` konumunda saklandı, tüm ayarlar varsayılana döndü), `config_partial` (yalnızca okunamayan değerler döndü), `chats_damaged` (`count` sohbet dosyası okunamadı, saklandı), `chats_not_saved` (bir sohbetin son kaydı başarısız oldu) ya da yalnız yöneticiye `mcp_general_memory` (`names` içindeki bağlı ajanlar 5.3'ten beri genel hafızaya ulaşıyor). |
| `/api/notices/dismiss` | `POST` | `{id}` — bu bildirimi bir daha gösterme. Yalnız yönetici. |
| `/api/chats` | `GET` | Mevcut tüm oturumları listele. |
| `/api/chats/new` | `POST` | Yeni bir oturum oluştur. |
| `/api/chats/delete` | `POST` | `{id, forget_memories}` — oturumu sil; `forget_memories: true` Memo'nun orada öğrendiklerini de siler (30 gün geri alınabilir). |
| `/api/chats/pin` | `POST` | `{id, pinned}` — sohbeti uygulamadaki listenin en üstünde tut. `/api/chats` onu `pinned` ile işaretler; oradaki sıra son kullanıma göre kalır. |
| `/api/chats/search?q=` | `GET` | `[{chat_id, title, updated_at, message_index, snippet}]` — bir mesajında bu metin geçen sohbetler; yeniden eskiye, en çok 50, iki harften itibaren. Büyük/küçük harf ve Türkçe harf farkı aranmaz. |

**Sağlayıcı hataları.** Bir `error` parçası (ve kaydedilen mesaj) sağlayıcının ham metni değil, arayüz dilinde düz bir cümledir; HTTP durumu sonda `(HTTP n)` etiketi olarak durur — `App.FriendlyError`, SSE sınırında ve mesaj kaydedilirken uygulanır. Ham metin önce sınıflandırılır (kota kartı yenilenme zamanını ondan okur) ve günlüğe yazılır.

#### Sohbet SSE akışındaki işaretçi parçalar (`/api/send/stream`, `/api/send/file/stream`)
Bir akış parçası, `finish_reason`'ı aşağıdaki işaretçilerden birini söylemiyorsa sıradan cevap metnidir. İstemciler bilinmeyen bir işaretçiyi "yok say" diye ele almalı, asla ekrana yazmamalı.

| `finish_reason` | `content` | Anlamı |
| :--- | :--- | :--- |
| `heartbeat` | boş | 10 sn sessizlikten sonra gönderilir; uzun, sessiz bir düşünme evresi kopmuş bağlantı sanılmasın diye. İstemcinin kendi zaman aşımı, bunların sıfırladığı bir *boşta kalma* zaman aşımı olmalı. |
| `agent_event` | JSON | Bir araç olayı (çağrı, sonuç, izin isteği) — rozet olarak göster, metin olarak değil. Savunmacı ayrıştır. |
| `browser_frame` | JSON `{screenshot, timestamp}` | Sayfayı değiştiren bir araçtan sonra etkileşimli tarayıcının taze ekran görüntüsü. Yalnızca canlı panele akar, sohbet geçmişine hiç girmez. |
| `quota_exhausted` | JSON `QuotaSignal` | Modelin arkasındaki kullanım hakkı bittiği için tur başarısız oldu; hata parçasından hemen önce gelir. |
| `quota_low` | JSON `QuotaSignal` | Tur çalıştı ama %10 ya da daha azı kaldı; hak penceresi başına bir kez gönderilir. |

`QuotaSignal` (`internal/models/quota_signal.go`): `kind` (`exhausted` \| `low`), `provider`, `model`, `vendor`, `remaining_percent` (0–100, bilinmiyorsa `-1`), `reset_at` (RFC 3339, bilinmiyorsa boş), `window` (`5h`, `7d` …). Kota işaretçileri tek bir yerde eklenir, `Server.withQuotaSignals`; CLI ajan akışları, WhatsApp akışları ve Self-Driving döngüsü sarılmaz. Düz bir sohbet turunu sabit toplam süre değil *sessizlik* bitirir (hiç parça gelmeden 300 sn, ilk kelime dahil) ve 30 dakikalık bir üst sınır vardır.

### 🧠 Hafıza (Memory)
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/status` | `GET` | Toplam hafıza sayısı ve sistem sağlığını al. |
| `/api/incognito` | `POST` | Gizli Modu aç/kapat. |
| `/api/memory/clear` | `POST` | Tüm hafızayı kalıcı olarak temizle, son silinenler dahil (geri alınamayan tek silme). `{"only": "history"}` yalnız tutulan sohbetleri siler ve geri getirilebilir. |
| `/api/memory/export` | `GET` | Bütün hafıza kayıtları tek bir JSON dosyası olarak. |
| `/api/memory/import` | `POST` | Böyle bir dosyadaki kayıtları ekle: `{imported, skipped, failed}` (`skipped` = zaten var). Gömme modeli olmadan da çalışır; vektörler arka planda tamamlanır. |
| `/api/memory/settings` | `PUT` | `{top_k, min_similarity}` ya da sohbetlerden bilgi öğrenmeyi açıp kapatmak için tek başına `{auto_fact_extraction}`. |
| `/api/memory/known-facts` | `GET` | Şu anda sabitlenmiş her bilgi ("Memo senin hakkında ne biliyor") — hata ayıklama aramasıyla aynı biçim, sorgu gerekmez. |
| `/api/memory/conversation?limit=&offset=` | `GET` | Sıradan (sabitlenmemiş) sohbet hafızalarından bir sayfa: `{results, total}`. |
| `/api/memory/delete-by-ids` | `POST` | `{ids: [...]}` — tam olarak bu kayıtları sil (asla bir desen değil); `{deleted: n}` döner. 30 gün boyunca geri getirilebilirler. |
| `/api/memory/deleted?limit=&offset=` | `GET` | Son silinenler: `{results: [{id, content, user_msg, deleted_at, reason, replaced_by}], total, keep_days}`; `reason`: `user`, `notes`, `replaced`, `dream`, `merged` ya da `stale`. |
| `/api/memory/deleted/restore`, `/api/memory/deleted/purge` | `POST` | `{ids: [...]}` — silinenleri geri getir (`{restored: n}`) ya da hemen tamamen sil (`{purged: n}`). |
| `/api/memory/dream/runs` | `GET` | Dream'in ve günlük tekrar temizliğinin son 30 günde birleştirdikleri: `[{id, at, reason, changes: [{from: [...], into}]}]`. |
| `/api/memory/dream/undo` | `POST` | `{id}` — bir çalışmayı bütünüyle geri al; `{restored: n}` döner. |
| `/api/memory/pinned/update` | `POST` | `{id, content, tags}` — tek bir sabitlenmiş bilgiyi yeniden yaz. |
| `/api/memory/from-chat?chat_id=` | `GET` | Memo'nun bir sohbetten tuttukları: `{facts, messages}` (orada öğrendiği bilgiler ve tuttuğu mesajlar; kişinin kaydettiği ya da düzenlediği ve sohbet kaydı başlamadan önceki kayıtlar sayılmaz). |
| `/api/memory/learned?limit=` | `GET` | Memo'nun kendi öğrendiği bilgiler, en yeni önce; hata ayıklama aramasıyla aynı biçim. |
| `/api/memory/learned/undo` | `POST` | `{id}` — Memo'nun kendi öğrendiği bir bilgiyi geri alır; yerini aldığı bilgi geri gelir. `{undone}` döner. |
| `/api/memory/forget/search?q=&chat_id=&chats=&limit=` | `GET` | `/forget` neyi silerdi: `q` içindeki her kelimenin (tam kelime, joker yok) geçtiği kayıtlı bilgiler ya da `chats=1` ile eski sohbet mesajları: `{results, total}`. Hiçbir şey silmez. |
| `/api/memory/explicit/save` | `POST` | `{content, tags, chat_id}` — açık bir "bunu hatırla" kaydı (gömme modeli olmadan da çalışır). `chat_id` ile o sohbetin okuduğu hafızaya yazılır: `{ok, project}` ya da `{ok: false, reason}` (`memory_off`, `no_project`). |
| `/api/memory/explicit/delete` | `POST` | `{pattern}` — eski tek adımlı unutma: tam kelimenin geçtiği kayıtlı bilgiler, en az 3 harf. Yerine yukarıdaki arama ve `delete-by-ids` önerilir. |
| `/api/system-prompt` | `PUT` | Yapay zeka kişiliğini güncelle. |
| `/api/config/key` | `PUT` | Yalnızca yönetici. `{key, value}` — bir `config.yaml` ayarını noktalı adıyla değiştir (`memo config set`); kaydedilen değeri döndürür. `remote_access.*` reddedilir. |

### 🏭 Modeller
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/models/local` | `GET` | İndirilen .gguf dosyalarını listele. |
| `/api/models/import` | `POST` | `{path}`: sunucunun diskindeki bir GGUF dosyasını, diğer parçaları ve görme eklentisiyle ekle. Hemen döner; süren kopya `download/progress` içinde `kind: "import"` ile görünür. |
| `/api/models/files?repo=` | `GET` | Bir deponun model dosyaları. Birkaç dosyalık model tek satırdır (`parts`). Hugging Face'e ulaşılamazsa sebebiyle birlikte `502`. |
| `/api/models/download` | `POST` | İndirmeyi başlat ya da yarım kalanı sürdür. |
| `/api/models/download/progress` | `GET` | Süren ve başarısız indirmeler; `error` sebebi arayüz dilinde verir. |
| `/api/models/download/cancel` | `POST` | İndirmeyi durdur ya da başarısız olanı kaldır; o ana kadar inen silinir. |
| `/api/models/start` | `POST` | Bir modeli, çalışanın yerine başlat. `ctx_size`: `0` bu model için seçilen boyutu kullanır (yoksa boş belleğe göre seçer), `-1` otomatiğe döner. Hata, sebebi metin olarak ve kodunu `X-Memo-Error-Code` başlığında verir. |
| `/api/models/stop` | `POST` | Aktif model sürecini sonlandır; bir sonraki açılışta kendiliğinden başlatılmaz. |
| `/api/gpu` | `GET` | CUDA/ROCm ve VRAM istatistiklerini algıla. |

### 🔑 Abonelikler ve model seçici
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/subscriptions` | `GET` / `POST` | Abonelikler (Memo'ya gömülü CLIProxyAPI yardımcısı): durum (gömülü mü, çalışıyor mu, hesaplar, modeller, süren giriş) ve `login` (`provider`: `antigravity` \| `claude` \| `codex`), `cancel_login`, `logout` eylemleri. POST yalnızca yöneticiye açık; GET modeller iznini ister, yardımcıyı asla başlatmaz ve kota rakamları için en fazla ~2 sn bekler. |
| `/api/providers/model?name=<sağlayıcı>` | `GET` | O sağlayıcının canlı modelleri. `Subscriptions` için her model `remaining` (0–1), `reset_at` ve `quota_window` taşıyabilir. Kota önbelleğinden anında cevap verir; `fresh=1` eklenirse (seçicinin arka plan yenilemesi) güncel rakamlar için 3 sn'ye kadar bekler. Modeller izni gerekir — saklı bir anahtar harcar. |
| `/api/providers/model` | `PUT` | `{name, model, activate}` — yalnızca o sağlayıcının modelini değiştir (diğer tüm ayarlar korunur); `activate` onu aktif sağlayıcı da yapar, böylece bir seçici için tek çağrı yeter. |
| `/api/providers/models` | `POST` | `{type, api_key, base_url}` — *çağıranın* verdiği bir anahtarın (asla saklı bir anahtar değil) kullanabildiği sohbet modelleri, en yenisi başta: `models`, `default` (başlamak için uygun bir model) ve `key_checked` (listenin alınması anahtarın çalıştığını gösteriyor mu). Hatada `error` arayüz dilinde bir cümle, `code` sabit bir kod, `detail` sağlayıcının kendi sözleridir. Modeller izni gerekir, çünkü `base_url` adresine Memo'nun kendisi istek gönderir. |

Kota, kimlik bilgisi dosyasındaki token'la sağlayıcıdan okunur; token yalnızca sağlayıcıya gider — bu API'ye, günlüklere ya da arayüze asla. Antigravity bunu model başına bildirir; Codex ve Claude hesabı pencerelerle ölçer, bu yüzden en sıkışık pencere o sağlayıcının tüm modellerine uygulanır. Claude ayrıştırıcısı uç noktanın bilinen biçiminden yazıldı ve canlı bir Claude girişine karşı doğrulanmadı.

### 🌐 Etkileşimli Tarayıcı Paneli
**Beta:** Ayarlar › Beta Özellikler kapalıyken navigate/click/scroll/type `{error: "...beta özelliğidir..."}` döner ve status oturum yok der; close serbest kalır.

Sohbetin yanındaki canlı tarayıcı paneli tek bir yalıtılmış Chromium oturumunu sürer (`internal/browserengine/`). Tüm oturum rotaları ajan (araç çalıştırma) izni ister, yalnızca `http`, `https` ve boş sayfayı kabul eder (`file://` yok) ve panel tek turda yeniden çizilebilsin diye `{screenshot_base64, url, error}` döner. İsteğe bağlı tarayıcı kurulumunu `GET`/`PUT /api/browser`, `POST /api/browser/install` ve `GET /api/browser/install/progress` yönetir.

| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/browser/session/navigate` | `POST` | `{url}` — şemasız adres kabul edilir. |
| `/api/browser/session/click` | `POST` | `{x, y}`, ekran görüntüsünün piksel uzayında. |
| `/api/browser/session/type` | `POST` | `{text, enter}` — son tıklamanın odakladığı yere yazılır. |
| `/api/browser/session/scroll` | `POST` | `{dx, dy}` |
| `/api/browser/session/status` | `GET` | `{active, url}` |
| `/api/browser/session/close` | `POST` | Oturumu bitir. |

### 🗂️ Skill'ler, Görseller, İstatistik
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/skills/active-list?chat_id=`, `/api/skills/active` (`{chat_id, names}`) | `GET` / `PUT` | **Tek bir sohbette** aktif skill'leri al/ayarla. Etkinleştirme sohbet başınadır; yeni sohbet hiçbiri olmadan başlar. |
| `/api/image?path=` | `GET` | Bir sohbet mesajının sakladığı görsel için `{data: <base64>}`. Yalnızca backend'in kendi görsel klasörlerindeki dosyalar sunulur (`..` ve geri kalan her şey reddedilir). Diskte şifreli saklanan görseller burada çözülerek sunulur. İstemciler sohbet görsellerini buradan yüklemeli, asla yerel bir yoldan değil — dosya backend'in diskindedir. |
| `/api/image/config` | `GET` / `PUT` | `{auto_route, default_provider, default_model}` — sohbette istenen görselin kendiliğinden bir görsel modeline gidip gitmediği ve API anahtarlı sağlayıcıların kullandığı varsayılan görsel modeli (Abonelik hesabı her zaman kendi hesabının görsel modelini kullanır). `PUT` verilmeyen alanı korur; varsayılan model hem sağlayıcı hem model ister (ya da ikisi de boş) ve sağlayıcı yapılandırılmış olmalı, yoksa nedeniyle birlikte `400`. Yazma yalnızca admin içindir.
| `/api/stats/usage` | `GET` | İstekler, token'lar, ortalama tok/s, modele göre döküm, 30 günlük geçmiş ve prompt önbelleği ayrımı: `total_cached_prompt_tokens`, `total_cache_write_tokens` ve her model/kategori satırında `cached_prompt_tokens` / `cache_write_tokens`. Sıfır, "sağlayıcı bir şey bildirmedi" demektir, ölçülmüş %0 değil. |

**Kapılama.** Her yeni rotanın açık bir kararı olmalı: yıkıcı eylemler (dışa/içe aktarma, silme, kaldırma, kapatma) yalnızca yöneticiye açıktır; GET'i arka planda okunan, durum değiştiren yönetici ayarları yönetici-yazma + sansürlü GET olur; bir kimlik bilgisi taşıyan GET, izni olmayan çağıranlar için sansürlenir; özel metin veren GET (hafıza, takvim, mesajlar, görev listeleri) iznin kendisini ister. Kimlik bilgisiz tek kullanıcılı masaüstü bundan asla etkilenmez.

### 📅 Takvim bildirimleri
Hepsi takvim izni ister, okumak da.

| Endpoint | Metod | Açıklama |
|---|---|---|
| `/api/calendar/notices` | `GET` | Mesajların takvimde ne değiştirdiği ve Memo'nun önce ne sorduğu: `kind` = `added`, `removed`, `suggest_add`, `suggest_remove`; yazan kişi (`who`), çakışma (`conflict`) ve etkinliklerle (okumak da takvim izni ister) |
| `/api/calendar/notices/{id}` | `POST` | `{action, event_id}`: `accept`, `undo` ya da `dismiss`; `event_id` birkaç etkinlikten birini seçer |

### ☁️ Senkronizasyon (Sync)
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/sync/settings` | `GET` | Google Drive senkronizasyon durumunu al. |
| `/api/sync/trigger`, `/api/sync/pull` | `POST` | Google Drive yedeğini ya da geri yüklemeyi arka planda başlat. |
| `/api/sync/status` | `GET` | Şu an ne çalışıyor, son başarılı yedek ve son hata. |
| `/api/import` | `POST` | `.memo` yedeğini geri yükle. Önce şu anki verinin kopyası `data/backups` içine alınır; alınamazsa 409 `safety_copy_failed` döner ve hiçbir şey değişmez, `?without_copy=1` yine de devam eder. Sonrasında Memo'yu yeniden başlat. |
| `/api/backups` | `GET` / `PUT` | Memo'nun kendiliğinden aldığı kopyalar (günlük ve geri yüklemelerden önce) ve günlük kopyanın durumu (`auto`). `PUT {"auto": false}` günlük kopyayı kapatır. |
| `/api/backups/restore` | `POST` | Bunlardan birini geri koy: `{"name": "..."}`. |

### ⏰ Rutinler
Hepsi rutin izni ister, okumak da. Oluşturmak, değiştirmek (`PUT`), `parse` ve `run` ayrıca agent iznini; rutin bir WhatsApp sohbetini okuyor ya da ona yazıyorsa WhatsApp iznini, hafızayı okuyorsa (`insight`) hafıza iznini, takvimi okuyorsa takvim iznini ister.

| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/routines` | `GET`/`POST` | Rutinleri listele / oluştur. Her biri `next_run`, `running`, son sonucu (`last_generated_content`, `last_generated_at`) ve `last_error`, `next_attempt_at`, `missed_at` alanlarını taşır. Oluştururken `draft.whatsapp_source_jid` okunan, `whatsapp_target_jid` sonucun gönderildiği sohbettir |
| `/api/routines/parse` | `POST` | Sade dildeki tarifi rutin taslağına çevirir; `not_connected` istenen ama bağlı olmayan kanalları söyler |
| `/api/routines/channels` | `GET` | Sonucun uygulama dışında gidebileceği yerler: `{whatsapp, whatsapp_self_jid, telegram}` |
| `/api/routines/notices` | `GET` | Kişinin henüz görmediği haberi olan rutinler: `notice`, `ready` ya da `failed` |
| `/api/routines/{id}` | `PUT`/`DELETE` | Yalnız gönderilen alanları değiştirir / rutini siler |
| `/api/routines/{id}/run` | `POST` | Şimdi çalıştırır (202; zaten çalışıyorsa 409) |
| `/api/routines/{id}/seen` | `POST` | Haberlerden çıkarır |

### ⏲️ Takvim
Hepsi takvim izni ister, okumak da.

| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/calendar/events?from=&to=` | `GET` | O sürede başlayan etkinlikler. Tekrarlanan bir etkinlik her tarihi için bir kez gelir; her birinin kendi id'si (`<series_id>@<unix başlangıç>`) ve dizinin `repeat` bilgisi vardır |
| `/api/calendar/events` | `POST` | `{title, start_time, end_time, all_day, description, repeat}`; `start_time` kişinin UTC farkıyla yazılır. `repeat`: `{freq: daily\|weekly\|monthly\|yearly, interval, days: [0=Pazar..6], until: "2027-06-30"}` |
| `/api/calendar/events/{id}` | `PUT` | Aynı gövde. Tek bir tarihin id'siyle yalnız o tarih değişir; `?scope=all` bütün diziyi değiştirir |
| `/api/calendar/events/{id}` | `DELETE` | Tek bir tarih; `series_id` ile bütün dizi |
| `/api/calendar/draft` | `POST` | `{text, now}`: bir cümlenin etkinlik olarak karşılığı (`title`, `start_time`, `time_guessed`, `repeat`). Hiçbir şey kaydedilmez |
| `/api/calendar/export.ics` | `GET` | Bütün takvim, iCalendar dosyası olarak (okumak da takvim izni ister) |
| `/api/calendar/import` | `POST` | `{ics}`: olmayanları ekler, `{added, known, simplified}` döner; `simplified` olanlar Memo'nun bilmediği biçimde tekrarlanır ve yalnız ilk tarihleriyle eklenmiştir |
| `/api/calendar/reminders` | `GET` | Şimdi hatırlatılacak etkinlikler: etkinliğin bütün alanları ve `minutes_left` (başladıysa eksi). Biri kapatılana ya da etkinlik başlayalı 12 saat olana kadar listede kalır (okumak da takvim izni ister) |
| `/api/calendar/reminders/{etkinlik id}` | `POST` | `{action, start_time, minutes}`: `dismiss` ya da `minutes` dakikalık `snooze` (varsayılan 10); `start_time` listede geldiği gibi |

### ✉️ Mail (yalnız yönetici) — bkz. [`DIGITAL_TWIN_AND_MAIL.md`](../DIGITAL_TWIN_AND_MAIL.md), [`MAIL_SECURITY.md`](../MAIL_SECURITY.md)
`stats` dışındaki her mail rotası yönetici oturumu ister; `settings` herkese okunur ama yalnız yönetici yazar. Bir hesap bağlanana kadar mail kapalıdır.

| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/mail/accounts` | `GET`/`DELETE` | Bağlı hesapları listele; `DELETE ?id=` birini kaldırır |
| `/api/mail/autodiscover` | `GET`/`POST` | `?email=` → hazır ayarlardan (Gmail, Outlook, …) ya da Thunderbird autoconfig veritabanından IMAP/SMTP ayarları |
| `/api/mail/oauth/start` | `GET`/`POST` | Gmail / Outlook girişini başlat; URL ve bir `state` döner |
| `/api/mail/oauth/status` | `GET`/`POST` | `?state=` → girişin bitip bitmediği |
| `/api/mail/oauth/manual` | `POST` | `{state, callback_url, email}` — yönlendirme URL'sini yapıştırarak girişi tamamla (başsız ve uzak kurulumlar) |
| `/api/mail/accounts/password` | `POST` | Parolayla herhangi bir IMAP/SMTP hesabı bağla |
| `/api/mail/inbox` | `GET` | `?account_id=&limit=` → hesabın son mesaj özetleri |
| `/api/mail/message` | `GET` | `?account_id=&seq_num=&uid=` → tek bir tam mesaj. `uid` maille birlikte kalır, `seq_num` başka mail silinince kayar; mail artık yoksa `404 mail_message_gone` |
| `/api/mail/attachment` | `GET` | `?account_id=&seq_num=&uid=&part=&filename=` → ek dosyanın baytları (en çok 50 MB) |
| `/api/mail/search` | `GET` | `?account_id=&q=&limit=` → posta kutusunda ara |
| `/api/mail/send` | `POST` | Mesaj gönder. Önce giden sır taraması çalışır; eşleşme `422` ve bir neden kodu döner, sırrı asla. `mail_send_uncertain`: sunucu mesajı aldı ama onaylamadı, gitmiş olabilir |
| `/api/mail/draft` | `POST` | Hesabın Taslaklar klasörüne taslak kaydet (aynı sır taraması) |
| `/api/mail/sync` | `POST` | Sonraki 60 saniyelik yoklamayı beklemeden hesapları şimdi yokla. `{ok, stats}` döner |
| `/api/mail/stats` | `GET` | İzleyicinin sayaçları (değerlendirilen, süzülen, güvenlik kalkanının engellediği). Yalnız neden kodları, mesaj metni asla |
| `/api/mail/security/check` | `POST` | Yapıştırılan metin için gelen injection kalkanını ve giden taramayı kuru çalıştır. Hiçbir şey göndermez, saklamaz, saymaz |
| `/api/mail/settings` | `GET`/`PUT` | İzleyici ve sınıflandırma ayarları |
| `/api/pause` | `GET`/`PUT` | `{"paused": bool}` — Memo'nun kendiliğinden yaptığı her şeyi durdurur: öneriler, rutinler, brifingler, otomatik yanıtlar, Telegram/WhatsApp bildirimleri. Yalnız yönetici değiştirebilir. Telegram'da ve WhatsApp'ta kendi sohbetinde `/pause` ve `/resume` aynısını yapar |
| `/api/message-reading` | `GET`/`PUT` | Başkalarının yazdıklarını bir yapay zekâ modeli okuyabilir mi: `whatsapp_plans`, `mail_ai`, `mail_memory`; yanıt modelleri, otomatik yanıt ya da taslakların hangi kanalda açık olduğunu (`whatsapp_replies`, `mail_replies`: anahtarlar ne derse desin o kanalın mesajlarını bir model okur) ve tek seferlik bildirimin açık olup olmadığını da söyler (`told: true` kapatır). Yalnız yönetici |

### 🪞 Dijital İkiz (yalnız yönetici) — bkz. [`DIGITAL_TWIN_AND_MAIL.md`](../DIGITAL_TWIN_AND_MAIL.md), [`DIGITAL_TWIN_APPROVAL.md`](../DIGITAL_TWIN_APPROVAL.md)
`/api/twin/{işlem}` altında işlem başına bir rota. `state`, `activity` ve `reminders` `GET`'tir; diğer her işlem en çok 32 KB'lık bir JSON gövdeli `POST`'tur ve bilinmeyen alanlar reddedilir. Bilinmeyen işlem `404` döner.

| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/twin/state` | `GET` | İkiz panelinin gösterdiği her şey: tercihler (otonomi, radar, **brifing**), yanıt modeli, kişiler, hazırlanan eylemler, bekleyen taahhütler, brifing kartları, denetim günlüğü |
| `/api/twin/activity` | `GET` | Son otonom kararlar |
| `/api/twin/events` | `GET` | `autonomy:action_pending` ve `autonomy:action_executed` gibi sunucu-gönderimli değişim sinyalleri; `Last-Event-ID` ile kaldığı yerden sürer. Yalnız kimlik ve durum taşır, konu, alıcı ya da gövde asla; yeniden bağlandıktan sonra gerçeği `/api/twin/activity`'den al |
| `/api/twin/preferences` | `POST` | Tercihleri kaydet; `briefing` dahil: `{morning, morning_time, pre_meeting, pre_meeting_minutes, sections[], custom[{title,prompt}], channels[], mail_account, model{provider,model}}` |
| `/api/twin/reply_model` | `POST` | `{provider, model}` — yanıt taslaklarını yazan model (karar modelinden bağımsız) |
| `/api/twin/contact` · `/merge` · `/contact_timeline` | `POST` | Kişi oluştur ya da düzenle (mail + WhatsApp takma adları, kişi başı politika `never`/`draft_only`/`full_auto`), iki kişiyi birleştir, bir kişinin kanallar arası zaman çizelgesini oku |
| `/api/twin/delete_contact` · `/delete_history` | `POST` | `{id}`: kişiyi saklanan bütün mesajları, yanıtları ve sözleriyle unut (`never` kuralı boş kartı tutar: `kept: true`; yanıt sürüyorsa `409 twin_contact_busy`). `{channel}`: `mail`, `whatsapp` ya da (boş) ikisinde toplanan her şey için aynısı. `DELETE /api/mail/accounts?delete_messages=1` ve `POST /api/whatsapp/logout {delete_messages: true}` tek kanal için yapar |
| `/api/twin/approve_action` · `/send_action` · `/hold_action` · `/cancel_action` | `POST` | Hazırlanmış bir yanıt üzerinde sahip kararları. İkinci onay `409` döner |
| `/api/twin/twin_commitments` · `/resolve_commitment` | `POST` | Açık "bekliyorum" ve "sözüm var" kayıtlarını listele; birini bitti işaretle |
| `/api/twin/briefing_read` | `POST` | `{key}` — bir brifing kartını okundu işaretle |
| `/api/twin/reminders` | `GET` | Sahibe şimdi gösterilecekler: `briefing` (bugünün okunmamış en yeni kartı ya da toplantı başlayana kadar toplantı notu) ve günü gelen `promises` |
| `/api/twin/reminder_seen` | `POST` | `{id}` — bir sözün hatırlatmasını kapat; söz açık kalır |
| `/api/twin/check_availability` · `/git_project_status` · `/dev_status` | `POST` | Salt-okunur kanıt araçları: maskeli boş/dolu, kayıtlı bir projenin git durumu, projelerdeki yarım işler |
| `/api/twin/task_from_action` | `POST` | Bir mesajı, yalnız sahibi isterse, boşta bir Self-Driving görevine dönüştür |

### 📊 Telemetri (anonim günlük özet) — bkz. [`TELEMETRY.md`](../TELEMETRY.md)
Resmî derlemelerde varsayılan olarak açık; kaynak derlemelerde sen açmadıkça kapalı. Okumalar açıktır; yazmalar yalnız yöneticiye.

| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/telemetry/status` | `GET` | Paylaşımın açık olup olmadığı, kişinin yanıtı, kurulum sayımı durumu |
| `/api/telemetry/preview` | `GET`/`POST` | Hiçbir şey gönderilmeden önce gönderilecek tam rapor |
| `/api/telemetry/consent` | `POST` | `{share: true|false}` — günlük paylaşımı aç ya da kapat |
| `/api/telemetry/reset-id` | `POST` | Yeni bir rastgele kurulum kimliği üret |
| `/api/telemetry/delete` | `POST` | Bu kurulum kimliğiyle tutulan verinin silinmesini iste |

### 🔒 Yalnızca bu bilgisayarda
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/privacy/only-this-computer` | `GET`/`PUT` | `{"enabled": bool}` — açıkken bu bilgisayarda çalışmayan hiçbir modele bir şey gönderilmez; engellenen istek bunu söyleyen bir cümleyle biter. Yanıtta `local_model_on_this_computer` da vardır (`api.base_url` başka bir bilgisayarı gösteriyorsa false). Yazma yalnız yöneticiye |

### 🔄 Uygulama içi güncelleme — bkz. [`AUTO_UPDATE.md`](AUTO_UPDATE.md)
| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/update/check` | `GET` | `?force=` → daha yeni bir Memo sürümü (ya da motor) yayımlanmış mı; `force` önbelleği atlar |
| `/api/update/status` | `GET`/`POST` | Sürmekte olan indirme ya da kurulumun durumu ve son denemenin sonucu |
| `/api/update/apply` | `POST` | Yalnız yönetici. İndir, imzalı manifesti doğrula, dosyaları değiştir ve yeniden başlat |

### 🧩 Sohbet alt ajanları — bkz. [`CHAT_SUBAGENTS.md`](../CHAT_SUBAGENTS.md)
Ajan (araç çalıştırma) izni gerekir.

| Endpoint | Metot | Açıklama |
| :--- | :--- | :--- |
| `/api/subagents` | `GET` | `?chat_id=` → sohbetin alt ajanları (çalışan, biten, geçmiş) |
| `/api/subagents/settings` | `GET`/`PUT` | Aynı anda kaç tanesinin çalışacağı (1–16, varsayılan 3) |
| `/api/subagents/{id}` | `GET` | `?chat_id=` → tek bir alt ajan: görevi, canlı çıktısı ve araç çağrıları |
| `/api/subagents/{id}/{send\|cancel\|close\|merge\|resume}` | `POST` | Takip mesajı gönder, durdur, kapat, projenin izole kopyasını birleştir ya da yarıda kalan incelemeyi sürdür |

---
*Detaylı JSON yükleri (payloads) için `internal/webserver/handlers_flutter.go` dosyasını inceleyin.*
