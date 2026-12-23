package replcli

import (
	"os"
	"strings"
)

// t returns the localized template for key in the CLI's active language —
// mirroring the GUI's language choice (frontend/lib/core/l10n.dart's
// MemoLocale, synced backend-side via Identity.UILanguage). Templates keep
// Go's fmt verbs (%s, %v, %d, %q) rather than l10n.dart's ${arg} style,
// since every call site already builds its output with
// fmt.Sprintf/Fprintf/Errorf and there's no reason to duplicate that
// machinery here. A key missing from the active language falls back to the
// other one, then to the raw key itself, so an unfinished translation
// degrades to *something* readable instead of a blank line.
//
// Every tr/en pair below was written to share the same argument order and
// count, even where that reads a little less idiomatically in English —
// Go's %s/%d/%v verbs are positional, and this codebase has no ICU-style
// indexed-verb convention (l10n.dart doesn't either), so reordering
// arguments per language isn't an option without inventing one.
func t(key string) string {
	first, second := en, tr
	if activeLang == "tr" {
		first, second = tr, en
	}
	if v, ok := first[key]; ok {
		return v
	}
	if v, ok := second[key]; ok {
		return v
	}
	return key
}

// activeLang is "tr" or "en", set via SetLanguage once the language is known
// (see ResolveLanguage). English until then, like the app and the backend's
// own App.t: the terminal used to start in Turkish for everybody whose
// backend had no language recorded, which is every install where nobody ever
// touched the app's language switch.
var activeLang = "en"

// SetLanguage sets the CLI's active language for every t() call for the
// rest of the process. Turkish is exactly "tr", anything else is English.
func SetLanguage(lang string) {
	if lang == "tr" {
		activeLang = "tr"
		return
	}
	activeLang = "en"
}

// Pick returns the text in the active language, for the few places outside
// this package's table (memo doctor).
func Pick(turkish, english string) string {
	if activeLang == "tr" {
		return turkish
	}
	return english
}

// langOverride is what `memo --lang` asked for, "" without the flag. It wins
// over the language recorded in Memo, for this process only.
var langOverride string

// SetLanguageOverride applies --lang. It reports whether lang is a language
// Memo speaks; an unknown one changes nothing.
func SetLanguageOverride(lang string) bool {
	code := parseLanguage(lang)
	if code == "" {
		return false
	}
	langOverride = code
	SetLanguage(code)
	return true
}

// ResolveLanguage picks the terminal's language, given the one recorded in
// Memo ("" when nobody chose one yet): --lang, then that choice, then the
// system's language, then English.
func ResolveLanguage(saved string) string {
	for _, candidate := range []string{langOverride, saved, systemLocale()} {
		if code := parseLanguage(candidate); code != "" {
			return code
		}
	}
	return "en"
}

// parseLanguage reads "tr", "en" or a locale such as "tr_TR.UTF-8", and
// returns "" for a language Memo has no texts in.
func parseLanguage(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexAny(s, "_-.@"); i > 0 {
		s = s[:i]
	}
	if s == "tr" || s == "en" {
		return s
	}
	return ""
}

// systemLocale is the computer's language setting: the POSIX variables, first
// one set wins as POSIX has it, then whatever the platform offers besides.
func systemLocale() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return platformLocale()
}

