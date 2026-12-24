package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	isatty "github.com/mattn/go-isatty"
	"golang.org/x/term"

	"memo/internal/api"
	"memo/internal/app"
	"memo/internal/bysystem"
	"memo/internal/config"
	"memo/internal/localkey"
	"memo/internal/logx"
	"memo/internal/procjob"
	"memo/internal/replcli"
	"memo/internal/shutdown"
)

// subcommandDispatch maps a verb (memo <verb> ...) to its handler. Checked
// before flag.Parse() below, and before any of the top-level --flags are
// even declared: Go's flag package has no notion of git-style subcommands,
// it would just silently treat "config"/"remote"/"service"/"provider"/
// "agent"/"model" as a stray positional argument and fall through to the
// normal REPL/backend startup path, ignoring everything after it. These
// (Faz 3, yapacam.md — "SSH + this CLI should be a complete management
// path") each parse their own remaining args independently. provider/agent/
// model added later, same reasoning: configuring an external provider,
// toggling agent mode, or downloading/starting a local model on a headless
// self-hosted install otherwise had no CLI path at all, only a raw curl
// against the REST API.
var subcommandDispatch = map[string]func([]string) int{
	"config":    runConfigCommand,
	"remote":    runRemoteCommand,
	"service":   runServiceCommand,
	"provider":  runProviderCommand,
	"agent":     runAgentCommand,
	"model":     runModelCommand,
	"telemetry": runTelemetryCommand, // the optional anonymous daily summary (docs/TELEMETRY.md)
	"mcp":       runMCPCommand,       // MCP server: stdio bridge for agents + client management (cli_mcp.go)
	"project":   runProjectCommand,   // Memo projects from the terminal: init, status (cli_project.go)
	"notes":     runNotesCommand,     // important memory as Markdown notes: where, sync, Obsidian vault (cli_notes.go)
	// The flags of the same names as words, which is what people type first.
	"help":    func([]string) int { printHelp(versionFile); return 0 },
	"version": func([]string) int { printVersion(versionFile); return 0 },
	"status":  portCommand("status", runStatus),
	"kill":    portCommand("kill", runKill),
	"update":  wordCommand(runUpdate),
	"gui":     runGUICommand,
	"docs":    wordCommand(func() int { return runOpenURL("Kılavuz / guide", guideURL) }),
	"doctor":  runDoctorCommand, // is everything there, and what to do if not (cli_doctor.go)
	"setup":   runSetupCommand,  // before the first start, for a system that brings Memo (cli_setup.go)
	// Capability probe for the memo-mcp npm launcher: a flag-shaped token on
	// purpose, because a Memo without MCP support stops at flag parsing
	// ("flag provided but not defined", exit 2) instead of starting its
	// terminal session the way an unknown word like "mcp" does there.
	"--mcp-capable": func([]string) int { fmt.Println("mcp 1"); return 0 },
}

