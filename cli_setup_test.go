// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"
)

func TestReadSetupChoice(t *testing.T) {
	c, err := readSetupChoice(strings.NewReader(`{"mode":"key","provider":"groq","api_key":"gsk_1","model":"","later":"unknown fields are fine"}`))
	if err != nil || c.Mode != "key" || c.Provider != "groq" || c.APIKey != "gsk_1" {
		t.Errorf("choice = %+v, %v", c, err)
	}
	const secret = "gsk_secret"
	for name, in := range map[string]string{
		"empty":      "",
		"not JSON":   secret,
		"wrong type": `{"api_key":["` + secret + `"]}`,
		"too long":   `{"api_key":"` + secret + strings.Repeat("x", maxSetupInput) + `"}`,
	} {
		_, err := readSetupChoice(strings.NewReader(in))
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error repeats the input: %v", name, err)
		}
	}
}

func TestRunSetupCommand_Usage(t *testing.T) {
	for _, args := range [][]string{{"--api-key", "x"}, {"check", "x"}, {"frobnicate"}} {
		if runSetupCommand(args) != 2 {
			t.Errorf("setup %v was accepted", args)
		}
	}
}
