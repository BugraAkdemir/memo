package twin

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// The zone nobody chose used to be stored as "UTC", so a morning briefing for
// 09:00 came three hours late in Türkiye.
func TestTimezoneFollowsTheComputerUntilOneIsChosen(t *testing.T) {
	computer := "Europe/Istanbul"
	old := ComputerTimezone
	ComputerTimezone = func() string { return computer }
	defer func() { ComputerTimezone = old }()

	ctx := context.Background()
	s := newBriefingStore(t)
	p, err := s.Preferences(ctx)
	if err != nil || p.Timezone != computer || p.TimezoneSet {
		t.Fatalf("new installation: %q, set %v, %v", p.Timezone, p.TimezoneSet, err)
	}

	// What an older version left behind.
	if err := s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO twin_preferences(id,value) VALUES(1,'{"timezone":"UTC","work_start":"09:00","work_end":"18:00"}')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Preferences(ctx); p.Timezone != computer || p.TimezoneSet {
		t.Fatalf("old preferences: %q, set %v", p.Timezone, p.TimezoneSet)
	}

	// Saving something else must not freeze the zone.
	if err := s.SavePreferences(ctx, p); err != nil {
		t.Fatal(err)
	}
	computer = "Europe/Berlin"
	if p, _ = s.Preferences(ctx); p.Timezone != "Europe/Berlin" {
		t.Fatalf("after moving the computer: %q", p.Timezone)
	}

	for _, zone := range []string{"UTC", "Asia/Tokyo"} {
		p.Timezone, p.TimezoneSet = zone, true
		if err := s.SavePreferences(ctx, p); err != nil {
			t.Fatal(err)
		}
		if p, _ = s.Preferences(ctx); p.Timezone != zone || !p.TimezoneSet {
			t.Fatalf("chosen %s: %q, set %v", zone, p.Timezone, p.TimezoneSet)
		}
	}
	p.Timezone, p.TimezoneSet = "", false
	if err := s.SavePreferences(ctx, p); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Preferences(ctx); p.Timezone != computer || p.TimezoneSet {
		t.Fatalf("back to the computer's zone: %q, set %v", p.Timezone, p.TimezoneSet)
	}
}

func TestComputerTimezoneIsAZoneWithTheComputersClock(t *testing.T) {
	loc, err := time.LoadLocation(ComputerTimezone())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if got, want := now.In(loc).Format(time.RFC3339), now.Format(time.RFC3339); got != want {
		t.Errorf("%s shows %s, the computer %s", ComputerTimezone(), got, want)
	}
}

func TestZoneLikeFindsANameForASystemThatHasNone(t *testing.T) {
	for zone, want := range map[string]string{"Asia/Riyadh": "Europe/Istanbul", "Europe/Paris": "Europe/Berlin", "Asia/Bangkok": "Etc/GMT-7"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		if got := zoneLike(loc); got != want {
			t.Errorf("%s: %q, want %q", zone, got, want)
		}
	}
}
