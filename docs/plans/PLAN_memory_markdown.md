# PLAN — Önemli hafıza Markdown'da, sohbet geçmişi RAG'de

Durum: **uygulandı** (2026-12-04, P0–P5 + P4b; P6 yapılmadı). Kullanım: [MEMORY_NOTES.md](../MEMORY_NOTES.md). Uygulamada plandan sapılan yerler: §13.

## 0. Amaç (tek paragraf)

Memo'nun **önemli** hafızası — kurallar, kararlar, kullanıcının kaydettiği bilgiler, AI'ın çıkardığı notlar, önemli kaynakların özeti — birbirine bağlı `.md` notlarında durur (her proje için bir klasör, projeler arası bağlantılar, Obsidian grafiğinde ağ olarak görünür); kullanıcı onları Obsidian'da ya da herhangi bir editörde okur, düzeltir, siler. **Notlar asıl kaynaktır, SQLite onların arama indeksidir.** Dosyadaki değişiklik git benzeri bir fark tespitiyle birkaç saniyede veritabanına geçer ve RAG (vektör + FTS5) yeni metni bulur. **Sohbet geçmişi ve mailler `.md`'ye hiç girmez**, bugünkü gibi yalnız RAG'de kalır. Token kullanımı değişmez.

## 1. Bugün nasıl (kodda doğrulandı)

**Veri (repo `data/`, 2026-12-03):** 188 kayıt — 139 `source=mail`, 40 `source=conversation`, 9 `source=explicit importance=5`. Yani `.md`'ye girecek küme bugün **9 kayıt**; sohbet ve mail parçaları zaten çoğunluk.

**"Önemli" bugün zaten tanımlı:** `GetPinnedFacts` = `source='explicit' AND importance=5 AND pending_deletion=0` (`internal/memory/store.go:1448`). Prompt'a `GetPinnedFactsRanked` ile soruya göre seçilip en fazla birkaç tanesi girer; dosyanın tamamı asla.

**Bu kümeye yazan her yol:**

| Yazıcı | Nerede | Etiket (tags) |
|---|---|---|
| "Bunu hatırla" (UI/chat) | `App.SaveExplicitMemory` → `store.SaveExplicit` (`internal/app/memory.go:870`) | kullanıcının verdiği |
| Sohbetten otomatik çıkarılan bilgi | `extractAndPinFacts` → `SaveExplicitMemory(fact, "auto-extracted")` (`memory.go:333`) | `auto-extracted` |
| İçe aktarma | `memory_import.go:151` | `imported` |
| Düzenleme (UI) | `UpdatePinnedFact` = yeni kayıt + eskiyi sil (`memory.go:930`) | — |
| Silme (UI) | `DeleteMemoriesByIDs` → `DeleteByUUIDs` | — |
| MCP ajanı | `mcpBackend.SaveMemory` → `SaveExplicit` (`internal/app/mcp.go:393`) | `mcp`, `mcp:<istemci>` |
| Dream (toparlama) | `replaceFactsWithDream` — eskileri `pending_deletion`, yenileri ekler (`store.go:2827`) | `explicit` |
| Pinned consolidation | `runPinnedConsolidation` → `savePinnedMerged` | — |

**Düzeltme (uygularken doğrulandı):** burada "proje sohbetinden çıkarılan bilgi genel hafızaya düşüyor" diye bir sorun yazılmıştı; yanlıştı. Otomatik bilgi çıkarımı proje sohbetlerinde hiç çalışmıyor (`internal/app/memory.go`, `if !sc.InProject()` → `queueFactExtraction`), `SaveExplicitMemory`'nin genel havuza yazması da yalnız genel sohbet ve Ayarlar içindir. P4'te bu yüzden kapsam değişikliği yapılmadı.

**Kaynak (fetch) özeti bugün hafızaya hiç yazılmıyor** — "Kaynaklar" bölümü yeni bir yazma yolu ister (P5).

**Yedek/senkron:** `cloudsync` bütün `data/` klasörünü yedekliyor (`SetBackupPaths(config.DataDir(), …)`), restore `memory.db`'yi değiştirip store'u yeniden açıyor (`internal/app/sync.go:58`). Proje klasörleri yedeğe girmez.

