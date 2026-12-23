package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// CommandWaitDelay is how long Wait keeps draining a finished command's pipes
// before closing them and giving up on a background process that inherited
// them. See PrepareCommand for what this actually prevents.
const CommandWaitDelay = 3 * time.Second

// BackgroundProcessNote is prepended to the output of a command that exited
// but left a child running (a server started with "&"). It tells the model
// what happened so it doesn't retry the same command believing it hung.
const BackgroundProcessNote = "Note: the command exited but left a background process running (its output pipes stayed open). It was not killed; anything it printed after this point is not captured. If you started a server this way, it is running."

// DefaultToolTimeout is the maximum execution time for any single tool call.
const DefaultToolTimeout = 60 * time.Second

// RunCommandArgs represents arguments for run_command tool.
type RunCommandArgs struct {
	Command string `json:"command"`
	CWD     string `json:"cwd"`
}

// rmTargetEnd matches what may legally follow a bare "/", "~", or "." target
// in an rm -rf command for it to still count as wiping that whole target:
// end of string, whitespace, or a shell operator/glob character. Using \b
// here (as the patterns below used to) is wrong — "/", "~", and "." are all
// non-word characters, so \b requires the *next* character to be a word
// character to form a boundary. At end of string (also non-word on that
// side) there is no boundary, so "rm -rf /", "rm -rf /*", "rm -rf ~", and
// "rm -rf ." never matched their own blacklist entry.
const rmTargetEnd = `(?:$|[\s;&|*])`

var blacklistedPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\brm\s+-rf\s+/` + rmTargetEnd),
	regexp.MustCompile(`\brm\s+-rf\s+~` + rmTargetEnd),
	regexp.MustCompile(`\brm\s+-rf\s+\.` + rmTargetEnd),
	regexp.MustCompile(`\bdd\s`), // dd (disk destroyer) followed by space
	regexp.MustCompile(`\bmkfs\b`),
	regexp.MustCompile(`\bfdisk\b`),
	regexp.MustCompile(`\bparted\b`),
	regexp.MustCompile(`\bchmod\s+777\b`),
	regexp.MustCompile(`\bsudo\b`),
	regexp.MustCompile(`\bpkexec\b`),
	regexp.MustCompile(`:\{\s*:\|\s*:\s*&\s*;?\s*:\s*\}`), // fork bomb
	// Block interactive/code-exec shell invocations but NOT .sh file references.
	// Patterns like "sh -c" or "bash -i" are shell escape vectors;
	// references like "./build.sh" or "ls *.sh" are legitimate.
	// Also block absolute-path variants: /bin/sh -c, /usr/bin/bash -i, etc.
	regexp.MustCompile(`\bsh\s+-[ci]\b`),
	regexp.MustCompile(`\bbash\s+-[ci]\b`),
	regexp.MustCompile(`\bzsh\s+-[ci]\b`),
	regexp.MustCompile(`\bdash\s+-[ci]\b`),
	regexp.MustCompile(`(?:^|[\s;&|])(?:\S*[/\\])?sh\s+-[ci]\b`),
	regexp.MustCompile(`(?:^|[\s;&|])(?:\S*[/\\])?bash\s+-[ci]\b`),
	// Block code execution via interpreters.
	regexp.MustCompile(`\bpython[23]?\s+-c\b`),
	regexp.MustCompile(`\bnode\s+-e\b`),
	regexp.MustCompile(`\bperl\s+-e\b`),
	regexp.MustCompile(`\bruby\s+-e\b`),
	regexp.MustCompile(`\bphp\s+-r\b`),
	regexp.MustCompile(`\blua\s+-e\b`),
	// Block privilege escalation.
	regexp.MustCompile(`\bsu\b`),
	regexp.MustCompile(`\bdoas\b`),
	regexp.MustCompile(`\bnc\s+-[^ ]*e\b`),
	regexp.MustCompile(`\bmkfifo\b`),
	regexp.MustCompile(`\bshutdown\b`),
	regexp.MustCompile(`\breboot\b`),
	regexp.MustCompile(`\bhalt\b`),
	regexp.MustCompile(`\bpoweroff\b`),
	// Windows-specific destructive commands (run_command uses `cmd /C` there).
	regexp.MustCompile(`\bformat\s`),                        // format a volume
	regexp.MustCompile(`\bdiskpart\b`),                      // partition editor
	regexp.MustCompile(`\bdel\b[^\n]*\s/[sq]\b`),            // del /s or /q (recursive/quiet)
	regexp.MustCompile(`\b(rd|rmdir)\b[^\n]*\s/s\b`),        // rd /s (recursive dir delete)
	regexp.MustCompile(`\breg\s+delete\b`),                  // registry deletion
	regexp.MustCompile(`\bvssadmin\s+delete\b`),             // delete shadow copies
	regexp.MustCompile(`\bcipher\s+/w\b`),                   // wipe free space
	regexp.MustCompile(`\b(net\s+user|net\s+localgroup)\b`), // account manipulation
	// Block long-option shell escape variants.
	regexp.MustCompile(`\bsh\s+--command\b`),
	regexp.MustCompile(`\bbash\s+--command\b`),
	regexp.MustCompile(`\bzsh\s+--command\b`),
	regexp.MustCompile(`\bdash\s+--command\b`),
}

// shellSubstitutionChars matches characters commonly used for shell command
// substitution / evaluation. run_command is intentionally not a full shell, so
// we reject these to reduce injection risk.
var shellSubstitutionChars = regexp.MustCompile("[\\$\\`\\`]")

// dequoteForBlacklist approximates bash's quote-removal step (word-boundary
// preserved, quote characters and unquoted backslash-escapes dropped) well
// enough to defeat the "split a blacklisted word across quotes so it never
// appears as a contiguous substring" bypass — e.g. rm -rf "/" (the pattern
// requires "/" to be whitespace-adjacent; the quote breaks that), s''udo or
// s\u\d\o (bash concatenates/unescapes these into the literal word "sudo"
// before executing, but the raw string never contains that substring).
// This is a detection aid only, run in ADDITION to the raw-string check
// below, not a real shell lexer — it does not change what actually runs.
// A command that already contains a blacklisted word as plain text matched
// before this existed and still does; this only adds matches for the
// deliberately-quote-split case, so it introduces no new false positive
// beyond what the existing raw substring check already produces for the
// same words used unsplit.
func dequoteForBlacklist(cmd string) string {
	var b strings.Builder
	b.Grow(len(cmd))
	inSingle, inDouble := false, false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
				continue
			}
			b.WriteByte(c)
		case inDouble:
			if c == '"' {
				inDouble = false
				continue
			}
			if c == '\\' && i+1 < len(cmd) {
				switch cmd[i+1] {
				case '"', '\\', '$', '`':
					b.WriteByte(cmd[i+1])
					i++
					continue
				}
			}
			b.WriteByte(c)
		default:
			switch c {
			case '\'':
				inSingle = true
			case '"':
				inDouble = true
			case '\\':
				if i+1 < len(cmd) {
					b.WriteByte(cmd[i+1])
					i++
				}
			default:
				b.WriteByte(c)
			}
		}
	}
	return b.String()
}

