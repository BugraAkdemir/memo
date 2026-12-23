package main

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	"memo/internal/config"
)

// Reads what the backend writes: the config is marshalled from the real type,
// so a renamed field breaks this test and not the terminal's language.
func TestSavedUILanguage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if got := savedUILanguage(path); got != "" {
		t.Errorf("no settings file: language = %q, want none", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("asking for the language must not create the settings file")
	}

	cfg := config.Default()
	cfg.Identity.UILanguage = "tr"
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := savedUILanguage(path); got != "tr" {
		t.Errorf("language = %q, want tr", got)
	}
}
