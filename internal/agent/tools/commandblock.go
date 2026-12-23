package tools

import (
	"path"
	"regexp"
	"runtime"
	"strings"
)

// This file holds the few commands that never run, whatever the person answers:
// the ones that can ruin the computer or that hide what they do. A rule is about
// the PROGRAM a line runs, not about a word somewhere in it: "dart format lib",
// "grep -rn shutdown ." and a commit message about sudo are ordinary work. Only
// where a line hands text to something that runs it (eval, xargs, ssh, awk, a
// here-document for a shell) is the whole line searched for the dangerous words,
// because there the program cannot be told from the words.

// blockReason is a sentence in Turkish and in English.
type blockReason [2]string

func (r blockReason) String() string { return T(r[0], r[1]) }

var (
	blockAdmin     = blockReason{"yönetici yetkisi istiyor; böyle bir komutu kendin bir terminalde çalıştır", "it asks for administrator rights; run such a command yourself in a terminal"}
	blockPower     = blockReason{"bilgisayarı kapatır ya da yeniden başlatır", "it turns the computer off or restarts it"}
	blockDisk      = blockReason{"bir diski siler, biçimlendirir ya da bölümlerini değiştirir", "it erases, formats or partitions a disk"}
	blockWipe      = blockReason{"bütün klasörü, ev klasörünü ya da diski siler; silinecek klasörü adıyla yaz", "it deletes the whole folder, the home folder or the disk; name the folder to delete"}
	blockInline    = blockReason{"kodu komutun içine gömüyor; kodu bir dosyaya yazıp o dosyayı çalıştır", "it hides code inside the command; write the code to a file and run that file"}
	blockShell     = blockReason{"başka bir kabuğa metin veriyor; komutu doğrudan yaz", "it passes text to another shell; write the command itself"}
	blockFork      = blockReason{"bilgisayar kilitlenene kadar kendini çoğaltır", "it copies itself until the computer hangs"}
	blockChmod     = blockReason{"dosyayı herkese açar; yalnız gereken izni ver, örneğin chmod +x", "it opens the file to everybody; give only the right that is needed, for example chmod +x"}
	blockRemote    = blockReason{"başka bir bilgisayara kabuk açabilir", "it can open a shell to another computer"}
	blockAccounts  = blockReason{"bilgisayarın kullanıcı hesaplarını değiştirir", "it changes the user accounts of the computer"}
	blockRegistry  = blockReason{"Windows kayıt defterinden siler", "it deletes from the Windows registry"}
	blockRestore   = blockReason{"geri yükleme kopyalarını siler", "it deletes the restore copies of the computer"}
	blockBulk      = blockReason{"sormadan toplu siler; bir klasörü delete_file aracıyla sil", "it deletes in bulk without asking; delete a folder with the delete_file tool"}
	blockExpansion = blockReason{"$ ve ` burada çalışmaz; değeri ya da komutu doğrudan yaz", "$ and ` do not work here; write the value or the command itself"}
)

// rmTargetEnd matches what may legally follow a bare "/", "~", or "." target
// in an rm -rf command for it to still count as wiping that whole target:
// end of string, whitespace, or a shell operator/glob character. Using \b
// here (as the patterns below used to) is wrong — "/", "~", and "." are all
// non-word characters, so \b requires the *next* character to be a word
// character to form a boundary. At end of string (also non-word on that
// side) there is no boundary, so "rm -rf /", "rm -rf /*", "rm -rf ~", and
// "rm -rf ." never matched their own blacklist entry.
const rmTargetEnd = `(?:$|[\s;&|*])`

type wordRule struct {
	re      *regexp.Regexp
	windows bool // exists on Windows only
	reason  blockReason
}