func isBlacklisted(cmd string) (string, bool) {
	// Checked against both the raw command and its quote-stripped form: a
	// quoting trick (rm -rf "/", s''udo) that hides a blacklisted word from
	// the raw string is still caught via the dequoted candidate.
	for _, candidate := range [2]string{cmd, dequoteForBlacklist(cmd)} {
		cmdLower := strings.ToLower(candidate)
		for _, re := range blacklistedPatterns {
			if re.MatchString(cmdLower) {
				return re.String(), true
			}
		}
		if shellSubstitutionChars.MatchString(candidate) {
			return "shell substitution characters ($ `) are not allowed", true
		}
	}
	return "", false
}

// commandPathSeparators are shell metacharacters that can separate or wrap a
// path-like argument inside a command string ("cat /etc/passwd && whoami").
// Replaced with spaces before splitting on whitespace, so a path token isn't
// left glued to its neighbor.
var commandPathSeparators = regexp.MustCompile("[;&|()<>`]")

// extractPathTokens returns every whitespace-separated argument in command
// that looks like a filesystem path reference (absolute, "~"-relative, or
// using ".." traversal) — a cheap, tokenizer-free heuristic, not a full
// shell parse. False positives (a non-path argument that happens to contain
// '/', e.g. a URL or a Go module path) are harmless here: they just get
// resolved and checked against the protected-paths list like any other
// candidate, and legitimately fail to match.
func extractPathTokens(command string) []string {
	normalized := commandPathSeparators.ReplaceAllString(command, " ")
	fields := strings.Fields(normalized)
	tokens := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.Trim(f, `"'`)
		// BUG-L2: a "--flag=/path/value"-shaped argument's actual path is
		// the part after "=" (e.g. "--file=/etc/passwd") — the raw token
		// isn't absolute on its own, so commandTargetsProtectedPath used to
		// join it against workingDir instead of recognizing it as pointing
		// at /etc, letting a protected-path target slip through disguised
		// behind a flag. Extract the suffix as the candidate instead of the
		// whole "--flag=..." token whenever it looks path-like.
		if idx := strings.LastIndex(f, "="); idx >= 0 && idx < len(f)-1 {
			if v := f[idx+1:]; strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~") || strings.Contains(v, "/") {
				tokens = append(tokens, v)
				continue
			}
		}
		if strings.HasPrefix(f, "/") || strings.HasPrefix(f, "~") || strings.Contains(f, "/") {
			tokens = append(tokens, f)
		}
	}
	return tokens
}

