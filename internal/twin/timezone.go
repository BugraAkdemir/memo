package twin

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// ComputerTimezone names the time zone this computer is set to, for example
// "Europe/Istanbul". Go only knows it as "Local", which says nothing to a person
// or a model.
var ComputerTimezone = func() string {
	names := []string{os.Getenv("TZ")}
	if link, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(link, "zoneinfo/"); ok {
			names = append(names, name)
		}
	}
	if raw, err := os.ReadFile("/etc/timezone"); err == nil {
		names = append(names, string(raw))
	}
	for _, name := range names {
		name = strings.TrimPrefix(strings.TrimSpace(name), ":")
		if name == "" || name == "Local" {
			continue
		}
		// A copied or outdated file must not beat the clock itself.
		if loc, err := time.LoadLocation(name); err == nil && sameClock(loc, time.Local) {
			return name
		}
	}
	return zoneLike(time.Local)
}

// UTCOffsetMinutes is how far the owner's zone is ahead of UTC at t.
func (p Preferences) UTCOffsetMinutes(t time.Time) int {
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		loc = time.Local
	}
	_, offset := t.In(loc).Zone()
	return offset / 60
}

// commonZones are tried where the system does not tell the name (Windows).
var commonZones = []string{
	"Europe/Istanbul", "UTC", "Europe/London", "Europe/Berlin", "Europe/Athens",
	"America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles",
	"Asia/Dubai", "Asia/Kolkata", "Asia/Shanghai", "Asia/Tokyo", "Australia/Sydney",
}

// sameClock reports whether two zones show the same time in winter and summer.
func sameClock(a, b *time.Location) bool {
	year := time.Now().Year()
	for _, month := range []time.Month{time.January, time.July} {
		at := time.Date(year, month, 1, 12, 0, 0, 0, time.UTC)
		_, x := at.In(a).Zone()
		_, y := at.In(b).Zone()
		if x != y {
			return false
		}
	}
	return true
}

func zoneLike(local *time.Location) string {
	for _, name := range commonZones {
		if loc, err := time.LoadLocation(name); err == nil && sameClock(loc, local) {
			return name
		}
	}
	_, offset := time.Now().In(local).Zone()
	if offset%3600 == 0 && offset != 0 {
		// The sign of these names is reversed: Etc/GMT-3 is three hours ahead.
		name := fmt.Sprintf("Etc/GMT%+d", -offset/3600)
		if _, err := time.LoadLocation(name); err == nil {
			return name
		}
	}
	return "Local"
}