func main() {
	if filepath.Base(os.Args[0]) == "setup" { // a link to this program
		os.Exit(runSetupCommand(os.Args[1:]))
	}
	if len(os.Args) > 1 {
		if handler, ok := subcommandDispatch[os.Args[1]]; ok {
			os.Exit(handler(os.Args[2:]))
		}
	}

	port := flag.Int("port", bysystem.Port(), "Backend REST API port — used both for a standalone --headless server and for the backend an interactive terminal session talks to")
	headless := flag.Bool("headless", false, "Force headless mode (no terminal REPL) even from an interactive terminal")
	autoShutdown := flag.Bool("auto-shutdown", false, "internal: set by memo itself when it spawns a detached backend for a terminal session — shuts down once no CLI/GUI client is attached (see internal/app/clients.go). Do not set this for a standalone/service backend.")
	desktopSession := flag.Bool("desktop-session", false, "internal: supervise desktop UI + owned headless backend cleanly across platforms")
	owned := flag.Bool("owned", false, "internal: bind headless backend lifetime to parent desktop-session stdin control pipe")
	uiPath := flag.String("ui", "", "Path to desktop UI executable for --desktop-session")
	prompt := flag.String("p", "", "Send a single message non-interactively, print the reply plus [chat:<id>] and a [memory:...] status line, then exit — no terminal REPL. Scripting/testing only, mirrors what the interactive REPL does for one turn.")
	chatID := flag.String("chat", "", "Existing chat ID to continue with -p (see [chat:<id>] from a previous -p run), or to target with -list/-memory. Omitted with -p: starts a brand-new agent chat, same as an interactive session would. -list/-memory require -chat — there is no bare, chat-less form of either.")
	autoAllow := flag.Bool("auto-allow", false, "With -p: automatically allow any tool permission request instead of denying it, so a scripted turn can actually run agent tools (file edit, command, web search) instead of being blocked. DANGEROUS outside a disposable test environment — the agent gets to act on the filesystem/shell with zero human review.")
	listMessages := flag.Bool("list", false, "Requires -chat <id>: print that chat's message history and exit — no message sent. Cannot be combined with -p or -memory.")
	memoryQuery := flag.String("memory", "", "Requires -chat <id>: usage|saved — show memory info for that chat and exit instead of sending a message. \"usage\" prints each message's memory_used count (real, persisted data). \"saved\" is refused with an explanation: memory entries don't record which chat produced them, so it can't be answered honestly. Cannot be combined with -p or -list.")
	lanMode := flag.Bool("lan", false, "Headless mode only: bind 0.0.0.0 instead of 127.0.0.1 and require the X-Memo-Token/Authorization Bearer header on every request from another device (same auth remote access uses), instead of a 127.0.0.1-only bind that nothing outside the host — including Docker's own port-forwarding — can reach. For running the backend as a LAN-reachable service (Docker/CasaOS, a home server), not for the interactive REPL/GUI path. A token is generated on first use and persisted to config.yaml; it is printed to the log on every boot.")
	osMode := flag.Bool("os-mode", false, "Hale only: give the agent the tools that change the computer through Hale's system service (/run/hale/sysd.sock, or KORTEKS_SYSD_SOCKET)")

	// Standalone commands: each prints or does one thing and exits, without
	// starting a session or touching the backend lifecycle. Both the short
	// and long spellings are declared because Go's flag package treats "-x"
	// and "--x" as the same flag but does NOT alias different names, so
	// --version and -v have to be separate declarations to both work.
	showHelp := flag.Bool("help", false, "Show the command reference and exit")
	showHelpH := flag.Bool("h", false, "Alias for --help")
	showVersion := flag.Bool("version", false, "Print the version and exit")
	showVersionV := flag.Bool("v", false, "Alias for --version")
	showStatus := flag.Bool("status", false, "Report whether a backend is running, and which model/memory it has loaded")
	doKill := flag.Bool("kill", false, "Stop everything Memo owns — the backend, llama-server, whisper-server and the desktop app — and release their ports")
	doUpdate := flag.Bool("update", false, "Update Memo to the latest release by re-running the platform installer")
	doGUI := flag.Bool("gui", false, "Open the desktop app")
	openGitHub := flag.Bool("github", false, "Open the GitHub repository in a browser")
	openBugReport := flag.Bool("bugreport", false, "Open the bug report page in a browser")
	openBugRep := flag.Bool("bugrep", false, "Alias for --bugreport")
	openDocs := flag.Bool("docs", false, "Open the user guide in a browser")

	lang := flag.String("lang", "", "Language of the terminal: tr or en. Without it: the language chosen in Memo, then the system's language, then English")

	flag.Usage = func() { printHelp(versionFile) }
	flag.Parse()

	if *lang != "" && !replcli.SetLanguageOverride(*lang) {
		fmt.Fprintf(os.Stderr, "Bilinmeyen dil / unknown language: %s (tr, en)\n", *lang)
		os.Exit(2)
	}

	if *osMode {
		_ = os.Setenv("KORTEKS_OS_MODE", "1")
	}

	// Handled before anything else — none of these need a backend, a config
	// load, or the log redirection below, and several are the things a user
	// reaches for precisely when the normal path is broken.
	//
	// The internal packages these call log through logx at INFO level (the
	// llama port sweep especially, several lines per port), all of it
	// diagnostic noise in a one-shot command whose entire job is to print a
	// short readable result. Silence it so each runX function fully owns
	// what reaches the terminal.
	if isStandaloneCommand() {
		silenceLogs()
	}

	switch {
	case *showHelp || *showHelpH:
		printHelp(versionFile)
		return
	case *showVersion || *showVersionV:
		printVersion(versionFile)
		return
	case *showStatus:
		os.Exit(runStatus(*port))
	case *doKill:
		os.Exit(runKill(*port))
	case *doUpdate:
		os.Exit(runUpdate())
	case *doGUI:
		os.Exit(runGUI(""))
	case *openGitHub:
		os.Exit(runOpenURL("GitHub", githubURL))
	case *openBugReport || *openBugRep:
		os.Exit(runOpenURL("Hata bildir / report a bug", issuesNewURL))
	case *openDocs:
		os.Exit(runOpenURL("Kılavuz / guide", guideURL))
	}

	// -p was actually passed (even as -p ""), as opposed to omitted
	// entirely: `*prompt != ""` couldn't tell those two cases apart, since
	// Go's flag package makes an explicit empty string indistinguishable
	// from the zero value. That silently fell through to the interactive/
	// headless branch below with a non-interactive stdin (script/automation
	// context) — no new backend started (port already bound), but the
	// process then blocked forever in the signal-wait loop, never exiting
	// on its own (BUG-L1).
	promptFlagPassed := flagPassed("p")

	// Words nothing above took. --desktop-session hands its own to the UI.
	if rest := flag.Args(); len(rest) > 0 && !*desktopSession {
		if promptFlagPassed {
			fmt.Fprintln(os.Stderr, "FATAL: mesajı tırnak içine al / put the message in quotes: memo -p \"...\"")
			os.Exit(2)
		}
		os.Exit(unknownCommand(rest, subcommandDispatch))
	}

	// -list/-memory are chat-scoped scripting flags, never standalone —
	// there is deliberately no `memo -list`/`memo -memory` that means
	// anything on its own, only `memo -chat <id> -list`/`-memory`. Checked
	// before the -p branch below since -p also accepts -chat, but for a
	// different purpose (continue that chat with a new message) — the two
	// are mutually exclusive per run, not stackable.
	if *listMessages || *memoryQuery != "" {
		if *chatID == "" {
			fmt.Fprintln(os.Stderr, "FATAL: -list ve -memory yalnızca -chat \"<id>\" ile birlikte kullanılabilir / -list and -memory require -chat \"<id>\"")
			os.Exit(1)
		}
		if *listMessages && *memoryQuery != "" {
			fmt.Fprintln(os.Stderr, "FATAL: -list ve -memory aynı çalıştırmada birlikte kullanılamaz / -list and -memory cannot be combined in the same run")
			os.Exit(1)
		}
		if promptFlagPassed {
			fmt.Fprintln(os.Stderr, "FATAL: -p, -list veya -memory ile aynı çalıştırmada kullanılamaz / -p cannot be combined with -list or -memory")
			os.Exit(1)
		}
		if *listMessages {
			os.Exit(runChatListMode(*port, *chatID))
		}
		os.Exit(runChatMemoryMode(*port, *chatID, *memoryQuery))
	}

	if promptFlagPassed {
		os.Exit(runPrintMode(*port, *prompt, *chatID, *autoAllow))
	}

	if *desktopSession {
		os.Exit(runDesktopSessionMain(*port, *uiPath, flag.Args()))
	}

	interactive := !*headless && isInteractive()

	// The backend logs heavily (slog via logx, plus the stdlib `log` calls in
	// this file). In headless mode that's the whole point — but in the REPL
	// it would interleave with the prompt on the same terminal, since stdout
	// and stderr both render to the same screen. Redirect it to a file
	// instead; anything the user must see (FATAL startup failures) is printed
	// straight to os.Stderr below, bypassing this redirect entirely.
	if interactive {
		os.MkdirAll(config.DataDir(), 0755)
		if logFile, err := logx.OpenFile(config.DataPath("repl.log")); err == nil {
			defer logFile.Close()
			logx.SetOutput(logFile)
			log.SetOutput(logFile)
		}
	}

	a := app.NewApp(embeddedBinaries, versionFile)

	// Create a context that will be cancelled on SIGINT/SIGTERM
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", *port)
	client := replcli.NewClient(baseURL)

	statusCtx, statusCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	alreadyRunning := client.Status(statusCtx) == nil
	statusCancel()

	if !interactive {
		if bysystem.Installed() {
			if alreadyRunning { // the service manager would wait for this one forever
				fmt.Fprintln(os.Stderr, "FATAL: Memo is already running at", baseURL)
				os.Exit(1)
			}
			if !flagPassed("port") {
				*port = bysystem.FreePort()
				client = replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", *port))
			}
		}
		var ownerGone atomic.Bool
		// Headless: this process itself is the backend — either a
		// standalone service (plain --headless, e.g. for remote access or
		// a persistent WhatsApp bridge) or the detached child a terminal
		// session spawned via spawnDetachedBackend (--auto-shutdown set).
		// Only start it if one isn't already listening on this port — lets
		// a second invocation attach instead of failing to bind.
		if !alreadyRunning {
			if *owned {
				procjob.WatchOwnerPipe(os.Stdin, func() {
					ownerGone.Store(true)
					shutdown.Request()
				})
			}

			a.Startup(ctx)
			if *autoShutdown {
				a.EnableAutoShutdown()
			}

			// fatalExit reports err and exits non-zero, but — unlike a bare
			// os.Exit, which skips every deferred call — first runs
			// a.Shutdown(ctx) explicitly so anything Startup() already
			// acquired (ngrok tunnel, embedding llama-server, etc.) doesn't
			// leak as an orphaned subprocess just because this process is
			// about to die.
			fatalExit := func(format string, args ...any) {
				fmt.Fprintf(os.Stderr, "FATAL: "+format+"\n", args...)
				a.Shutdown(ctx)
				os.Exit(1)
			}

			// Asked for from the first request on, published once the address is ours.
			localKey, keyFile := "", localKeyFile()
			if keyFile != "" {
				localKey = localkey.New()
				a.RequireLocalKey(localKey)
			}

			// Start the REST API server for Flutter frontend (plain HTTP, no TLS)
			if err := a.StartWebServerHTTP(*port); err != nil {
				// The "is something already listening" probe above and this
				// bind are not atomic — a second `memo` invocation starting
				// within that narrow window can lose the race to bind
				// first. Clean up whatever Startup() already acquired, then
				// check whether the winner is actually serving before
				// giving up entirely: if so, fall through to the same
				// "attach instead of running our own backend" path used
				// when alreadyRunning was true from the start, rather than
				// crashing this process (and orphaning anything it already
				// started) just because it happened to lose a race that
				// was never fatal to begin with.
				a.Shutdown(ctx)
				recheckCtx, recheckCancel := context.WithTimeout(ctx, 2*time.Second)
				wonByAnother := client.Status(recheckCtx) == nil
				recheckCancel()
				if !wonByAnother {
					fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
					os.Exit(1)
				}
				log.Printf("another memo instance won the race to bind port %d — attaching to it instead", *port)
				alreadyRunning = true
			} else {
				defer a.Shutdown(ctx)
				if keyFile != "" {
					withdraw, err := localkey.Publish(keyFile, localKey)
					if err != nil { // Memo would answer nobody
						fatalExit("the key to Memo's address: %v", err)
					}
					defer withdraw()
				}
				if !waitForBackend(client, 10*time.Second) {
					fatalExit("backend %d portunda ayağa kalkmadı", *port)
				}
				log.Printf("Memo backend server running on port %d", *port)
				if bysystem.Installed() {
					defer bysystem.Announce(*port)()
				}

				if *lanMode {
					if err := a.OpenNetwork(*port); err != nil {
						fatalExit("--lan: %v", err)
					}
					status, _ := a.GetRemoteAccessStatus().(app.RemoteAccessStatus)
					switch status.AuthMode {
					case "none":
						log.Printf("⚠️  Memo backend bound to 0.0.0.0:%d (LAN mode) — AUTH DISABLED (auth_mode: none). Anyone on this network can reach the API with no credential at all.", *port)
					case "password":
						log.Printf("Memo backend bound to 0.0.0.0:%d (LAN mode) — password login required (user: %s). POST /api/auth/login to get a session token.", *port, status.Username)
					default: // "token" or "token_password"
						if status.Token != "" {
							log.Printf("Memo backend bound to 0.0.0.0:%d (LAN mode) — X-Memo-Token required on every request: %s", *port, status.Token)
						} else {
							log.Printf("Memo backend bound to 0.0.0.0:%d (LAN mode) — a device token is required; existing paired device token(s) remain valid.", *port)
						}
					}
				}
			}
		}

		// Wait for an interrupt signal or an internal shutdown request.
		// Internal requests (client-registry auto-shutdown in
		// internal/app/clients.go, POST /api/shutdown in
		// internal/webserver/handlers_flutter.go) go through
		// internal/shutdown rather than self-delivering an OS signal —
		// os.Process.Signal only implements os.Kill on Windows, so a
		// self-signal there was a silent no-op and the backend never
		// actually stopped.
		sigCh := make(chan os.Signal, 1)
		sigs := []os.Signal{os.Interrupt}
		if runtime.GOOS != "windows" {
			// SIGHUP too: a standalone --headless backend started in a
			// terminal gets it when that terminal closes, and its default
			// disposition is to terminate immediately — skipping the
			// graceful Shutdown below, which is what stops llama-server and
			// whisper-server. Left unhandled, closing the terminal is
			// exactly the case that orphans those children with their ports
			// still bound. (A backend spawned by spawnDetachedBackend has no
			// controlling terminal thanks to Setsid, so it never sees this.)
			sigs = append(sigs, syscall.SIGTERM, syscall.SIGHUP)
		}
		signal.Notify(sigCh, sigs...)
		for {
			select {
			case <-sigCh:
			case <-shutdown.Requested():
			}
			// An auto-shutdown backend can receive a stale request: it
			// decided to shut down while idle (internal/app/clients.go), but
			// a new client (e.g. /gui spawning right as the last CLI session
			// disconnects) registered in the gap between that decision and
			// this signal actually arriving. Re-check before committing —
			// an external kill/Ctrl+C when no client is attached still goes
			// through immediately, same as before.
			if shouldIgnoreAutoShutdown(*autoShutdown, ownerGone.Load(), a.HasActiveClients()) {
				logx.Printf("ignoring stale auto-shutdown signal — a client is attached")
				continue
			}
			break
		}
		fmt.Println("\nShutting down backend...")
		return
	}

	// Interactive: this process is a pure client of the backend, never the
	// backend itself — spawning one on demand (below) as a genuinely
	// separate, detached process instead of running it in-process here
	// means exiting the REPL never has to decide whether some other client
	// (a GUI opened via /gui) still needs it; the backend's own client
	// registry (internal/app/clients.go) decides that.
	ownBackend := !alreadyRunning
	if ownBackend {
		var err error
		if *port, err = startBackend(*port); err != nil {
			fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
			os.Exit(1)
		}
		baseURL = fmt.Sprintf("http://127.0.0.1:%d", *port)
		client = replcli.NewClient(baseURL)
		if !waitForBackend(client, 10*time.Second) {
			fmt.Fprintf(os.Stderr, "FATAL: backend %d portunda ayağa kalkmadı (bkz. %s)\n", *port, config.DataPath("backend.log"))
			os.Exit(1)
		}
	}

	// Wait for interrupt signal
	sigCh := make(chan os.Signal, 1)
	sigs := []os.Signal{os.Interrupt}
	if runtime.GOOS != "windows" {
		// SIGHUP matters most of all here: closing the terminal window is
		// the ordinary way people quit this, and its default disposition
		// kills the process outright — so the signal branch below never ran,
		// the client never said goodbye, and the backend it spawned had to
		// wait out the registry's 90s staleness sweep before shutting down.
		// That window is exactly what "I closed the app and the port is
		// still open" looks like from outside.
		sigs = append(sigs, syscall.SIGTERM, syscall.SIGHUP)
	}
	signal.Notify(sigCh, sigs...)

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: çalışma dizini alınamadı: %v\n", err)
		os.Exit(1)
	}

	// replcli.Run puts the terminal into raw mode and only restores it
	// once its own goroutine returns normally (/exit, EOF, double
	// Ctrl+C). On an external SIGTERM/SIGINT — Ctrl+C typed at the
	// keyboard never reaches here, raw mode disables the signal and
	// turns it into a plain keypress the REPL already handles — this
	// function returns without waiting for that goroutine, so its
	// deferred restore would never run and the shell is left reading
	// raw, garbled input until the user runs `stty sane`/`reset`.
	// Capturing the pre-raw state here lets the signal branch restore
	// it directly instead.
	var termState *term.State
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		termState, _ = term.GetState(fd)
	}

	// Run's own deferred UnregisterClient (internal/replcli/repl.go) never
	// gets a chance to run on an external signal — its goroutine is left
	// blocked on stdin and simply abandoned when this function returns and
	// the process exits, the same problem the termState capture above
	// solves for raw-mode restore. The callback delivers the ID over a
	// channel (not a shared variable — it's written from Run's goroutine
	// and would otherwise be read here unsynchronized) so the signal
	// branch can send the goodbye itself instead of leaving the backend to
	// notice via its 90s heartbeat-staleness sweep.
	clientIDCh := make(chan string, 1)
	replDone := make(chan error, 1)
	go func() {
		defer func() {
			// A panicking replcli.Run would otherwise never send to replDone,
			// leaving the select below stuck waiting on sigCh only — and the
			// unrecovered panic would crash the process without giving the
			// caller a chance to restore the terminal's raw mode first.
			if r := recover(); r != nil {
				logx.Printf("PANIC in replcli.Run: %v", r)
				replDone <- fmt.Errorf("internal error: %v", r)
			}
		}()
		replDone <- replcli.Run(baseURL, cwd, os.Stdin, os.Stdout, ownBackend, func(id string) {
			clientIDCh <- id
		})
	}()

	select {
	case err := <-replDone:
		if err != nil {
			fmt.Fprintf(os.Stderr, "REPL hatası: %v\n", err)
		}
	case <-sigCh:
		fmt.Println()
		if termState != nil {
			term.Restore(int(os.Stdin.Fd()), termState)
		}
		select {
		case clientID := <-clientIDCh:
			unregCtx, unregCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = replcli.NewClient(baseURL).UnregisterClient(unregCtx, clientID)
			unregCancel()
		default:
			// Not registered yet (or registration failed) — nothing to unregister.
		}
	}
}

