# PLAN — Önemli hafıza Markdown'da, sohbet geçmişi RAG'de

Durum: **taslak, onay bekliyor** (2026-12-03). Kod yazılmadı.

## 0. Amaç (tek paragraf)

Memo'nun **önemli** hafızası — kurallar, kararlar, kullanıcının kaydettiği bilgiler, AI'ın çıkardığı notlar, önemli kaynakların özeti — düz bir `.md` dosyasında durur; kullanıcı onu Obsidian'da ya da herhangi bir editörde okur, düzeltir, siler. **Dosya asıl kaynaktır, SQLite onun arama indeksidir.** Dosyadaki değişiklik git benzeri bir fark tespitiyle birkaç saniyede veritabanına geçer ve RAG (vektör + FTS5) yeni metni bulur. **Sohbet geçmişi ve mailler `.md`'ye hiç girmez**, bugünkü gibi yalnız RAG'de kalır. Token kullanımı değişmez.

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

**Yolda bulunan sorun (bu plandan bağımsız, P4'te düzeltilir):** `SaveExplicitMemory` ve `UpdatePinnedFact` `memory.AllProjects` ile yazıyor; yazmada bu **genel havuz** demek. Proje sohbetinden otomatik çıkarılan bir bilgi ("bu projede pnpm") bu yüzden genel hafızaya düşüyor ve başka projelerde de görünüyor.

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

## 3. Dosyalar ve biçim

- Genel hafıza: `data/memory/memory.md`
- Her Memo projesi: `<proje>/.memo/memory.md`
- Hangi projeye ait olduğu dosyanın **yerinden** belli; satırda proje yazmaz.

```markdown
# Memo hafızası — genel
<!-- Memo bu dosyayı okur ve yazar. Satır sonundaki ^m-… kimliktir, silme.
     Yeni satır ekleyebilir, metni değiştirebilir, satırı silebilirsin; birkaç saniyede aramaya yansır. -->

## Kurallar
- Cevaplar Türkçe, kısa ve net olsun ^m-91be04

## Bilgiler
- Editörüm Helix ^m-1c77d2
- Annemle akşam yemekleri genelde Salı ^m-5f0a9e

## AI notları
- (ai · 2026-12-03) Kullanıcı uzun açıklama yerine tablo tercih ediyor ^m-4c2e17
- (ai: claude-code · 2026-12-03) MCP testleri gerçek data/ üzerinde yapılır ^m-0d93aa

## Kaynaklar
- (ai · 2026-12-03) MCP 2026-07-28 spec: roots/sampling/logging kullanımdan kalktı; Go SDK v1.7+ stateless HTTP — https://github.com/modelcontextprotocol/go-sdk/releases ^m-a81f30
```

Kurallar:

- **Bir madde = bir hafıza.** Uzun bir madde girintili alt satırlarla devam edebilir; kimlik son satırın sonunda.
- **Kimlik `^m-` + 6 hex** — Obsidian'ın blok referans biçimi, orada link olarak çalışır. Veritabanında yeni `md_id` sütunu.
- **Bölüm = etiket.** `## Kurallar` ↔ `rule`, `## Bilgiler` ↔ kullanıcı/`imported`, `## AI notları` ↔ `auto-extracted`/`explicit`(Dream)/`mcp:*`, `## Kaynaklar` ↔ `source:url`. Bir maddeyi başka bölüme taşımak etiketini değiştirir.
- **`(ai · tarih)` önekini Memo yazar**; kullanıcı öneki silerse madde "kullanıcının" olur. Kullanıcının kendi yazdığı maddede önek yoktur.
- **Madde olmayan satırlar** (başlık, yorum, boş satır, serbest metin) olduğu gibi korunur ama içe alınmaz. Bilinmeyen bir `## Başlık` altındaki maddeler `## Bilgiler` sayılır.

## 4. Senkron motoru — "git changes" mantığı

Yeni paket: `internal/memory/mdmirror` (`memory.Store` API'sini kullanır; `internal/app` başlatır).

### 4.1 Her kaydın parmak izi

`memories` tablosuna iki sütun: `md_id TEXT` (dosyadaki `^m-…`) ve `md_hash TEXT` (maddenin normalleştirilmiş metni + bölümünün SHA-256'sı). Git'in dosya başına yaptığını madde başına yapar.

### 4.2 Kullanıcı dosyayı düzenleyince

1. **İzleme:** her 2 sn'de dosyaların `mtime+size`'ına bakılır (polling). `fsnotify` yerine bilerek: yeni bağımlılık yok; editörlerin "geçici dosyaya yaz + yeniden adlandır" kaydetmesini, ağ disklerini ve Windows'u aynı şekilde yakalar; izlenen dosya sayısı küçük (1 + proje sayısı).
2. **Değiştiyse** 1,5 sn sessizlik beklenir (editör hâlâ yazıyor olabilir), sonra dosya parse edilir.
3. **Fark** (`md_id` → `md_hash` karşılaştırması):

| Dosyada | Veritabanında | İşlem |
|---|---|---|
| kimliksiz yeni madde | — | `SaveExplicit` + yeni `md_id` üretilip **dosyaya geri yazılır** |
| kimlik var, hash farklı | var | metin/etiket **yerinde** güncellenir, yeniden embedding (~10 ms), FTS ve vec güncellenir; `uuid` aynı kalır |
| kimlik yok oldu | var | `pending_deletion = 1` (geri alınabilir; Dream/purge politikası aynı) |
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

Dream ve pinned consolidation bugün eski kayıtları `pending_deletion` yapıp yenilerini ekliyor. Aynı işlem `mdmirror` üzerinden: dosya kilidi altında eski maddeler çıkar, yeniler `## AI notları`'na `(ai · dream · tarih)` önekiyle eklenir. Kullanıcının elle düzelttiği bir madde (hash'i Memo'nun yazdığından farklı) Dream'e **girmez** — kullanıcının düzeltmesini AI yeniden yazmasın.

## 5. Kenar durumlar

| Durum | Davranış |
|---|---|
| Editör dosyayı açık tutarken Memo madde ekler | Memo okuyup birleştirerek yazar; çoğu editör dosyayı yeniden yükler. Yüklemeyen editör eski hâli kaydederse Memo'nun eklediği madde 4.2'de "silindi" görünür → `pending_deletion`, **geri alınabilir**; masaüstünde "dosyadan silindi" bildirimi. |
| Dosya bozuk / parse edilemeyen satırlar | O satırlar korunur, içe alınmaz; hiçbir kayıt silinmez. Tamamen okunamazsa senkron o dosya için durur, uyarı. |
| Kullanıcı dosyayı tamamen siler | Toplu silme sayılmaz: dosya yoksa 4.4'teki gibi yeniden oluşturulur. Tek tek silmek = maddeyi silmek. |
| Satır sonu CRLF, BOM | Parse eder; yazarken dosyanın mevcut satır sonunu korur. |
| Embedding sunucusu kapalı | Bugünkü `SaveExplicit` gibi vektörsüz yazılır, FTS bulur; sunucu açılınca eksik vektörler tamamlanır. |
| Hafıza kapalı (`memory_enabled: false`) | Dosya izlenmez, yazılmaz; açılınca 4.4. |
| Gizli bilgi (token, şifre) | Dosya düz metin (`data/` zaten öyle). Memo yazarken bilinen token kalıplarını kaydetmez. |

## 6. Projeler, MCP ve kapsam

- `SaveExplicitMemory` / `UpdatePinnedFact` **proje kapsamıyla** yazmalı: proje sohbetinden gelen bilgi `.memo/memory.md`'ye, genel sohbetten gelen `data/memory/memory.md`'ye (bölüm 1'deki sorun).
- MCP `memory_save` zaten doğru kapsamla yazıyor; `all` kapsamının etiketli okuması değişmez (arama hâlâ DB'den).
- MCP'ye opsiyonel `kind` parametresi: `rule | fact | note | source` → doğru bölüme düşer. `source` için `url` zorunlu, özet en fazla ~400 karakter.

## 7. Yedek, senkron, git

- `data/memory/memory.md` `data/` altında → mevcut bulut yedeğine **kendiliğinden** girer. Restore sonrası 4.4 çalışır.
- `.memo/memory.md` proje klasörüyle gider. **Açık karar:** projenin git deposuna girsin mi (takımla paylaşılan kurallar değerli) yoksa `.memo/.gitignore`'a mı eklensin (kişisel notlar sızmasın)? Öneri: varsayılan **gitignore**, ayarla açılabilir.
- **Opsiyonel geçmiş (P6):** `data/memory/` küçük bir git deposu olur, Memo her değişiklikte commit atar → "neyi ne zaman kim değiştirdi" ve geri alma. Varsayılan kapalı.

## 8. Token etkisi

**Değişmez.** Prompt'a dosya hiç girmez; `GetPinnedFactsRanked` soruya göre seçilmiş birkaç maddeyi, RAG en ilgili birkaç parçayı ekler — bugün olduğu gibi. Kaynak özetleri kısa tutulur (~400 karakter), sayfa tam metni asla. Embedding maliyeti yalnız **değişen** maddeler için, madde başına ~10 ms (yerel CPU).

## 9. Arayüz

- Ayarlar › Hafıza: "memory.md'yi aç" ve "klasörde göster" düğmeleri; sabitlenmiş bilgi listesi dosyadan okunur, düzenleme dosyaya yazar (tek kaynak).
- Dosyadan gelen değişiklik için küçük bildirim: "memory.md'de 2 değişiklik alındı".
- Proje ekranında `.memo/memory.md` bağlantısı.

## 10. Aşamalar ve kabul testleri

| Aşama | İş | Kabul |
|---|---|---|
| **P0** | Şema göçü: `md_id`, `md_hash`; `store.UpdateExplicitInPlace` (uuid korunarak metin + vec + FTS günceller) | Göç eski DB'de çalışır; yerinde güncelleme sonrası RAG yeni metni bulur |
| **P1** | `mdmirror` biçim: parse/format (gidiş-dönüş birebir), ilk çalışmada pinned kümeden dosya oluşturma | Parse→format aynı dosyayı üretir (CRLF dahil); 9 mevcut kayıt dosyaya düşer |
| **P2** | Okuma yolu: polling izleyici + fark + uzlaştırma | Uçtan uca: dosyada metin değiştir → ≤5 sn içinde `memory_search` yeni metni döner; satır sil → bulunmaz; kimliksiz satır ekle → kimlik dosyaya yazılır ve aranır |
| **P3** | Yazma yolu: bütün yazıcılar (`SaveExplicitMemory`, otomatik çıkarım, import, UI düzenle/sil, MCP, Dream, consolidation) `mdmirror` üzerinden | Memo bir bilgi eklerken dosya aynı anda düzenlenirse ikisi de kalır; çökme simülasyonu sonrası uzlaştırma tamamlar |
| **P4** | Proje dosyaları + kapsam düzeltmesi (`SaveExplicitMemory` proje kapsamıyla) | Proje sohbetinde çıkarılan bilgi `.memo/memory.md`'ye gider, genel dosyada görünmez |
| **P5** | Kaynaklar: MCP `kind`/`url`, sohbet ajanına "önemli kaynağı kaydet"; UI düğmeleri | `fetch_page` sonrası kaydedilen özet `## Kaynaklar`'da link ile görünür |
| **P6** | Opsiyonel git geçmişi | Açıkken her değişiklik bir commit; kapalıyken `.git` oluşmaz |

Her aşama: `-race` ile `internal/memory`, `internal/app`, `internal/e2e`; Windows için CRLF ve yol testleri; repo kuralına göre gerçek `data/` üzerinde canlı deneme.

## 11. Açık kararlar (onayın gereken)

1. `.memo/memory.md` projenin git'ine girsin mi? (öneri: hayır, ayarla açılır)
2. Dosya başlıkları: Türkçe mi (`## Kurallar`), İngilizce mi, arayüz diline göre mi? (öneri: arayüz dili; parse ikisini de tanır)
3. Dream kullanıcının düzelttiği maddelere hiç dokunmasın mı? (öneri: dokunmasın)
4. AI notları ayrı bölümde mi, yoksa kategorisine göre dağıtılıp `(ai)` önekiyle mi? (öneri: ayrı bölüm — gözden geçirmesi kolay)
5. Otomatik çıkarılan bilgi önce "öneri" olarak mı dursun, yoksa bugünkü gibi direkt mi yazılsın? (öneri: direkt; dosyada silmek tek hamle)
6. P6 git geçmişi istenir mi?
7. Bölüm 1'deki kapsam sorunu bu plandan bağımsız şimdi mi düzeltilsin?

## 12. Riskler

- **İki kaynak** her zaman ayrışma riski taşır; savunma "dosya kazanır + açılışta uzlaştırma + her yazmada yeniden oku". Testler bunu çökme ve eşzamanlı düzenleme senaryolarıyla zorlamalı.
- **Dream ve otomatik çıkarım** dosyaya sık yazarsa editörü açık kullanıcıyı rahatsız eder → yazmalar 2 sn toplanıp tek seferde yapılır.
- **Gizlilik:** dosya, veritabanından daha kolay okunur/paylaşılır (Obsidian vault'u buluta senkronlanıyor olabilir). Arayüzde dosyanın yeri açıkça gösterilir.