// commandTargetsProtectedPath scans command for a path-like argument that
// resolves — absolute as-is, "~" expanded to the home directory, anything
// else joined against workingDir (so "../../etc/passwd" traversal is caught
// too) — outside basePath AND under one of defaultProtectedPaths(). This
// mirrors validatePath's actual two-step check (file.go): a resolved path is
// only compared against the protected list once it's already established to
// fall outside the project directory, so an ordinary relative path *inside*
// the project (e.g. "./...") is never flagged just because the project
// itself happens to live under a protected prefix like "/home/". Returns the
// first offending token found, if any.
func commandTargetsProtectedPath(command, workingDir, basePath string) (string, bool) {
	homeDir, _ := os.UserHomeDir()
	// "cd frontend && cat ../README.md" never leaves the project.
	relativeOK := relativePathsStayInside(command, workingDir, basePath)
	for _, tok := range extractPathTokens(command) {
		if relativeOK && !strings.HasPrefix(tok, "~") && !filepath.IsAbs(tok) {
			continue
		}
		resolved := tok
		if strings.HasPrefix(resolved, "~") {
			if homeDir == "" {
				continue
			}
			resolved = homeDir + resolved[1:]
		}
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(workingDir, resolved)
		}
		resolved = filepath.Clean(resolved)

		rel, relErr := filepath.Rel(basePath, resolved)
		outside := relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
		if !outside {
			continue // inside the project directory — allowed
		}

		if isHarmlessDevice(resolved) {
			continue
		}

		cmp := resolved
		if runtime.GOOS == "windows" {
			cmp = strings.ToLower(resolved)
		}
		for _, protected := range defaultProtectedPaths() {
			needle := protected
			if runtime.GOOS == "windows" {
				needle = strings.ToLower(protected)
			}
			if strings.HasPrefix(cmp, needle) {
				return tok, true
			}
		}
	}
	return "", false
}

// harmlessDevices are the character devices that appear in ordinary shell
// idiom and carry no data the sandbox is protecting. /dev/ as a whole stays
// blocked (/dev/sda, /dev/mem, /dev/input/*), but rejecting "2>/dev/null"
// was pure friction: seen live, a task's model wrote a perfectly normal
// "pkill -f x 2>/dev/null; ..." three times in a row, each rejected with
// "command references /dev/null, outside the project directory", burning
// three model round-trips before it gave up and dropped the redirect.
var harmlessDevices = map[string]bool{
	"/dev/null":    true,
	"/dev/zero":    true,
	"/dev/full":    true,
	"/dev/random":  true,
	"/dev/urandom": true,
	"/dev/stdin":   true,
	"/dev/stdout":  true,
	"/dev/stderr":  true,
	"/dev/tty":     true,
}

func isHarmlessDevice(resolved string) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	// /dev/fd/N and /proc/self/fd/N are the same class of thing: the process's
	// own descriptors, not somebody else's data.
	if strings.HasPrefix(resolved, "/dev/fd/") || strings.HasPrefix(resolved, "/proc/self/fd/") {
		return true
	}
	return harmlessDevices[resolved]
}

// CheckBlacklist exposes the same dangerous-command guard run_command uses,
// including the shell-substitution ($ `) block. Appropriate for a command
// string built from live LLM/user input at call time, where that
// substitution block is a real injection defense.
func CheckBlacklist(cmd string) (string, bool) {
	return isBlacklisted(cmd)
}

