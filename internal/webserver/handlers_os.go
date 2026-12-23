// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"time"

	"memo/internal/osbridge"
	"memo/internal/proactive"
)

func (s *Server) handleOSDoctorEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload proactive.DoctorEventPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid doctor event payload", http.StatusBadRequest)
		return
	}

	bridge := proactive.DefaultDoctorBridge()
	suggestion := bridge.Ingest(payload)

	writeJSON(w, map[string]any{
		"ok":         true,
		"incidents":  len(payload.Report.Incidents),
		"suggestion": suggestion,
	})
}

func (s *Server) handleOSStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	client := osbridge.NewClient("")
	osMode := os.Getenv("KORTEKS_OS_MODE") == "1"
	if _, err := os.Stat(client.SocketPath); err == nil {
		osMode = true
	}

	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()

	var sysdHealth any
	sysdReachable := false
	if rawHealth, err := client.Health(ctx); err == nil {
		sysdReachable = true
		var parsed any
		if json.Unmarshal([]byte(rawHealth), &parsed) == nil {
			sysdHealth = parsed
		} else {
			sysdHealth = rawHealth
		}
	}

	latestReport, hasReport := proactive.DefaultDoctorBridge().Latest()

	resp := map[string]any{
		"os_mode":        osMode,
		"sysd_socket":    client.SocketPath,
		"sysd_reachable": sysdReachable,
		"sysd_health":    sysdHealth,
		"briefing_card":  proactive.DefaultDoctorBridge().FormatDailyBriefingSection(0),
	}
	if hasReport {
		resp["latest_doctor_report"] = latestReport
	}
	writeJSON(w, resp)
}
