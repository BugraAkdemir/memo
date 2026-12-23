package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"memo/internal/bysystem"
)

const systemdUnitName = "memo.service"

// runServiceCommand implements `memo service install|uninstall|status` —
// systemd --user service management (Faz 3, yapacam.md). A user service
// rather than a system one deliberately: it needs no root/sudo, matching
// this being a personal, single-user self-hosted setup, not a
// multi-tenant system daemon. A user service ends with the last login session
// and does not start before one, unless the account may "linger". Install turns
// that on (it needs no root for one's own account) and says so: it used to be
// printed as a follow-up, and whoever skipped the line had a server that stopped
// the moment the SSH window was closed.
func runServiceCommand(args []string) int {
	if runtime.GOOS != "linux" {
		fmt.Fprintln(os.Stderr, "`memo service` yalnızca Linux'ta destekleniyor (systemd). / `memo service` is only supported on Linux (systemd).")
		return 1
	}
	if len(args) < 1 {
		printServiceUsage()
		return 1
	}

	if bysystem.Installed() && (args[0] == "install" || args[0] == "uninstall") {
		fmt.Println("Memo bu sistemde zaten bir hizmet. / Memo already is a service of this system.")
		return 0
	}

	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ContinueOnError)
		fs.Usage = printServiceUsage
		port := fs.Int("port", 8090, "Backend port")
		lan := fs.Bool("lan", false, "Bind 0.0.0.0 instead of 127.0.0.1 (see --lan's own help)")
		flagArgs, _ := splitFlagsAndPositional(args[1:], map[string]bool{"lan": true})
		if err := fs.Parse(flagArgs); err != nil {
			return 1
		}
		return serviceInstall(*port, *lan)
	case "uninstall":
		return serviceUninstall()
	case "status":
		return serviceStatus()
	case "restart":
		return serviceRestart()
	default:
		printServiceUsage()
		return 1
	}
}

func printServiceUsage() {
	fmt.Fprintln(os.Stderr, `kullanım / usage:
  memo service install [--port N] [--lan]
  memo service uninstall
  memo service status
  memo service restart

not / note: bunlar hep "systemctl --user" komutlarını sarmalıyor (root/sudo
gerekmez) — elle systemctl kullanmak isterseniz de "--user" ekleyin, aksi
halde farklı bir yetkilendirme yoluna (sistem geneli, polkit) girer ve
"Unit memo.service not found" hatası alırsınız.
note: these all wrap "systemctl --user" commands (no root/sudo needed) — if
you run systemctl by hand instead, include "--user" too, otherwise it goes
through a different (system-wide, polkit) authorization path and fails
with "Unit memo.service not found".`)
}

// buildUnitFile is a pure function (no filesystem/exec access) so its
// output is directly testable without a real systemd around.
//
// Found live on a real RPi self-hosted install (uninstall-selfhosted.sh
// deleted ~/.memo/ completely, yet the account/memory/chat history it was
// supposed to remove came right back on the next install): this never set
// MEMO_DATA_DIR, so config.DataDir() (internal/config/config.go) fell back
// to its relative-path default ("data") — and since systemd --user units
// default their working directory to $HOME when WorkingDirectory= isn't
// set, every systemd-managed backend was silently reading/writing
// $HOME/data (and, since ConfigDir() derives from DataDir(), $HOME/config)
// instead of ~/.memo/data — the location every install/update/uninstall
// script actually manages. binPath resolves to <MEMO_HOME>/bin/memo (the
// CLI wrapper always execs that real path before `service install` runs),
// so its grandparent directory IS MEMO_HOME — matches the exact
// MEMO_DATA_DIR value internal/app/cliadmin.go's ReinstallCLI wrapper
// generation already uses for the desktop-app install path.
func buildUnitFile(binPath string, port int, lan bool) string {
	execArgs := fmt.Sprintf("--headless --port %d", port)
	if lan {
		execArgs += " --lan"
	}
	dataDir := filepath.Join(filepath.Dir(filepath.Dir(binPath)), "data")
	return fmt.Sprintf(`[Unit]
Description=Memo self-hosted backend
After=network.target

[Service]
Environment=MEMO_DATA_DIR=%s
ExecStart=%s %s
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`, dataDir, binPath, execArgs)
}

func systemdUnitPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "systemd", "user", systemdUnitName), nil
}