// wordRules find a dangerous command anywhere in a text (lower case). They are
// for lines that hand text to a program that runs it; see runsText.
var wordRules = []wordRule{
	// -rf, -fr, -r -f: only the target counts here.
	{regexp.MustCompile(`\brm\s+(?:-\S+\s+)+(?:/|~/?|\.\.?/?)` + rmTargetEnd), false, blockWipe},
	{regexp.MustCompile(`\bdd\s`), false, blockDisk}, // dd (disk destroyer) followed by space
	{regexp.MustCompile(`\b(?:mkfs|fdisk|parted)\b`), false, blockDisk},
	{regexp.MustCompile(`\bchmod\s+777\b`), false, blockChmod},
	{regexp.MustCompile(`\b(?:sudo|sudoedit|pkexec|su|doas)\b`), false, blockAdmin},
	// "sh -c" and "bash -i" pass text to a shell; "./build.sh", "ls *.sh" and
	// "bash build.sh" do not.
	{regexp.MustCompile(`\b(?:sh|bash|zsh|dash)\s+-(?:[ci]\b|-command\b)`), false, blockShell},
	{regexp.MustCompile(`\bpython[23]?\s+-c\b`), false, blockInline},
	{regexp.MustCompile(`\b(?:node|perl|ruby|lua)\s+-e\b`), false, blockInline},
	{regexp.MustCompile(`\bphp\s+-r\b`), false, blockInline},
	{regexp.MustCompile(`\bnc\s+-[^ ]*e\b`), false, blockRemote},
	{regexp.MustCompile(`\bmkfifo\b`), false, blockRemote},
	{regexp.MustCompile(`\b(?:shutdown|reboot|halt|poweroff)\b`), false, blockPower},
	{regexp.MustCompile(`\bformat\s`), true, blockDisk},                        // format a volume
	{regexp.MustCompile(`\bdiskpart\b`), true, blockDisk},                      // partition editor
	{regexp.MustCompile(`\bdel\b[^\n]*\s/[sq]\b`), true, blockBulk},            // del /s or /q (recursive/quiet)
	{regexp.MustCompile(`\b(?:rd|rmdir)\b[^\n]*\s/s\b`), true, blockBulk},      // rd /s (recursive dir delete)
	{regexp.MustCompile(`\breg\s+delete\b`), true, blockRegistry},              // registry deletion
	{regexp.MustCompile(`\bvssadmin\s+delete\b`), true, blockRestore},          // delete shadow copies
	{regexp.MustCompile(`\bcipher\s+/w\b`), true, blockDisk},                   // wipe free space
	{regexp.MustCompile(`\bnet\s+(?:user|localgroup)\b`), true, blockAccounts}, // account manipulation
}

// forkBomb matches ":(){ :|:& };:", a function that starts itself twice.
var forkBomb = regexp.MustCompile(`:\s*(?:\(\s*\)\s*)?\{\s*:\s*\|\s*:\s*&[\s;:]*\}`)

// matchWords looks for a dangerous command anywhere in text, as it is written
// and as the shell reads it after removing quotes.
func matchWords(text string, windows bool) (blockReason, bool) {
	for _, candidate := range [2]string{text, dequoteForBlacklist(text)} {
		lower := strings.ToLower(candidate)
		for _, rule := range wordRules {
			if (windows || !rule.windows) && rule.re.MatchString(lower) {
				return rule.reason, true
			}
		}
	}
	return blockReason{}, false
}

// findBlocked says why a line never runs, or false.
func findBlocked(line string, windows bool) (blockReason, bool) {
	if forkBomb.MatchString(line) {
		return blockFork, true
	}
	toks, ok := lexShell(line, windows)
	commands := simpleCommands(toks, windows)
	for _, args := range commands {
		if reason, blocked := blockedProgram(args, windows); blocked {
			return reason, true
		}
	}
	// Backquotes, $( ) and a line that cannot be read hide their commands from
	// the lexer.
	search := !ok || strings.Contains(line, "`") || strings.Contains(line, "$(") || strings.Contains(line, "${")
	for _, args := range commands {
		search = search || runsText(args, windows)
	}
	if search {
		return matchWords(line, windows)
	}
	return blockReason{}, false
}

// shellKeywords stand before a command without changing which program runs.
var shellKeywords = map[string]bool{
	"{": true, "}": true, "!": true, "if": true, "then": true, "elif": true, "else": true, "fi": true,
	"do": true, "done": true, "while": true, "until": true, "time": true, "command": true,
	"builtin": true, "nohup": true, "esac": true,
}

