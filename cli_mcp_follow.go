// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"memo/internal/app"
	"memo/internal/config"
	"memo/internal/mcpinstall"
	"memo/internal/mcpserver"
	"memo/internal/replcli"
)

// mcpFollowCmd is `memo mcp follow`, which a system that Memo came with runs every
// minute: it fetches the agents chosen in the setup and connects new ones.
func mcpFollowCmd(port int) int {
	path, err := app.SetupFilePath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "memo mcp follow:", err)
		return 1
	}
	catalogue, err := app.LoadSetupCatalogue(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "memo mcp follow:", err)
		return 1
	}
	in, err := mcpinstall.New(nil, mcpInstallsPath(), config.DataDir(), port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "memo mcp follow:", err)
		return 1
	}
	var client *replcli.Client
	names := map[string]string{}
	f := &mcpinstall.Follower{
		In: in, Wanted: app.AgentsToFetchPath(), State: filepath.Join(config.ConfigDir(), "agents-followed.json"),
		Source: map[string]string{}, Groups: followedGroups(),
		Client: &http.Client{Timeout: time.Minute}, Now: time.Now,
		Reachable: func() (mcpinstall.Clients, error) {
			var err error
			client, err = ensureBackendRunning(port)
			if err != nil {
				return nil, err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if st, err := client.GetMCPStatus(ctx); err != nil {
				return nil, err
			} else if !st.Enabled {
				if err := client.SetMCPEnabled(ctx, true); err != nil {
					return nil, err
				}
			}
			return cliClients{client}, nil
		},
		Connected: func(r mcpinstall.Result, fetched bool) {
			printInstalled(os.Stdout, r)
			tellConnected(r.Label, names[r.Agent], fetched)
		},
	}
	for _, a := range catalogue.Agents {
		f.Source[a.ID] = a.Source
		names[a.ID] = a.Command
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	if err := f.Round(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "memo mcp follow:", err)
		return 1
	}
	return 0
}

// followedGroups is everything: the person of such a system wants an agent to be able
// to do what Memo can. Sending something still asks them each time.
func followedGroups() []string {
	return slices.DeleteFunc(mcpserver.KnownGroups(), func(g string) bool { return g == mcpserver.GroupMemoryWrite })
}

// tellConnected says so on the desktop. command is what starts the agent.
func tellConnected(label, command string, fetched bool) {
	title, text := label+" is connected to Memo", "It can use Memo and this computer. You approve what matters."
	if app.SystemLanguage() == "tr" {
		title, text = label+" Memo'ya bağlandı", "Memo'yu ve bu bilgisayarı kullanabilir. Önemli işleri sen onaylarsın."
		if fetched && command != "" {
			title, text = label+" hazır", "Başlatmak için terminale "+command+" yaz. Memo'ya bağlandı."
		}
	} else if fetched && command != "" {
		title, text = label+" is ready", "To start it, type "+command+" in a terminal. It is connected to Memo."
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, "notify-send", "--app-name=Memo", "--icon=memo", "--", title, text).Run()
	if err != nil && !errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintln(os.Stderr, "memo mcp follow: notify-send:", err)
	}
}
