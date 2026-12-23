package tools

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// This file reads a shell line the way a person approving it would: where does
// it work, and what can it destroy? It decides whether a command that would
// normally run without a question (Code Mode's Build, "allow for this session")
// has to be asked about after all. It is a guard against mistakes and against a
// model that was talked into something, not a sandbox: a script or a test the
// command starts can still do anything the user can. When the line cannot be
// read with certainty the answer is "ask".

// CommandRisk is why a shell command needs a person's yes. An empty Kind means
// nothing stood out.
type CommandRisk struct {
	Kind   string
	Detail string // the path or the command that stood out
}

const (
	// RiskOutside: the command works outside the project folder.
	RiskOutside = "outside"
	// RiskDestructive: it deletes a lot at once or throws away work Git has not
	// saved; Memo's undo does not cover shell commands.
	RiskDestructive = "destructive"
	// RiskOpaque: it runs text as commands (eval, a pipe into a shell), so what
	// it does cannot be seen from the line.
	RiskOpaque = "opaque"
)

// AssessCommand looks at a run_command call. basePath is the project folder.
func AssessCommand(argsJSON json.RawMessage, basePath string) CommandRisk {
	var args RunCommandArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil || strings.TrimSpace(args.Command) == "" {
		return CommandRisk{}
	}
	dir := basePath
	if args.CWD != "" {
		dir = args.CWD
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(basePath, dir)
		}
	}
	return assessCommandLine(args.Command, dir, basePath)
}

func assessCommandLine(command, dir, basePath string) CommandRisk {
	s := newCommandScan(command, dir, basePath, runtime.GOOS == "windows")
	s.strict = true
	s.run()
	switch {
	case s.outside != "":
		return CommandRisk{RiskOutside, s.outside}
	case s.opaque != "":
		return CommandRisk{RiskOpaque, s.opaque}
	case s.destructive != "":
		return CommandRisk{RiskDestructive, s.destructive}
	}
	return CommandRisk{}
}

type commandApprovedKey struct{}

// WithCommandApproved marks ctx: a person saw this exact command, with the
// warning that it leaves the project folder, and allowed it.
func WithCommandApproved(ctx context.Context) context.Context {
	return context.WithValue(ctx, commandApprovedKey{}, true)
}

func commandApproved(ctx context.Context) bool {
	ok, _ := ctx.Value(commandApprovedKey{}).(bool)
	return ok
}

// commandWalksOut reports a "cd .." (or a bare cd, or a ".." argument) that takes
// an unapproved command from the project folder into a protected area. It assumes
// every cd succeeds: "mkdir build; cd build; cmake .." stays in the project.
func commandWalksOut(command, dir, basePath string) (string, bool) {
	s := newCommandScan(command, dir, basePath, runtime.GOOS == "windows")
	s.run()
	return s.walkedOut, s.walkedOut != ""
}

// relativePathsStayInside is true when every relative path of the line is known
// to end up inside the project, whatever cd came before it
// ("cd frontend && cat ../README.md").
func relativePathsStayInside(command, dir, basePath string) bool {
	s := newCommandScan(command, dir, basePath, runtime.GOOS == "windows")
	s.strict = true
	s.run()
	return s.outside == "" && s.opaque == "" && !s.spacedDotDot
}

// ── reading the line ────────────────────────────────────────────────────

type shellToken struct {
	op       string // "" for a word; else one of && || ; | & ( ) or newline
	text     string // the word after quote removal
	glob     bool   // it has an unquoted * ? or [
	brace    bool   // it has an unquoted {
	redirect bool   // it is the file of a redirection, not an argument
}

type heredoc struct {
	delimiter string
	stripTabs bool
	quoted    bool
}

