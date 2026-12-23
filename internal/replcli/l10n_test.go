package replcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// These tests name the *testing.T parameter "tt", not the Go-idiomatic "t":
// this package's own l10n helper is a function named t(key string) string,
// and a parameter named t would shadow it for the whole test body, turning
// every t("key") call into a compile error ("cannot call non-function t").

func TestT_SetLanguageTr_SwitchesToTurkish(tt *testing.T) {
	SetLanguage("tr")
	if got := t("welcome_back"); got != tr["welcome_back"] {
		tt.Errorf("t(welcome_back) = %q, want the Turkish value %q", got, tr["welcome_back"])
	}
}

func TestT_SetLanguageEn_SwitchesActiveLanguage(tt *testing.T) {
	SetLanguage("en")
	defer SetLanguage("tr")
	if got := t("welcome_back"); got != en["welcome_back"] {
		tt.Errorf("after SetLanguage(en), t(welcome_back) = %q, want %q", got, en["welcome_back"])
	}
}

// Turkish only for exactly "tr", like App.t in the backend. "" is what a
// backend reports when nobody chose a language.
func TestSetLanguage_AnythingOtherThanTrIsEnglish(tt *testing.T) {
	defer SetLanguage("tr")
	for _, lang := range []string{"", "fr", "en"} {
		SetLanguage("tr")
		SetLanguage(lang)
		if got := t("welcome_back"); got != en["welcome_back"] {
			tt.Errorf("SetLanguage(%q): t(welcome_back) = %q, want the English text", lang, got)
		}
	}
}

func TestResolveLanguage_FlagThenChoiceThenSystemThenEnglish(tt *testing.T) {
	defer func() { langOverride = ""; SetLanguage("tr") }()
	cases := []struct {
		name, flag, saved, locale, want string
	}{
		{"the flag wins", "en", "tr", "tr_TR.UTF-8", "en"},
		{"the language chosen in Memo", "", "tr", "en_US.UTF-8", "tr"},
		{"chosen English on a Turkish system", "", "en", "tr_TR.UTF-8", "en"},
		{"nothing chosen, Turkish system", "", "", "tr_TR.UTF-8", "tr"},
		{"nothing chosen, English system", "", "", "en_US.UTF-8", "en"},
		{"a system language Memo does not speak", "", "", "de_DE.UTF-8", "en"},
		{"a bare server", "", "", "C.UTF-8", "en"},
	}
	for _, c := range cases {
		langOverride = ""
		tt.Setenv("LC_ALL", c.locale)
		if c.flag != "" && !SetLanguageOverride(c.flag) {
			tt.Fatalf("%s: SetLanguageOverride(%q) refused", c.name, c.flag)
		}
		if got := ResolveLanguage(c.saved); got != c.want {
			tt.Errorf("%s: ResolveLanguage(%q) = %q, want %q", c.name, c.saved, got, c.want)
		}
	}
	if SetLanguageOverride("de") {
		tt.Error("--lang de must be refused, not silently ignored")
	}
}

// Someone who installed Memo from the English README and never opened the
// desktop app got a Turkish prompt and Turkish permission questions.
func TestRun_SpeaksTheSystemLanguageWhenNoneWasChosen(tt *testing.T) {
	defer SetLanguage("tr")
	tt.Setenv("LC_ALL", "en_US.UTF-8")
	got := runWelcomeOnce(tt, false)
	if !strings.Contains(got, en["memory_off_hint"]) {
		tt.Errorf("welcome is not in English:\n%s", got)
	}
}

func TestCmdLang_ChangesTheTerminalAndMemo(tt *testing.T) {
	defer SetLanguage("tr")
	var saved []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/system-prompt/ui-language", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		saved = append(saved, r.Method+" "+body["language"])
		_ = json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var out bytes.Buffer
	s := &session{client: NewClient(srv.URL), ctx: context.Background(), out: &out}
	s.handleCommand("/lang en")
	if len(saved) != 1 || saved[0] != "PUT en" {
		tt.Errorf("requests = %v, want one PUT en", saved)
	}
	if !strings.Contains(out.String(), en["lang_switched"]) {
		tt.Errorf("the answer is not in the new language: %q", out.String())
	}

	s.handleCommand("/lang de")
	if len(saved) != 1 || activeLang != "en" {
		tt.Errorf("an unknown language must change nothing: requests %v, language %q", saved, activeLang)
	}
}

func TestT_UnknownKeyFallsBackToRawKey(tt *testing.T) {
	if got := t("this_key_does_not_exist"); got != "this_key_does_not_exist" {
		tt.Errorf("t(unknown) = %q, want the raw key back", got)
	}
}

func TestL10nMaps_TrAndEnHaveTheSameKeySet(tt *testing.T) {
	// Guards against the actual failure mode of hand-maintaining two large
	// parallel maps: a typo'd or forgotten key silently degrades that one
	// string to Turkish (or the raw key) under "en" instead of failing
	// anything visibly.
	for k := range tr {
		if _, ok := en[k]; !ok {
			tt.Errorf("key %q exists in tr but not en", k)
		}
	}
	for k := range en {
		if _, ok := tr[k]; !ok {
			tt.Errorf("key %q exists in en but not tr", k)
		}
	}
}

var fmtVerbPattern = regexp.MustCompile(`%[a-zA-Z]|%%`)

func TestL10nMaps_FormatVerbsMatchBetweenLanguages(tt *testing.T) {
	// Every t()-returned template is fed straight into fmt.Sprintf/Fprintf/
	// Errorf by its call site with a fixed argument list (same call site,
	// same args, regardless of language) — so a tr/en pair whose verb
	// sequences differ (wrong count, wrong type, or %% miscounted) would
	// panic or silently misformat only under "en", the language nobody was
	// looking at while writing the call site.
	for k, trVal := range tr {
		enVal, ok := en[k]
		if !ok {
			continue // already reported by TestL10nMaps_TrAndEnHaveTheSameKeySet
		}
		trVerbs := fmtVerbPattern.FindAllString(trVal, -1)
		enVerbs := fmtVerbPattern.FindAllString(enVal, -1)
		if len(trVerbs) != len(enVerbs) {
			tt.Errorf("key %q: tr has %d format verbs %v, en has %d %v", k, len(trVerbs), trVerbs, len(enVerbs), enVerbs)
			continue
		}
		for i := range trVerbs {
			if trVerbs[i] != enVerbs[i] {
				tt.Errorf("key %q: verb #%d differs — tr has %q, en has %q (%v vs %v)", k, i, trVerbs[i], enVerbs[i], trVerbs, enVerbs)
			}
		}
	}
}

func TestT_EnMissingKeyFallsBackToTurkish(tt *testing.T) {
	// A key present only in tr (an unfinished translation) must still
	// resolve to *something* readable under "en", not the raw key —
	// mirrors l10n.dart's own fallback order.
	const key = "l10n_test_tr_only_key"
	tr[key] = "sadece türkçe"
	defer delete(tr, key)

	SetLanguage("en")
	defer SetLanguage("tr")
	if got := t(key); got != "sadece türkçe" {
		tt.Errorf("t(%s) under en = %q, want the Turkish fallback %q", key, got, "sadece türkçe")
	}
}
