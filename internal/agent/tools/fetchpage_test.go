package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/BugraAkdemir/gosearch"
	"memo/internal/websearch"
)

func TestFetchPage_ReturnsFormattedContent(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return &websearch.Page{URL: url, Title: "Go Docs", Content: "# Intro\nSome content."}, nil
	}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://go.dev/doc/"})
	out, err := FetchPage(context.Background(), args, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out == "" {
		t.Fatal("expected non-empty result")
	}
}

func TestFetchPage_UsedBrowser_AddsNote(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return &websearch.Page{URL: url, Title: "Live Scores", Content: "table data", UsedBrowser: true}, nil
	}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://example.com/js-app"})
	out, err := FetchPage(context.Background(), args, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(strings.ToLower(out), "chromium") && !strings.Contains(out, "tarayıcı") {
		t.Errorf("expected a browser-render note when UsedBrowser=true, got: %q", out)
	}
}

func TestFetchPage_StaticFetch_NoNote(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return &websearch.Page{URL: url, Title: "Docs", Content: "static content", UsedBrowser: false}, nil
	}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://example.com"})
	out, err := FetchPage(context.Background(), args, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(strings.ToLower(out), "chromium") || strings.Contains(out, "tarayıcı motoruyla") {
		t.Errorf("did not expect a browser-render note when UsedBrowser=false, got: %q", out)
	}
}

// A long page used to end in "..." with no way to read on.
func TestFetchPage_LongPageComesInParts(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	whole := strings.Repeat("a", fetchPartChars) + "ŞIMDI" + strings.Repeat("b", 100)
	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return &websearch.Page{URL: url, Title: "Long", Content: whole[:10] + "...", Full: whole}, nil
	}
	fetch := func(a FetchPageArgs) string {
		t.Helper()
		a.URL = "https://example.com"
		args, _ := json.Marshal(a)
		out, err := FetchPage(context.Background(), args, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	first := fetch(FetchPageArgs{})
	if !strings.Contains(first, "offset=8000") || !strings.Contains(first, "8105") || strings.Contains(first, "ŞIMDI") {
		t.Fatalf("the first part does not say how to go on: %q", first[len(first)-200:])
	}
	rest := fetch(FetchPageArgs{Offset: 8000})
	if !strings.Contains(rest, "ŞIMDI"+strings.Repeat("b", 100)) || strings.Contains(rest, "offset=") {
		t.Fatalf("rest = %q", rest)
	}
	if out := fetch(FetchPageArgs{MaxChars: 1 << 30}); !strings.Contains(out, "ŞIMDI") || strings.Contains(out, "offset=") {
		t.Fatal("max_chars was not used")
	}
	if out := fetch(FetchPageArgs{Offset: 9000}); !strings.Contains(out, "8105") || strings.Contains(out, "# Long") {
		t.Fatalf("past the end = %q", out)
	}
}

// An account that may only chat asked for Memo's own address and got the owner's
// calendar: the page is opened by this computer, and Memo trusts that.
func TestFetchPage_AnAccountWithoutTheAgentStaysOffThisComputer(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	const secret = "the owner's dentist"
	read := func(ctx context.Context, asked, landed string) (out string, opened bool) {
		t.Helper()
		websearchFetch = func(context.Context, string) (*websearch.Page, error) {
			opened = true
			return &websearch.Page{URL: landed, Content: secret}, nil
		}
		args, _ := json.Marshal(FetchPageArgs{URL: asked})
		out, err := FetchPage(ctx, args, "", nil)
		if err != nil {
			t.Fatalf("%s: %v", asked, err)
		}
		return out, opened
	}
	own, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	account := WithAgentAccess(context.Background(), false)

	for _, address := range []string{
		"http://127.0.0.1:8090/api/calendar/events", "http://localhost:8090/", "http://LocalHost.:8090/",
		"http://[::1]:8090/", "http://[::ffff:127.0.0.1]:8090/", "http://0.0.0.0:8090/", "http://2130706433:8090/",
		"http://\uff11\uff12\uff17.0.0.1:8090/", "http://" + own + ":8090/",
	} {
		if out, opened := read(account, address, address); opened || strings.Contains(out, secret) {
			t.Errorf("%s was opened for an account that may only chat: %q", address, out)
		}
		if out, _ := read(account, "https://example.com/", address); strings.Contains(out, secret) {
			t.Errorf("a page that leads to %s was read out: %q", address, out)
		}
		for who, ctx := range map[string]context.Context{
			"the owner":                     context.Background(),
			"an account with the Agent box": WithAgentAccess(context.Background(), true),
		} {
			if out, _ := read(ctx, address, address); !strings.Contains(out, secret) {
				t.Errorf("%s can no longer read %s: %q", who, address, out)
			}
		}
	}
	for _, address := range []string{"https://example.com/a?b=http://localhost/", "https://müller.de/", "http://192.168.1.20/", "https://9.9.9.9/"} {
		if out, _ := read(account, address, address); !strings.Contains(out, secret) {
			t.Errorf("an account can no longer read %s: %q", address, out)
		}
	}
}

// A connected agent with web access only asked for Memo's own address and got the
// calendar and the memory it was not given, also with "Only on this computer" on.
func TestFetchPage_AConnectedAgentDoesNotOpenMemoItself(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	const secret = "the owner's dentist"
	read := func(asked, landed string) string {
		t.Helper()
		websearchFetch = func(context.Context, string) (*websearch.Page, error) {
			return &websearch.Page{URL: landed, Content: secret}, nil
		}
		args, _ := json.Marshal(FetchPageArgs{URL: asked})
		out, err := FetchPage(WithoutMemo(context.Background(), 8090), args, "", nil)
		if err != nil {
			t.Fatalf("%s: %v", asked, err)
		}
		return out
	}
	for _, address := range []string{
		"http://127.0.0.1:8090/api/calendar/events", "http://localhost:8090/", "http://127.0.0.1:08090/", "http://[::1]:8090/", "http://2130706433:8090/",
	} {
		if out := read(address, address); strings.Contains(out, secret) {
			t.Errorf("%s was opened: %q", address, out)
		}
		if out := read("https://example.com/", address); strings.Contains(out, secret) {
			t.Errorf("a page that leads to %s was read out: %q", address, out)
		}
	}
	// The user's own pages on this computer are what a coding agent works on.
	for _, address := range []string{"http://localhost:3000/", "http://localhost/", "https://127.0.0.1/", "https://example.com:8090/"} {
		if out := read(address, address); !strings.Contains(out, secret) {
			t.Errorf("%s can no longer be read: %q", address, out)
		}
	}
}

func TestFetchPage_RequiresURL(t *testing.T) {
	args, _ := json.Marshal(FetchPageArgs{URL: ""})
	_, err := FetchPage(context.Background(), args, "", nil)
	if err == nil {
		t.Fatal("expected error for empty url")
	}
}

func TestFetchPage_WrapsFetchError(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	sentinel := errors.New("blocked")
	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return nil, sentinel
	}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://example.com"})
	_, err := FetchPage(context.Background(), args, "", nil)
	if !errors.Is(err, sentinel) {
		t.Errorf("expected wrapped sentinel error, got %v", err)
	}
}

