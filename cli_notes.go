// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"memo/internal/bysystem"
)

// runNotesCommand implements `memo notes`: Memo's important memory as
// Markdown notes (docs/MEMORY_NOTES.md).
//
//	memo notes                 where the notes are
//	memo notes sync            sync notes and memory now
//	memo notes vault <dir>     show the notes inside an Obsidian vault
func runNotesCommand(args []string) int {
	verb := ""
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		verb, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("notes", flag.ContinueOnError)
	port := fs.Int("port", bysystem.Port(), "Backend port")
	flagArgs, positional := splitFlagsAndPositional(args, nil)
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	c, err := ensureBackendRunning(*port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	switch verb {
	case "":
		pools, err := c.MemoryNotesPools(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		fmt.Println("Hafıza notları / memory notes:")
		for _, p := range pools {
			fmt.Printf("  %-24s %s\n", p.Name, p.Dir)
		}
		fmt.Println("\nDüzenle, birkaç saniyede aramaya yansır / edit them; search picks it up within seconds.")
		return 0
	case "sync":
		rep, err := c.SyncMemoryNotes(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		fmt.Printf("notlardan / from notes: +%d ~%d ↔%d -%d   hafızadan / from memory: +%d -%d\n",
			rep.Imported, rep.Updated, rep.Moved, rep.Retired, rep.Exported, rep.Removed)
		return 0
	case "vault":
		if len(positional) != 1 {
			fmt.Fprintln(os.Stderr, "kullanım / usage: memo notes vault <Obsidian vault klasörü / folder>")
			return 1
		}
		vault, err := filepath.Abs(positional[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		links, err := c.LinkMemoryNotesVault(ctx, vault)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		code := 0
		for _, l := range links {
			fmt.Printf("  %-24s %s → %s  [%s]\n", l.Pool, l.Link, l.Target, l.Status)
			if l.Status != "created" && l.Status != "exists" {
				code = 1
			}
		}
		return code
	}
	fmt.Fprintln(os.Stderr, "kullanım / usage: memo notes [sync | vault <dir>] [--port 8090]")
	return 1
}
