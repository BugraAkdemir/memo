package routecatalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCatalogOfflineFallbackAndExactEndpoint(t *testing.T) {
	var fail bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "unavailable", 503)
			return
		}
		w.Write([]byte(`{"one":{"api":"https://one/v1","models":{"shared":{"id":"shared","tool_call":true,"limit":{"context":100000},"modalities":{"input":["text"],"output":["text"]}}}},"two":{"api":"https://two/v1","models":{"shared":{"id":"shared","tool_call":true,"limit":{"context":200000},"modalities":{"input":["text"],"output":["text"]}}}}}`))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "cache.json")
	c := New(path, srv.URL, srv.Client())
	c.Ensure(context.Background())
	if m, ok := c.Lookup("https://one/v1", "shared"); !ok || m.Limit.Context != 100000 {
		t.Fatalf("endpoint metadata lost: %+v %v", m, ok)
	}
	if _, ok := c.Lookup("", "shared"); ok {
		t.Fatal("ambiguous capacity treated as a fact")
	}
	if _, ok := c.Lookup("https://one/v1", "shared-alias"); ok {
		t.Fatal("invented alias match")
	}
	fail = true
	past := time.Now().Add(-24 * time.Hour)
	if e := os.Chtimes(path, past, past); e != nil {
		t.Fatal(e)
	}
	offline := New(path, srv.URL, srv.Client())
	offline.Ensure(context.Background())
	if m, ok := offline.Lookup("https://two/v1", "shared"); !ok || m.Limit.Context != 200000 {
		t.Fatalf("last good snapshot lost on outage: %+v %v", m, ok)
	}
	empty := New(filepath.Join(t.TempDir(), "missing.json"), srv.URL, srv.Client())
	empty.Ensure(context.Background())
	if _, ok := empty.Lookup("", "shared"); ok {
		t.Fatal("missing cache must remain unknown")
	}
}

// A vendor's own entry answers for its own endpoint even when other vendors
// resell the same id with a different window (the cross-vendor rule in Lookup
// would call that ambiguous).
func TestLookupVendorIsNotAmbiguousAcrossResellers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"anthropic":{"models":{"m":{"id":"m","limit":{"context":1000000}}}},"reseller":{"models":{"m":{"id":"m","limit":{"context":200000}}}}}`))
	}))
	defer srv.Close()
	c := New(filepath.Join(t.TempDir(), "cache.json"), srv.URL, srv.Client())
	c.Ensure(context.Background())
	if m, ok := c.LookupVendor("anthropic", "m"); !ok || m.Limit.Context != 1000000 {
		t.Fatalf("vendor entry lost: %+v %v", m, ok)
	}
	if _, ok := c.Lookup("", "m"); ok {
		t.Fatal("Lookup must still refuse an ambiguous id")
	}
	if _, ok := c.LookupVendor("nobody", "m"); ok {
		t.Fatal("unknown vendor matched")
	}
}

// A service that waits all day has the catalogue in memory only while it is asked.
func TestUseWhenNeededLetsGo(t *testing.T) {
	WhenNeeded.Store(true)
	defer WhenNeeded.Store(false)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.Write([]byte(`{"one":{"models":{"m":{"id":"m","limit":{"context":1000}}}}}`))
	}))
	defer srv.Close()
	c := New(filepath.Join(t.TempDir(), "cache.json"), srv.URL, srv.Client())
	first, second := c.Use(context.Background()), c.Use(context.Background())
	first()
	first() // once is enough
	if _, ok := c.LookupVendor("one", "m"); !ok {
		t.Error("gone while somebody still asks")
	}
	second()
	if c.data != nil {
		t.Error("kept in memory after the last question")
	}
	defer c.Use(context.Background())()
	if _, ok := c.LookupVendor("one", "m"); !ok || asked != 1 {
		t.Errorf("not read again from the disk: found %v, %d downloads", ok, asked)
	}
}