// runSystemctl shells out to `systemctl --user <args...>`, returning
// combined stdout+stderr for the caller to surface on failure.
func runSystemctl(args ...string) (string, error) {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func serviceInstall(port int, lan bool) int {
	binPath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "binary yolu bulunamadı / failed to resolve binary path: %v\n", err)
		return 1
	}
	unitPath, err := systemdUnitPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "systemd yolu bulunamadı / failed to resolve systemd path: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "dizin oluşturulamadı / failed to create directory: %v\n", err)
		return 1
	}
	if err := os.WriteFile(unitPath, []byte(buildUnitFile(binPath, port, lan)), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "unit dosyası yazılamadı / failed to write unit file: %v\n", err)
		return 1
	}

	if out, err := runSystemctl("daemon-reload"); err != nil {
		fmt.Fprintf(os.Stderr, "daemon-reload başarısız / daemon-reload failed: %v\n%s\n", err, out)
		return 1
	}
	if out, err := runSystemctl("enable", "--now", systemdUnitName); err != nil {
		fmt.Fprintf(os.Stderr, "servis etkinleştirilemedi / failed to enable service: %v\n%s\n", err, out)
		return 1
	}

	fmt.Printf("✓ Servis kuruldu ve başlatıldı / service installed and started: %s\n", unitPath)
	fmt.Println(keepServiceAfterLogout())
	return 0
}

// runLoginctl is a variable so a test can stand in for the real program.
var runLoginctl = func(args ...string) (string, error) {
	out, err := exec.Command("loginctl", append([]string{"--no-ask-password"}, args...)...).CombinedOutput()
	return string(out), err
}

// keepServiceAfterLogout lets the services of this account run without a login
// session and returns what to tell the person.
func keepServiceAfterLogout() string {
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if out, err := runLoginctl("enable-linger", name); err != nil {
		return fmt.Sprintf(`⚠ Memo şu an çalışıyor, ama oturumu (SSH) kapatınca duracak. Bir kez şunu çalıştır:
⚠ Memo is running now, but it will stop when you log out (close SSH). Run this once:
  sudo loginctl enable-linger %s
  (%s)`, name, strings.TrimSpace(out+" "+err.Error()))
	}
	return "✓ Oturumu kapatsan da çalışır, bilgisayar yeniden başlayınca kendiliğinden açılır / " +
		"it keeps running after you log out and starts again after a reboot."
}

func serviceUninstall() int {
	unitPath, err := systemdUnitPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "systemd yolu bulunamadı / failed to resolve systemd path: %v\n", err)
		return 1
	}

	// Best-effort: disable+stop even if the unit file is already gone (a
	// previous partial uninstall, or systemd still remembers it from
	// daemon-reload) — systemctl itself reports a clear error in that case,
	// which is fine to just surface rather than treat as fatal.
	if out, err := runSystemctl("disable", "--now", systemdUnitName); err != nil {
		fmt.Fprintf(os.Stderr, "servis durdurulamadı (muhtemelen zaten kurulu değil) / failed to stop service (likely already not installed): %s\n", out)
	}

	if _, err := os.Stat(unitPath); err == nil {
		if err := os.Remove(unitPath); err != nil {
			fmt.Fprintf(os.Stderr, "unit dosyası silinemedi / failed to remove unit file: %v\n", err)
			return 1
		}
	}
	runSystemctl("daemon-reload")

	fmt.Println("✓ Servis kaldırıldı / service uninstalled.")
	return 0
}

func serviceStatus() int {
	out, err := runSystemctl("status", systemdUnitName, "--no-pager")
	fmt.Print(out)
	if err != nil {
		// systemctl status exits non-zero for a stopped-but-installed unit
		// too (not just "doesn't exist") — the printed output above already
		// distinguishes those cases, so this isn't itself a command failure.
		return 0
	}
	return 0
}

// serviceRestart exists so a user's natural first instinct — "restart the
// service" — has a `memo service` subcommand to reach for, instead of
// requiring them to already know the unit is a "--user" one and type the
// full `systemctl --user restart memo` themselves (BUG-ONB2: a plain
// `systemctl restart memo`/`sudo systemctl restart memo` both fail, for two
// different reasons, with no indication either time that "--user" was the
// missing piece).
func serviceRestart() int {
	out, err := runSystemctl("restart", systemdUnitName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "servis yeniden başlatılamadı / failed to restart service: %v\n%s\n", err, out)
		return 1
	}
	fmt.Println("✓ Servis yeniden başlatıldı / service restarted.")
	return 0
}