// lexShell splits a line into words and operators. ok is false when it cannot
// be read reliably (an open quote, a here-document with joined lines).
func lexShell(line string, windows bool) (toks []shellToken, ok bool) {
	ok = true
	var (
		word       strings.Builder
		have       bool
		cur        shellToken
		nextRedir  bool
		wantHere   bool
		hereStrip  bool
		wordQuoted bool
		pending    []heredoc
	)
	flush := func() {
		if !have {
			return
		}
		cur.text = word.String()
		cur.redirect = nextRedir
		if wantHere {
			pending = append(pending, heredoc{delimiter: cur.text, stripTabs: hereStrip, quoted: wordQuoted})
		} else {
			toks = append(toks, cur)
		}
		nextRedir, wantHere, wordQuoted = false, false, false
		cur = shellToken{}
		word.Reset()
		have = false
	}
	op := func(s string) {
		flush()
		nextRedir, wantHere = false, false
		toks = append(toks, shellToken{op: s})
	}
	at := func(i int) byte {
		if i < len(line) {
			return line[i]
		}
		return 0
	}

	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && !windows:
			if at(i+1) == '\n' {
				i++ // a joined line
				continue
			}
			have, wordQuoted = true, true
			if i+1 < len(line) {
				i++
				word.WriteByte(line[i])
			}
		case c == '^' && windows:
			if i+1 < len(line) {
				i++
				have = true
				word.WriteByte(line[i])
			}
		case c == '\'' && !windows:
			end := strings.IndexByte(line[i+1:], '\'')
			if end < 0 {
				return toks, false
			}
			have, wordQuoted = true, true
			word.WriteString(line[i+1 : i+1+end])
			i += end + 1
		case c == '"':
			have, wordQuoted = true, true
			closed := false
			for i++; i < len(line); i++ {
				if line[i] == '"' {
					closed = true
					break
				}
				if line[i] == '\\' && !windows && i+1 < len(line) {
					next := line[i+1]
					if next == '\n' {
						i++
						continue
					}
					if strings.IndexByte("\"\\$`", next) >= 0 {
						i++
					}
				}
				word.WriteByte(line[i])
			}
			if !closed {
				return toks, false
			}
		case c == '#' && !have && !windows:
			for i+1 < len(line) && line[i+1] != '\n' {
				i++
			}
		case c == ' ' || c == '\t' || c == '\r':
			flush()
		case c == '\n':
			op("\n")
			for _, h := range pending {
				rest, closed, joined := skipHeredoc(line[i+1:], h)
				if joined {
					ok = false
				}
				if !closed {
					return toks, ok
				}
				i = len(line) - len(rest) - 1
			}
			pending = nil
		case c == '&' && at(i+1) == '>', c == '<', c == '>':
			flush()
			start := i
			for i+1 < len(line) && (line[i+1] == '<' || line[i+1] == '>') {
				i++
			}
			run := line[start : i+1]
			if n := at(i + 1); n == '&' || (n == '|' && c == '>') {
				i++ // >&2, <&3, >|file
			}
			wantHere, nextRedir = false, true
			if run == "<<" {
				wantHere, nextRedir = true, false
				hereStrip = at(i+1) == '-'
				if hereStrip {
					i++
				}
			}
		case c == ';' || c == '&' || c == '|':
			if at(i+1) == c || (c == '|' && at(i+1) == '&') {
				if c == '|' && at(i+1) == '&' {
					op("|")
				} else {
					op(string([]byte{c, c}))
				}
				i++
			} else {
				op(string(c))
			}
		case c == '(' || c == ')':
			op(string(c))
		default:
			have = true
			switch c {
			case '*', '?', '[':
				cur.glob = true
			case '{':
				cur.brace = true
			}
			word.WriteByte(c)
		}
	}
	flush()
	return toks, ok
}

// skipHeredoc drops the body of a here-document and returns what follows it.
func skipHeredoc(text string, h heredoc) (rest string, closed, joined bool) {
	for {
		line, after, more := strings.Cut(text, "\n")
		if h.stripTabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.delimiter {
			if !more {
				return "", true, joined
			}
			return after, true, joined
		}
		if !h.quoted && strings.HasSuffix(line, "\\") {
			joined = true
		}
		if !more {
			return "", false, joined
		}
		text = after
	}
}

// ── following it ────────────────────────────────────────────────────────

type commandScan struct {
	command string
	windows bool
	strict  bool // consider that a cd may fail, and look through symlinks
	base    string

	dirs    []string // where the next command may run
	carry   []string // where the next line runs if this && or || chain broke
	visited []string
	stack   []scanPlace
	prevOp  string

	outside      string
	destructive  string
	opaque       string
	walkedOut    string
	spacedDotDot bool
	sawDotDot    bool
	repeats      bool // a loop or a function: its cd may run more than once
	mutates      bool // it moves or deletes, so a folder seen now may be gone
	conditional  bool // parts of it may not run at all
}

