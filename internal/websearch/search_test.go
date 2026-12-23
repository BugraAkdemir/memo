package websearch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/BugraAkdemir/gosearch"
	"memo/internal/logx"
)

func TestSearch_MapsResultsAndUsesDuckDuckGoOnly(t *testing.T) {
	orig := gosearchSearch
	defer func() { gosearchSearch = orig }()

	var gotEngine gosearch.Engine
	var gotOptCount int
	gosearchSearch = func(ctx context.Context, query string, engine gosearch.Engine, opts ...gosearch.Option) ([]gosearch.Result, error) {
		gotEngine = engine
		gotOptCount = len(opts)
		return []gosearch.Result{
			{Title: "t1", URL: "u1", Snippet: "s1", Date: "2026-08-24"},
		}, nil
	}

	results, err := Search(context.Background(), "query", 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Result{Title: "t1", URL: "u1", Snippet: "s1"}
	if len(results) != 1 || results[0] != want {
		t.Errorf("unexpected mapped result: %+v, want [%+v]", results, want)
	}
	if gotEngine != gosearch.DuckDuckGo {
		t.Errorf("expected DuckDuckGo as the (sole) engine, got %v", gotEngine)
	}
	// Only WithMaxResults, deliberately no WithFallback — see Search's doc
	// comment: Bing proved actively misleading rather than erroring cleanly,
	// so no fallback engine is configured at all.
	if gotOptCount != 1 {
		t.Errorf("expected exactly 1 option (WithMaxResults, no fallback), got %d", gotOptCount)
	}
}

func TestSearch_DefaultMaxResults(t *testing.T) {
	orig := gosearchSearch
	defer func() { gosearchSearch = orig }()

	called := false
	gosearchSearch = func(ctx context.Context, query string, engine gosearch.Engine, opts ...gosearch.Option) ([]gosearch.Result, error) {
		called = true
		return nil, nil
	}

	if _, err := Search(context.Background(), "query", 0); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called {
		t.Fatal("gosearchSearch was not called")
	}
}

func TestSearch_WrapsError(t *testing.T) {
	orig := gosearchSearch
	defer func() { gosearchSearch = orig }()

	sentinel := errors.New("boom")
	gosearchSearch = func(ctx context.Context, query string, engine gosearch.Engine, opts ...gosearch.Option) ([]gosearch.Result, error) {
		return nil, sentinel
	}

	_, err := Search(context.Background(), "query", 5)
	if !errors.Is(err, sentinel) {
		t.Errorf("expected wrapped sentinel error, got %v", err)
	}
}

// The query is the person's question in other words. It was logged with every
// result, and a failed request quoted the whole address with the query in it.
func TestLog_HoldsNoSearchAndNoPage(t *testing.T) {
	origSearch, origFetch, origBrowser := gosearchSearch, gosearchFetch, browserFallbackFetch
	defer func() { gosearchSearch, gosearchFetch, browserFallbackFetch = origSearch, origFetch, origBrowser }()
	var log bytes.Buffer
	logx.SetOutput(&log)
	defer logx.SetOutput(os.Stderr)
	ctx := context.Background()
	const page = "https://zebrafish.example/a?q=zebrafish"
	cause := errors.New("timeout")

	gosearchSearch = func(context.Context, string, gosearch.Engine, ...gosearch.Option) ([]gosearch.Result, error) {
		return []gosearch.Result{{Title: "zebrafish", URL: page, Snippet: "zebrafish"}}, nil
	}
	if results, err := Search(ctx, "zebrafish symptoms", 3); err != nil || len(results) != 1 {
		t.Fatalf("Search = %v, %v", results, err)
	}
	gosearchSearch = func(context.Context, string, gosearch.Engine, ...gosearch.Option) ([]gosearch.Result, error) {
		return nil, fmt.Errorf(`httpclient: get "https://html.example/html/?q=zebrafish+symptoms": %w`, cause)
	}
	_, searchErr := Search(ctx, "zebrafish symptoms", 3)

	gosearchFetch = func(_ context.Context, url string, _ ...gosearch.Option) (*gosearch.Page, error) {
		return &gosearch.Page{URL: url, Title: "zebrafish", Content: "zebrafish"}, nil
	}
	if _, err := Fetch(ctx, page); err != nil {
		t.Fatal(err)
	}
	gosearchFetch = func(_ context.Context, url string, _ ...gosearch.Option) (*gosearch.Page, error) {
		return &gosearch.Page{URL: url}, nil
	}
	browserFallbackFetch = func(context.Context, string) (*gosearch.Page, error) {
		return nil, fmt.Errorf("render %s: %w", page, cause)
	}
	if _, err := Fetch(ctx, page); err != nil {
		t.Fatal(err)
	}
	gosearchFetch = func(context.Context, string, ...gosearch.Option) (*gosearch.Page, error) {
		return nil, fmt.Errorf("fetch %q: %w", page, cause)
	}
	_, fetchErr := Fetch(ctx, page)

	// The caller logs the error as well: it is clean itself, and still says why.
	for _, err := range []error{searchErr, fetchErr} {
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), "timeout") || strings.Contains(err.Error(), "zebrafish") {
			t.Errorf("error = %v", err)
		}
	}
	if strings.Contains(log.String(), "zebrafish") {
		t.Errorf("the log says what was searched or read:\n%s", log.String())
	}
	if !strings.Contains(log.String(), "result_count=1") {
		t.Errorf("the log lost how many results came:\n%s", log.String())
	}
}

func TestFormatForContext(t *testing.T) {
	results := []Result{{Title: "Go Dili", URL: "https://example.com", Snippet: "Güzel bir dil"}}
	out := FormatForContext("golang", results)
	if out == "" {
		t.Error("sonuçlu FormatForContext boş string döndürmemeli")
	}
	if out == FormatForContext("golang", nil) {
		t.Error("sonuçsuz FormatForContext boş string döndürmeli")
	}
}
