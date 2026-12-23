package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/config"
)

type configKeyBridge struct {
	*swarmStubBridge
	cfg *config.AppConfig
}

func (b *configKeyBridge) SetConfigKey(key, value string) (string, error) {
	if err := config.SetKey(b.cfg, key, value); err != nil {
		return "", err
	}
	return config.KeyValue(b.cfg, key)
}

func TestHandleConfigKey(t *testing.T) {
	b := &configKeyBridge{swarmStubBridge: &swarmStubBridge{}, cfg: config.Default()}
	s := New(b)
	put := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleConfigKey(w, httptest.NewRequest(method, "/api/config/key", strings.NewReader(body)))
		return w
	}

	if w := put(http.MethodPut, `{"key":"llama.port","value":"9191"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "9191") {
		t.Errorf("set: %d %s", w.Code, w.Body.String())
	}
	if b.cfg.Llama.Port != 9191 {
		t.Errorf("port = %d", b.cfg.Llama.Port)
	}
	if w := put(http.MethodPut, `{"key":"llama.prot","value":"9191"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "llama.prot") {
		t.Errorf("a typo: %d %s", w.Code, w.Body.String())
	}
	if w := put(http.MethodPut, `{"key":"remote_access.auth_mode","value":"none"}`); w.Code != http.StatusBadRequest {
		t.Errorf("the access section: %d %s", w.Code, w.Body.String())
	}
	if w := put(http.MethodGet, ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
}
