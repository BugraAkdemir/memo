package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A typo in config.yaml sends every setting back to its default. The one that
// keeps conversations away from the cloud must not be among them.
func TestLoad_ADamagedFileKeepsOnlyThisComputer(t *testing.T) {
	for text, want := range map[string]bool{
		"only_this_computer: true\nidentity: [broken\n":  true,
		"only_this_computer: false\nidentity: [broken\n": false,
		"identity: [broken\n":                            false,
	} {
		dir := t.TempDir()
		t.Setenv("MEMO_DATA_DIR", dir)
		ResetForTests()
		t.Cleanup(ResetForTests)
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if cfg.Recovery == nil || cfg.Recovery.Partial {
			t.Fatalf("%q was not taken for a damaged file: %+v", text, cfg.Recovery)
		}
		if cfg.OnlyThisComputer != want {
			t.Errorf("%q: OnlyThisComputer = %v, want %v", text, cfg.OnlyThisComputer, want)
		}
	}
}