**Dosya izleme kütüphanesi yok** (`go.mod`'da `fsnotify` yok).

## 2. Ne `.md`'ye girer, ne girmez

| Girer (dosya + indeks) | Girmez (yalnız indeks / RAG) |
|---|---|
| Kurallar, kararlar | Sohbet parçaları (`source=conversation`) |
| Kullanıcının kaydettiği bilgiler | Mail parçaları (`source=mail`) |
| AI notları (otomatik çıkarılan, Dream, MCP ajanları) | Sayfaların tam metni |
| Önemli kaynakların **özeti + linki** | `pending_deletion` kayıtlar |

Kural tek cümle: **dosya = pinned küme** (`source='explicit' AND importance=5`), yani bugün prompt'a "her zaman önemli" diye giren kümenin ta kendisi. Yeni bir "önem" ölçütü icat edilmez; Kaynaklar da bu kümeye `source:url` etiketiyle girer.

## 3. Dosyalar: birbirine bağlı notlar (Obsidian grafiği)

Tek bir dosya değil, **her hafıza havuzu bir klasör ve içinde birbirine bağlı notlar**. Bir proje hakkında istediğin kadar not olabilir; projeler de birbirine bağlanır. Obsidian'ın grafik görünümünde bu bir ağ olarak görünür.

### 3.1 Klasörler

| Havuz | Klasör |
|---|---|
| Genel hafıza | `data/memory/notes/` |
| Her Memo projesi | `<proje>/.memo/memory/` |

Bir maddenin hangi projeye ait olduğunu **bulunduğu klasör** belirler (`project_id`); hangi dosyada durduğu yalnız düzen içindir. Aynı klasörde bir maddeyi bir nottan ötekine taşımak hafızayı değiştirmez (aynı kimlik, yeniden embedding yok). Başka bir projenin klasörüne taşımak = o projeye taşımak.

### 3.2 Notlar

Her klasörde:

- **Merkez not** — klasörün kimliği. Proje için `<proje adı>.md` (örn. `memo.md`), genel için `Genel hafıza.md`. İçinde: kısa açıklama, o havuzdaki bütün notlara linkler, ilişkili projeler.
- **Konu notları** — Memo'nun varsayılan olarak yazdıkları: `<proje> · Kurallar.md`, `<proje> · Kararlar.md`, `<proje> · AI notları.md`, `<proje> · Kaynaklar.md`.
- **Senin notların** — klasöre koyduğun her `.md` okunur: `memo · Mimari.md`, `memo · MCP.md`, `memo · Lansman.md`… İçindeki madde satırları (`- … ^m-…`) hafızadır; düz paragraflar, başlıklar, görseller sadece not olarak kalır, içe alınmaz.

Dosya adlarında proje adı öneki bilerek: Obsidian'da `[[Kurallar]]` hangi projenin kuralı belli olmadan çakışırdı; `[[memo · Kurallar]]` tek anlamlı.

### 3.3 Bağlantılar

| Bağlantı | Kim yazar | Grafikte |
|---|---|---|
| Merkez not → klasördeki her not | Memo (yeni not görünce listeye ekler) | proje kümesi |
| Her not → kendi merkez notu (`üst: [[memo]]`, frontmatter) | Memo | kümenin ortası |
| Proje merkez notu → `[[Genel hafıza]]` | Memo | her proje genele bağlı |
| **Proje → proje**: `ilişkili: [[memo]]` | sen, ya da Memo önerir | `shop` → `memo` kenarı |
| Madde içinde başka projenin adı geçerse `[[memo]]` | Memo, yalnız kendi yazdığı maddelerde | madde düzeyinde çapraz bağ |
| Kavram linkleri `[[MCP]]`, `[[Go SDK]]` | Memo AI notlarında/kaynaklarda; sen istediğin yerde | konu düğümleri |
| Etiketler `#kural #karar #ai #kaynak` | Memo | etiket paneli |
| Maddeye link `[[memo · Kurallar#^m-91be04]]` | sen | tek maddeye bağ |

Senin yazdığın satırlara Memo link **eklemez**; yalnız kendi yazdığı maddelere ve merkez notlara yazar.

**İlişkili proje nasıl anlaşılır:** merkez notun frontmatter'ındaki `ilişkili:` listesi. Memo, bir projede başka kayıtlı bir projenin adı sık geçince (örn. `shop` sohbetlerinde "memo") "ilişkili proje olarak bağlayayım mı?" diye **önerir**; kendisi eklemez.

### 3.4 Örnek

```
data/memory/notes/
  Genel hafıza.md            ← merkez
  Genel · Kurallar.md
  Genel · AI notları.md
~/Documents/memo/.memo/memory/
  memo.md                    ← merkez
  memo · Kurallar.md
  memo · Kararlar.md
  memo · MCP.md              ← senin açtığın konu notu
  memo · Kaynaklar.md
~/Documents/shop/.memo/memory/
  shop.md                    ← merkez, ilişkili: [[memo]]
  shop · Kurallar.md
```

`memo.md`:

```markdown
---
memo: hub
proje: memo
ilişkili: []
---
# memo
Memo projesinin hafızası. Genel hafıza: [[Genel hafıza]]

- [[memo · Kurallar]]
- [[memo · Kararlar]]
- [[memo · MCP]]
- [[memo · Kaynaklar]]
```

`memo · MCP.md` (senin notun; maddeleri hafıza, gerisi not):

```markdown
---
üst: "[[memo]]"
---
# MCP sunucusu
Dış ajanlar Memo'yu MCP ile kullanır. Ayrıntı: docs/MCP.md

- #karar MCP araçları gruplara ayrılır, varsayılan yalnız okuma ^m-2b91c0
- #kural Güvenlik ayarları MCP'den değiştirilemez ^m-7ad4e3
- (ai · 2026-12-03) #ai [[Codex]] MCP roots göndermiyor; çalışma klasörü X-Memo-Workdir ile gelir ^m-c03f11
```

`shop.md`:

```markdown
---
memo: hub
proje: shop
ilişkili: ["[[memo]]"]
---
# shop
Memo'yu kullanan e-ticaret projesi. Genel hafıza: [[Genel hafıza]]
- [[shop · Kurallar]]
```

Grafikte: `Genel hafıza` ortada; `memo` ve `shop` kümeleri ona bağlı; `shop` → `memo` kenarı; `memo · MCP` notundan `Codex` kavram düğümüne bir bağ.

### 3.5 Madde biçimi

- **Bir madde = bir hafıza**: `- metin ^m-xxxxxx`. Uzun madde girintili alt satırlarla sürebilir; kimlik son satırda.
- **Kimlik `^m-` + 6 hex** — Obsidian blok referansı; veritabanında `md_id`.
- **Tür etiketle**: `#kural`, `#karar`, `#ai`, `#kaynak`; etiketsiz madde "bilgi". Memo yeni maddeyi türüne göre varsayılan konu notuna yazar; senin taşıdığın yerde kalır.
- **`(ai · tarih)` öneki** Memo'nun yazdığını gösterir; öneki silersen madde senin olur.
- **Karşılaştırmada linkler sayılmaz**: `[[MCP]]` ile `MCP` aynı metin; yalnız link eklemek yeniden embedding'e yol açmaz. Embedding'e de link işaretleri olmadan, düz metin gider.
- **Madde olmayan her şey** (başlık, paragraf, frontmatter, görsel) olduğu gibi korunur, hafızaya alınmaz.

### 3.6 Obsidian vault'u

Hafıza klasörleri Obsidian'da tek bir vault altında görünür: Memo, seçtiğin vault'ta `Hafıza/` klasörü oluşturup her havuzu **symlink** ile bağlar (`Hafıza/Genel`, `Hafıza/memo`, `Hafıza/shop`). Dosyalar yerinde kalır, kopya yok. Windows'ta symlink yetkisi yoksa *junction* kullanılır; o da olmazsa vault doğrudan `data/memory/notes/` açılır ve projeler orada görünmez (uyarıyla). Repo'daki `obsidian-doc/Memo` vault'u da seçilebilir.

## 4. Senkron motoru — "git changes" mantığı

Yeni paket: `internal/memory/mdmirror` (`memory.Store` API'sini kullanır; `internal/app` başlatır).

### 4.1 Her kaydın parmak izi

`memories` tablosuna üç sütun: `md_id TEXT` (dosyadaki `^m-…`), `md_hash TEXT` (maddenin linklerden arındırılmış, normalleştirilmiş metni + etiketlerinin SHA-256'sı) ve `md_note TEXT` (bulunduğu notun adı). Git'in dosya başına yaptığını madde başına yapar.

### 4.2 Kullanıcı dosyayı düzenleyince

1. **İzleme:** her 2 sn'de hafıza klasörlerindeki `.md` dosyalarının listesine ve `mtime+size`'larına bakılır (polling). `fsnotify` yerine bilerek: yeni bağımlılık yok; editörlerin "geçici dosyaya yaz + yeniden adlandır" kaydetmesini, ağ disklerini ve Windows'u aynı şekilde yakalar; dosya sayısı küçük (havuz başına birkaç-onlarca not). Fark klasör başına hesaplanır: bir maddenin aynı klasörde dosya değiştirmesi "taşındı" sayılır, silinmiş değil.
2. **Değiştiyse** 1,5 sn sessizlik beklenir (editör hâlâ yazıyor olabilir), sonra dosya parse edilir.
3. **Fark** (`md_id` → `md_hash` karşılaştırması):

| Dosyada | Veritabanında | İşlem |
|---|---|---|
| kimliksiz yeni madde | — | `SaveExplicit` + yeni `md_id` üretilip **dosyaya geri yazılır** |
| kimlik var, hash farklı | var | metin/etiket **yerinde** güncellenir, yeniden embedding (~10 ms), FTS ve vec güncellenir; `uuid` aynı kalır |
| kimlik başka nota taşındı (aynı klasör) | var | yalnız not adı güncellenir, embedding yok |
| kimlik başka projenin klasörüne taşındı | var | `project_id` değişir |
| kimlik hiçbir notta yok | var | `pending_deletion = 1` (geri alınabilir; Dream/purge politikası aynı) |
| not dosyası yeniden adlandırıldı | — | maddeleri aynı; Memo merkez nottaki linki günceller |
| bilinmeyen kimlik (başka makineden, elle yazılmış) | — | yeni kayıt sayılır, kimliği korunur |
| aynı kimlik iki kez | — | ikincisine yeni kimlik verilir; hiçbir madde sessizce kaybolmaz |

4. Değişiklik bitince `memory:changed` olayı yayınlanır; masaüstü hafıza ekranı tazelenir. Sonraki RAG araması yeni metni bulur — hedef: **kaydetmeden ≤ 5 sn**.

### 4.3 Memo yazınca (önce `.md`, sonra `.db`)

Her yazıcı (bölüm 1'deki tablo) doğrudan store yerine `mdmirror` üzerinden geçer:

1. Dosya kilidi (süreç içi mutex; aynı dosyaya iki yazıcı sırayla).
2. **Dosyayı yeniden oku ve parse et** — kullanıcının o anki değişikliği ezilmesin; önce 4.2'deki fark uygulanır.
3. Değişikliği kimliğe göre uygula, **atomik yaz** (geçici dosya + `rename`).
4. Sonra veritabanı; `md_hash` güncellenir.
5. Yazılan dosyanın hash'i not edilir → izleyici bunu "kullanıcı düzenlemesi" sanıp tekrar işlemez.

**Çökme arada olursa** (dosya yazıldı, DB yazılmadı): açılıştaki uzlaştırma (4.4) dosyayı esas alıp tamamlar. Sıra bu yüzden önce dosya.

### 4.4 Açılışta uzlaştırma

Memo açılırken her dosya için 4.2 adım 3 bir kez çalışır — Memo kapalıyken yapılan düzenlemeler, başka makineden gelen proje dosyası, restore sonrası durum burada yakalanır. **Dosya kazanır.** Dosya hiç yoksa (ilk çalışma) bugünkü pinned kayıtlardan **oluşturulur** (göç; P1).

### 4.5 Dream ve birleştirme

Dream ve pinned consolidation bugün eski kayıtları `pending_deletion` yapıp yenilerini ekliyor. Aynı işlem `mdmirror` üzerinden: dosya kilidi altında eski maddeler çıkar, yeniler eski maddelerin bulunduğu notlara (yoksa `<proje> · AI notları`) `(ai · dream · tarih)` önekiyle eklenir. Dream notların arasında madde taşımaz; düzen senin. Kullanıcının elle düzelttiği bir madde (hash'i Memo'nun yazdığından farklı) Dream'e **girmez** — kullanıcının düzeltmesini AI yeniden yazmasın.

## 5. Kenar durumlar

| Durum | Davranış |
|---|---|
| Editör dosyayı açık tutarken Memo madde ekler | Memo okuyup birleştirerek yazar; çoğu editör dosyayı yeniden yükler. Yüklemeyen editör eski hâli kaydederse Memo'nun eklediği madde 4.2'de "silindi" görünür → `pending_deletion`, **geri alınabilir**; masaüstünde "dosyadan silindi" bildirimi. |
| Dosya bozuk / parse edilemeyen satırlar | O satırlar korunur, içe alınmaz; hiçbir kayıt silinmez. Tamamen okunamazsa senkron o dosya için durur, uyarı. |
| Kullanıcı bir notu tamamen siler | İçindeki maddeler "hiçbir notta yok" sayılır → `pending_deletion` (geri alınabilir) ve bildirim: "memo · MCP notu silindi, 3 madde silinecek olarak işaretlendi". Merkez not silinirse yeniden oluşturulur. Bütün klasör silinirse toplu silme sayılmaz, 4.4'teki gibi yeniden oluşturulur. |
| Satır sonu CRLF, BOM | Parse eder; yazarken dosyanın mevcut satır sonunu korur. |
| Embedding sunucusu kapalı | Bugünkü `SaveExplicit` gibi vektörsüz yazılır, FTS bulur; sunucu açılınca eksik vektörler tamamlanır. |
| Hafıza kapalı (`memory_enabled: false`) | Dosya izlenmez, yazılmaz; açılınca 4.4. |
| Gizli bilgi (token, şifre) | Dosya düz metin (`data/` zaten öyle). Memo yazarken bilinen token kalıplarını kaydetmez. |

## 6. Projeler, MCP ve kapsam

- `SaveExplicitMemory` / `UpdatePinnedFact` **proje kapsamıyla** yazmalı: proje sohbetinden gelen bilgi `.memo/memory/`'ye, genel sohbetten gelen `data/memory/notes/`'a (bölüm 1'deki sorun).
- MCP `memory_save` zaten doğru kapsamla yazıyor; `all` kapsamının etiketli okuması değişmez (arama hâlâ DB'den).
- MCP'ye opsiyonel `kind` parametresi: `rule | fact | note | source` → doğru bölüme düşer. `source` için `url` zorunlu, özet en fazla ~400 karakter.

## 7. Yedek, senkron, git

- `data/memory/notes/` `data/` altında → mevcut bulut yedeğine **kendiliğinden** girer. Restore sonrası 4.4 çalışır.
- `.memo/memory/` proje klasörüyle gider. **Açık karar:** projenin git deposuna girsin mi (takımla paylaşılan kurallar değerli) yoksa `.memo/.gitignore`'a mı eklensin (kişisel notlar sızmasın)? Öneri: varsayılan **gitignore**, ayarla açılabilir.
- **Opsiyonel geçmiş (P6):** `data/memory/` küçük bir git deposu olur, Memo her değişiklikte commit atar → "neyi ne zaman kim değiştirdi" ve geri alma. Varsayılan kapalı.

## 8. Token etkisi

**Değişmez.** Prompt'a dosya hiç girmez; `GetPinnedFactsRanked` soruya göre seçilmiş birkaç maddeyi, RAG en ilgili birkaç parçayı ekler — bugün olduğu gibi. Kaynak özetleri kısa tutulur (~400 karakter), sayfa tam metni asla. Embedding maliyeti yalnız **değişen** maddeler için, madde başına ~10 ms (yerel CPU).

## 9. Arayüz

- Ayarlar › Hafıza: "Obsidian'da aç" (vault seçimi + symlink kurulumu, 3.6), "klasörde göster"; sabitlenmiş bilgi listesi dosyalardan okunur, düzenleme dosyaya yazar (tek kaynak).
- Dosyadan gelen değişiklik için küçük bildirim: "memo · MCP notunda 2 değişiklik alındı".
- Proje ekranında merkez nota bağlantı; "ilişkili proje" önerisi (3.3) burada onaylanır.
- MCP `all` kapsamında ilişkili projeler etiketlenir: "## Another project: shop — related to this project (uses memo)" — benzer ama ilişkisiz projeden ayrılsın.

## 10. Aşamalar ve kabul testleri

| Aşama | İş | Kabul |
|---|---|---|
| **P0** | Şema göçü: `md_id`, `md_hash`; `store.UpdateExplicitInPlace` (uuid korunarak metin + vec + FTS günceller) | Göç eski DB'de çalışır; yerinde güncelleme sonrası RAG yeni metni bulur |
| **P1** | `mdmirror` biçim: not parse/format (frontmatter, maddeler, serbest metin; gidiş-dönüş birebir); ilk çalışmada pinned kümeden merkez + konu notlarını oluşturma | Parse→format aynı dosyayı üretir (CRLF dahil); 9 mevcut kayıt türlerine göre notlara düşer, merkez not hepsine link verir |
| **P2** | Okuma yolu: klasör polling + klasör başına fark (taşıma/silme ayrımı) + uzlaştırma | Uçtan uca: dosyada metin değiştir → ≤5 sn içinde `memory_search` yeni metni döner; satır sil → bulunmaz; kimliksiz satır ekle → kimlik dosyaya yazılır ve aranır |
| **P3** | Yazma yolu: bütün yazıcılar (`SaveExplicitMemory`, otomatik çıkarım, import, UI düzenle/sil, MCP, Dream, consolidation) `mdmirror` üzerinden | Memo bir bilgi eklerken dosya aynı anda düzenlenirse ikisi de kalır; çökme simülasyonu sonrası uzlaştırma tamamlar |
| **P4** | Proje klasörleri + kapsam düzeltmesi (`SaveExplicitMemory` proje kapsamıyla) + bağlantılar (merkez notlar, `ilişkili:`, öneri) | Proje sohbetinde çıkarılan bilgi `.memo/memory/`'ye gider, genel notlarda görünmez; `shop.md`'ye `ilişkili: [[memo]]` yazınca MCP etiketi "related" olur |
| **P4b** | Obsidian vault bağlama (symlink/junction) + "Obsidian'da aç" | Seçilen vault'ta `Hafıza/Genel`, `Hafıza/memo` görünür; grafik merkez notları ve proje kenarını gösterir |
| **P5** | Kaynaklar: MCP `kind`/`url`, sohbet ajanına "önemli kaynağı kaydet"; UI düğmeleri | `fetch_page` sonrası kaydedilen özet `## Kaynaklar`'da link ile görünür |
| **P6** | Opsiyonel git geçmişi | Açıkken her değişiklik bir commit; kapalıyken `.git` oluşmaz |

Her aşama: `-race` ile `internal/memory`, `internal/app`, `internal/e2e`; Windows için CRLF ve yol testleri; repo kuralına göre gerçek `data/` üzerinde canlı deneme.

## 11. Açık kararlar (onayın gereken)

1. `.memo/memory/` projenin git'ine girsin mi? (öneri: hayır, ayarla açılır)
2. Not adları ve etiketler: Türkçe mi (`memo · Kurallar`, `#kural`), İngilizce mi, arayüz diline göre mi? (öneri: arayüz dili; parse ikisini de tanır)
3. Dream kullanıcının düzelttiği maddelere hiç dokunmasın mı? (öneri: dokunmasın)
4. Memo'nun yeni AI notu varsayılan olarak `<proje> · AI notları`'na mı gitsin, yoksa konusuna en yakın mevcut nota mı (embedding benzerliğiyle)? (öneri: önce AI notları; konuya göre yerleştirme sonra)
8. Obsidian vault'u: yeni bir "Memo Hafıza" vault'u mu, mevcut bir vault'a (`obsidian-doc/Memo` gibi) `Hafıza/` klasörü mü? (öneri: kullanıcı seçer, varsayılan yeni vault)
9. Memo kavram linklerini (`[[MCP]]`) otomatik koysun mu? (öneri: yalnız kendi yazdığı maddelerde, ayarla kapatılabilir)
5. Otomatik çıkarılan bilgi önce "öneri" olarak mı dursun, yoksa bugünkü gibi direkt mi yazılsın? (öneri: direkt; dosyada silmek tek hamle)
6. P6 git geçmişi istenir mi?
7. Bölüm 1'deki kapsam sorunu bu plandan bağımsız şimdi mi düzeltilsin?

## 12. Riskler

- **İki kaynak** her zaman ayrışma riski taşır; savunma "dosya kazanır + açılışta uzlaştırma + her yazmada yeniden oku". Testler bunu çökme ve eşzamanlı düzenleme senaryolarıyla zorlamalı.
- **Dream ve otomatik çıkarım** dosyaya sık yazarsa editörü açık kullanıcıyı rahatsız eder → yazmalar 2 sn toplanıp tek seferde yapılır.
- **Gizlilik:** dosya, veritabanından daha kolay okunur/paylaşılır (Obsidian vault'u buluta senkronlanıyor olabilir). Arayüzde dosyanın yeri açıkça gösterilir.

## 13. Uygulama durumu ve plandan sapmalar (2026-12-04)

| Aşama | Durum | Commit |
|---|---|---|
| P0 şema + store API | yapıldı | `1b2e240a` |
| P1 not okuma/yazma, ilk dışa aktarma | yapıldı | `0acf0e61` |
| P2 izleme + üç yönlü senkron | yapıldı | `0acf0e61`, mirror runtime |
| P3 yazıcılar | yapıldı | `fe27b1af` |
| P4 ilişkili projeler (MCP etiketi) | yapıldı; "Memo önersin" kısmı yapılmadı | `445709eb` |
| P4b Obsidian vault, `memo notes`, API | yapıldı | `bc5ee8b7` |
| P5 kaynaklar (`memory_save` kind/url) | yapıldı; sohbet ajanına ayrı "kaynağı kaydet" aracı eklenmedi | `d95a73fc` |
| Proje notları git dışı (karar 1) | yapıldı | `0e512c00` |
| Masaüstü kartı (§9) | yapıldı (klasörler, şimdi senkronla, vault bağla) | `06bd5364` |
| P6 git geçmişi | yapılmadı (varsayılan kapalı karar) | — |

**Sapmalar:**

- **Üç yönlü birleştirme (§4).** Planda "dosya kazanır" vardı; uygularken bunun Memo'nun sildiği bir bilgiyi dosyadan geri dirilteceği görüldü. Son senkron durumu `data/memory/mirror-state.json`'da tutuluyor; her madde bu "base"e karşı notlarla ve veritabanıyla karşılaştırılıyor (git gibi). Kural: kullanıcının değiştirdiği kazanır; Memo'nun sildiği, kullanıcı dokunmadıysa nottan da çıkar.
- **Yazma sırası (§4.3).** Memo'nun yazıcıları (sohbet, otomatik çıkarım, içe aktarma, MCP, Dream) veritabanına yazıp aynayı dürtüyor; ayna yeni satırı notuna aktarıyor (kimliği olmayan satır = Memo'nun yeni yazdığı). Bu, "önce dosya" kadar güvenli: arada çökerse satırın `md_id`'si boş kalır ve sonraki turda yine aktarılır. Masaüstündeki **düzenleme** ise gerçekten önce notu değiştiriyor (`EditEntry`), madde yerini ve kimliğini koruyor.
- **Merkez notlar hafıza değil.** `memo: hub` frontmatter'lı notların liste maddeleri link listesidir, içe alınmaz.
- **Kavram linkleri (§3.3, karar 9).** Memo kendi yazdığı maddelere otomatik `[[kavram]]` linki koymuyor; yalnız ajan adı, tür etiketi ve proje/merkez bağlantıları yazılıyor. Linkleri kullanıcı ya da ajan metne kendisi koyabilir (hash'i değiştirmez).
- **Ajan adı.** MCP kayıtları `agent:<istemci adı>` etiketi taşıyor; notta `(ai: claude-code · tarih)` görünür (istemci kimliği değil).
