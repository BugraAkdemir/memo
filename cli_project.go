// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"memo/internal/bysystem"
	"memo/internal/replcli"
)

// runProjectCommand implements `memo project` (docs/PROJECT_FOLDER.md):
//
//	memo project init [folder]     set the folder up as a Memo project
//	memo project status [folder]   which project the folder belongs to
//
// The desktop app offers the same when a folder is picked for an agent chat;
// people who use Memo only from other agents never see that.
func runProjectCommand(args []string) int {
	verb := ""
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		verb, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("project", flag.ContinueOnError)
	port := fs.Int("port", bysystem.Port(), "Backend port")
	flagArgs, positional := splitFlagsAndPositional(args, nil)
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if verb != "init" && verb != "status" || len(positional) > 1 {
		fmt.Fprintln(os.Stderr, "kullanım / usage: memo project init|status [klasör / folder] [--port 8090]")
		return 1
	}
	folder := "."
	if len(positional) == 1 {
		folder = positional[0]
	}
	folder, err := filepath.Abs(folder)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	c, err := ensureBackendRunning(*port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if verb == "status" {
		return projectStatusCmd(ctx, c, folder, os.Stdout)
	}
	return projectInitCmd(ctx, c, folder, os.Stdout)
}

func projectInitCmd(ctx context.Context, c *replcli.Client, folder string, out io.Writer) int {
	res, err := c.SetupProject(ctx, folder)
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	fmt.Fprintf(out, "✓ Memo projesi / Memo project: %s\n", res.Root)
	for _, f := range res.Created {
		fmt.Fprintln(out, "  +", f)
	}
	fmt.Fprintln(out, "Bu klasörde çalışan ajanlar artık yalnız bu projenin hafızasını görür. Genel hafızandaki eski kayıtlar yerinde kalır.")
	fmt.Fprintln(out, "Agents working in this folder now see only this project's memory. Older entries stay in your general memory.")
	return 0
}

func projectStatusCmd(ctx context.Context, c *replcli.Client, folder string, out io.Writer) int {
	check, err := c.CheckMCP(ctx, folder)
	switch {
	case err != nil:
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	case check.ProjectRoot != "":
		fmt.Fprintf(out, "Memo projesi / Memo project: %s\n", check.ProjectRoot)
	case check.CannotBeProject != "":
		fmt.Fprintln(out, check.CannotBeProject)
	default:
		fmt.Fprintf(out, "%s Memo projesi değil / is not a Memo project. memo project init\n", folder)
	}
	return 0
}