// scanPlace is what a ( ... ) group gives back when it ends.
type scanPlace struct{ dirs, carry []string }

func newCommandScan(command, dir, basePath string, windows bool) *commandScan {
	base := physicalPath(basePath)
	start := physicalPath(dir)
	return &commandScan{command: command, windows: windows, base: base, dirs: []string{start}, visited: []string{start}}
}

func (s *commandScan) run() {
	toks, ok := lexShell(s.command, s.windows)
	if !ok {
		s.opaque = commandFirstLine(s.command)
	}
	if s.windows && strings.Contains(s.command, "%") {
		s.opaque = commandFirstLine(s.command) // %VAR% can be any path
	}
	for i, t := range toks {
		if t.op == "(" && i > 0 && i+1 < len(toks) && toks[i-1].op == "" && toks[i+1].op == ")" {
			s.repeats = true // name() { ... }
		}
		switch commandName(t.text, s.windows) {
		case "for", "while", "until", "select", "function":
			s.repeats = true
		case "rm", "rmdir", "mv", "ln", "chmod", "find", "git":
			s.mutates = true
		case "then", "else", "do", "case", "{":
			s.conditional = true
		}
		if strings.Contains(t.text, "..") && strings.ContainsAny(t.text, " \t\n") {
			s.spacedDotDot = true
		}
	}
	var words []shellToken
	for _, t := range toks {
		if t.op == "" {
			words = append(words, t)
			continue
		}
		if len(words) > 0 || t.op != "(" {
			s.step(words, t.op)
		}
		words = nil
		s.prevOp = t.op
		switch t.op {
		case "(":
			s.stack = append(s.stack, scanPlace{s.dirs, s.carry})
			s.carry = nil
		case ")":
			// A group has its own folder; the line goes on where it was.
			if n := len(s.stack); n > 0 {
				s.dirs, s.carry, s.stack = s.stack[n-1].dirs, s.stack[n-1].carry, s.stack[:n-1]
			}
		}
	}
	s.step(words, "")
	if s.repeats && s.sawDotDot && s.outside == "" {
		s.outside = ".."
	}
}

func commandFirstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func commandName(word string, windows bool) string {
	if windows {
		word = strings.ReplaceAll(word, "\\", "/")
	}
	return strings.TrimSuffix(strings.ToLower(path.Base(word)), ".exe")
}

// commandWrappers run the command that follows them.
var commandWrappers = map[string]bool{
	"{": true, "}": true, "!": true, "if": true, "then": true, "elif": true, "else": true, "fi": true,
	"do": true, "done": true, "while": true, "until": true, "time": true, "command": true,
	"builtin": true, "exec": true, "nohup": true, "nice": true, "env": true, "esac": true,
}

var shellNames = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true,
	"cmd": true, "powershell": true, "pwsh": true,
}

