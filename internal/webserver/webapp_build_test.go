package webserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The browser version needs its drawing engine before it can show anything. Left
// to itself the build fetches it from Google on every visit: a phone in a home
// without internet got an empty page, and Google learned of each visit.
func TestWorkflows_BrowserVersionBringsItsOwnEngine(t *testing.T) {
	files, err := filepath.Glob("../../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Skip("no workflows in this copy of the source")
	}
	builds := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") || !strings.Contains(line, "flutter build web") {
				continue
			}
			builds++
			if !strings.Contains(line, "--no-web-resources-cdn") {
				t.Errorf("%s:%d builds the browser version without its engine: %s", filepath.Base(f), i+1, line)
			}
		}
	}
	if builds == 0 {
		t.Error("no workflow builds the browser version any more; look where it is built now")
	}
}