// simpleCommands splits a line at its operators and drops redirections,
// assignments and keywords, so that each part starts with its program.
func simpleCommands(toks []shellToken, windows bool) [][]shellToken {
	var out [][]shellToken
	var args []shellToken
	add := func() {
		for len(args) > 0 {
			switch text := args[0].text; {
			case isAssignment(text):
				args = args[1:]
				continue
			case shellKeywords[text] && !windows:
				args = args[1:]
				for len(args) > 0 && strings.HasPrefix(args[0].text, "-") {
					args = args[1:]
				}
				continue
			}
			out = append(out, args)
			break
		}
		args = nil
	}
	for _, t := range toks {
		switch {
		case t.op != "":
			add()
		case !t.redirect:
			args = append(args, t)
		}
	}
	add()
	return out
}

// programName is the name of a program without its folder and extension.
func programName(word string, windows bool) string {
	name := commandName(word, windows)
	if windows {
		name = strings.TrimPrefix(name, "@") // @echo off
		for _, ext := range []string{".com", ".bat", ".cmd"} {
			name = strings.TrimSuffix(name, ext)
		}
	}
	return name
}

var ncRuns = regexp.MustCompile(`^(?:-[^-]*e\b|--(?:sh-)?exec)`)

// splitSwitches separates "del/s" into the program and its switch.
func splitSwitches(args []shellToken, windows bool) []shellToken {
	if !windows {
		return args
	}
	name, switches, ok := strings.Cut(args[0].text, "/")
	switch strings.ToLower(strings.TrimPrefix(name, "@")) {
	case "del", "erase", "rd", "rmdir", "format", "cipher":
		if ok {
			return append([]shellToken{{text: name}, {text: "/" + switches}}, args[1:]...)
		}
	}
	return args
}

// blockedProgram applies the rules to one simple command.
func blockedProgram(args []shellToken, windows bool) (blockReason, bool) {
	args = splitSwitches(args, windows)
	name, rest := programName(args[0].text, windows), args[1:]
	has := func(texts ...string) bool {
		for _, a := range rest {
			for _, t := range texts {
				if strings.EqualFold(a.text, t) {
					return true
				}
			}
		}
		return false
	}
	first := func(texts ...string) bool {
		for _, t := range texts {
			if len(rest) > 0 && strings.EqualFold(rest[0].text, t) {
				return true
			}
		}
		return false
	}

	switch name {
	case "sudo", "sudoedit", "doas", "pkexec", "su":
		return blockAdmin, true
	case "shutdown", "reboot", "halt", "poweroff":
		return blockPower, true
	case "dd", "fdisk", "parted":
		return blockDisk, true
	case "mkfifo":
		return blockRemote, true
	case "rm":
		if hasFlag(rest, "rR", "--recursive") {
			for _, a := range rest {
				if wipesAll(a.text) {
					return blockWipe, true
				}
			}
		}
	case "chmod":
		if has("777", "0777") {
			return blockChmod, true
		}
	case "nc", "ncat", "netcat":
		for _, a := range rest {
			if ncRuns.MatchString(a.text) {
				return blockRemote, true
			}
		}
	case "sh", "bash", "zsh", "dash":
		if first("-c", "-i", "--command") {
			return blockShell, true
		}
	case "python", "python2", "python3":
		if first("-c") {
			return blockInline, true
		}
	case "node", "perl", "ruby", "lua":
		if first("-e") {
			return blockInline, true
		}
	case "php":
		if first("-r") {
			return blockInline, true
		}
	}
	if name == "mkfs" || strings.HasPrefix(name, "mkfs.") {
		return blockDisk, true
	}
	if !windows {
		return blockReason{}, false
	}
	switch name {
	case "format", "diskpart":
		return blockDisk, true
	case "del", "erase":
		if hasSwitch(rest, "sq") {
			return blockBulk, true
		}
	case "rd", "rmdir":
		if hasSwitch(rest, "s") {
			return blockBulk, true
		}
	case "reg":
		if first("delete") {
			return blockRegistry, true
		}
	case "vssadmin":
		if first("delete") {
			return blockRestore, true
		}
	case "cipher":
		for _, a := range rest {
			if strings.HasPrefix(strings.ToLower(a.text), "/w") {
				return blockDisk, true
			}
		}
	case "net", "net1":
		if first("user", "localgroup") {
			return blockAccounts, true
		}
	}
	return blockReason{}, false
}