// CheckDestructivePatterns checks cmd against only the fixed destructive-
// command patterns (rm -rf /, mkfs, sudo, fork bombs, ...) — not the
// shell-substitution ($ `) block CheckBlacklist also applies. For callers
// whose command string is author-trusted static content rather than
// something assembled from live input (e.g. a skill manifest's own
// `command:` field, chosen when the skill was written/installed), that
// substitution block would reject legitimate $VAR usage — including the
// MEMO_SKILL_NAME/MEMO_PROJECT_DIR env vars this codebase itself passes to
// skill tool processes — without adding real protection, since there is no
// LLM-controlled string being interpolated into the command at call time.
func CheckDestructivePatterns(cmd string) (string, bool) {
	cmdLower := strings.ToLower(cmd)
	for _, re := range blacklistedPatterns {
		if re.MatchString(cmdLower) {
			return re.String(), true
		}
	}
	return "", false
}

// PrepareCommand builds a sandboxed *exec.Cmd for running `command` (via
// the platform shell) in workingDir, with a minimal explicit environment
// (no os.Environ() passthrough) — the same construction run_command uses.
// execCtx carries either ctx's own deadline or, if ctx has none, a fresh
// DefaultToolTimeout deadline; callers that need to distinguish a timeout
// from an ordinary failure after cmd.Run() returns should check
// execCtx.Err() == context.DeadlineExceeded. cancel is always non-nil and
// must be deferred by the caller.
func PrepareCommand(ctx context.Context, command, workingDir string) (cmd *exec.Cmd, execCtx context.Context, cancel context.CancelFunc) {
	execCtx = ctx
	cancel = func() {}
	if _, ok := ctx.Deadline(); !ok {
		execCtx, cancel = context.WithTimeout(ctx, DefaultToolTimeout)
	}

	homeDir, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(execCtx, "cmd", "/C", command)
		userProfile := os.Getenv("USERPROFILE")
		if userProfile == "" {
			userProfile = homeDir
		}
		temp := os.Getenv("TEMP")
		if temp == "" {
			temp = os.TempDir()
		}
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"USERPROFILE=" + userProfile,
			"SystemRoot=" + os.Getenv("SystemRoot"),
			"USERNAME=" + os.Getenv("USERNAME"),
			"TEMP=" + temp,
			"TMP=" + temp,
			"COMSPEC=" + os.Getenv("COMSPEC"),
			"HOMEDRIVE=" + os.Getenv("HOMEDRIVE"),
			"HOMEPATH=" + os.Getenv("HOMEPATH"),
		}
	} else {
		cmd = exec.CommandContext(execCtx, "bash", "-c", command)
		userPath := os.Getenv("PATH")
		if userPath == "" {
			userPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
		}
		home := os.Getenv("HOME")
		if home == "" {
			home = homeDir
		}
		user := os.Getenv("USER")
		if user == "" {
			user = os.Getenv("USERNAME")
		}
		cmd.Env = []string{
			"PATH=" + userPath,
			"HOME=" + home,
			"USER=" + user,
			"LANG=en_US.UTF-8",
		}
	}
	cmd.Dir = workingDir

	// A command that backgrounds something ("python3 server.py &") leaves the
	// grandchild holding the stdout/stderr pipes this Cmd hands out. os/exec's
	// Wait blocks until every writer closes them, so `cmd.Run()` sat there
	// forever even though bash itself had exited — and because the shell was
	// already gone, the context deadline had nothing left to kill. Live, this
	// froze a whole Self-Driving list on item 1: the tool never returned, the
	// worker turn never ended, and the card just said "No response".
	//
	// WaitDelay bounds exactly that wait: once the process has exited (or ctx
	// is done), give the pipes a moment to drain, then close them and return
	// whatever was captured. Cancel kills the process *group* so a timeout
	// takes the background children with it instead of orphaning them.
	cmd.WaitDelay = CommandWaitDelay
	cmd.SysProcAttr = newSysProcAttr()
	cmd.Cancel = func() error { return killProcessGroup(cmd) }

	return cmd, execCtx, cancel
}

