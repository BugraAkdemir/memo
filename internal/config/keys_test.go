package config

import (
	"errors"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestSetKey_ParsesEveryKindOfValue(t *testing.T) {
	cfg := Default()
	for key, raw := range map[string]string{
		"llama.port":              "9999",
		"memory.memory_enabled":   "false",
		"memory.min_similarity":   "0.5",
		"identity.assistant_name": "Bot",
	} {
		if err := SetKey(cfg, key, raw); err != nil {
			t.Fatalf("SetKey(%s): %v", key, err)
		}
		if got, err := KeyValue(cfg, key); err != nil || got != raw {
			t.Errorf("KeyValue(%s) = %q, %v, want %q", key, got, err, raw)
		}
	}
	if cfg.Llama.Port != 9999 || cfg.Memory.MemoryEnabled || cfg.Memory.MinSimilarity != 0.5 || cfg.Identity.AssistantName != "Bot" {
		t.Errorf("the values did not reach their fields: %+v %+v %+v", cfg.Llama.Port, cfg.Memory, cfg.Identity.AssistantName)
	}
}

// A running backend applies this to the settings it is using, so everything
// next to the key must stay as it is, lists included.
func TestSetKey_TouchesNothingElse(t *testing.T) {
	cfg := Default()
	cfg.RemoteAccess.Devices = []RemoteDevice{{ID: "1", Name: "phone", TokenHash: "h"}}
	want := Default()
	want.RemoteAccess.Devices = []RemoteDevice{{ID: "1", Name: "phone", TokenHash: "h"}}
	want.Llama.CtxSize = 8192
	if err := SetKey(cfg, "llama.ctx_size", "8192"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Error("more than llama.ctx_size changed")
	}
}

func TestSetKey_RefusesWhatItCannotMean(t *testing.T) {
	for _, c := range []struct{ key, raw string }{
		{"llama.not_a_real_field", "1"},
		{"nonexistent_section.port", "1"},
		{"llama", "1"},
		{"llama.port.deeper", "1"},
		{"llama.port", "not-a-number"},
		{"memory.memory_enabled", "belki"},
		{"swarm.workers", "x"},
		{"remote_access", "x"},
		{"remote_access.auth_mode", "none"},
		{"remote_access.devices", "x"},
	} {
		cfg := Default()
		err := SetKey(cfg, c.key, c.raw)
		var keyErr *KeyError
		if !errors.As(err, &keyErr) {
			t.Errorf("SetKey(%s, %s) = %v, want a KeyError", c.key, c.raw, err)
		}
		if !reflect.DeepEqual(cfg, Default()) {
			t.Errorf("SetKey(%s, %s) failed but changed something", c.key, c.raw)
		}
	}
}

func TestIsRemoteAccessKey(t *testing.T) {
	cases := map[string]bool{
		"remote_access":                true,
		"remote_access.auth_mode":      true,
		"remote_access.devices":        true,
		"llama.port":                   false,
		"remote_access_something_else": false, // must not match on a bare prefix without the dot
	}
	for key, want := range cases {
		if got := IsRemoteAccessKey(key); got != want {
			t.Errorf("IsRemoteAccessKey(%q) = %v, want %v", key, got, want)
		}
	}
}

// Every name a person can read in config.yaml has to be reachable, or
// "memo config set" calls a key unknown that is there in the file.
func TestFindKey_KnowsEveryNameInTheFile(t *testing.T) {
	data, err := yaml.Marshal(Default())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			if section, ok := v.(map[string]any); ok {
				walk(prefix+k+".", section)
				continue
			}
			if _, err := findKey(Default(), prefix+k); err != nil {
				t.Errorf("%s%s is in config.yaml: %v", prefix, k, err)
			}
		}
	}
	walk("", m)
}
