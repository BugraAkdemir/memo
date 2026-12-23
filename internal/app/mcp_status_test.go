// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"memo/internal/mcpserver"
)

func TestMCPMemoryState_SaysWhetherASearchFindsByMeaning(t *testing.T) {
	var down atomic.Bool
	a := newMCPSearchApp(t, &down)
	if st := a.mcpMemoryState(context.Background()); !st.On || !st.Ready || !st.ByMeaning {
		t.Fatalf("with an embedding model = %+v", st)
	}
	down.Store(true)
	st := a.mcpMemoryState(context.Background())
	if st.ByMeaning || !strings.Contains(st.Describe(), "words only") {
		t.Fatalf("without one = %+v", st)
	}
	a.cfg.Memory.MemoryEnabled = false
	if st := a.mcpMemoryState(context.Background()); st.On || !strings.Contains(st.Describe(), "turned off") {
		t.Fatalf("switched off = %+v", st)
	}
}

func TestMCPAddCalendarEvent_NeedsTheApprovalOfThisCall(t *testing.T) {
	var down atomic.Bool
	b := mcpBackend{newMCPSearchApp(t, &down)}
	if _, err := b.AddCalendarEvent(context.Background(), mcpserver.CalendarEntry{Title: "x"}); !errors.Is(err, errMCPNotApproved) {
		t.Fatalf("err = %v", err)
	}
}
