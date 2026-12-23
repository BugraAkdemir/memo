package main

import (
	"os"

	"gopkg.in/yaml.v3"

	"memo/internal/config"
	"memo/internal/replcli"
)

// chooseLanguage sets the language of the commands that print one language
// rather than both, for a run that may have no backend to ask: --lang, the
// language chosen in Memo (read from its settings file), the system's
// language, English. The chat asks the backend itself (replcli.Run).
func chooseLanguage() {
	replcli.SetLanguage(replcli.ResolveLanguage(savedUILanguage(config.ConfigFilePath())))
}

// savedUILanguage reads the one value out of config.yaml. config.Load is not
// used on purpose: it creates or repairs the file, which asking for a
// language must never do.
func savedUILanguage(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var cfg struct {
		Identity struct {
			UILanguage string `yaml:"ui_language"`
		} `yaml:"identity"`
	}
	if yaml.Unmarshal(data, &cfg) != nil {
		return ""
	}
	return cfg.Identity.UILanguage
}
