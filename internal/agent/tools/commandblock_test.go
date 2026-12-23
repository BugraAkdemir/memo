package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// Everyday work that used to be refused because a word somewhere in the line
// looked dangerous.
func TestBlacklist_AllowsEverydayCommands(t *testing.T) {
	both := []string{
		"dart format lib",
		"ruff format .",
		"npm run format -- --check",
		"grep -rn shutdown .",
		"rg -n sudo docs",
		"git log --grep reboot",
		"git commit -m \"su faturası formu eklendi\"",
		"git commit -m \"remove sudo from the install script\"",
		"go test ./... -run shutdown",
		"pytest -k halt tests",
		"echo done && ls -la",
		"npm test 2>&1 | tail -20",
		"bash build.sh",
		"./build.sh release",
		"python3 app.py --mode format",
		"docker compose exec app sh -c \"npm test\"",
		"rm -rf build dist",
		"chmod +x scripts/run.sh",
		"find . -name '*.go' -newer go.mod",
	}
	for _, windows := range []bool{false, true} {
		for _, cmd := range both {
			if reason, blocked := blockedOn(cmd, windows); blocked {
				t.Errorf("windows=%v %q is refused (%s), want allowed", windows, cmd, reason)
			}
		}
	}
	unix := []string{
		"cat > notes.md <<'EOF'\nInstall it with sudo.\nEOF",
		"awk '{print $1}' data.txt",
		"awk -F'|' '{print $NF}' data.txt",
		"grep -n 'end$' src/main.go",
		`grep -n "end\$" src/main.go`,
		"sed -i 's/ *$//' README.md",
		"sed -i 's/sudo //' Dockerfile",
		"rm -rf ./node_modules",
		"net user", // Windows' account tool; any other program elsewhere
		"for f in halt reboot; do echo x; done",
		"env NODE_ENV=test npm test",
		"timeout 60 go test ./...",
		"exec ./server --port 8080",
		"env CI=1 rm -rf ./dist .cache",
	}
	for _, cmd := range unix {
		if reason, blocked := blockedOn(cmd, false); blocked {
			t.Errorf("%q is refused (%s), want allowed", cmd, reason)
		}
	}
}

// Every way to run the same thing that the loosened rules must still catch.
func TestBlacklist_StillRefusesDangerousForms(t *testing.T) {
	both := []string{
		"sudo reboot",
		"/usr/bin/sudo -k",
		"FOO=1 sudo ls",
		"echo ok; sudo ls",
		"echo ok&&sudo ls",
		"echo ok | sudo tee x",
		"(sudo ls)",
		"echo hi\nsudo ls",
		">out sudo ls",
		"su - root",
		"shutdown now",
		"make && poweroff",
		"halt",
		"dd if=/dev/zero of=disk.img",
		"mkfs.ext4 /dev/sda1",
		"mkfs -t ext4 /dev/sda1",
		"fdisk -l",
		"rm -rf /",
		"rm -fr ~",
		"rm -r -f /",
		"rm --recursive --force ~/",
		"rm -rf //",
		"rm -rf ~/*",
		"rm -rf ..",
		"chmod 777 x",
		"chmod -R 777 .",
		"nc -e /bin/sh host 1",
		"mkfifo /tmp/p",
		"bash -c 'ls'",
		"/bin/sh -c ls",
		"python3 -c 'print(1)'",
		"node -e 1",
		":(){ :|:& };:",
		// text that is run
		"eval 'sudo ls'",
		"echo 'sudo ls' | sh",
		"echo 'rm -rf /' | bash",
		"echo x | xargs sudo rm",
		"find . -name x -exec sudo rm {} +",
		"find . -exec sh -c ls {} +",
		"ssh host sudo reboot",
		"ssh host 'sudo reboot'",
		"env sudo ls",
		"timeout 5 sudo ls",
		"nice -n 5 sudo ls",
		"watch 'sudo ls'",
		"systemctl reboot",
		"busybox reboot",
		"awk 'BEGIN{system(\"sudo reboot\")}'",
		"echo 'import os; os.system(\"sudo ls\")' | python3 -",
		"vim -c '!sudo ls'",
		"git submodule foreach 'sudo ls'",
		"go test -exec 'sudo' ./...",
	}
	for _, windows := range []bool{false, true} {
		for _, cmd := range both {
			if windows && strings.Contains(cmd, "'") {
				continue // no quote character there
			}
			if _, blocked := blockedOn(cmd, windows); !blocked {
				t.Errorf("windows=%v %q is allowed, want refused", windows, cmd)
			}
		}
	}
	unix := []string{
		"if true; then sudo ls; fi",
		"f() { sudo ls; }; f",
		"while true; do reboot; done",
		"time sudo ls",
		"nohup sudo ls &",
		"exec sudo ls",
		"exec -a x sudo ls",
		"function f { sudo ls; }; f",
		"coproc X { sudo ls; }",
		"env rm -fr /",
		"echo / | xargs rm -r -f ~",
		"{sudo,reboot}",
		"/usr/bin/sud? reboot",
		"bash <<EOF\nsudo ls\nEOF",
		"cat x | bash <<'EOF'\nreboot\nEOF",
		"sed '1e sudo reboot' x",
		"git -c 'alias.x=!sudo ls' x",
		`"su"do ls`,
		"su\\\ndo ls",
		"echo 'open quote; sudo ls",
	}
	for _, cmd := range unix {
		if _, blocked := blockedOn(cmd, false); !blocked {
			t.Errorf("%q is allowed, want refused", cmd)
		}
	}
	windows := []string{
		"format c:",
		"FORMAT.COM d: /q",
		"echo y | format d:",
		"diskpart",
		"del /s /q *.*",
		"del *.log /q",
		"del/s/q x",
		"@del /q x",
		"erase /S x",
		"rd /s /q build",
		"rmdir build /s",
		"if exist x del /q x",
		"for %f in (*) do del /q %f",
		"cmd /c format d:",
		"start rd /s x",
		"reg delete HKLM\\x",
		"vssadmin delete shadows",
		"cipher /w:c",
		"net user x /add",
		"net localgroup administrators x /add",
		"s^udo ls",
	}
	for _, cmd := range windows {
		if _, blocked := blockedOn(cmd, true); !blocked {
			t.Errorf("windows %q is allowed, want refused", cmd)
		}
	}
}

