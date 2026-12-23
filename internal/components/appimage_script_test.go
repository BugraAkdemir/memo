// SPDX-License-Identifier: AGPL-3.0-or-later

package components

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// appImageLauncher cuts out the run_memo.sh the release build writes for Linux x86_64; it is
// the AppImage's start script as well (AppRun).
func appImageLauncher(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../.github/workflows/build-linux.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(raw), `cat << 'EOF' > "$S/run_memo.sh"`+"\n")
	script, _, ok2 := strings.Cut(rest, "\n          EOF\n")
	if !ok || !ok2 {
		t.Fatal("run_memo.sh was not found in build-linux.yml")
	}
	lines := strings.Split(script, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, "          ")
	}
	return strings.Join(lines, "\n") + "\n"
}

// A connected agent starts Memo's program itself. The AppImage's own is gone when it
// exits, so a copy has to stay in ~/.memo/bin.
func TestAppImage_KeepsACopyOfTheProgramForAgents(t *testing.T) {
	const program = "#!/bin/sh\necho \"$@\" > \"$HOME/started\"\n"
	for _, tc := range []struct {
		name     string
		appImage bool
		before   map[string]string
		want     string // ~/.memo/bin/memo afterwards, "" = none
	}{
		{"first start", true, nil, program},
		{"after an update", true, map[string]string{".memo/bin/memo": "5.2.0"}, program},
		{"with an installed Memo", true, map[string]string{".memo/memo-backend": "5.3.0", ".memo/bin/memo": "5.3.0"}, "5.3.0"},
		{"no AppImage", false, nil, ""},
		{"nothing can be written", true, map[string]string{".memo/bin": "a file"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeInstall(t)
			if err := os.RemoveAll(filepath.Join(f.home, ".memo")); err != nil {
				t.Fatal(err)
			}
			for rel, body := range tc.before {
				f.write(t, rel, body)
			}
			mount := t.TempDir()
			for name, body := range map[string]string{"run_memo.sh": appImageLauncher(t), "memo-backend": program} {
				if err := os.WriteFile(filepath.Join(mount, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", filepath.Join(mount, "run_memo.sh"))
			cmd.Dir = f.home
			cmd.Env = []string{"HOME=" + f.home, "PATH=" + os.Getenv("PATH")}
			if tc.appImage {
				cmd.Env = append(cmd.Env, "APPIMAGE="+filepath.Join(f.home, "memo.AppImage"))
			}
			if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
				t.Fatalf("Memo did not start quietly: %v\n%s", err, out)
			}
			if got := f.read(t, "started"); !strings.HasPrefix(got, "--desktop-session") {
				t.Errorf("started with %q", got)
			}

			// The copy is made in the background; the start does not wait for it.
			kept, got := filepath.Join(f.home, ".memo/bin/memo"), ""
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				b, _ := os.ReadFile(kept)
				if got = string(b); tc.want == program && got != tc.want && time.Now().Before(end) {
					continue
				}
				break
			}
			if got != tc.want {
				t.Fatalf("~/.memo/bin/memo is %q, want %q", got, tc.want)
			}
			if tc.want == program {
				if st, err := os.Stat(kept); err != nil || st.Mode().Perm() != 0o755 {
					t.Errorf("an agent cannot start the copy: %v, %v", st, err)
				}
			}
			if f.exists(".memo/bin/memo.new") {
				t.Error("an unfinished copy stayed behind")
			}
		})
	}
}