// RunCapturingOutput runs cmd and returns what it wrote to stdout/stderr.
//
// The capture goes through temp *files*, not bytes.Buffers, and that is the
// whole point. Assigning an io.Writer to cmd.Stdout makes os/exec create an
// OS pipe plus a copier goroutine, and Wait blocks until every writer closes
// the pipe — including a grandchild the command backgrounded. Live, a model
// testing the app it had just written ran
//
//	python3 blog.py 8080 &
//
// and run_command never returned: bash had exited, but the server held the
// pipe, and the context deadline could only kill the shell that was already
// gone. WaitDelay (set in PrepareCommand) puts a ceiling on that, but it
// unblocks Wait by *closing* the pipes, which then kills the background
// process with SIGPIPE the first time it logs a request — turning "your
// server is running" into "your server died a second later".
//
// An *os.File is passed to the child as a plain fd: no pipe, no copier, so
// Wait returns as soon as the shell itself exits, and whatever the background
// process keeps writing lands harmlessly in a file nobody reads. The files are
// unlinked before returning; a child still holding one writes into an unlinked
// inode that disappears when it exits.
func RunCapturingOutput(cmd *exec.Cmd) (stdout, stderr string, runErr error) {
	outF, errF, cleanup, err := newCaptureFiles()
	if err != nil {
		// Fall back to in-memory capture rather than failing the tool call.
		var ob, eb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &ob, &eb
		runErr = cmd.Run()
		return ob.String(), eb.String(), runErr
	}
	defer cleanup()

	cmd.Stdout = outF
	cmd.Stderr = errF
	runErr = cmd.Run()

	return readCapture(outF), readCapture(errF), runErr
}

// newCaptureFiles creates the two temp files RunCapturingOutput writes into,
// already unlinked from the directory tree on Unix so nothing is left behind
// even if this process dies.
func newCaptureFiles() (outF, errF *os.File, cleanup func(), err error) {
	outF, err = os.CreateTemp("", "memo-cmd-out-*")
	if err != nil {
		return nil, nil, nil, err
	}
	errF, err = os.CreateTemp("", "memo-cmd-err-*")
	if err != nil {
		outF.Close()
		os.Remove(outF.Name())
		return nil, nil, nil, err
	}
	return outF, errF, func() {
		outName, errName := outF.Name(), errF.Name()
		outF.Close()
		errF.Close()
		os.Remove(outName)
		os.Remove(errName)
	}, nil
}

// readCapture reads a capture file from the start, capped so a runaway
// background writer can't be slurped into memory whole. FormatCommandOutput
// applies the real, user-facing truncation on top.
func readCapture(f *os.File) string {
	const maxCapture = 10 * 1024 * 1024
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, maxCapture))
	if err != nil {
		return string(b)
	}
	return string(b)
}

// FormatCommandOutput renders captured stdout/stderr into the truncated
// STDOUT/STDERR text returned to the LLM — shared by run_command and
// internal/skill's tool executor so both truncate/report identically.
func FormatCommandOutput(runErr error, timedOut bool, stdout, stderr string) string {
	var result strings.Builder
	if runErr != nil {
		if timedOut {
			result.WriteString("Command timed out\n")
		} else {
			fmt.Fprintf(&result, "Command failed with error: %v\n", runErr)
		}
	}

	// Truncate COMBINED output if it exceeds the 10MB limit.
	// We proportionally preserve stdout and stderr rather than truncating independently.
	const maxSize = 10 * 1024 * 1024
	total := len(stdout) + len(stderr)
	if total > maxSize {
		result.WriteString("\n... Output truncated, exceeded 10MB limit ...\n")
		ratio := float64(maxSize) / float64(total)
		outLimit := int(float64(len(stdout)) * ratio)
		errLimit := int(float64(len(stderr)) * ratio)
		if outLimit < len(stdout) {
			stdout = stdout[:outLimit]
		}
		if errLimit < len(stderr) {
			stderr = stderr[:errLimit]
		}
	}

	if stdout != "" {
		fmt.Fprintf(&result, "STDOUT:\n%s\n", stdout)
	}
	if stderr != "" {
		fmt.Fprintf(&result, "STDERR:\n%s\n", stderr)
	}

	if result.Len() == 0 {
		return "(Command executed successfully with no output)"
	}
	return result.String()
}