// hasSwitch looks for one of the letters among Windows switches: /s, /S/Q.
func hasSwitch(args []shellToken, letters string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a.text, "/") {
			continue
		}
		for _, sw := range strings.Split(strings.ToLower(a.text[1:]), "/") {
			if len(sw) == 1 && strings.Contains(letters, sw) {
				return true
			}
		}
	}
	return false
}

// wipesAll is true for the disk, the home folder, the folder itself and the one
// above it, also written as "//", "~/" or "/*".
func wipesAll(target string) bool {
	if all, ok := strings.CutSuffix(target, "/*"); ok {
		clean := path.Clean(all + "/")
		return clean == "/" || clean == "~"
	}
	switch path.Clean(target) {
	case "/", "~", "..":
		return true
	case ".":
		return target != ""
	}
	return false
}

// textRunners take a command, or the text of one, as their argument or input.
var textRunners = map[string]bool{
	// A name may stand between these and the command: exec -a x sudo, function f { sudo; }.
	"exec": true, "coproc": true, "function": true,
	"eval": true, "trap": true, "alias": true, "xargs": true, "parallel": true, "watch": true,
	"env": true, "timeout": true, "setsid": true, "stdbuf": true, "nice": true, "ionice": true,
	"chrt": true, "taskset": true, "strace": true, "ltrace": true, "gdb": true, "unshare": true,
	"nsenter": true, "chroot": true, "busybox": true, "toybox": true, "script": true, "flock": true,
	"tmux": true, "screen": true, "expect": true, "at": true, "batch": true, "crontab": true,
	"ssh": true, "systemctl": true, "loginctl": true, "systemd-run": true,
	"awk": true, "gawk": true, "mawk": true, "nawk": true, "vim": true, "vi": true, "nvim": true,
	"ex": true, "ed": true, "emacs": true, "sqlite3": true, "psql": true, "mysql": true,
}

// windowsRunners do the same in cmd.exe, whose if and for take their command
// without a separator before it.
var windowsRunners = map[string]bool{
	"if": true, "else": true, "for": true, "do": true, "start": true, "call": true,
	"forfiles": true, "runas": true, "wsl": true, "wmic": true, "schtasks": true,
	"cmd": true, "powershell": true, "pwsh": true,
}

// runnerFlags pass a command to a program that is harmless otherwise: find -exec,
// fd -x, go test -exec, rebase --exec.
var runnerFlags = map[string]bool{
	"-exec": true, "-execdir": true, "-ok": true, "-okdir": true, "--exec": true,
	"--exec-batch": true, "-toolexec": true, "--command": true, "--call": true,
}

var (
	// sedRuns finds sed's e command and the e flag of s///, which run text.
	sedRuns = regexp.MustCompile(`(?:^|[\s;{}0-9$])e(?:\s|$)|/[gpim0-9]*e[gpim0-9]*(?:$|[\s;}])`)
	// awkRuns finds what makes awk run a command.
	awkRuns = regexp.MustCompile(`system|getline|\||close`)
)

func isAwk(name string) bool { return strings.HasSuffix(name, "awk") && textRunners[name] }

// runsText reports whether a simple command runs text it is given.
func runsText(args []shellToken, windows bool) bool {
	first, rest := args[0], args[1:]
	name := programName(first.text, windows)
	if first.glob || first.brace { // {sudo,reboot}, /usr/bin/sud?
		return true
	}
	if textRunners[name] || (windows && windowsRunners[name]) || (shellNames[name] && !namesAScript(rest, windows)) {
		return true
	}
	for _, a := range rest {
		flag, _, _ := strings.Cut(a.text, "=")
		if runnerFlags[flag] {
			return true
		}
	}
	switch name {
	case "python", "python2", "python3", "node", "php", "lua", "deno", "bun", "osascript", "tclsh":
		return !namesAFile(rest) // the program comes from the pipe
	case "perl", "ruby":
		return !namesAFile(rest) || hasFlag(rest, "e", "--eval")
	case "sed", "gsed":
		for _, a := range rest {
			if sedRuns.MatchString(a.text) {
				return true
			}
		}
	case "fd", "fdfind":
		return hasFlag(rest, "xX", "--exec")
	case "npx", "npm", "pnpm", "yarn":
		return wordIn(rest, "-c")
	case "git":
		for _, a := range rest {
			// An alias that starts with "!" is a shell command.
			if strings.Contains(a.text, "=!") {
				return true
			}
		}
		return wordIn(rest, "foreach", "filter-branch") || (wordIn(rest, "bisect") && wordIn(rest, "run")) || (wordIn(rest, "rebase") && wordIn(rest, "-x"))
	}
	return false
}

