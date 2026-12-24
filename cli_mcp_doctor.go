// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"memo/internal/localkey"
	"memo/internal/replcli"
)

// `memo mcp doctor`: everything between an agent and Memo on one screen, and
// for each thing that is wrong the command or the place that fixes it.

// doctorReport collects the lines and remembers whether anything is broken.
type doctorReport struct {
	out    io.Writer
	broken bool
}

func (d *doctorReport) ok(format string, args ...any) {
	fmt.Fprintf(d.out, "✓ "+format+"\n", args...)
}

// bad is something that keeps an agent from working, fix what to do.
func (d *doctorReport) bad(what, fix string) {
	d.broken = true
	fmt.Fprintf(d.out, "✗ %s\n  → %s\n", what, fix)
}

// note is something that works, but less well than it could.
func (d *doctorReport) note(what, fix string) {
	fmt.Fprintf(d.out, "! %s\n  → %s\n", what, fix)
}

// mcpDoctor checks for an agent that would work in folder. The exit code is 1
// if something is broken.
func mcpDoctor(ctx context.Context, c *replcli.Client, port int, folder string, wasRunning bool, out io.Writer) int {
	d := &doctorReport{out: out}
	check, err := c.CheckMCP(ctx, folder)
	if err != nil {
		d.bad("Memo cevap vermedi / Memo did not answer: "+err.Error(), "memo --status")
		return 1
	}
	if wasRunning {
		d.ok("Memo %s çalışıyor / is running (port %d)", check.Version, port)
	} else {
		d.ok("Memo %s kapalıydı, sorun değil: ajan onu başlatır / was not running, which is fine: an agent starts it (port %d)", check.Version, port)
	}
	if check.Enabled {
		d.ok("MCP sunucusu açık / MCP server on")
	} else {
		d.bad("MCP sunucusu kapalı / the MCP server is off", "memo mcp enable")
	}

	doctorAgents(ctx, d, c, port, check.Enabled)

	switch m := check.Memory; {
	case !m.On:
		d.bad("Hafıza kapalı / memory is off", "Memo › Ayarlar › Hafıza / Memo › Settings › Memory")
	case !m.Ready:
		d.note("Hafıza hâlâ açılıyor / memory is still starting", "Birkaç saniye sonra tekrar dene / try again in a few seconds")
	case !m.ByMeaning:
		d.note("Hafıza yalnız kelimeyle aranıyor: gömme modeli çalışmıyor / memory is searched by words only: the embedding model is not running",
			"Memo › Ayarlar › Hafıza / Memo › Settings › Memory (memo model list)")
	default:
		d.ok("Hafıza anlam ve kelimeyle aranıyor / memory is searched by meaning and by words")
	}

	switch {
	case check.ProjectRoot != "":
		d.ok("Bu klasör bir Memo projesi, kendi hafızası var / this folder is a Memo project with its own memory: %s", check.ProjectRoot)
	case check.CannotBeProject != "":
		d.ok("Bu klasörde genel hafıza kullanılır / this folder uses the general memory: %s", folder)
	default:
		d.note(fmt.Sprintf("Bu klasör Memo projesi değil, genel hafıza kullanılır / this folder is not a Memo project, it uses the general memory: %s", folder),
			"Kendi hafızası olsun istersen / to give it a memory of its own: memo project init")
	}
	if d.broken {
		return 1
	}
	return 0
}

func doctorAgents(ctx context.Context, d *doctorReport, c *replcli.Client, port int, serverOn bool) {
	in, err := newMCPInstaller(c, port)
	if err != nil {
		d.bad(err.Error(), "memo mcp setup")
		return
	}
	states, err := in.States(ctx)
	if err != nil {
		d.bad(err.Error(), "memo mcp setup")
		return
	}
	connected := false
	for _, st := range states {
		repair := "memo mcp install " + st.Agent
		if !st.Connected {
			d.note(st.Label+": bulundu ama bağlı değil / found, not connected", repair)
			continue
		}
		connected = true
		if st.Problem != "" {
			d.bad(st.Label+": "+st.Problem, repair)
			continue
		}
		tokens, file, known := in.Tokens(st.Agent)
		switch {
		case !known || !serverOn:
			// The file is somewhere else, or no token works right now.
			d.ok("%s: bağlı / connected", st.Label)
		case len(tokens) == 0:
			d.bad(fmt.Sprintf("%s: Memo %s içinde yok / Memo is not in %s", st.Label, file, file), repair)
		case !slices.ContainsFunc(tokens, func(t string) bool { return tokenWorks(ctx, port, t) }):
			d.bad(fmt.Sprintf("%s: %s içindeki token geçersiz / the token in %s is not valid any more", st.Label, file, file), repair)
		default:
			d.ok("%s: bağlı, token geçerli / connected, its token works", st.Label)
		}
	}
	if !connected {
		d.bad("Bağlı ajan yok / no agent is connected", "memo mcp setup")
	}
}

// tokenWorks asks the MCP endpoint itself. A request without a session is
// refused either way, but a wrong token is refused first, with 401.
func tokenWorks(ctx context.Context, port int, token string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, fmt.Sprintf("http://127.0.0.1:%d/mcp", port), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	resp, err := (&http.Client{Transport: localkey.Transport{}}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode != http.StatusUnauthorized
}