// checkCommand applies run_command's fixed limits, the ones no approval lifts,
// and resolves the working directory. approved is true when a person allowed
// this exact command after being told that it leaves the project folder.
func checkCommand(args RunCommandArgs, basePath string, approved bool) (workingDir string, err error) {
	// Resolve CWD
	if args.CWD != "" {
		if filepath.IsAbs(args.CWD) {
			workingDir = args.CWD
		} else {
			workingDir = filepath.Join(basePath, args.CWD)
		}
	} else {
		workingDir = basePath
	}

	// Security: validate CWD is inside basePath regardless of whether it exists yet.
	realCWD, err := filepath.EvalSymlinks(workingDir)
	if err != nil {
		if os.IsNotExist(err) {
			// The dir doesn't exist yet — resolve as much of the path as
			// actually exists instead of falling back to it unresolved
			// (BUG-C1, same gap as validatePath in file.go): an existing
			// ancestor directory earlier in the path could itself be a
			// symlink pointing outside basePath, and a bare Clean(path)
			// fallback left that completely unresolved, defeating the Rel
			// check below.
			realCWD = resolveExistingAncestor(workingDir)
		} else {
			// On Windows the caller may lack SeCreateSymbolicLinkPrivilege
			// to resolve a junction point — fall back to Clean path same as
			// before; the Rel check below still enforces the boundary as
			// best it can without that resolution.
			realCWD = filepath.Clean(workingDir)
		}
	}
	rel, relErr := filepath.Rel(basePath, realCWD)
	if relErr != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("cwd %q is outside the project directory — only %s is accessible.%s", workingDir, basePath, OutsideSandboxHint)
	}
	workingDir = realCWD

	// Security: Blacklist check
	if pattern, blocked := isBlacklisted(args.Command); blocked {
		return "", fmt.Errorf("command is blacklisted for safety: %s", pattern)
	}

	// Security: reject any path-like argument inside the command string that
	// resolves under a protected system directory — the same boundary
	// validatePath already enforces for read_file/write_file/list_directory.
	// Without this, run_command was a complete bypass of that boundary: cwd
	// was validated but nothing stopped e.g. "cat /etc/shadow" or
	// "cat ~/.ssh/id_rsa" from reading straight through it (BUG-M7).
	if target, blocked := commandTargetsProtectedPath(args.Command, workingDir, basePath); blocked {
		return "", fmt.Errorf("access denied: command references %q, outside the project directory — only %s is accessible.%s", target, basePath, OutsideSandboxHint)
	}

	// "cd .." or a bare "cd" reaches the same places without naming them. A
	// person who saw the command may allow it; nothing else can.
	if !approved {
		if target, blocked := commandWalksOut(args.Command, workingDir, basePath); blocked {
			return "", fmt.Errorf("access denied: %q leaves the project directory — only %s is accessible.%s", target, basePath, OutsideSandboxHint)
		}
	}
	return workingDir, nil
}

// CommandRefusal returns the error run_command gives for this call whatever the
// person answers, or nil. Asking about such a call would be pointless.
func CommandRefusal(argsJSON json.RawMessage, basePath string) error {
	var args RunCommandArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	_, err := checkCommand(args, basePath, true)
	return err
}

// RunCommandPreview is what a permission question shows: the whole command, the
// folder it runs in, and a warning when it leaves the project or deletes much.
func RunCommandPreview(argsJSON json.RawMessage, basePath string) (string, error) {
	var args RunCommandArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if err := CommandRefusal(argsJSON, basePath); err != nil {
		return "", err
	}
	dir := basePath
	if args.CWD != "" {
		dir = args.CWD
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(basePath, dir)
		}
	}
	text := args.Command + "\n" + fmt.Sprintf(T("Klasör: %s", "Folder: %s"), dir)
	switch risk := AssessCommand(argsJSON, basePath); risk.Kind {
	case RiskOutside:
		text += "\n" + fmt.Sprintf(T("Dikkat: proje klasörünün dışına çıkıyor (%s)", "Warning: it leaves the project folder (%s)"), risk.Detail)
	case RiskDestructive:
		text += "\n" + fmt.Sprintf(T("Dikkat: kalıcı olarak siliyor ya da geri alıyor (%s); Memo bunu geri alamaz", "Warning: it deletes or discards for good (%s); Memo cannot undo it"), risk.Detail)
	case RiskOpaque:
		text += "\n" + fmt.Sprintf(T("Dikkat: bir metni komut olarak çalıştırıyor (%s)", "Warning: it runs a piece of text as commands (%s)"), risk.Detail)
	}
	return text, nil
}

