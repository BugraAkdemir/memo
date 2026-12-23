// SPDX-License-Identifier: AGPL-3.0-or-later

package remoteauth

import (
	"crypto/rand"
	"crypto/subtle"
	"math/big"
	"strings"
)

// setupCodeAlphabet leaves out what is easily misread when a person copies the
// code from a terminal to a phone: 0/O, 1/I/L.
const setupCodeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// GenerateSetupCode returns the code that proves somebody can see this
// computer's screen or log, in the form "ABCD-2345". Together with the
// brute-force limiter its eight characters are far out of reach for guessing.
func GenerateSetupCode() (string, error) {
	max := big.NewInt(int64(len(setupCodeAlphabet)))
	var b strings.Builder
	for i := 0; i < 8; i++ {
		if i == 4 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(setupCodeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// VerifySetupCode compares what a person typed with the code: case, spaces and
// the dash do not matter. An empty code never matches.
func VerifySetupCode(want, typed string) bool {
	w, t := plainSetupCode(want), plainSetupCode(typed)
	return w != "" && subtle.ConstantTimeCompare([]byte(w), []byte(t)) == 1
}

func plainSetupCode(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(setupCodeAlphabet, r) {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}
