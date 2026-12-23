package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"strings"

	"memo/internal/bysystem"
	"memo/internal/logx"
)

// portCommand turns one of the single-purpose flags (--status, --kill) into a
// word command: "memo status --port 9000" does what "memo --status --port
// 9000" does. People type the word first.
func portCommand(name string, run func(port int) int) func([]string) int {
	return func(args []string) int {
		fs := flag.NewFlagSet(name, flag.ContinueOnError)
		port := fs.Int("port", bysystem.Port(), "Backend port")
		if err := fs.Parse(args); err != nil {
			return 2
		}
		silenceLogs()
		return run(*port)
	}
}

// wordCommand is portCommand for a command that takes nothing at all.
func wordCommand(run func() int) func([]string) int {
	return func([]string) int {
		silenceLogs()
		return run()
	}
}

// silenceLogs keeps the internal packages' INFO lines out of a one-shot
// command's short, readable result.
func silenceLogs() {
	logx.SetOutput(io.Discard)
	log.SetOutput(io.Discard)
}

// unknownCommand answers words after "memo" that mean nothing. They used to
// be ignored, so a typo such as "memo provder list" started a backend and
// opened a chat instead of saying so.
func unknownCommand(words []string, known map[string]func([]string) int) int {
	word := words[0]
	if _, ok := known[word]; ok {
		fmt.Fprintf(os.Stderr, "Komutu başa yaz / write the command first: memo %s ...\n", strings.Join(words, " "))
		return 2
	}
	fmt.Fprintf(os.Stderr, "Bilinmeyen komut / unknown command: %s\n", word)
	if best := closestCommand(word, known); best != "" {
		fmt.Fprintf(os.Stderr, "Bunu mu demek istedin / did you mean: memo %s\n", best)
	}
	fmt.Fprintln(os.Stderr, "Bütün komutlar / all commands: memo help")
	fmt.Fprintf(os.Stderr, "Tek soru sormak için / to ask one question: memo -p %q\n", strings.Join(words, " "))
	return 2
}

// closestCommand is the command a mistyped word most likely meant, or "".
func closestCommand(word string, known map[string]func([]string) int) string {
	word = strings.ToLower(word)
	limit := 1
	if len([]rune(word)) >= 4 {
		limit = 2
	}
	names := make([]string, 0, len(known))
	for name := range known {
		if !strings.HasPrefix(name, "-") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	best, bestDistance := "", limit+1
	for _, name := range names {
		d := editDistance(word, name)
		if len(word) >= 3 && strings.HasPrefix(name, word) {
			d = 0 // "prov" is the beginning of "provider"
		}
		if d < bestDistance {
			best, bestDistance = name, d
		}
	}
	return best
}

// editDistance counts the letters to add, drop or replace to get from a to b.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
