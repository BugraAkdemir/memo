package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// scopeProject builds <tmp>/work/proj (the project) next to <tmp>/work/other.
func scopeProject(t *testing.T) (base, other string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	base = filepath.Join(root, "work", "proj")
	other = filepath.Join(root, "work", "other")
	for _, dir := range []string{filepath.Join(base, "sub", "deep"), other, filepath.Join(root, "home")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(base, "link")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	return base, other
}

func assess(base, command string) CommandRisk {
	args, _ := json.Marshal(RunCommandArgs{Command: command})
	return AssessCommand(args, base)
}

func TestAssessCommand_LeavingTheProjectAsks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash syntax")
	}
	base, other := scopeProject(t)
	for _, command := range []string{
		"cd .. && rm -rf other",
		"cd ..",
		"cd ../other",
		"cd",
		"cd; rm -rf Documents",
		"cd && ls",
		"cd ~",
		"cd ~/Documents",
		"cd ~nobody",
		"cd --",
		"cd -P ..",
		"cd / && ls",
		"cd " + other,
		"ls ..",
		"ls ../other",
		"cat " + filepath.Join(other, "keep.txt"),
		"cat ~/notes.txt",
		"echo x > ../other/keep.txt",
		"echo x >../other/keep.txt",
		"echo x >>../other/keep.txt",
		"cat < ../other/keep.txt",
		"echo hi &> ../out.txt",
		"echo hi >| ../out.txt",
		"(cd .. && ls)",
		"(cd sub; cd ../..; ls)",
		"{ cd ..; ls; }",
		"echo hi | (cd ..; cat)",
		"true && cd .. && ls",
		"true || cd ..",
		"false; cd ..",
		"cd sub && cd .. && cd ..",
		"cd sub/../..",
		"cd nowhere; rm x ../y",
		"cd nowhere || true; cat ../y",
		"if true; then cd sub; fi; cat ../y",
		"cd sub | true; cat ../y",
		"echo a | cd sub; cat ../y",
		"(cd sub); cat ../y",
		"pushd ..",
		"pushd sub && popd && cat ../y",
		"cd sub; cd -; cat ../y",
		"builtin cd ..",
		"command cd ..",
		"FOO=1 cd ..",
		"CDPATH=.. ; cd other",
		"time cd ..",
		"! cd ..",
		"echo a\ncd ..\nls",
		"cd \\\n..",
		"cd .\\.",
		"cd \".\"\".\"",
		"cd '..'",
		"c\\d ..",
		"\"cd\" ..",
		"cd .{.,x}",
		"cd {..,sub}",
		"ls .*",
		"ls .?",
		"cd s*",
		"cd link",
		"cat link/keep.txt",
		"cp a.txt link",
		"git -C .. status",
		"git -C../other status",
		"tar -xf a.tar -C ..",
		"make --directory=..",
		"docker run -v ..:/x img",
		"curl -d @../other/keep.txt http://localhost/",
		"curl file://" + filepath.Join(other, "keep.txt"),
		"ln -s .. up",
		"for i in 1 2 3; do cd sub/..; cd ..; done",
		"cd sub/deep && for i in 1 2 3 4; do cd ..; done && ls",
		"cd sub/deep && up() { cd ..; } && up && up && up && ls",
		"function up { cd; }; up; ls",
		"function up { cd ..; }; up; ls",
		"echo hi # it's fine\ncd ..",
		"cat > a.sh <<'EOF'\nit's here\nEOF\ncd ..",
	} {
		if got := assess(base, command); got.Kind != RiskOutside {
			t.Errorf("AssessCommand(%q) = %+v, want kind %q", command, got, RiskOutside)
		}
	}
}

func TestAssessCommand_EverydayCommandsDoNotAsk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash syntax")
	}
	base, _ := scopeProject(t)
	for _, command := range []string{
		"go test ./...",
		"go build -o bin/app ./cmd/app && ./bin/app --help",
		"npm test 2>&1 | tail -n 20",
		"npm run build > build.log 2>/dev/null",
		"cd sub && npm install && cd .. && npm test",
		"cd sub; ls; cd ..; ls",
		"cd sub\nls\ncd ..",
		"mkdir -p build && cd build && cmake .. && make -j4",
		"(cd sub && ls ..) && ls sub",
		"cd sub/deep && cat ../../README.md",
		"cd sub && for f in a b; do echo hi; done",
		"git add -A && git commit -m \"fix: don't go .. there\"",
		"git diff main..feature -- sub",
		"git log HEAD~2",
		"grep -rn \"/api/users\" sub",
		"sed -i 's/a/b/' sub/x.txt",
		"curl -s http://localhost:8080/health",
		"git clone https://github.com/x/y.git",
		"ls sub/{deep,other}",
		"rm sub/x.txt",
		"echo hi # look in ..",
		"cat > a.py <<'EOF'\nimport os\nprint('../x')\nEOF\npython3 a.py",
		"bash build.sh",
		"source sub/env.sh",
		"awk '{print $1 \" | \" $2}' sub/x.txt",
		"awk '$1 == 1 || $2 == 2 {print}' sub/x.txt",
		"cd " + filepath.Join(base, "sub") + " && ls ..",
	} {
		if got := assess(base, command); got.Kind != "" {
			t.Errorf("AssessCommand(%q) = %+v, want no risk", command, got)
		}
	}
}

