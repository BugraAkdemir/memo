// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"memo/internal/app"
	"memo/internal/bysystem"
	"memo/internal/replcli"
	"memo/internal/signin"
)

// maxSetupInput is far more than a key, a sign-in and a few names need.
const maxSetupInput = 128 << 10

// runSetupCommand implements `memo setup`, which an operating system that brings
// Memo runs before Memo's first start (/usr/lib/memo/setup is a link to it):
//
//	setup          reads {"mode","provider","api_key","model","service","agents"} on stdin and saves it
//	setup check    tries the same input and saves nothing
//	setup login    signs in with a second device while installing (internal/signin)
//	setup status   says whether Memo is set up, and how
//
// The answer is one JSON object on stdout. The key comes in on stdin only, because
// everybody on the computer can read a command line, and it is never printed. Exit
// code 0: done, 1: not done and the answer says why, 2: the input is unusable.
func runSetupCommand(args []string) int {
	silenceLogs()
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	if verb == "login" {
		path, err := app.SetupFilePath()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return signin.Main(args[1:], path, os.Stdout)
	}
	if len(args) > 1 || verb != "" && verb != "check" && verb != "status" {
		fmt.Fprintln(os.Stderr, "usage: setup [check|status|login --service ID --state DIR]  < {\"mode\",\"provider\",\"api_key\",\"model\",\"service\",\"agents\"}")
		return 2
	}
	path, err := app.SetupFilePath()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	catalogue, err := app.LoadSetupCatalogue(path)
	if err != nil && verb != "status" {
		fmt.Fprintln(os.Stderr, "setup:", err)
		return 1
	}
	if verb == "status" {
		return printSetup(app.SetupStatus(catalogue))
	}
	choice, err := readSetupChoice(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "setup:", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if verb == "check" {
		return printSetup(app.CheckSetup(ctx, catalogue, choice))
	}
	if replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", bysystem.Port())).Status(ctx) == nil {
		return printSetup(app.SetupResult{Mode: choice.Mode, Problem: &app.SetupProblem{Code: "running",
			TR: "Memo şu an çalışıyor. Ayarlarını kendi penceresinden değiştir.",
			EN: "Memo is running. Change its settings in its own window."}})
	}
	return printSetup(app.SetUp(ctx, catalogue, choice))
}

// readSetupChoice never repeats the input in an error: it holds the key.
func readSetupChoice(in io.Reader) (choice app.SetupChoice, err error) {
	raw, err := io.ReadAll(io.LimitReader(in, maxSetupInput+1))
	switch {
	case err != nil:
		return choice, errors.New("the input could not be read")
	case len(raw) > maxSetupInput:
		return choice, errors.New("the input is too long")
	case json.Unmarshal(raw, &choice) != nil:
		return choice, errors.New("the input is not a JSON object with the texts mode, provider, api_key, model and service, and the list agents")
	}
	return choice, nil
}

func printSetup(res app.SetupResult) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil || !res.OK {
		return 1
	}
	return 0
}