// namesAFile is true for "python3 app.py" and "python3 -m http.server", false
// for "python3" and "python3 -".
func namesAFile(args []shellToken) bool {
	for _, a := range args {
		if !strings.HasPrefix(a.text, "-") {
			return true
		}
		if a.text == "--version" || a.text == "--help" {
			return true
		}
	}
	return false
}

// expandsText reports whether the shell would replace a part of the line: $NAME,
// $( ), a backquote. A "$" that the shell leaves alone and that means nothing to
// a program running the text either is fine: the end of a pattern ('foo$'), a
// column in awk ('{print $1}').
func expandsText(line string, windows bool) bool {
	if !strings.ContainsAny(line, "$`") {
		return false
	}
	if windows || strings.ContainsAny(line, "`#") || strings.Contains(line, "<<") {
		return true // a comment or a here-document moves the quotes
	}
	toks, ok := lexShell(line, windows)
	if !ok {
		return true
	}
	for _, args := range simpleCommands(toks, windows) {
		if !runsText(args, windows) {
			continue
		}
		if !isAwk(programName(args[0].text, windows)) {
			return true
		}
		for _, a := range args[1:] {
			if strings.Contains(a.text, "{") && awkRuns.MatchString(a.text) {
				return true
			}
		}
	}

	const (
		plain = iota
		single
		double
	)
	quote := plain
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '\'' && quote == plain:
			quote = single
		case c == '\'' && quote == single, c == '"' && quote == double:
			quote = plain
		case c == '"' && quote == plain:
			quote = double
		case c == '\\' && quote != single:
			i++
			if i < len(line) && line[i] == '$' && !harmlessDollar(line[i+1:]) {
				return true
			}
		case c == '$':
			if quote != single || !harmlessDollar(line[i+1:]) {
				return true
			}
		}
	}
	return false
}

// harmlessDollar looks at what follows a "$" the shell does not expand.
func harmlessDollar(rest string) bool {
	if rest == "" {
		return true
	}
	if rest[0] >= '0' && rest[0] <= '9' {
		return true
	}
	if strings.HasPrefix(rest, "NF") || strings.HasPrefix(rest, "NR") {
		rest = rest[2:]
		return rest == "" || strings.IndexByte(" \t+-*/,;)}'\"", rest[0]) >= 0
	}
	return strings.IndexByte(" \t/|),;:'\"\\]}", rest[0]) >= 0
}

func isBlacklisted(cmd string) (string, bool) {
	return blockedOn(cmd, runtime.GOOS == "windows")
}

func blockedOn(cmd string, windows bool) (string, bool) {
	if reason, blocked := findBlocked(cmd, windows); blocked {
		return reason.String(), true
	}
	if expandsText(cmd, windows) {
		return blockExpansion.String(), true
	}
	return "", false
}

// CheckBlacklist exposes the same dangerous-command guard run_command uses,
// including the shell-substitution ($ `) block. Appropriate for a command
// string built from live LLM/user input at call time, where that
// substitution block is a real injection defense. The text says why, in the
// interface language.
func CheckBlacklist(cmd string) (string, bool) {
	return isBlacklisted(cmd)
}

// CheckDestructivePatterns checks cmd against only the fixed destructive-
// command rules (rm -rf /, mkfs, sudo, fork bombs, ...) — not the
// shell-substitution ($ `) block CheckBlacklist also applies. For callers
// whose command string is author-trusted static content rather than
// something assembled from live input (e.g. a skill manifest's own
// `command:` field, chosen when the skill was written/installed), that
// substitution block would reject legitimate $VAR usage — including the
// MEMO_SKILL_NAME/MEMO_PROJECT_DIR env vars this codebase itself passes to
// skill tool processes — without adding real protection, since there is no
// LLM-controlled string being interpolated into the command at call time.
func CheckDestructivePatterns(cmd string) (string, bool) {
	reason, blocked := findBlocked(cmd, runtime.GOOS == "windows")
	if !blocked {
		return "", false
	}
	return reason.String(), true
}