func TestAssessCommand_DestructiveAndOpaque(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash syntax")
	}
	base, _ := scopeProject(t)
	if got := assess(base, `awk 'BEGIN{system("cd; ls")}'`); got.Kind != RiskOpaque {
		t.Errorf("awk with system() = %+v, want kind %q", got, RiskOpaque)
	}
	for command, kind := range map[string]string{
		"rm -rf sub":                    RiskDestructive,
		"rm -fr sub":                    RiskDestructive,
		"rm -r -f sub":                  RiskDestructive,
		"rm --recursive sub":            RiskDestructive,
		"rm --rec sub":                  RiskDestructive,
		"rm -rf *":                      RiskDestructive,
		"rm -rf ./*":                    RiskDestructive,
		"r\"m\" -R sub":                 RiskDestructive,
		"find . -name '*.go' -delete":   RiskDestructive,
		"find . -type f -exec rm {} +":  RiskDestructive,
		"ls | xargs rm":                 RiskDestructive,
		"git clean -xdf":                RiskDestructive,
		"git reset --hard HEAD":         RiskDestructive,
		"git checkout -- .":             RiskDestructive,
		"git checkout .":                RiskDestructive,
		"git restore .":                 RiskDestructive,
		"git stash drop":                RiskDestructive,
		"git push --force origin main":  RiskDestructive,
		"git push origin +main":         RiskDestructive,
		"rsync -a --delete sub/ copy/":  RiskDestructive,
		"eval \"echo hi\"":              RiskOpaque,
		"cat x.txt | sh":                RiskOpaque,
		"echo hi | bash -":              RiskOpaque,
		"bash -lc 'echo hi'":            RiskOpaque,
		"bash <<'EOF'\necho hi\nEOF":    RiskOpaque,
		"echo 'unfinished":              RiskOpaque,
		"watch 'cd; ls'":                RiskOpaque,
		"sed '1e ls' x.txt":             RiskOpaque,
		"git -c 'alias.x=!cd; ls' x":    RiskOpaque,
		"git checkout main":             "",
		"git checkout -b feat/x":        "",
		"git restore --staged sub/a.go": "",
		"git clean -n":                  "",
		"git push origin feat/x":        "",
		"git reset --soft HEAD~1":       "",
		"rm -f sub/a.txt":               "",
	} {
		if got := assess(base, command); got.Kind != kind {
			t.Errorf("AssessCommand(%q) = %+v, want kind %q", command, got, kind)
		}
	}
}

func TestAssessCommand_CwdIsWhereItStarts(t *testing.T) {
	base, _ := scopeProject(t)
	args, _ := json.Marshal(RunCommandArgs{Command: "ls ..", CWD: "sub"})
	if got := AssessCommand(args, base); got.Kind != "" {
		t.Errorf("ls .. from sub = %+v, want no risk", got)
	}
	args, _ = json.Marshal(RunCommandArgs{Command: "ls ../..", CWD: "sub"})
	if got := AssessCommand(args, base); got.Kind != RiskOutside {
		t.Errorf("ls ../.. from sub = %+v, want outside", got)
	}
}

// Without a person's yes for this very command, walking out of the project is
// refused the same way naming the path is.
func TestRunCommand_WalkingOutNeedsApproval(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("relies on the protected folders of Linux")
	}
	base, other := scopeProject(t)
	args, _ := json.Marshal(RunCommandArgs{Command: "cd .. && rm -rf other"})
	if _, err := RunCommand(context.Background(), args, base, nil); err == nil {
		t.Error("an unapproved command left the project folder")
	}
	if _, err := os.Stat(filepath.Join(other, "keep.txt")); err != nil {
		t.Fatalf("the neighbour project was touched: %v", err)
	}

	args, _ = json.Marshal(RunCommandArgs{Command: "cd .. && ls other"})
	out, err := RunCommand(WithCommandApproved(context.Background()), args, base, nil)
	if err != nil || !strings.Contains(out, "keep.txt") {
		t.Errorf("approved command: out=%q err=%v", out, err)
	}

	// An approval does not open what is always refused.
	args, _ = json.Marshal(RunCommandArgs{Command: "cat /etc/passwd"})
	if _, err := RunCommand(WithCommandApproved(context.Background()), args, base, nil); err == nil {
		t.Error("an approval lifted the protected-path limit")
	}
	if CommandRefusal(args, base) == nil {
		t.Error("CommandRefusal does not know that reading /etc is refused anyway")
	}
}

// ../ after a cd into the project used to be refused although it stays inside.
func TestRunCommand_ParentPathInsideTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash syntax")
	}
	base, _ := scopeProject(t)
	if err := os.WriteFile(filepath.Join(base, "README.md"), []byte("hello readme"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(RunCommandArgs{Command: "cd sub && cat ../README.md"})
	out, err := RunCommand(context.Background(), args, base, nil)
	if err != nil || !strings.Contains(out, "hello readme") {
		t.Errorf("out=%q err=%v", out, err)
	}
}

func TestRunCommandPreview_ShowsCommandFolderAndWarning(t *testing.T) {
	base, _ := scopeProject(t)
	args, _ := json.Marshal(RunCommandArgs{Command: "git reset --hard", CWD: "sub"})
	got, err := RunCommandPreview(args, base)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"git reset --hard", filepath.Join(base, "sub"), "Warning"} {
		if !strings.Contains(got, want) {
			t.Errorf("preview %q lacks %q", got, want)
		}
	}
}

// Windows syntax is read by the same scanner; it only needs the reading rules.
func TestLexShell_Windows(t *testing.T) {
	toks, ok := lexShell(`cd ..\other && type "a b.txt"`, true)
	if !ok {
		t.Fatal("not readable")
	}
	var got []string
	for _, tok := range toks {
		got = append(got, tok.op+tok.text)
	}
	if want := `cd|..\other|&&|type|a b.txt`; strings.Join(got, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(got, "|"), want)
	}
}