func RunCommand(ctx context.Context, argsJSON json.RawMessage, basePath string, createBackup func(string) error) (string, error) {
	var args RunCommandArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	workingDir, err := checkCommand(args, basePath, commandApproved(ctx))
	if err != nil {
		return "", err
	}

	// PrepareCommand honors the caller's own deadline (e.g. the pipeline's
	// 120s per-tool budget) instead of silently truncating it to
	// DefaultToolTimeout; it only falls back to DefaultToolTimeout when the
	// caller passed no deadline at all.
	cmd, execCtx, cancel := PrepareCommand(ctx, args.Command, workingDir)
	defer cancel()

	stdout, stderr, runErr := RunCapturingOutput(cmd)
	timedOut := execCtx.Err() == context.DeadlineExceeded

	// The command finished but left a background process holding its pipes
	// (a started server, a daemonised worker). That is not a failure — report
	// it as what it is, with the output captured so far, instead of surfacing
	// Go's internal "WaitDelay expired" as a command error.
	if errors.Is(runErr, exec.ErrWaitDelay) && !timedOut {
		return BackgroundProcessNote + "\n" + FormatCommandOutput(nil, false, stdout, stderr), nil
	}

	return FormatCommandOutput(runErr, timedOut, stdout, stderr), nil
}

// readOnlyCommandAllowlist is the set of command prefixes a read-only
// sub-agent may run. Matching is prefix-anchored on the trimmed command
// string, so "go test ./..." is allowed but "go run x.go" and
// "gofmt -w ." are not. This is not a syscall sandbox — `go test` can still
// write files — it only removes the obvious mutation paths.
//
// "python3 <script>.py" / "python3 -c ..." are deliberately NOT here: either
// one is arbitrary code execution disguised as "running a test", which is
// exactly what the read-only boundary exists to stop. A test-runner that
// wrote its own check as a bare script must be told to invoke it through
// pytest/unittest instead, not have the script itself allowlisted.
var readOnlyCommandAllowlist = []string{
	"go test", "go build", "go vet", "go doc", "go list", "go env",
	"git status", "git diff", "git log", "git show", "git branch", "git blame",
	"ls", "cat", "head", "tail", "wc", "file", "stat", "tree",
	"rg", "grep", "find", "fd", "which", "lsof",
	"flutter analyze", "flutter test", "dart analyze",
	"npm test", "npm run test", "pnpm test", "yarn test",
	"pytest", "python -m pytest", "python3 -m pytest",
	"python -m unittest", "python3 -m unittest",
	// Handled specially in isReadOnlyCommand — this entry is a marker, not a
	// plain prefix — see isAllowedReadOnlyCurl.
	"curl",
}

// curlURLPattern extracts bare http(s):// URL tokens from a shell command
// string — good enough for the safety check below without a full shell
// parse.
var curlURLPattern = regexp.MustCompile(`https?://([^/\s'"]+)`)

// curlNoTargetOutputFlags are curl flags that write the response to disk
// and have NO safe form — -O/--remote-name always derive a real filename
// from the URL and write it, no matter what follows on the command line.
// A read-only sub-agent's curl is meant only for polling a server the
// coder just started, never for writing a file — see
// isAllowedReadOnlyCurl. -o/--output are handled separately below since
// they have one legitimate form ("-o /dev/null", discarding the body —
// exactly what TestRunCommandReadOnly_CurlReachesTheSandboxedServer/the
// live incident isAllowedReadOnlyCurl's own doc comment describes use).
var curlNoTargetOutputFlags = map[string]bool{
	"-O": true, "--remote-name": true, "--remote-name-all": true,
	"-J": true, "--remote-header-name": true, "--output-dir": true,
}

// curlDiscardTargets are the only arguments to -o/--output this tool
// accepts — writing anywhere else is a real file write inside the
// project, violating the single-writer invariant (see
// isAllowedReadOnlyCurl's doc comment).
var curlDiscardTargets = map[string]bool{
	"/dev/null": true, "NUL": true, "nul": true,
}

