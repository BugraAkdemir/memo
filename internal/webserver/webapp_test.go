package webserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"
)

// A build without the web app must say so instead of showing a white page; a build
// with it must not be touched.
func TestHandleWebUIAssets_SaysWhenTheWebAppIsMissing(t *testing.T) {
	index := &fstest.MapFile{Data: []byte("<script src=flutter_bootstrap.js></script>")}
	for _, tc := range []struct {
		name   string
		assets fstest.MapFS
		want   string
	}{
		{"without", fstest.MapFS{"index.html": index}, "no web app inside"},
		{"with", fstest.MapFS{"index.html": index, "flutter_bootstrap.js": {Data: []byte("x")}}, "flutter_bootstrap.js"},
	} {
		s := newMockServer(&mockBridge{})
		s.assets = tc.assets
		w := httptest.NewRecorder()
		s.handleWebUIAssets(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %q, want %q", tc.name, w.Code, w.Body.String(), tc.want)
		}
	}
}

// The icon in CasaOS has to open the app, not an API address, on both processors
// the image is built for.
func TestCasaOSFile_OpensTheApp(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docker", "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		CasaOS struct {
			Index         string   `yaml:"index"`
			Architectures []string `yaml:"architectures"`
		} `yaml:"x-casaos"`
	}
	if err := yaml.Unmarshal(raw, &compose); err != nil {
		t.Fatal(err)
	}
	if compose.CasaOS.Index != "/" {
		t.Errorf("index = %q, want /", compose.CasaOS.Index)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if !slices.Contains(compose.CasaOS.Architectures, arch) {
			t.Errorf("architectures = %v, %s is missing", compose.CasaOS.Architectures, arch)
		}
	}
}