// flagPassed reports whether a top-level flag was given, whatever its value.
func flagPassed(name string) (passed bool) {
	flag.Visit(func(f *flag.Flag) { passed = passed || f.Name == name })
	return passed
}

// isInteractive reports whether stdin is an interactive terminal, including
// a Cygwin/MSYS terminal on Windows.
func isInteractive() bool {
	fd := os.Stdin.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// spawnDetachedBackend starts this same binary as a standalone, detached
// headless backend on port — used when an interactive session finds no
// backend already running. --auto-shutdown arms the client-registry-driven
// self-shutdown (internal/app/clients.go) so it stays up exactly as long as
// something is attached to it (this CLI, or a GUI opened via /gui later),
// instead of being tied to this specific terminal session's lifetime.
// detachAttr (main_unix.go/main_windows.go) makes sure it survives this
// process exiting and isn't killed by a signal meant for this terminal.
func spawnDetachedBackend(port int) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("çalıştırılabilir dosya yolu bulunamadı: %w", err)
	}

	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		return fmt.Errorf("veri dizini oluşturulamadı: %w", err)
	}
	logFile, err := logx.OpenFile(config.DataPath("backend.log"))
	if err != nil {
		return fmt.Errorf("backend log dosyası açılamadı: %w", err)
	}
	defer logFile.Close()

	cmd := exec.Command(exe, "--headless", "--port", strconv.Itoa(port), "--auto-shutdown")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachAttr()

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("backend başlatılamadı: %w", err)
	}
	// The child's own client registry decides its lifetime, not this
	// process — Setsid detaches it into its own session so it survives
	// this process exiting. But Setsid alone doesn't change who its OS
	// parent is: as long as this process is still alive, the child is
	// still ours, and on Unix an exited child that nobody wait()s on stays
	// a zombie until its parent does (or exits, at which point it's
	// re-parented to init and reaped automatically). cmd.Process.Release()
	// used to be the "don't manage it" call here, but it does nothing to
	// prevent that zombie window — it just stops Go from tracking the
	// process, it doesn't waitpid() it. Reap it as soon as it exits
	// instead, so this call still returns immediately and the child's
	// lifetime stays independent of ours.
	reapInBackground(cmd)
	return nil
}