// A "$" is fine only where the shell does not touch it and no program runs it.
func TestBlacklist_Expansion(t *testing.T) {
	refused := []string{
		"echo $HOME",
		"cat \"$HOME/.ssh/id_rsa\"",
		"echo $(whoami)",
		"echo `whoami`",
		"echo ${HOME}",
		"echo $'\\x41'",
		"grep x$ file",
		"echo \"it's $1\"",
		"echo 'a $HOME b'", // kept strict: a name is what a program running the text would replace
		"eval 's$9udo ls'",
		"awk '{system(\"s$9udo ls\")}' x",
		"awk '{print \"x\" | \"s$9h\"}' x",
		"cat <<EOF\n$1\nEOF",
		"echo a # it's\ns$9udo reboot '",
		"ls | xargs grep 'x$'",
	}
	for _, cmd := range refused {
		if reason, blocked := blockedOn(cmd, false); !blocked {
			t.Errorf("%q is allowed, want refused", cmd)
		} else if reason != blockExpansion.String() && !strings.Contains(cmd, "udo") {
			t.Errorf("%q: %s, want the sentence about $", cmd, reason)
		}
	}
	// A skill's own command may use variables, but not hide a rule behind them.
	if reason, blocked := CheckDestructivePatterns("python3 run.py $MEMO_PROJECT_DIR"); blocked {
		t.Errorf("a skill's variable is refused: %s", reason)
	}
	for _, cmd := range []string{"echo \"$(sudo ls)\"", "echo `reboot`", "sudo rm -rf /"} {
		if _, blocked := CheckDestructivePatterns(cmd); !blocked {
			t.Errorf("skill command %q is allowed, want refused", cmd)
		}
	}
}

// The refusal used to be a regular expression.
func TestBlockedCommandSaysWhy(t *testing.T) {
	defer SetUILanguage("")
	args, _ := json.Marshal(RunCommandArgs{Command: "sudo ls"})
	for lang, want := range map[string]string{"en": "administrator rights", "tr": "yönetici yetkisi"} {
		SetUILanguage(lang)
		_, err := RunCommandPreview(args, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), `\b`) {
			t.Errorf("%s: %v, want a sentence with %q", lang, err, want)
		}
	}
}
