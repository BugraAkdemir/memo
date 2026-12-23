package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/config"
	"memo/internal/taskloop"
)

func TestRunCheckCommand(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("world"), 0o644)

	if ok, detail := a.runCheckCommand(context.Background(), dir, "test -f hello.txt", "", 0); !ok {
		t.Fatalf("expected pass, got %s", detail)
	}
	if ok, _ := a.runCheckCommand(context.Background(), dir, "test -f nope.txt", "", 0); ok {
		t.Fatal("expected fail for a missing file")
	}
	if ok, _ := a.runCheckCommand(context.Background(), dir, "cat hello.txt", "world", 0); !ok {
		t.Fatal("expected pass when output contains the expected substring")
	}
	if ok, _ := a.runCheckCommand(context.Background(), dir, "cat hello.txt", "absent-string", 0); ok {
		t.Fatal("expected fail when output lacks the expected substring")
	}
}

func TestRunCheckGrep(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\nfunc Foo() {}\n"), 0o644)

	if ok, detail := a.runCheckGrep(context.Background(), dir, "func Foo", ""); !ok {
		t.Fatalf("expected present pass, got %s", detail)
	}
	if ok, _ := a.runCheckGrep(context.Background(), dir, "func Bar", ""); ok {
		t.Fatal("expected fail when pattern is absent")
	}
	if ok, _ := a.runCheckGrep(context.Background(), dir, "func Bar", "absent"); !ok {
		t.Fatal("expected pass when an absent pattern is expected absent")
	}
	if ok, _ := a.runCheckGrep(context.Background(), dir, "func Foo", "absent"); ok {
		t.Fatal("expected fail when a present pattern is expected absent")
	}
}

// The one who is to check the work cannot be used: that is no "looks fine".
func TestAcceptanceCheck_UnusableVerifierDoesNotPass(t *testing.T) {
	a, sm := taskProvidersApp(t)
	tl, _ := listFromTaskMd(t, a, sm, "# doğrulayıcı: old\n\n- [ ] a\n")
	step := taskloop.PlanStep{ID: "S1", AcceptanceChecks: []taskloop.AcceptanceCheck{{Kind: "fuzzy", Spec: "a private rule"}}}
	ok, _, err := a.acceptancecheck(context.Background(), tl.ID, step)
	var gone *taskloop.ProviderUnusableError
	if ok || !errors.As(err, &gone) {
		t.Errorf("check = %v, %v; want the reason that ends the list", ok, err)
	}
	if _, err := a.compactPlanState(context.Background(), tl.ID, "a private state"); !errors.As(err, &gone) {
		t.Errorf("shortening the state = %v, want the reason", err)
	}
}

// A step that stays unfinished says in the person's language which check it did not
// pass, and the model that checks is asked for its reason in that language.
func TestAcceptanceCheck_SaysWhatIsMissing(t *testing.T) {
	reqs := &capturedRequests{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reqs.add(string(body))
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"approved\": false, \"feedback\": \"\"}"}}]}`)
	}))
	defer srv.Close()
	a, sm := taskProvidersApp(t)
	home, _ := a.providerConfigByName("home")
	home.BaseURL = srv.URL
	if err := a.providerCfgMgr.Set(home); err != nil {
		t.Fatal(err)
	}
	tl, _ := listFromTaskMd(t, a, sm, "# doğrulayıcı: home\n\n- [ ] a\n")
	if err := os.WriteFile(filepath.Join(a.taskListProjectPath(tl.ID), "a.txt"), []byte("old name"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		check  taskloop.AcceptanceCheck
		en, tr string
	}{
		{taskloop.AcceptanceCheck{Kind: "command", Spec: "echo hi; exit 3"},
			"the command \"echo hi; exit 3\" failed: exit status 3\nhi", "\"echo hi; exit 3\" komutu hata verdi: exit status 3\nhi"},
		{taskloop.AcceptanceCheck{Kind: "command", Spec: "echo hi", Expect: "ok"},
			`the output of the command "echo hi" does not contain "ok"`, `"echo hi" komutunun çıktısında "ok" yok`},
		{taskloop.AcceptanceCheck{Kind: "grep", Spec: "new name"},
			`"new name" was not found in the project`, `"new name" projede bulunamadı`},
		{taskloop.AcceptanceCheck{Kind: "grep", Spec: "old name", Expect: "absent"},
			`"old name" is still in the project`, `"old name" projede hâlâ var`},
		{taskloop.AcceptanceCheck{Kind: "fuzzy", Spec: "it has a test"},
			"this was not met: it has a test", "şu koşul sağlanmadı: it has a test"},
	} {
		for lang, want := range map[string]string{"en": tc.en, "tr": tc.tr} {
			a.cfg.Identity.UILanguage = lang
			ok, reason, err := a.acceptancecheck(context.Background(), tl.ID, taskloop.PlanStep{ID: "S1", AcceptanceChecks: []taskloop.AcceptanceCheck{tc.check}})
			if ok || err != nil || strings.TrimSpace(reason) != want {
				t.Errorf("%s: %v, %q, %v; want %q", lang, ok, reason, err, want)
			}
		}
	}
	if !reqs.containsAny("İngilizce yaz") || !reqs.containsAny("Türkçe yaz") {
		t.Errorf("the model that checks is not told the person's language:\n%s", reqs)
	}
}