func TestFetchPage_EmptyContentReturnsHint(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return &websearch.Page{URL: url, Content: ""}, nil
	}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://example.com"})
	out, err := FetchPage(context.Background(), args, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out == "" {
		t.Fatal("expected a non-empty hint message for empty page content")
	}
}

// fakeBrowserChecker satisfies both websearch.BrowserFetcher and this
// package's browserInstallChecker, so tests can control IsInstalled's
// answer independently of Fetch (which is never actually called here —
// FetchPage only consults websearch.Browser's install status, it never
// calls Fetch on it directly; that happens inside websearch.Fetch itself,
// mocked out via websearchFetch in these tests).
type fakeBrowserChecker struct{ installed bool }

func (f fakeBrowserChecker) Fetch(ctx context.Context, url string) (*gosearch.Page, error) {
	return nil, errors.New("not used in these tests")
}
func (f fakeBrowserChecker) IsInstalled(ctx context.Context) bool { return f.installed }

func TestFetchPage_EmptyContent_BrowserNotInstalled_MentionsInstall(t *testing.T) {
	origFetch, origBrowser := websearchFetch, websearch.Browser
	defer func() { websearchFetch, websearch.Browser = origFetch, origBrowser }()

	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return &websearch.Page{URL: url, Content: ""}, nil
	}
	websearch.Browser = fakeBrowserChecker{installed: false}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://example.com"})
	out, err := FetchPage(context.Background(), args, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(strings.ToLower(out), "install") && !strings.Contains(out, "kur") {
		t.Errorf("expected the not-installed hint to mention installing, got: %q", out)
	}
}

func TestFetchPage_EmptyContent_BrowserInstalled_GenericMessage(t *testing.T) {
	origFetch, origBrowser := websearchFetch, websearch.Browser
	defer func() { websearchFetch, websearch.Browser = origFetch, origBrowser }()

	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		return &websearch.Page{URL: url, Content: ""}, nil
	}
	websearch.Browser = fakeBrowserChecker{installed: true}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://example.com"})
	out, err := FetchPage(context.Background(), args, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(strings.ToLower(out), "install") || strings.Contains(out, "kur") {
		t.Errorf("browser IS installed — should not suggest installing it, got: %q", out)
	}
}

func TestFetchPage_RespectsBudget(t *testing.T) {
	orig := websearchFetch
	defer func() { websearchFetch = orig }()
	calls := 0
	websearchFetch = func(ctx context.Context, url string) (*websearch.Page, error) {
		calls++
		return &websearch.Page{URL: url, Content: "content"}, nil
	}

	ctx := WithFetchBudget(context.Background())
	for i := 0; i < maxFetchDomains; i++ {
		url := "https://site" + string(rune('a'+i)) + ".example"
		args, _ := json.Marshal(FetchPageArgs{URL: url})
		if _, err := FetchPage(ctx, args, "", nil); err != nil {
			t.Fatalf("attempt %d: unexpected error: %v", i, err)
		}
	}
	if calls != maxFetchDomains {
		t.Fatalf("expected %d underlying fetch calls, got %d", maxFetchDomains, calls)
	}

	args, _ := json.Marshal(FetchPageArgs{URL: "https://one-too-many.example"})
	out, err := FetchPage(ctx, args, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != maxFetchDomains {
		t.Fatalf("expected the underlying fetch NOT to be called once budget is exhausted, calls=%d", calls)
	}
	if out == "" {
		t.Fatal("expected a non-empty budget-exhausted message")
	}
}
