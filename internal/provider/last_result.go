package provider

import (
	"crypto/sha256"
	"sync"
)

// lastResults remembers, for this run of the app, how the last call to a
// provider ended. It is keyed by what was really called (type, address, key and
// model), so it survives every rebuild of the router and says nothing about a
// config that was changed since. Keys are hashed: no API key is kept here.
var lastResults = struct {
	sync.Mutex
	m map[[sha256.Size]byte]string // error text, "" for success
}{m: map[[sha256.Size]byte]string{}}

func resultKey(cfg ProviderConfig) [sha256.Size]byte {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = DefaultBaseURL(cfg.Type)
	}
	return sha256.Sum256([]byte(string(cfg.Type) + "\x00" + baseURL + "\x00" + cfg.APIKey + "\x00" + cfg.Model))
}

// NoteResult records the outcome of a real call or connection test.
func NoteResult(cfg ProviderConfig, err error) {
	text := ""
	if err != nil {
		text = err.Error()
	}
	lastResults.Lock()
	defer lastResults.Unlock()
	lastResults.m[resultKey(cfg)] = text
}

// LastResult returns the error text of the last call made with exactly this
// config ("" after a success); known is false when none was made yet.
func LastResult(cfg ProviderConfig) (errText string, known bool) {
	lastResults.Lock()
	defer lastResults.Unlock()
	errText, known = lastResults.m[resultKey(cfg)]
	return errText, known
}