// isAllowedReadOnlyCurl reports whether cmd is a curl invocation that only
// ever talks to localhost — the one legitimate need a read-only test-runner
// has for curl (verifying a server the coder just started), without opening
// the door to a read-only sub-agent exfiltrating file contents or repo
// secrets to an attacker-controlled URL. Found missing live: a Self-Driving
// run's test-runner tried "curl -s -o /dev/null -w ... http://127.0.0.1:PORT/"
// and gave up after three rejections — but a blanket "curl" prefix (the
// first fix attempted here) turned out to allow curl to ANY host, which
// TestRunCommandReadOnly_RejectsNonAllowlisted already existed specifically
// to catch ("curl http://x" must be denied) — so the allowlist below still
// admits curl by prefix, and this second check narrows what it may target.
func isAllowedReadOnlyCurl(cmd string) bool {
	c := strings.TrimSpace(cmd)
	if c != "curl" && !strings.HasPrefix(c, "curl ") {
		return false
	}
	// Never allow writing the response to a real file: -o/-O and friends
	// let a read-only sub-agent (analyzer/reviewer/test-runner, run in
	// parallel with each other per SubAgentOrchestrator's Phase 2,
	// subagent.go) write a file inside the project — violating the
	// single-writer invariant the orchestrator's whole race-freedom design
	// assumes ("the coder is the ONLY sub-agent allowed to write files").
	// That the write target can't escape the project directory
	// (commandTargetsProtectedPath) is a different, already-enforced
	// property from write-exclusivity. -o/--output specifically to
	// /dev/null (discarding the body, not writing anything) stays allowed
	// — that's the actual, live, legitimate use case this tool exists for.
	// Token-based, like the rest of this file's "good enough without a
	// full shell parse" checks — a glued short option ("-o/tmp/x" with no
	// space) is not recognized as -o at all here and slips through
	// unexamined; realistic tool-call syntax (and every example in this
	// codebase's own tests) always uses the spaced form.
	if strings.Contains(c, ">") {
		return false
	}
	toks := strings.Fields(c)
	for i, tok := range toks {
		if curlNoTargetOutputFlags[tok] {
			return false
		}
		if tok == "-o" || tok == "--output" {
			if i+1 >= len(toks) || !curlDiscardTargets[toks[i+1]] {
				return false
			}
		}
	}
	matches := curlURLPattern.FindAllStringSubmatch(c, -1)
	if len(matches) == 0 {
		// No http(s):// URL at all — "curl --help", a malformed invocation,
		// etc. Nothing to exfiltrate to; let RunCommand's own execution
		// report the real error.
		return true
	}
	for _, m := range matches {
		host := m[1]
		if i := strings.IndexAny(host, ":/"); i >= 0 {
			host = host[:i]
		}
		switch strings.ToLower(host) {
		case "127.0.0.1", "localhost", "::1", "0.0.0.0":
		default:
			return false
		}
	}
	return true
}

// readOnlyUnsafeFlags are flags on otherwise read-only allowlisted binaries
// (find, go test/build/vet/list, git log/diff/show) that execute arbitrary
// commands or write files to disk. Checked token-by-token (with leading
// dashes and any "=..." value stripped) for non-curl allowlisted commands.
var readOnlyUnsafeFlags = map[string]bool{
	"exec": true, "execdir": true, "ok": true, "okdir": true,
	"delete": true, "fprint": true, "fprint0": true, "fls": true,
	"toolexec": true, "output": true, "upload-pack": true,
}

func hasReadOnlyUnsafeFlag(cmd string) bool {
	for _, tok := range strings.Fields(cmd) {
		if !strings.HasPrefix(tok, "-") {
			continue
		}
		name := strings.TrimLeft(tok, "-")
		if i := strings.IndexByte(name, '='); i >= 0 {
			name = name[:i]
		}
		if readOnlyUnsafeFlags[strings.ToLower(name)] {
			return true
		}
	}
	return false
}

func isReadOnlyCommand(cmd string) bool {
	if strings.ContainsAny(cmd, ";|&><\n\r`$") {
		return false
	}
	c := strings.TrimSpace(cmd)
	for _, p := range readOnlyCommandAllowlist {
		if p == "curl" {
			if isAllowedReadOnlyCurl(c) {
				return true
			}
			continue
		}
		if c == p || strings.HasPrefix(c, p+" ") {
			return !hasReadOnlyUnsafeFlag(c)
		}
	}
	return false
}

// RunCommandReadOnly is the ExecuteFn for the run_command_readonly tool given
// to read-only sub-agents. It rejects anything not on
// readOnlyCommandAllowlist, then delegates to RunCommand.
func RunCommandReadOnly(ctx context.Context, argsJSON json.RawMessage, basePath string, createBackup func(string) error) (string, error) {
	var args RunCommandArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if !isReadOnlyCommand(args.Command) {
		return "", fmt.Errorf("run_command_readonly: %q is not on the read-only allowlist (build/test/inspect commands only)", args.Command)
	}
	return RunCommand(ctx, argsJSON, basePath, createBackup)
}
