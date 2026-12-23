// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"encoding/json"
	"net/http"

	"memo/internal/apierr"
)

// writeAPIError answers with {"error": text, "code": code}. The app turns the
// code into a sentence that says what to do and falls back to the text; a
// plain http.Error body carries no code, so its reader only sees the raw text.
// The code comes from the error itself (internal/apierr) and is left out when
// it has none.
func writeAPIError(w http.ResponseWriter, status int, err error) {
	body := map[string]string{"error": err.Error()}
	if code := apierr.Code(err); code != "" {
		body["code"] = code
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

// apiErrorStatus is the HTTP status for err: 409 when the request is fine but
// the person has to decide or wait first, 400 for the other known cases, and
// fallback for an error nobody gave a code.
func apiErrorStatus(err error, fallback int) int {
	switch apierr.Code(err) {
	case "":
		return fallback
	case apierr.SafetyCopyFailed, apierr.SyncBusy, apierr.WipeIncomplete:
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}
