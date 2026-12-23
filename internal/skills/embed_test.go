// SPDX-License-Identifier: AGPL-3.0-or-later

package skills

import (
	"os/exec"
	"strings"
	"testing"
)

// TestMemoSystemFS_ContainsSkillMd guards the go:embed contract:
// skill.MaterializeEmbedded (internal/skill) reads this exact path at
// startup to write the built-in skill to disk. A rename/move of
// memo-system/SKILL.md would fail the build outright (go:embed requires
// the path to exist), but a change to its *content* — e.g. accidentally
// emptying the file — would not, and would only surface later as a
// built-in skill with no instructions.
func TestMemoSystemFS_ContainsSkillMd(t *testing.T) {
	data, err := MemoSystemFS.ReadFile("memo-system/SKILL.md")
	if err != nil {
		t.Fatalf("ReadFile(memo-system/SKILL.md): %v", err)
	}
	if len(data) == 0 {
		t.Error("memo-system/SKILL.md is embedded but empty")
	}
}

// The Windows release is built from a checkout in which Git gives every text file \r\n
// line ends unless .gitattributes says otherwise. These texts are embedded and compared
// with files on the person's computer, or searched for a whole line.
func TestEmbeddedTexts_KeepTheirLineEndsInAWindowsCheckout(t *testing.T) {
	// Source unpacked inside somebody else's repository is no checkout either.
	if err := exec.Command("git", "ls-files", "--error-unmatch", "embed_test.go").Run(); err != nil {
		t.Skipf("not a git checkout: %v", err)
	}
	for _, dir := range []string{"internal/mcpserver/skill", "internal/project/templates", "internal/skills/memo-system"} {
		out, err := exec.Command("git", "-C", "../..", "ls-files", "--eol", "--", dir).Output()
		if err != nil {
			t.Fatal(err)
		}
		files := strings.Split(strings.TrimSpace(string(out)), "\n")
		for _, f := range files {
			if !strings.Contains(f, "eol=lf") {
				t.Errorf("%s: no \"text eol=lf\" in .gitattributes for %q", dir, f)
			}
		}
	}
}
