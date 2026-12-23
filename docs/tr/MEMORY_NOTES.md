# Hafıza notları — Memo'nun önemli hafızası Markdown'da

*English: [docs/MEMORY_NOTES.md](../MEMORY_NOTES.md)*

Memo iki tür hafıza tutar:

| | Nerede | Sen düzenler misin |
|---|---|---|
| **Önemli hafıza**: kurallar, kararlar, kaydettiğin bilgiler, AI notları, kaynaklar | **Markdown notları** (bu sayfa) + arama indeksi | evet, herhangi bir editörde ya da Obsidian'da |
| **Sohbet geçmişi ve mailler**: binlerce konuşma parçası | yalnız arama indeksi (`data/memory/memory.db`) | hayır (Ayarlar › Hafıza › Geçmiş'te listelenir) |

Önemli hafızanın asıl kaynağı notlardır. Veritabanı onun arama indeksidir: yerel embedding modeliyle anlamsal arama, yanında kelime araması. Bir notta yaptığın değişiklik birkaç saniyede aramaya yansır. Token kullanımı değişmez. Memo bir notu bütünüyle prompt'a koymaz; her mesajda yine soruyla ilgili birkaç madde gider.

## Notlar nerede

| Havuz | Klasör |
|---|---|
| Genel hafıza | `data/memory/notes/` (kurulu Memo'da `~/.memo/data/memory/notes/`) |
| Her Memo projesi (`.memo/` kurulu klasör) | `<proje>/.memo/memory/` |

Bir hafızanın hangi projeye ait olduğunu bulunduğu klasör belirler. Klasörleri `memo notes` komutu ve Ayarlar › Hafıza › Bilgiler gösterir.

Projenin notları projenin git deposuna girmez. Memo `.memo/memory/` klasörünü ilk oluşturduğunda `.memo/.gitignore`'a `memory/` satırını ekler. Notları commit'lemek istersen o satırı sil; Memo geri eklemez.

## Birbirine bağlı notlar

Her klasörde bir **merkez not** vardır. Adı projenin adıdır (`memo.md`); genel havuzda `Hafıza.md`. Merkez not klasördeki bütün notlara bağlanır; proje merkezi ayrıca genel hafızaya bağlanır. Memo her tür için bir nota yazar; o türden ilk hafıza geldiğinde açılır. Genel havuzun notlarının adları kısadır; projeninkiler proje adını taşır, böylece aynı Obsidian kasasında çakışmazlar:

```
data/memory/notes/
  Hafıza.md                      ← merkez
  Kurallar.md
  Bilgiler.md
  AI notları.md
~/work/memo/.memo/memory/
  memo.md                        ← merkez, [[Hafıza]]'ya bağlı
  memo - Kurallar.md
  memo - Kararlar.md
  memo - Kaynaklar.md
  memo - MCP.md                  ← senin açtığın not
```

Klasöre istediğin kadar not ekleyebilirsin; Memo içindeki her `.md`'yi okur ve yenilerini merkez nota bağlar. Yalnız **en üst düzeydeki liste maddeleri** hafızadır. Başlıklar, paragraflar, görseller ve frontmatter senin notundur; Memo onları içe almaz ve yeniden yazmaz.

```markdown
---
üst: "[[memo]]"
---
# MCP sunucusu
Dış ajanlar Memo'yu MCP ile kullanır. Ayrıntı: docs/MCP.md

- MCP araçları gruplara ayrılır, gönderme varsayılan olarak hiç açık değil #karar ^m-2b91c0
- Güvenlik ayarları MCP'den hiçbir zaman değiştirilemez #kural ^m-7ad4e3
- (ai: claude-code · 2026-12-03) [[Codex]] MCP roots göndermiyor; çalışma klasörünü köprü bildirir ^m-c03f11
```

- **`^m-…` maddenin kimliğidir**, silme. Kimliksiz eklediğin satıra kimliği Memo yazar.
- **Tür:** `#kural`, `#karar`, `#kaynak` (İngilizce `#rule`, `#decision`, `#source` de olur) ya da maddenin durduğu not (`Kurallar`, `memo - Kurallar`). Gerisi "bilgi"dir.
- **`(ai · tarih)`** Memo'nun ya da bir ajanın yazdığını gösterir; `(ai: claude-code · …)` ajanın adını verir. Öneki silersen madde senin olur.
- **Linkler ve etiketler süstür.** `[[Codex]]` ile `Codex` aynı metin sayılır; link eklemek hiçbir şeyi yeniden indekslemez.

Not adları Memo'nun arayüz diline, arayüz henüz bir dil yazmadıysa sistem diline göre yazılır (İngilizcede `Rules`, `memo - Rules`, `#rule`). Okurken iki dil de tanınır. Eski usulle (`Genel hafıza · Kurallar`, `memo · Kurallar`) ya da öteki dilde adlandırılmış notlar bir sonraki eşitlemede yeniden adlandırılır, linkler ve başlıklar da; hafızalar kimliklerini korur.

### İlişkili projeler

İki projeyi merkez notun frontmatter'ında bağla:

```markdown
---
memo: hub
ilişkili: ["[[memo]]"]
---
# shop
```

Obsidian grafiğinde iki proje arasında bir kenar görünür. Hafıza kapsamı `all` olan MCP istemcileri bağlı projeyi **"Related project — NOT the current project"** diye etiketler ve önce onu arar. Bağlanmamış, benzeyen bir proje "Another project" olarak kalır; böylece birbirine çok benzeyen iki proje karışmaz ([MCP.md](MCP.md)).

## Ne olunca ne olur

| Sen ya da Memo… | Sonuç |
|---|---|
| bir maddenin metnini değiştirirsin | hafıza yerinde güncellenir (aynı kimlik), yeniden indekslenir |
| liste maddesi eklersin | yeni hafıza; Memo kimliğini satıra yazar |
| liste maddesini silersin | hafıza silinir; Ayarlar › Hafıza › Son Silinenler 30 gün boyunca geri getirebilir |
| maddeyi aynı klasörde başka nota taşırsın | yeniden indeksleme yok; yalnız notu değişir |
| maddeyi başka projenin klasörüne taşırsın | artık o projenin hafızasıdır |
| bir notu tamamen silersin | içindeki maddeler silinir, 30 gün geri getirilebilir |
| bütün klasörü silersin | toplu silme sayılmaz; Memo notları yeniden yazar |
| Memo bir bilgi kaydeder (sohbette "hatırla", otomatik çıkarım, bir MCP ajanı) | bir saniye içinde türünün notunda görünür |
| Memo bir bilgiyi siler (Ayarlar, Dream) | nottan çıkar |
| Memo'nun az önce sildiği bir bilgiyi düzenlersin | senin düzenlemen kazanır; bilgi geri gelir |
| Ayarlar › Hafıza'da bir bilgiyi düzenlersin | notundaki satır yerinde değişir |

Arka planda git'in yaptığı gibi üç yönlü bir birleştirme çalışır. Son senkronun durumu `data/memory/mirror-state.json`'da durur; her madde orada notlarla (senin değişikliklerin) ve veritabanıyla (Memo'nun değişiklikleri) karşılaştırılır. Klasörlere 2 saniyede bir bakılır; değişiklik 1,5 sn durulunca senkron çalışır. Dakikada bir de tam tur yapılır; Dream gibi arka plan işleri bununla yakalanır. Memo'nun hafızası kapalıyken hiçbir şey çalışmaz.

## Obsidian

Memo'ya bir vault göster: Ayarlar › Hafıza › Bilgiler › *Obsidian'a bağla*, ya da

```bash
memo notes vault ~/Documents/VaultUm
```

Her klasör vault içinde `Memo hafızası/<havuz>` olarak görünür. Bunlar kopya değil bağlantıdır (symlink'e izin olmayan Windows'ta junction). Tekrar çalıştırmak zararsızdır; aynı adda var olan bir klasöre dokunulmaz.

## CLI

```bash
memo notes              # notlar nerede
memo notes sync         # şimdi senkronla
memo notes vault <dir>  # Obsidian vault'unda göster
```

API (yalnız bu makine, yönetici): `GET /api/memory/notes`, `POST /api/memory/notes/sync`, `POST /api/memory/notes/vault {"vault": "/tam/yol"}`.

## Sınırlar

- Notlarda yalnız önemli hafıza (Memo'nun sabitlenmiş kümesi) var; sohbet ve mail hafızası yalnız aramada.
- Klasörü silinmiş ya da kaydı kaldırılmış bir projenin hafızası notlara yansıtılmaz; veritabanında durur.
- Değişen dosyayı yeniden yüklemeyen bir editör, Memo'nun az önce eklediği satırın üstüne eski hâli kaydedebilir. Satır o zaman "silindi" görünür; geri alınabilir ve sonraki senkronda görünür.
- Notlar diskte düz metindir, `data/`'nın geri kalanı gibi. Obsidian vault'unun nereye senkronlandığına dikkat et.

Tasarım ve kararlar: [plans/PLAN_memory_markdown.md](../plans/PLAN_memory_markdown.md).