// reapInBackground waits on cmd from a background goroutine so an already-
// Start()ed, detached child process is waitpid()'d the moment it exits
// instead of lingering as a zombie until this process itself exits. Doesn't
// block the caller and doesn't affect the child's own independent lifetime.
func reapInBackground(cmd *exec.Cmd) {
	go func() {
		defer logx.Recover("reapInBackground")
		_ = cmd.Wait()
	}()
}

// runPrintMode sends a single message non-interactively and prints the
// reply, for scripting/testing (`memo -p "message"`) — no terminal REPL, no
// raw mode, works from a plain pipe or a driving process with no TTY at all.
// Ensures a backend is up exactly like the interactive path (attaches to one
// already listening on *port, otherwise spawns a detached one via
// spawnDetachedBackend, which ends itself a while after the last such run),
// then either continues chatID (if given) or starts a brand-new agent chat,
// mirroring session.startFreshChat/activateChat so a -p run exercises the
// exact same code path a real interactive turn does. Text piped in is added
// to the message: memo -p "summarise this" < notes.txt.
//
// The exit code is what a script goes by: 0 only when an answer came.
func runPrintMode(port int, prompt, chatID string, autoAllow bool) int {
	piped, err := readPipedText(os.Stdin, pipedTextWait)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
		return 1
	}
	if piped = strings.TrimSpace(piped); piped != "" {
		prompt = strings.TrimSpace(prompt + "\n\n" + piped)
	}
	if strings.TrimSpace(prompt) == "" {
		fmt.Fprintln(os.Stderr, "FATAL: boş mesaj gönderilemez, -p için bir metin ver / empty message, give -p some text")
		return 1
	}

	ctx := context.Background()
	client, err := ensureBackendRunning(port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
		return 1
	}

	if chatID == "" {
		cwd, _ := os.Getwd()
		id, err := client.NewAgentChat(ctx, cwd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FATAL: sohbet oluşturulamadı / could not create a chat: %v\n", err)
			return 1
		}
		chatID = id
	}
	// No SwitchChat / SetAgentEnabled: both are backend-wide, so they moved a
	// desktop app on the same backend. The request names its chat, and an agent
	// chat runs its tools per call regardless of the global agent flag.

	memoryLikely := false
	if status, err := client.EmbeddingStatus(ctx); err == nil && status.Running {
		memoryLikely = true
	}
	var lastSeqBefore uint64
	if memoryLikely {
		if events, err := client.Events(ctx); err == nil && len(events) > 0 {
			lastSeqBefore = events[len(events)-1].Seq
		}
	}

	var reply strings.Builder
	failed := false
	onChunk := func(chunk api.StreamChunk) error {
		if chunk.Error != "" {
			fmt.Fprintf(os.Stderr, "[error] %s\n", chunk.Error)
			failed = true
			return nil
		}
		switch chunk.FinishReason {
		case "agent_event":
			var ev replcli.AgentEvent
			if err := json.Unmarshal([]byte(chunk.Content), &ev); err != nil {
				return nil
			}
			switch ev.Type {
			case "tool_executing":
				fmt.Fprintf(os.Stderr, "[tool: %s]\n", ev.Tool)
			case "tool_result":
				fmt.Fprintf(os.Stderr, "[tool: %s ✓]\n", ev.Tool)
			case "tool_error":
				fmt.Fprintf(os.Stderr, "[tool: %s ✗ %s]\n", ev.Tool, ev.Error)
			case "permission_request":
				// Scripting mode has no interactive prompt to answer this —
				// resolve it automatically one way or the other rather than
				// hang forever waiting for input that will never come.
				policy := "deny_once"
				verb := "auto-denied"
				if autoAllow {
					policy = "allow_once"
					verb = "auto-allowed"
				}
				_ = client.SendPermission(ctx, ev.RequestID, policy)
				fmt.Fprintf(os.Stderr, "[permission: %s %s (print mode)]\n", ev.Tool, verb)
			}
		case "status", "usage", "activity", "memory_used", "browser_frame", "model_route":
			// Data for the app, not words of the answer.
		case "generated_image":
			// The path of the picture is the answer. One drawn in Incognito has
			// none, so a script must not take its name for a file.
			if note := replcli.PrivatePictureNote(chunk.Content); note != "" {
				fmt.Fprintf(os.Stderr, "[error] %s\n", note)
				failed = true
				return nil
			}
			reply.WriteString(chunk.Content)
		default:
			reply.WriteString(chunk.Content)
		}
		return nil
	}
	// Ctrl+C ends the turn on the backend too, not only this process.
	streamCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	err = client.SendStreamWith(streamCtx, chatID, prompt, replcli.SendOptions{AutoPermission: &autoAllow}, onChunk)
	stopSignals()
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
		return 1
	}

	fmt.Println(reply.String())
	fmt.Printf("[chat:%s]\n", chatID)
	if !failed && strings.TrimSpace(reply.String()) == "" {
		fmt.Fprintln(os.Stderr, "[error] cevap boş geldi / the answer came back empty")
		failed = true
	}
	if failed {
		return 1
	}

	if !memoryLikely {
		fmt.Println("[memory:embedding-not-running]")
		return 0
	}
	const attempts = 6
	const interval = 400 * time.Millisecond
	for range attempts {
		time.Sleep(interval)
		events, err := client.Events(ctx)
		if err != nil || len(events) == 0 {
			continue
		}
		if replcli.MemorySavedSince(events, lastSeqBefore) {
			fmt.Println("[memory:saved]")
			return 0
		}
		if msg, ok := replcli.EventDataSince(events, lastSeqBefore, "memory:error"); ok {
			fmt.Printf("[memory:error:%s]\n", msg)
			return 0
		}
	}
	fmt.Println("[memory:none-detected]")
	return 0
}