var tr = map[string]string{
	// repl.go
	"chat_create_failed":        "sohbet oluşturulamadı: %w",
	"chat_switch_failed":        "sohbete geçilemedi: %w",
	"history_divider_start":     "── önceki sohbet geçmişi ──",
	"history_divider_end":       "── buradan devam ediyorsun ──",
	"cancelled_stream":          "⨯ iptal edildi",
	"image_saved":               "🖼 görsel kaydedildi: %s",
	"image_private":             "🖼 görsel çizildi ama kaydedilmedi: Memo'da Gizli Mod açık, terminal de görsel gösteremiyor. Dosya olarak istiyorsan Gizli Mod'u kapatıp yeniden iste.",
	"error_prefix":              "Hata: %s",
	"memory_saved":              "✓ hafıza kaydedildi",
	"model_not_loaded_hint":     "yüklü değil — /model ya da /connect",
	"model_loading":             "%s başlatılıyor…",
	"model_starts_with_message": "%s (ilk mesajla başlar)",
	"local_model":               "yerel model",
	"tool_running":              "⚙ %s çalışıyor...",
	"tool_done":                 "✓ %s tamamlandı",
	"tool_error":                "✗ %s hata: %s",
	"tool_denied":               "✗ %s reddedildi",
	"danger_prefix":             "🛑 TEHLİKELİ",
	"permission_ask":            "%s %s bu işlemi yapmak istiyor: %s",
	"args_hidden_chars":         "… (%d karakter daha var, burada gösterilmiyor)",
	"permission_prompt_simple":  "İzin ver mi? [y/n] ",
	"permission_prompt_session": "İzin ver mi? [y = bir kere, a = bu oturum boyunca, n = hayır] ",
	"permission_always_command": "k = bu komuta bu projede hep izin ver (Ayarlar > Ajan İzinleri'nden kaldırılır)",
	"permission_always_tool":    "k = bu araca bu projede hep izin ver (Ayarlar > Ajan İzinleri'nden kaldırılır)",
	"permission_preview_cut":    "[%d satır daha var]",
	"permission_closed":         "Bu soru artık açık değil: süresi doldu ya da başka yerden cevaplandı.",
	"friendly_no_model_error":   "Önce bir model başlatmalısın: /model <isim> ile yerel bir model, ya da /connect ile harici bir sağlayıcı bağla. Yüklü modelleri görmek için /models yaz.",

	// commands.go: the state of a task list
	"taskstatus_idle":                   "başlamadı",
	"taskstatus_planning":               "planlanıyor",
	"taskstatus_executing":              "çalışıyor",
	"taskstatus_running":                "çalışıyor",
	"taskstatus_waiting_limit":          "sağlayıcı limitini bekliyor, kendisi sürdürecek",
	"taskstatus_waiting_user":           "seni bekliyor",
	"taskstatus_paused":                 "duraklatıldı",
	"taskstatus_done":                   "bitti",
	"taskstatus_failed":                 "başarısız",
	"taskstatus_cancelled":              "iptal edildi",
	"taskstatus_awaiting_plan_approval": "plan onayını bekliyor",
	"taskstatus_waiting_escalation":     "bağlantıyı bekliyor",

	// menu.go
	"menu_footer_hint": "↑↓ gezin · Enter seç · Esc iptal",

	// editor.go — slash command hints (labels themselves are literal syntax,
	// never translated)
	"cmd_help_hint":             "komut listesini göster",
	"cmd_models_hint":           "modelleri ve sağlayıcıları listele",
	"cmd_model_hint":            "bir sohbet modeli seç ve başlat",
	"cmd_embedding_hint":        "bir embedding modeli seç ve başlat",
	"cmd_model_download_hint":   "Hugging Face'te model ara ve indir",
	"cmd_connect_hint":          "harici bir API sağlayıcısına bağlan",
	"cmd_disconnect_hint":       "aktif harici/CLI sağlayıcıyı bırak, yerel modele dön",
	"cmd_web_hint":              "web araçlarını bu oturum için aç/kapat/durumunu göster",
	"cmd_gui_hint":              "masaüstü uygulamasını aç",
	"cmd_clear_hint":            "sohbeti temizle, yeni bir sohbet başlat",
	"cmd_session_hint":          "bu projedeki sohbetler arasında geç",
	"cmd_remember_hint":         "bir bilgiyi hafızaya kaydet",
	"cmd_forget_hint":           "hafızadan sil (önce bulduklarını gösterir)",
	"cmd_tasklist_hint":         "görev listelerini yönet (list/create/start/retry/stop/delete/show)",
	"cmd_mail_hint":             "e-posta gelen kutusu, okuma, arama ve senkronizasyon",
	"cmd_twin_hint":             "dijital ikiz durumu, bekleyen onaylar, kişiler, sözler ve günlük",
	"cmd_remote_hint":           "ngrok ile uzak erişim tüneli aç",
	"cmd_update_hint":           "Memo'yu en son sürüme güncelle",
	"cmd_theme_hint":            "arayüz temasını değiştir/seç",
	"cmd_lang_hint":             "Memo'nun dilini değiştir (Türkçe/İngilizce)",
	"cmd_exit_hint":             "çık",
	"status_bar_text":           "/ komutlar  ·  @ dosya  ·  Esc durdur  ·  Ctrl+D çık",
	"auto_permission_status_on": "⏵⏵ otomatik onay açık (kapatmak için Shift+Tab)",
	"live_status_memory_label":  "hafıza",
	"live_status_auto_on":       "⏵⏵ oto-onay açık",
	"live_status_auto_off":      "oto-onay kapalı",
	"live_status_esc_hint":      "esc durdur",
	"menu_title_theme":          "Tema Seç",
	"theme_current_hint":        "(mevcut)",
	"theme_current":             "Mevcut tema: %s (değiştirmek için: /theme, veya /theme default|claude-code)",
	"theme_unknown":             "Bilinmeyen tema: %s (default veya claude-code yaz)",
	"theme_switched":            "✓ Tema değiştirildi: %s",
	"menu_title_lang":           "Dil Seç",
	"lang_current":              "Memo Türkçe konuşuyor. Değiştirmek için: /lang en",
	"lang_unknown":              "Bu dil yok: %s. /lang tr ya da /lang en yaz.",
	"lang_switched":             "✓ Memo artık Türkçe. WhatsApp ve Telegram yanıtları da öyle.",
	"lang_save_failed":          "Dil bu oturumda değişti ama kaydedilemedi: %v",
	"ctrl_c_again_to_exit":      "çıkmak için tekrar Ctrl+C",
	"dropdown_hint_slash":       "↑↓ gezin · Tab tamamla · Enter çalıştır · Esc kapat",
	"dropdown_hint_at":          "↑↓ gezin · Tab/Enter seç · Esc kapat",

	// color.go — welcome panel / tips
	"welcome_back": "Tekrar hoş geldin!",
	"label_model":  "Model:  ",
	"tips_title":   "İpuçları",
	// Shown instead of a memory status row, which was dropped for being
	// untrustworthy — see leftColumn (color.go).
	"memory_off_hint": "Hafıza açık, yalnız kelimeyle arıyor. Anlama göre araması için /embedding yaz",
	// Tip descriptions are kept short on purpose: they render as one
	// truncated row each in the welcome panel's right column (~20 cells
	// after the label), so anything longer just gets cut with "…".
	"tip_help":           "tüm komutları listele",
	"tip_at":             "dosya referansı ver",
	"tip_stop":           "yanıtı durdur",
	"tip_exit":           "çık",
	"tip_models":         "modelleri listele",
	"tip_model":          "sohbet modeli başlat",
	"tip_embedding":      "embedding modeli aç",
	"tip_connect":        "API sağlayıcısı bağla",
	"tip_clear":          "sohbeti temizle",
	"tip_session":        "sohbetler arası geç",
	"tip_tasklist":       "görev listeleri",
	"tip_remote":         "uzaktan erişim aç",
	"tip_gui":            "masaüstü uygulaması",
	"tip_model_download": "yeni model indir",
	"tip_update":         "son sürüme güncelle",
	"tip_tab":            "komutu tamamla",
	"tip_history":        "geçmiş mesajlar",
	"tip_clear_screen":   "ekranı temizle",
	"tip_delete_word":    "son kelimeyi sil",
	"tip_permission":     "izin cevabı ver",

	// spinner.go
	"spinner_thinking": "düşünüyor...",

	// commands.go
	"unknown_command":                "Bilinmeyen komut: %s (yardım için /help yaz)",
	"menu_title_commands":            "Komutlar ve skiller",
	"connect_usage":                  "Kullanım: /connect <base_url> <api_key> <model>",
	"connect_ask_url":                "API adresi (ör. https://api.openai.com/v1): ",
	"connect_ask_key":                "API anahtarı (gizli; yerel sunucuda boş bırak): ",
	"connect_ask_model":              "Model adı: ",
	"remote_status_failed":           "Uzak erişim durumu alınamadı: %v",
	"ngrok_already_running":          "✓ ngrok zaten çalışıyor: %s",
	"ngrok_token_needed":             "ngrok authtoken gerekiyor (dashboard.ngrok.com hesabından alabilirsin).",
	"ngrok_token_prompt":             "ngrok authtoken: ",
	"cancelled_dot":                  "İptal edildi.",
	"backend_port_unknown":           "Backend portu belirlenemedi.",
	"ngrok_starting":                 "ngrok tüneli başlatılıyor...",
	"update_confirm_prompt":          "Bu komutu çalıştırıp güncellemek istiyor musun? [y/n] ",
	"update_by_system":               "Memo sistemle birlikte güncellenir.",
	"update_running":                 "Güncelleme çalışıyor, bu biraz sürebilir...",
	"update_failed":                  "Güncelleme başarısız oldu: %v",
	"update_done":                    "✓ Güncelleme tamamlandı — devam etmek için memo'yu yeniden başlat.",
	"update_available":               "yeni sürüm mevcut: v%s — güncellemek için /update yaz",
	"start_failed":                   "Başlatılamadı: %v",
	"remote_access_open":             "✓ Uzak erişim açık: %s",
	"ngrok_error":                    "ngrok hatası: %s",
	"ngrok_started_link_pending":     "ngrok başlatıldı ama link henüz hazır değil — birkaç saniye sonra /remote yazarak tekrar kontrol edebilirsin.",
	"remote_exposure_warning":        "⚠ Bu linke sahip olan herkes Memo'nun tüm API'sine (sohbet, ajan, hafıza, WhatsApp dahil) erişebilir — sadece güvendiğin yerlerde paylaş.",
	"chat_cleared":                   "✓ Sohbet geçmişi temizlendi, yeni bir sohbet başladı.",
	"chats_list_failed":              "Sohbetler listelenemedi: %v",
	"no_saved_chats":                 "Kayıtlı sohbet yok.",
	"new_chat_entry":                 "+ Yeni sohbet",
	"menu_title_pick_chat":           "Sohbet seç",
	"invalid_chat_number":            "Geçersiz sohbet numarası: %d",
	"chat_query_not_found":           "%q ile eşleşen bir sohbet bulunamadı (/session list ile listele)",
	"local_models_title":             "Yerel modeller:",
	"models_list_failed":             "  Modeller listelenemedi: %v",
	"models_list_failed_plain":       "Modeller listelenemedi: %v",
	"models_list_failed_lower":       "modeller listelenemedi: %w",
	"no_local_models":                "  Hiç yerel model bulunamadı.",
	"api_providers_title":            "API sağlayıcılar:",
	"providers_list_failed":          "  Sağlayıcılar listelenemedi: %v",
	"no_providers_configured":        "  Hiç sağlayıcı yapılandırılmamış. /connect ile ekleyebilirsin.",
	"provider_inactive":              "[pasif]",
	"provider_active":                "[aktif]",
	"model_usage":                    "Kullanım: /model <isim>",
	"no_embedding_model":             "Hiç embedding modeli bulunamadı.",
	"no_kind_model_found":            "Hiç %s modeli bulunamadı. /model-download ile indirebilirsin.",
	"menu_title_pick_chat_model":     "Bir sohbet modeli seç",
	"menu_title_pick_provider_model": "%s için bir model seç",
	"current_marker":                 "şu an",
	"provider_model_switched":        "Model değiştirildi: %s (%s)",
	"provider_model_switch_failed":   "Model değiştirilemedi: %v",
	"menu_title_pick_embed_model":    "Bir embedding modeli seç",
	"starting_model":                 "%s %s başlatılıyor, bu biraz sürebilir (Esc ile beklemeyi bırakabilirsin)...\n",
	"wait_cancelled":                 "⨯ beklemeyi bıraktın — model arka planda yüklenmeye devam ediyor olabilir, /models ile kontrol et.",
	"model_started":                  "✓ %s başlatıldı.",
	"model_no_tools_warning":         "⚠ Bu model tool-calling (araç kullanımı) desteklemiyor görünüyor — agent modundaki dosya/komut/arama araçları düzgün çalışmayabilir.",
	"connect_failed":                 "Bağlanılamadı: %v",
	"provider_activate_failed":       "Sağlayıcı aktif edilemedi: %v",
	"connected_to":                   "✓ %s adresine bağlanıldı (model: %s).",
	"disconnect_already_none":        "Zaten aktif bir harici sağlayıcı yok.",
	"disconnect_failed":              "Sağlayıcı bırakılamadı: %v",
	"disconnected_from":              "✓ %s bırakıldı, yerel modele dönüldü.",
	"cmd_skill_hint":                 "skilleri listele; bu oturum için aç/kapat",
	"skill_none":                     "Yüklü skill yok.",
	"skill_list_header":              "Skiller (✓ = bu oturumda aktif; yalnız bu sohbet için geçerli):",
	"skill_usage":                    "Kullanım: /skill [on|off <isim>]",
	"skill_not_found":                "Skill bulunamadı: %s",
	"skill_turned_on":                "✓ %s bu oturum için açıldı.",
	"skill_turned_off":               "✓ %s bu oturum için kapatıldı.",
	"skill_failed":                   "Skill değiştirilemedi: %v",
	"skill_state_on":                 "✓ aktif (bu oturum)",
	"skill_state_off":                "kapalı",
	"web_usage":                      "Kullanım: /web on|off",
	"web_status_failed":              "Web arama durumu alınamadı: %v",
	"web_status_on":                  "Web araçları (bu oturum): açık.",
	"web_status_off":                 "Web araçları (bu oturum): kapalı.",
	"web_toggle_failed":              "Web arama değiştirilemedi: %v",
	"web_turned_on":                  "✓ Web araçları bu oturum için açıldı.",
	"web_turned_off":                 "✓ Web araçları bu oturum için kapatıldı.",
	"exe_path_not_found":             "Çalıştırılabilir dosya yolu bulunamadı: %v",
	"gui_not_found":                  "GUI bulunamadı (%s) — bu kurulum GUI içermiyor olabilir.",
	"gui_start_failed":               "GUI başlatılamadı: %v",
	"gui_started":                    "✓ GUI başlatıldı (arka planda çalışıyor).",
	"download_guide":                 "Modeli kabuktan indirebilirsin:\n  memo model search <ad>\n  memo model files <depo>\n  memo model download <depo> <dosya>\nYa da tarayıcıda Modeller sayfasından: %s",
	"download_search_prompt":         "Hangi model aransın? ",
	"download_nothing_found":         "%q için model bulunamadı.",
	"menu_title_pick_repo":           "Depo seç",
	"menu_title_pick_file":           "Dosya seç (küçük dosya: daha hızlı, biraz daha az doğru)",
	"download_no_files":              "%s içinde indirilebilir model dosyası yok.",
	"download_more_files":            "%d dosya daha var, hepsi için: memo model files %s",
	"download_started":               "İndiriliyor. Beklemeyi bırakmak için Esc.",
	"download_keep_prompt":           "İndirme arka planda sürsün mü? [y = evet, n = iptal et ve sil] ",
	"download_goes_on":               "İndirme Memo açık kaldıkça sürer. Bitince /model ile başlatabilirsin.",
	"download_cancelled":             "İndirme iptal edildi.",
	"download_failed":                "İndirilemedi: %s",
	"download_done":                  "✓ İndirildi: %s",
	"download_start_prompt":          "Şimdi başlatılsın mı? [y/n] ",
	"download_not_there":             "İndirme durdu ama %s model klasöründe yok. Bir kez daha dene.",
	"model_query_not_found":          "%q ile eşleşen bir %s modeli bulunamadı (/models ile listele)",
	"kind_chat":                      "sohbet",
	"kind_embedding":                 "embedding",
	"kind_word_chat_model":           "modeli",
	"kind_word_embedding_model":      "embedding modeli",
	"tasklist_create_usage":          "Kullanım: /tasklist create \"başlık\" \"madde 1\" \"madde 2\" ...",
	"tasklist_ask_title":             "Listenin başlığı: ",
	"tasklist_ask_items":             "Her satıra bir görev yaz; boş satır bitirir.",
	"tasklist_not_found":             "%s diye bir liste yok. Numaralar için: /tasklist list",
	"tasklist_ambiguous":             "%s birden çok listeye uyuyor. Biraz daha uzun yaz:",
	"tasklist_created":               "%d maddelik \"%s\" listesi oluşturuldu (ID: %s)",
	"tasklist_show_usage":            "Kullanım: /tasklist show <id>",
	"tasklist_summary_line":          "%s — %s (%d madde)\n",
	"tasklist_note_suffix":           " — %s",
	"tasklist_rounds_suffix":         " (%d tur)",
	"tasklist_start_usage":           "Kullanım: /tasklist start <id>",
	"tasklist_started":               "Görev listesi başlatıldı. Duraklatmak için /tasklist stop ",
	"tasklist_retry_usage":           "Kullanım: /tasklist retry <id>",
	"tasklist_retried":               "Bitmeyen maddeler yeniden deneniyor.",
	"tasklist_stop_usage":            "Kullanım: /tasklist stop <id>",
	"tasklist_stopped":               "Görev listesi durduruldu.",
	"tasklist_delete_usage":          "Kullanım: /tasklist delete <id>",
	"tasklist_deleted":               "Görev listesi silindi.",
	"tasklist_usage_general":         "Kullanılabilir: /tasklist list|create|show|start|retry|stop|delete",
	"tasklist_none_yet":              "Henüz görev listesi yok. Oluşturmak için: /tasklist create \"başlık\" \"madde 1\" \"madde 2\"",
	"tasklist_lists_title":           "Görev Listeleri",
	"tasklist_lists_header":          "%s (%d liste)\n",
	"tasklist_interactive_footer":    "\nKomutlar: /tasklist list | create <başlık> <maddeler> | show <id> | start <id> | retry <id> | stop <id> | delete <id>",
	"mail_no_accounts":               "Bağlı e-posta hesabı yok.",
	"mail_accounts_header":           "E-posta Hesapları:",
	"mail_stats_line":                "  İzleyici: %d işlendi · %d bülten atlandı · %d hafızaya kaydedildi · %d güvenlik için engellendi",
	"mail_inbox_empty":               "Gelen kutusu boş.",
	"mail_inbox_header":              "\nGelen Kutusu — %s (toplam %d):",
	"mail_usage_footer":              "Komutlar: /mail [inbox | use <no|adres> | read <sıra_no> | search <sorgu> | sync]",
	"mail_use_usage":                 "Hesap değiştirmek için: /mail use <numara|adres>",
	"mail_using":                     "✓ /mail artık bu hesabı gösteriyor: %s",
	"mail_account_not_found":         "%s diye bir hesap yok. Numaralar için: /mail",
	"mail_read_usage":                "Kullanım: /mail read <sıra_no>",
	"mail_subject_label":             "Konu:",
	"mail_from_label":                "Kimden:",
	"mail_attachments_label":         "Ekler",
	"mail_search_usage":              "Kullanım: /mail search <sorgu>",
	"mail_search_empty":              "Eşleşen e-posta bulunamadı.",
	"mail_synced":                    "✓ E-posta senkronize edildi (%d işlendi).",
	"twin_state_on":                  "açık",
	"twin_state_off":                 "kapalı",
	"twin_header":                    "Dijital İkiz:",
	"twin_mode_label":                "varsayılan mod",
	"twin_counts_line":               "  %d kişi · %d bekleyen onay · %d açık söz/beklenen · %d günlük kaydı",
	"twin_pending_header":            "Bekleyen Onaylar:",
	"twin_usage_footer":              "Komutlar: /twin [status | contacts | commitments | audit | approve <kod> | cancel <kod> | on | off | mode <draft_only|full_auto|manual>]",
	"twin_no_contacts":               "Henüz kayıtlı kişi yok.",
	"twin_no_commitments":            "Açık söz veya beklenen yanıt yok.",
	"twin_no_audit":                  "Henüz ikiz günlüğü kaydı yok.",
	"twin_approve_usage":             "Kullanım: /twin approve <id_veya_kod>",
	"twin_action_approved":           "✓ İşlem onaylandı: %s",
	"twin_cancel_usage":              "Kullanım: /twin cancel <id_veya_kod>",
	"twin_action_cancelled":          "✓ İşlem iptal edildi: %s",
	"twin_turned_on":                 "✓ Dijital ikiz açıldı.",
	"twin_turned_off":                "✓ Dijital ikiz kapatıldı.",
	"twin_mode_usage":                "Kullanım: /twin mode <draft_only|full_auto|manual>",
	"twin_mode_changed":              "✓ Dijital ikiz varsayılan modu değiştirildi: %s",
	"generic_error":                  "Hata: %v",
	"session_hint_with_project":      "%s · %d mesaj · %s",
	"session_hint_plain":             "%s · %d mesaj",
	"help_text": `Kullanılabilir komutlar:
  /help                                   bu yardım metnini gösterir
  /models                                 yüklü modelleri ve sağlayıcıları listeler
  /model [isim]                           bir sohbet modeli başlatır (isim boşsa listeden seçtirir)
  /embedding [isim]                       embedding modelini başlatır (isim boşsa ilk bulunanı kullanır)
  /model-download [ad]                    Hugging Face'te model arar ve indirir
  /connect [<base_url> <api_key> <model>] harici bir API sağlayıcısına bağlanır (boşsa tek tek sorar)
  /disconnect                             aktif harici/CLI sağlayıcıyı bırakır, yerel modele döner
  /web [on|off]                           web araçlarını bu oturum için açar/kapatır (varsayılan: açık)
  /skill [on|off <isim>]                  skilleri listeler; bu oturum (sohbet) için açar/kapatır
  /gui                                    masaüstü uygulamasını açar
  /clear                                  sohbet geçmişini temizler, yeni bir sohbet başlatır
  /session [isim|numara|new|list]         bu projedeki sohbetler arasında geçiş yapar
  /remember <bilgi>                       bir bilgiyi bu projenin hafızasına kaydeder
  /forget <kelime>                        hafızada arar; silmek için /forget! <kelime>, geri almak için /unforget
  /tasklist list                          tüm görev listelerini listeler; <id> yerine sıra numarası da olur
  /tasklist create ["başlık" "madde" ...] yeni görev listesi oluşturur (boşsa tek tek sorar)
  /tasklist show <id>                     liste detaylarını gösterir
  /tasklist start <id>                    görev listesini başlatır (otomatik çalışma)
  /tasklist retry <id>                    bitmeyen maddeleri yeniden dener
  /tasklist stop <id>                     çalışan listeyi durdurur
  /tasklist delete <id>                   görev listesini siler
  /mail [inbox|use|read|search|sync]      e-posta gelen kutusunu, mesajları ve aramayı yönetir; use hesap değiştirir
  /twin [status|contacts|commitments|...] dijital ikiz durumunu, onayları ve günlüğü yönetir
  /remote                                 ngrok ile uzak erişim tüneli açar ve linkini gösterir
  /update                                 Memo'yu en son sürüme günceller
  /lang [tr|en]                           Memo'nun dilini değiştirir
  /theme [default|claude-code]            arayüz temasını değiştirir (boşsa seçtirir; varsayılan: default)
  /exit                                   çıkar
`,
}