func isAssignment(word string) bool {
	name, _, ok := strings.Cut(word, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// step looks at one simple command and moves on to where the next one runs.
func (s *commandScan) step(words []shellToken, op string) {
	var args []shellToken
	for _, w := range words {
		if !w.redirect {
			args = append(args, w)
		}
	}
	for len(args) > 0 {
		name := args[0].text
		if isAssignment(name) {
			s.checkWord(args[0], false)
			args = args[1:]
			continue
		}
		if name == "function" && len(args) > 1 {
			args = args[2:] // function up { cd; }
			continue
		}
		if !commandWrappers[name] {
			break
		}
		args = args[1:]
		for len(args) > 0 && strings.HasPrefix(args[0].text, "-") {
			if name == "env" && (strings.HasPrefix(args[0].text, "-S") || strings.HasPrefix(args[0].text, "--split")) {
				s.setOpaque("env -S")
			}
			s.checkWord(args[0], false)
			args = args[1:]
		}
	}
	for _, w := range words {
		if w.redirect {
			s.checkWord(w, false)
		}
	}

	before := s.dirs
	ok, failed := before, before // where it leaves the line when it works, and when not
	if len(args) > 0 {
		name := args[0].text
		s.checkWord(args[0], true)
		if to, isCd, sure := s.changesDir(name, args[1:]); isCd {
			ok = to
			if sure && !s.conditional && op != "|" && op != "&" && s.prevOp != "|" {
				failed = nil
			}
		} else {
			for _, w := range args[1:] {
				s.checkWord(w, false)
			}
			s.checkRunsText(args)
			s.checkDestroys(args)
		}
	}

	switch {
	case !s.strict:
		s.dirs = ok
	case op == "&&":
		s.carry = mergeDirs(s.carry, failed)
		s.dirs = ok
	case op == "||":
		// The other side may be skipped, so this stays possible to the end.
		s.dirs = mergeDirs(ok, failed, s.carry)
		s.carry = s.dirs
	default:
		s.dirs = mergeDirs(ok, failed, s.carry)
		s.carry = nil
	}
}

func mergeDirs(sets ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, set := range sets {
		for _, d := range set {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// changesDir follows cd, pushd and popd. sure is false when the folder may not
// be there, so that the command can go on where it was.
func (s *commandScan) changesDir(name string, args []shellToken) (to []string, isCd, sure bool) {
	switch {
	case name == "cd" || name == "pushd" || name == "popd":
	case s.windows && (strings.EqualFold(name, "cd") || strings.EqualFold(name, "chdir") || strings.EqualFold(name, "pushd") || strings.EqualFold(name, "popd")):
		name = strings.ToLower(name)
	default:
		return nil, false, false
	}
	var target *shellToken
	for i := range args {
		text := args[i].text
		if len(text) > 1 && (text[0] == '-' || (text[0] == '+' && name != "cd")) {
			if name != "cd" && strings.Trim(text[1:], "0123456789") == "" {
				return s.visited, true, false // pushd +1
			}
			continue
		}
		if s.windows && strings.EqualFold(text, "/d") {
			continue
		}
		target = &args[i]
		break
	}
	if name == "popd" || (target == nil && name == "pushd") || (target != nil && target.text == "-") {
		return s.visited, true, false
	}
	if target == nil {
		if s.windows {
			return s.dirs, true, true // prints the folder
		}
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			s.leave("cd", "", true)
			return s.dirs, true, true
		}
		home = physicalPath(home)
		if !s.inside(home) {
			s.leave("cd", home, true)
		}
		return s.moveTo([]string{home}), true, true
	}
	texts, readable := []string{target.text}, !target.glob
	if target.brace && readable {
		texts, readable = expandBraces(target.text, 0)
	}
	if !readable {
		s.leave("cd "+target.text, "", true)
		return s.dirs, true, false
	}
	sure = !s.mutates
	for _, dir := range s.dirs {
		for _, text := range texts {
			if s.windows {
				text = strings.ReplaceAll(text, "\\", "/")
			}
			for _, p := range s.resolve(text, dir, false, true) {
				if p == "" {
					s.leave("cd "+target.text, "", true)
					sure = false
					continue
				}
				if info, err := os.Stat(p); err != nil || !info.IsDir() {
					sure = false
				}
				if !s.inside(p) {
					s.leave("cd "+target.text, p, true)
				}
				to = append(to, p)
			}
		}
	}
	if len(to) == 0 {
		return s.dirs, true, false
	}
	return s.moveTo(to), true, sure
}

func (s *commandScan) moveTo(dirs []string) []string {
	s.visited = mergeDirs(s.visited, dirs)
	return dirs
}

// leave records that a word points to p, outside the project ("" = it cannot be
// told where). walks is set when the command itself moves there.
func (s *commandScan) leave(what, p string, walks bool) {
	if s.outside == "" {
		s.outside = what
		if p != "" {
			s.outside = p
		}
	}
	if walks && s.walkedOut == "" && p != "" && nearProtectedPath(p) {
		s.walkedOut = what
	}
}

// nearProtectedPath is true for a protected folder, anything below it, and the
// folders above it (/, /home): from there a plain name reaches into it.
func nearProtectedPath(p string) bool {
	if isHarmlessDevice(p) {
		return false
	}
	sep := string(filepath.Separator)
	withSep := strings.TrimSuffix(p, sep) + sep
	if runtime.GOOS == "windows" {
		withSep = strings.ToLower(withSep)
	}
	for _, protected := range defaultProtectedPaths() {
		if runtime.GOOS == "windows" {
			protected = strings.ToLower(protected)
		}
		if strings.HasPrefix(withSep, protected) || strings.HasPrefix(protected, withSep) {
			return true
		}
	}
	return false
}

func (s *commandScan) inside(p string) bool {
	rel, err := filepath.Rel(s.base, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// checkWord checks every path a word may stand for, from every folder the
// command may run in.
func (s *commandScan) checkWord(w shellToken, isProgram bool) {
	for _, dir := range s.dirs {
		for _, p := range s.pathsIn(w, dir, s.strict && !isProgram) {
			if p == "" {
				s.leave(w.text, "", false)
			} else if !s.inside(p) {
				s.leave(w.text, p, w.text == "..")
			}
		}
	}
}

// pathsIn lists the absolute paths word may mean in dir. An empty string stands
// for "somewhere that cannot be told". With follow set, symbolic links are
// followed, also for a plain file name.
func (s *commandScan) pathsIn(w shellToken, dir string, follow bool) []string {
	texts := []string{w.text}
	if w.brace {
		var ok bool
		if texts, ok = expandBraces(w.text, 0); !ok {
			return []string{""}
		}
	}
	var out []string
	for _, text := range texts {
		if s.windows {
			text = strings.ReplaceAll(text, "\\", "/")
		}
		if follow && !strings.HasPrefix(text, "-") && !strings.Contains(text, "/") && text != "" && text != ".." && !strings.HasPrefix(text, "~") {
			plain := filepath.Join(dir, text)
			if info, err := os.Lstat(plain); err == nil && info.Mode()&os.ModeSymlink != 0 {
				out = append(out, physicalPath(plain))
			}
		}
		for _, piece := range pathPieces(text, s.windows) {
			out = append(out, s.resolve(piece, dir, w.glob, follow)...)
		}
	}
	return out
}

// pathPieces finds the parts of a word that can be a path: the word itself, a
// flag's value (--file=../x, -C../x), and the sides of "a:b" and "a,b".
func pathPieces(text string, windows bool) []string {
	var parts []string
	switch {
	case strings.Contains(text, "://"):
		for _, p := range strings.FieldsFunc(text, func(r rune) bool { return r == '=' || r == ',' || r == '@' }) {
			if rest, ok := strings.CutPrefix(p, "file://"); ok {
				parts = append(parts, rest)
			} else if !strings.Contains(p, "://") {
				parts = append(parts, p)
			}
		}
	case windows:
		parts = append([]string{text}, strings.FieldsFunc(text, func(r rune) bool { return r == '=' || r == ',' || r == '@' })...)
	default:
		parts = append([]string{text}, strings.FieldsFunc(text, func(r rune) bool { return r == '=' || r == ',' || r == '@' || r == ':' })...)
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		if strings.HasPrefix(p, "-") {
			i := strings.IndexAny(p, "./~")
			if i < 0 {
				continue
			}
			p = p[i:]
		}
		if seen[p] || p == "" {
			continue
		}
		seen[p] = true
		if strings.Contains(p, "/") || strings.HasPrefix(p, "~") || strings.HasPrefix(p, ".") || (windows && len(p) > 1 && p[1] == ':') {
			out = append(out, p)
		}
	}
	return out
}

func (s *commandScan) resolve(piece, dir string, glob, follow bool) []string {
	if strings.HasPrefix(piece, "~") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" || (piece != "~" && !strings.HasPrefix(piece, "~/")) {
			return []string{""} // ~name, ~+, ~-
		}
		piece = home + piece[1:]
	}
	parts := strings.Split(piece, "/")
	for i, part := range parts {
		if glob && strings.HasPrefix(part, ".") && strings.ContainsAny(part, "*?[") {
			if hit, err := path.Match(part, ".."); hit || err != nil {
				parts[i] = ".." // .* also means ..
			}
		}
		if parts[i] == ".." {
			s.sawDotDot = true
		}
	}
	piece = strings.Join(parts, "/")

	if s.windows {
		if vol := filepath.VolumeName(filepath.FromSlash(piece)); vol != "" || strings.HasPrefix(piece, "//") {
			if !filepath.IsAbs(filepath.FromSlash(piece)) {
				return []string{""} // D:name, \\server
			}
			return []string{physicalPath(filepath.FromSlash(piece))}
		}
		if strings.HasPrefix(piece, "/") && !strings.Contains(piece[1:], "/") {
			return nil // a switch such as /s
		}
	}
	if strings.HasPrefix(piece, "/") {
		if isHarmlessDevice(path.Clean(piece)) {
			return nil
		}
		first, _, _ := strings.Cut(strings.TrimLeft(piece, "/"), "/")
		if first != "" && first != "." && first != ".." && !(glob && strings.ContainsAny(first, "*?[")) && !s.windows {
			if _, err := os.Lstat("/" + first); err != nil {
				return nil // "/api/users" is a route or a pattern, not a folder
			}
		}
		if !follow {
			return []string{filepath.Clean(filepath.FromSlash(piece))}
		}
		return []string{physicalPath(filepath.FromSlash(piece))}
	}
	joined := dir + string(filepath.Separator) + filepath.FromSlash(piece)
	if !follow {
		return []string{filepath.Clean(joined)}
	}
	// The shell's cd counts ".." from the name, every other program from the
	// folder a link really leads to; both must stay inside.
	return mergeDirs([]string{physicalPath(joined)}, []string{physicalPath(filepath.Clean(joined))})
}

// physicalPath resolves symbolic links and ".." one step at a time, the way the
// kernel does. Parts that do not exist are kept as they are.
func physicalPath(p string) string {
	if !filepath.IsAbs(p) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	vol := filepath.VolumeName(p)
	cur := vol + string(filepath.Separator)
	for _, part := range strings.Split(filepath.ToSlash(p[len(vol):]), "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		if target, err := filepath.EvalSymlinks(next); err == nil {
			next = target
		} else if link, err := os.Readlink(next); err == nil {
			// A link to something that is not there yet: writing creates it there.
			if !filepath.IsAbs(link) {
				link = filepath.Join(cur, link)
			}
			next = filepath.Clean(link)
		}
		cur = next
	}
	return cur
}

// expandBraces expands a{b,c}d the way bash does. ok is false when there is too
// much of it to look at.
func expandBraces(text string, depth int) ([]string, bool) {
	if depth > 6 {
		return nil, false
	}
	for open := strings.IndexByte(text, '{'); open >= 0; {
		level := 0
		closeAt := -1
		commas := []int{open}
		for i := open; i < len(text); i++ {
			switch text[i] {
			case '{':
				level++
			case '}':
				level--
			case ',':
				if level == 1 {
					commas = append(commas, i)
				}
			}
			if level == 0 {
				closeAt = i
				break
			}
		}
		if closeAt > 0 && len(commas) > 1 {
			commas = append(commas, closeAt)
			var out []string
			for i := 0; i+1 < len(commas); i++ {
				more, ok := expandBraces(text[:open]+text[commas[i]+1:commas[i+1]]+text[closeAt+1:], depth+1)
				if !ok || len(out)+len(more) > 64 {
					return nil, false
				}
				out = append(out, more...)
			}
			return out, true
		}
		next := strings.IndexByte(text[open+1:], '{')
		if next < 0 {
			break
		}
		open += 1 + next
	}
	return []string{text}, true
}

func (s *commandScan) setOpaque(what string) {
	if s.opaque == "" {
		s.opaque = what
	}
}

// checkRunsText flags commands that take their instructions from a text.
func (s *commandScan) checkRunsText(args []shellToken) {
	for i, a := range args {
		if i > 0 && !wordIn(args[:i], "xargs", "timeout", "setsid", "stdbuf", "-exec", "-execdir", "-ok", "-okdir") {
			return
		}
		name := commandName(a.text, s.windows)
		switch name {
		case "eval", "trap", "alias", "shopt", "coproc", "watch", "parallel", "script", "at", "batch", "crontab":
			s.setOpaque(name)
		}
		if hidesCommand(name, args[i+1:]) {
			s.setOpaque(name)
		}
		if shellNames[name] && !namesAScript(args[i+1:], s.windows) {
			s.setOpaque(name)
		}
	}
}

var (
	awkString = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)
	awkShell  = regexp.MustCompile(`\bsystem\s*\(|\bgetline\b|[^|]\|\s*""`)
)

// hidesCommand reports whether a program that is harmless otherwise is given a
// command as text: awk's system() and pipes, sed's e, a Git alias with "!".
func hidesCommand(name string, args []shellToken) bool {
	for _, a := range args {
		switch {
		case isAwk(name):
			if strings.Contains(a.text, "{") && awkShell.MatchString(awkString.ReplaceAllString(a.text, `""`)) {
				return true
			}
		case name == "sed", name == "gsed":
			if sedRuns.MatchString(a.text) {
				return true
			}
		case name == "git":
			if strings.Contains(a.text, "=!") {
				return true
			}
		}
	}
	return false
}

// namesAScript is true for "bash build.sh"; false for "bash", "bash -s" and
// "bash -lc '...'".
func namesAScript(args []shellToken, windows bool) bool {
	for _, a := range args {
		if !strings.HasPrefix(a.text, "-") && !(windows && strings.HasPrefix(a.text, "/")) {
			return true
		}
		if !strings.HasPrefix(a.text, "--") && strings.ContainsAny(a.text, "cskCK") {
			return false
		}
	}
	return false
}

// checkDestroys flags what removes much at once or discards unsaved work.
func (s *commandScan) checkDestroys(args []shellToken) {
	hit := func(what string) {
		if s.destructive == "" {
			s.destructive = what
		}
	}
	for i, a := range args {
		rest := args[i+1:]
		switch commandName(a.text, s.windows) {
		case "rm":
			if hasFlag(rest, "rR", "--recursive") || i > 0 && wordIn(args[:i], "xargs", "-exec", "-execdir", "-ok", "-okdir") {
				hit("rm")
			}
		case "remove-item", "ri", "shred":
			hit(commandName(a.text, s.windows))
		case "find":
			if wordIn(rest, "-delete") {
				hit("find -delete")
			}
		case "rsync":
			for _, r := range rest {
				if strings.HasPrefix(r.text, "--del") || r.text == "--remove-source-files" {
					hit("rsync " + r.text)
				}
			}
		case "git":
			if what := gitDiscards(rest); what != "" {
				hit(what)
			}
		}
	}
}

func wordIn(words []shellToken, names ...string) bool {
	for _, w := range words {
		for _, n := range names {
			if commandName(w.text, false) == n {
				return true
			}
		}
	}
	return false
}

// hasFlag looks for one of the short letters (also inside -rf) or the long
// option, which may be shortened (--rec).
func hasFlag(words []shellToken, letters, long string) bool {
	for _, w := range words {
		t := w.text
		if strings.HasPrefix(t, "--") {
			name, _, _ := strings.Cut(t, "=")
			if len(name) > 2 && strings.HasPrefix(long, name) {
				return true
			}
			continue
		}
		if len(t) > 1 && t[0] == '-' && strings.ContainsAny(t, letters) {
			return true
		}
	}
	return false
}

func gitDiscards(args []shellToken) string {
	for len(args) > 0 && strings.HasPrefix(args[0].text, "-") {
		if t := args[0].text; (t == "-C" || t == "-c" || t == "--git-dir" || t == "--work-tree") && len(args) > 1 {
			args = args[1:]
		}
		args = args[1:]
	}
	if len(args) == 0 {
		return ""
	}
	rest := args[1:]
	switch args[0].text {
	case "clean":
		if hasFlag(rest, "f", "--force") {
			return "git clean"
		}
	case "reset":
		if hasFlag(rest, "", "--hard") || hasFlag(rest, "", "--merge") {
			return "git reset --hard"
		}
	case "checkout":
		if hasFlag(rest, "f", "--force") || wordIn(rest, ".", "--") {
			return "git checkout"
		}
	case "switch":
		if hasFlag(rest, "f", "--force") || hasFlag(rest, "", "--discard-changes") {
			return "git switch"
		}
	case "restore":
		if !hasFlag(rest, "S", "--staged") || hasFlag(rest, "W", "--worktree") {
			return "git restore"
		}
	case "stash":
		if wordIn(rest, "drop", "clear") {
			return "git stash"
		}
	case "branch":
		if hasFlag(rest, "D", "--force") {
			return "git branch -D"
		}
	case "push":
		if hasFlag(rest, "fd", "--force-with-lease") || hasFlag(rest, "", "--mirror") || hasFlag(rest, "", "--delete") {
			return "git push"
		}
		for _, r := range rest {
			if strings.HasPrefix(r.text, "+") {
				return "git push"
			}
		}
	}
	return ""
}