// waitForBackend polls /api/status until it responds or timeout elapses.
func waitForBackend(client *replcli.Client, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		pollCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err := client.Status(pollCtx)
		cancel()
		if err == nil {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// shouldIgnoreAutoShutdown returns true only when an unowned auto-shutdown
// backend receives a stale idle-shutdown trigger while an active client is
// still attached. An owned desktop backend shuts down immediately on owner pipe
// EOF rather than waiting for client TTL expiry.
func shouldIgnoreAutoShutdown(autoShutdown, ownerGone, hasClients bool) bool {
	return autoShutdown && !ownerGone && hasClients
}

func runDesktopSessionMain(port int, uiPath string, uiArgs []string) int {
	uiPath = strings.TrimSpace(uiPath)
	if uiPath == "" {
		fmt.Fprintln(os.Stderr, "FATAL: --desktop-session requires --ui <path>")
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: resolve backend executable: %v\n", err)
		return 1
	}

	var logOut io.Writer = io.Discard
	_ = os.MkdirAll(config.DataDir(), 0755)
	if logFile, lErr := logx.OpenFile(config.DataPath("backend.log")); lErr == nil {
		defer logFile.Close()
		logOut = logFile
	}

	launchMs := strings.TrimSpace(os.Getenv("MEMO_LAUNCH_START_MS"))
	if launchMs == "" {
		launchMs = strconv.FormatInt(time.Now().UnixMilli(), 10)
	}
	uiEnv := []string{
		"MEMO_LAUNCH_START_MS=" + launchMs,
		"MEMO_BACKEND_READY_MS=" + launchMs,
	}

	sigs := []os.Signal{os.Interrupt}
	if runtime.GOOS != "windows" {
		sigs = append(sigs, syscall.SIGTERM, syscall.SIGHUP)
	}
	sigCtx, stopSig := signal.NotifyContext(context.Background(), sigs...)
	defer stopSig()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := replcli.NewClient(baseURL)

	backendArgs := []string{"--headless", "--port", strconv.Itoa(port), "--auto-shutdown", "--owned"}
	if os.Getenv("KORTEKS_OS_MODE") == "1" {
		backendArgs = append(backendArgs, "--os-mode")
	}

	code, err := procjob.RunDesktopSession(sigCtx, procjob.DesktopSessionConfig{
		UIPath:      uiPath,
		UIArgs:      uiArgs,
		UIEnv:       uiEnv,
		BackendPath: exe,
		BackendArgs: backendArgs,
		ProbeHealthy: func(pCtx context.Context) bool {
			return client.Status(pCtx) == nil
		},
		ReadyTimeout:    15 * time.Second,
		GracefulTimeout: 18 * time.Second,
		LogOut:          logOut,
		OnBackendReady: func() {
			uiEnv[1] = "MEMO_BACKEND_READY_MS=" + strconv.FormatInt(time.Now().UnixMilli(), 10)
		},
	})
	if err != nil {
		_, _ = fmt.Fprintf(logOut, "desktop-session error: %v\n", err)
		fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
		if code == 0 {
			return 1
		}
	}
	return code
}
