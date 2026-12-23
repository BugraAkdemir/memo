// SPDX-License-Identifier: AGPL-3.0-or-later

package remoteauth

import (
	"strings"
	"testing"
)

func TestSetupCode(t *testing.T) {
	code, err := GenerateSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 9 || code[4] != '-' {
		t.Fatalf("code = %q, want the form ABCD-2345", code)
	}
	other, err := GenerateSetupCode()
	if err != nil {
		t.Fatal(err)
	}
	if other == code {
		t.Fatal("two codes are the same")
	}
	for _, typed := range []string{code, strings.ToLower(code), " " + strings.ReplaceAll(code, "-", " ")} {
		if !VerifySetupCode(code, typed) {
			t.Errorf("%q was refused for %q", typed, code)
		}
	}
	for _, typed := range []string{"", "-", other, code[:4]} {
		if VerifySetupCode(code, typed) {
			t.Errorf("%q was accepted for %q", typed, code)
		}
	}
	if VerifySetupCode("", "") {
		t.Error("an empty code must never match")
	}
}