var en = map[string]string{
	// repl.go
	"chat_create_failed":        "could not create chat: %w",
	"chat_switch_failed":        "could not switch chat: %w",
	"history_divider_start":     "── previous conversation ──",
	"history_divider_end":       "── continuing from here ──",
	"cancelled_stream":          "⨯ cancelled",
	"image_saved":               "🖼 image saved: %s",
	"image_private":             "🖼 an image was drawn but not saved: Incognito is on in Memo, and a terminal cannot show it. If you want it as a file, turn Incognito off and ask again.",
	"error_prefix":              "Error: %s",
	"memory_saved":              "✓ memory saved",
	"model_not_loaded_hint":     "not loaded — /model or /connect",
	"model_loading":             "Starting %s…",
	"model_starts_with_message": "%s (starts with your first message)",
	"local_model":               "local model",
	"tool_running":              "⚙ running %s...",
	"tool_done":                 "✓ %s done",
	"tool_error":                "✗ %s error: %s",
	"tool_denied":               "✗ %s denied",
	"danger_prefix":             "🛑 DANGEROUS",
	"permission_ask":            "%s %s wants to do this: %s",
	"args_hidden_chars":         "… (%d more characters, not shown here)",
	"permission_prompt_simple":  "Allow? [y/n] ",
	"permission_prompt_session": "Allow? [y = once, a = for this session, n = no] ",
	"permission_always_command": "k = always allow this command in this project (remove it in Settings > Agent Permissions)",
	"permission_always_tool":    "k = always allow this tool in this project (remove it in Settings > Agent Permissions)",
	"permission_preview_cut":    "[%d more lines]",
	"permission_closed":         "This question is no longer open: its time ran out or it was answered elsewhere.",
	"friendly_no_model_error":   "You need to start a model first: /model <name> for a local model, or /connect for an external provider. Type /models to see what's installed.",

	// commands.go: the state of a task list
	"taskstatus_idle":                   "not started",
	"taskstatus_planning":               "planning",
	"taskstatus_executing":              "working",
	"taskstatus_running":                "working",
	"taskstatus_waiting_limit":          "waiting for the provider, goes on by itself",
	"taskstatus_waiting_user":           "waiting for you",
	"taskstatus_paused":                 "paused",
	"taskstatus_done":                   "finished",
	"taskstatus_failed":                 "failed",
	"taskstatus_cancelled":              "cancelled",
	"taskstatus_awaiting_plan_approval": "waiting for your approval of the plan",
	"taskstatus_waiting_escalation":     "waiting for a connection",

	// menu.go
	"menu_footer_hint": "↑↓ navigate · Enter select · Esc cancel",

	// editor.go
	"cmd_help_hint":             "list every command",
	"cmd_models_hint":           "list installed models and providers",
	"cmd_model_hint":            "pick and start a chat model",
	"cmd_embedding_hint":        "pick and start an embedding model",
	"cmd_model_download_hint":   "find and download a model from Hugging Face",
	"cmd_connect_hint":          "connect to an external API provider",
	"cmd_disconnect_hint":       "drop the active external/CLI provider, go back to the local model",
	"cmd_web_hint":              "turn web tools on/off for this session, or show the state",
	"cmd_gui_hint":              "open the desktop app",
	"cmd_clear_hint":            "clear the chat, start a new one",
	"cmd_session_hint":          "switch between this project's chats",
	"cmd_remember_hint":         "save a fact to memory",
	"cmd_forget_hint":           "delete from memory (shows what it found first)",
	"cmd_tasklist_hint":         "manage task lists (list/create/start/retry/stop/delete/show)",
	"cmd_mail_hint":             "email inbox, reading, search, and sync",
	"cmd_twin_hint":             "digital twin status, pending approvals, contacts, commitments, and log",
	"cmd_remote_hint":           "open a remote-access tunnel via ngrok",
	"cmd_update_hint":           "update Memo to the latest release",
	"cmd_theme_hint":            "switch/pick the interface theme",
	"cmd_lang_hint":             "change Memo's language (Turkish/English)",
	"cmd_exit_hint":             "exit",
	"status_bar_text":           "/ commands  ·  @ file  ·  Esc stop  ·  Ctrl+D quit",
	"auto_permission_status_on": "⏵⏵ auto-accept on (Shift+Tab to turn off)",
	"live_status_memory_label":  "memory",
	"live_status_auto_on":       "⏵⏵ auto-approve on",
	"live_status_auto_off":      "auto-approve off",
	"live_status_esc_hint":      "esc to stop",
	"menu_title_theme":          "Choose Theme",
	"theme_current_hint":        "(current)",
	"theme_current":             "Current theme: %s (to change: /theme, or /theme default|claude-code)",
	"theme_unknown":             "Unknown theme: %s (use default or claude-code)",
	"theme_switched":            "✓ Theme switched: %s",
	"menu_title_lang":           "Pick a language",
	"lang_current":              "Memo speaks English. To change it: /lang tr",
	"lang_unknown":              "No such language: %s. Type /lang tr or /lang en.",
	"lang_switched":             "✓ Memo now speaks English, in its WhatsApp and Telegram replies too.",
	"lang_save_failed":          "The language changed for this session but could not be saved: %v",
	"ctrl_c_again_to_exit":      "press Ctrl+C again to exit",
	"dropdown_hint_slash":       "↑↓ navigate · Tab complete · Enter run · Esc close",
	"dropdown_hint_at":          "↑↓ navigate · Tab/Enter select · Esc close",

	// color.go
	"welcome_back":    "Welcome back!",
	"label_model":     "Model:  ",
	"tips_title":      "Tips",
	"memory_off_hint": "Memory is on, but by keyword only. Type /embedding to search by meaning too",
	// Kept short for the same reason as the Turkish set above — one
	// truncated row each in the welcome panel's right column.
	"tip_help":           "list every command",
	"tip_at":             "reference a file",
	"tip_stop":           "stop the reply",
	"tip_exit":           "quit",
	"tip_models":         "list models",
	"tip_model":          "start a chat model",
	"tip_embedding":      "start the embedder",
	"tip_connect":        "connect a provider",
	"tip_clear":          "clear the chat",
	"tip_session":        "switch chats",
	"tip_tasklist":       "task lists",
	"tip_remote":         "open remote access",
	"tip_gui":            "open the desktop app",
	"tip_model_download": "download a model",
	"tip_update":         "update to the latest",
	"tip_tab":            "complete the command",
	"tip_history":        "previous messages",
	"tip_clear_screen":   "clear the screen",
	"tip_delete_word":    "delete the last word",
	"tip_permission":     "answer once/session/no",

	// spinner.go
	"spinner_thinking": "thinking...",

	// commands.go
	"unknown_command":                "Unknown command: %s (type /help for help)",
	"menu_title_commands":            "Commands and skills",
	"connect_usage":                  "Usage: /connect <base_url> <api_key> <model>",
	"connect_ask_url":                "API address (e.g. https://api.openai.com/v1): ",
	"connect_ask_key":                "API key (hidden; leave empty for a local server): ",
	"connect_ask_model":              "Model name: ",
	"remote_status_failed":           "Could not get remote access status: %v",
	"ngrok_already_running":          "✓ ngrok already running: %s",
	"ngrok_token_needed":             "An ngrok authtoken is needed (get one from your dashboard.ngrok.com account).",
	"ngrok_token_prompt":             "ngrok authtoken: ",
	"cancelled_dot":                  "Cancelled.",
	"backend_port_unknown":           "Could not determine the backend port.",
	"ngrok_starting":                 "Starting ngrok tunnel...",
	"update_confirm_prompt":          "Run this command and update now? [y/n] ",
	"update_by_system":               "Memo is updated together with the system.",
	"update_running":                 "Updating, this can take a while...",
	"update_failed":                  "Update failed: %v",
	"update_done":                    "✓ Update complete — restart memo to continue.",
	"update_available":               "new version available: v%s — run /update to install it",
	"start_failed":                   "Could not start: %v",
	"remote_access_open":             "✓ Remote access open: %s",
	"ngrok_error":                    "ngrok error: %s",
	"ngrok_started_link_pending":     "ngrok started but the link isn't ready yet — type /remote again in a few seconds to check.",
	"remote_exposure_warning":        "⚠ Anyone with this link can reach Memo's entire API (chat, agent, memory, WhatsApp included) — only share it somewhere you trust.",
	"chat_cleared":                   "✓ Chat history cleared, a new chat has started.",
	"chats_list_failed":              "Could not list chats: %v",
	"no_saved_chats":                 "No saved chats.",
	"new_chat_entry":                 "+ New chat",
	"menu_title_pick_chat":           "Pick a chat",
	"invalid_chat_number":            "Invalid chat number: %d",
	"chat_query_not_found":           "No chat matching %q found (list with /session list)",
	"local_models_title":             "Local models:",
	"models_list_failed":             "  Could not list models: %v",
	"models_list_failed_plain":       "Could not list models: %v",
	"models_list_failed_lower":       "could not list models: %w",
	"no_local_models":                "  No local models found.",
	"api_providers_title":            "API providers:",
	"providers_list_failed":          "  Could not list providers: %v",
	"no_providers_configured":        "  No providers configured. Add one with /connect.",
	"provider_inactive":              "[inactive]",
	"provider_active":                "[active]",
	"model_usage":                    "Usage: /model <name>",
	"no_embedding_model":             "No embedding model found.",
	"no_kind_model_found":            "No %s model found. Download one with /model-download.",
	"menu_title_pick_chat_model":     "Pick a chat model",
	"menu_title_pick_provider_model": "Pick a model for %s",
	"current_marker":                 "current",
	"provider_model_switched":        "Model switched: %s (%s)",
	"provider_model_switch_failed":   "Could not switch model: %v",
	"menu_title_pick_embed_model":    "Pick an embedding model",
	"starting_model":                 "Starting %s %s, this can take a while (Esc stops waiting)...\n",
	"wait_cancelled":                 "⨯ you stopped waiting — the model may still be loading in the background, check with /models.",
	"model_started":                  "✓ %s started.",
	"model_no_tools_warning":         "⚠ This model doesn't appear to support tool-calling — agent mode's file/command/search tools may not work correctly.",
	"connect_failed":                 "Could not connect: %v",
	"provider_activate_failed":       "Could not activate provider: %v",
	"disconnect_already_none":        "No external provider is currently active.",
	"disconnect_failed":              "Could not disconnect provider: %v",
	"disconnected_from":              "✓ Disconnected %s, back to the local model.",
	"cmd_skill_hint":                 "list skills; turn them on/off for this session",
	"skill_none":                     "No skills installed.",
	"skill_list_header":              "Skills (✓ = active in this session; applies to this chat only):",
	"skill_usage":                    "Usage: /skill [on|off <name>]",
	"skill_not_found":                "Skill not found: %s",
	"skill_turned_on":                "✓ %s turned on for this session.",
	"skill_turned_off":               "✓ %s turned off for this session.",
	"skill_failed":                   "Could not change the skill: %v",
	"skill_state_on":                 "✓ active (this session)",
	"skill_state_off":                "off",
	"web_usage":                      "Usage: /web on|off",
	"web_status_failed":              "Could not get web search status: %v",
	"web_status_on":                  "Web tools (this session): on.",
	"web_status_off":                 "Web tools (this session): off.",
	"web_toggle_failed":              "Could not change web search: %v",
	"web_turned_on":                  "✓ Web tools turned on for this session.",
	"web_turned_off":                 "✓ Web tools turned off for this session.",
	"connected_to":                   "✓ Connected to %s (model: %s).",
	"exe_path_not_found":             "Could not find the executable path: %v",
	"gui_not_found":                  "GUI not found (%s) — this install may not include the GUI.",
	"gui_start_failed":               "Could not start the GUI: %v",
	"gui_started":                    "✓ GUI started (running in the background).",
	"download_guide":                 "You can download a model from the shell:\n  memo model search <name>\n  memo model files <repo>\n  memo model download <repo> <file>\nOr in a browser, on the Models page: %s",
	"download_search_prompt":         "Which model are you looking for? ",
	"download_nothing_found":         "No model found for %q.",
	"menu_title_pick_repo":           "Pick a repository",
	"menu_title_pick_file":           "Pick a file (smaller: faster, a little less accurate)",
	"download_no_files":              "%s has no model file to download.",
	"download_more_files":            "%d more files, all of them with: memo model files %s",
	"download_started":               "Downloading. Esc stops waiting.",
	"download_keep_prompt":           "Keep downloading in the background? [y = yes, n = cancel and delete] ",
	"download_goes_on":               "The download goes on as long as Memo runs. Start the model with /model when it is there.",
	"download_cancelled":             "Download cancelled.",
	"download_failed":                "Download failed: %s",
	"download_done":                  "✓ Downloaded: %s",
	"download_start_prompt":          "Start it now? [y/n] ",
	"download_not_there":             "The download ended but %s is not in the models folder. Please try again.",
	"model_query_not_found":          "%q didn't match any %s model (list with /models)",
	"kind_chat":                      "chat",
	"kind_embedding":                 "embedding",
	"kind_word_chat_model":           "model",
	"kind_word_embedding_model":      "embedding model",
	"tasklist_create_usage":          "Usage: /tasklist create \"title\" \"item 1\" \"item 2\" ...",
	"tasklist_ask_title":             "Title of the list: ",
	"tasklist_ask_items":             "Type one task per line; an empty line ends the list.",
	"tasklist_not_found":             "There is no list %s. For the numbers: /tasklist list",
	"tasklist_ambiguous":             "%s fits more than one list. Type a little more of it:",
	"tasklist_created":               "Created a %d-item list \"%s\" (ID: %s)",
	"tasklist_show_usage":            "Usage: /tasklist show <id>",
	"tasklist_summary_line":          "%s — %s (%d items)\n",
	"tasklist_note_suffix":           " — %s",
	"tasklist_rounds_suffix":         " (%d rounds)",
	"tasklist_start_usage":           "Usage: /tasklist start <id>",
	"tasklist_started":               "Task list started. Pause it with /tasklist stop ",
	"tasklist_retry_usage":           "Usage: /tasklist retry <id>",
	"tasklist_retried":               "Trying the unfinished items again.",
	"tasklist_stop_usage":            "Usage: /tasklist stop <id>",
	"tasklist_stopped":               "Task list stopped.",
	"tasklist_delete_usage":          "Usage: /tasklist delete <id>",
	"tasklist_deleted":               "Task list deleted.",
	"tasklist_usage_general":         "Available: /tasklist list|create|show|start|retry|stop|delete",
	"tasklist_none_yet":              "No task lists yet. Create one with: /tasklist create \"title\" \"item 1\" \"item 2\"",
	"tasklist_lists_title":           "Task Lists",
	"tasklist_lists_header":          "%s (%d lists)\n",
	"tasklist_interactive_footer":    "\nCommands: /tasklist list | create <title> <items> | show <id> | start <id> | retry <id> | stop <id> | delete <id>",
	"mail_no_accounts":               "No connected email accounts.",
	"mail_accounts_header":           "Email Accounts:",
	"mail_stats_line":                "  Watcher: %d processed · %d newsletters skipped · %d saved to memory · %d blocked for security",
	"mail_inbox_empty":               "Inbox is empty.",
	"mail_inbox_header":              "\nInbox — %s (%d total):",
	"mail_usage_footer":              "Commands: /mail [inbox | use <number|address> | read <seq_num> | search <query> | sync]",
	"mail_use_usage":                 "To switch the account: /mail use <number|address>",
	"mail_using":                     "✓ /mail now shows this account: %s",
	"mail_account_not_found":         "There is no account %s. For the numbers: /mail",
	"mail_read_usage":                "Usage: /mail read <seq_num>",
	"mail_subject_label":             "Subject:",
	"mail_from_label":                "From:",
	"mail_attachments_label":         "Attachments",
	"mail_search_usage":              "Usage: /mail search <query>",
	"mail_search_empty":              "No matching emails found.",
	"mail_synced":                    "✓ Email synced (%d processed).",
	"twin_state_on":                  "on",
	"twin_state_off":                 "off",
	"twin_header":                    "Digital Twin:",
	"twin_mode_label":                "default mode",
	"twin_counts_line":               "  %d contacts · %d pending approvals · %d open commitments · %d audit entries",
	"twin_pending_header":            "Pending Approvals:",
	"twin_usage_footer":              "Commands: /twin [status | contacts | commitments | audit | approve <code> | cancel <code> | on | off | mode <draft_only|full_auto|manual>]",
	"twin_no_contacts":               "No contacts recorded yet.",
	"twin_no_commitments":            "No open commitments or awaited replies.",
	"twin_no_audit":                  "No twin audit log entries yet.",
	"twin_approve_usage":             "Usage: /twin approve <id_or_code>",
	"twin_action_approved":           "✓ Action approved: %s",
	"twin_cancel_usage":              "Usage: /twin cancel <id_or_code>",
	"twin_action_cancelled":          "✓ Action cancelled: %s",
	"twin_turned_on":                 "✓ Digital twin turned on.",
	"twin_turned_off":                "✓ Digital twin turned off.",
	"twin_mode_usage":                "Usage: /twin mode <draft_only|full_auto|manual>",
	"twin_mode_changed":              "✓ Digital twin default mode changed: %s",
	"generic_error":                  "Error: %v",
	"session_hint_with_project":      "%s · %d messages · %s",
	"session_hint_plain":             "%s · %d messages",
	"help_text": `Available commands:
  /help                                   shows this help text
  /models                                 lists installed models and providers
  /model [name]                           starts a chat model (prompts you to pick one if no name given)
  /embedding [name]                       starts the embedding model (uses the first one found if no name given)
  /model-download [name]                  finds a model on Hugging Face and downloads it
  /connect [<base_url> <api_key> <model>] connects to an external API provider (asks when empty)
  /disconnect                             drops the active external/CLI provider, back to the local model
  /web [on|off]                           turns web tools on/off for this session (default: on)
  /skill [on|off <name>]                  lists skills; turns one on/off for this session (chat)
  /gui                                    opens the desktop app
  /clear                                  clears the chat history, starts a new chat
  /session [name|number|new|list]         switches between this project's chats
  /remember <fact>                        saves a fact to this project's memory
  /forget <word>                          searches memory; /forget! <word> deletes, /unforget undoes it
  /tasklist list                          lists every task list; its number works in place of <id>
  /tasklist create ["title" "item" ...]   creates a new task list (asks when empty)
  /tasklist show <id>                     shows a list's details
  /tasklist start <id>                    starts a task list (runs automatically)
  /tasklist retry <id>                    tries the unfinished items again
  /tasklist stop <id>                     stops a running list
  /tasklist delete <id>                   deletes a task list
  /mail [inbox|use|read|search|sync]      manages email inbox, messages, and search; use switches the account
  /twin [status|contacts|commitments|...] manages digital twin status, approvals, and audit log
  /remote                                 opens a remote-access tunnel via ngrok and shows its link
  /update                                 updates Memo to the latest release
  /lang [tr|en]                           changes the language Memo speaks
  /theme [default|claude-code]            switches the interface theme (prompts you to pick one if empty; default: default)
  /exit                                   exits
`,
}
