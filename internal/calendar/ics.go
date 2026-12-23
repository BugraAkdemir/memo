// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Reading and writing of iCalendar files (RFC 5545), the format every calendar
// can export and import. The mail package reads invitations with a parser of its
// own; this one also knows repeats, exceptions, all-day events and alarms.

// ErrNotICS marks data that is not an iCalendar file.
var ErrNotICS = errors.New("calendar: not an iCalendar file")

const (
	// uidSuffix makes the uid of an event that was born in Memo from its id.
	uidSuffix = "@memo"

	icsLocal = "20060102T150405"
	icsUTC   = "20060102T150405Z"
	icsDay   = "20060102"

	// icsOwnZone names this computer's zone when its real name is not known; the
	// VTIMEZONE written along says what it means.
	icsOwnZone = "Memo-Local"

	// A series said to happen more often than this just goes on: nobody sees its
	// end, and looking for the last date must not keep Memo busy.
	icsCountedUpTo = 5000
)

var icsDays = [7]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// ─── Writing ────────────────────────────────────────────────────

type icsWriter struct{ b strings.Builder }

// line writes one line, folded after 75 bytes without cutting a character.
func (w *icsWriter) line(s string) {
	room := 75
	for len(s) > room {
		cut := room
		for cut > room-utf8.UTFMax && !utf8.RuneStart(s[cut]) {
			cut--
		}
		w.b.WriteString(s[:cut] + "\r\n ")
		s = s[cut:]
		room = 74 // the space that marks the continued line counts
	}
	w.b.WriteString(s + "\r\n")
}

func (w *icsWriter) text(name, value string) {
	if value != "" {
		w.line(name + ":" + escapeICS(value))
	}
}

var icsEscaper = strings.NewReplacer("\\", "\\\\", ";", "\\;", ",", "\\,", "\r\n", "\\n", "\n", "\\n", "\r", "\\n")

func escapeICS(s string) string { return icsEscaper.Replace(s) }

// ExportICS writes stored events (Store.All) as an iCalendar file. own is the
// name of this computer's zone, "" when nobody knows it.
func ExportICS(events []Event, now time.Time, own string) string {
	w := &icsWriter{}
	w.line("BEGIN:VCALENDAR")
	w.line("VERSION:2.0")
	w.line("PRODID:-//Memo//Calendar//EN")
	w.line("CALSCALE:GREGORIAN")
	if own == "" {
		own = icsOwnZone
	}
	zoneID := func(e Event) string {
		if e.TimeZone == "" {
			return own
		}
		return e.TimeZone
	}
	// A zone is described from the first event that uses it.
	first := map[string]time.Time{}
	locs := map[string]*time.Location{}
	for _, e := range events {
		if e.Repeat == nil || e.AllDay {
			continue
		}
		id := zoneID(e)
		if t, ok := first[id]; !ok || e.StartTime.Before(t) {
			first[id], locs[id] = e.StartTime, zone(e.TimeZone)
		}
	}
	ids := make([]string, 0, len(first))
	for id := range first {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		w.timeZone(id, locs[id], first[id], now.AddDate(10, 0, 0))
	}
	for _, e := range events {
		w.event(e, zoneID(e), now)
	}
	w.line("END:VCALENDAR")
	return w.b.String()
}

func (w *icsWriter) event(e Event, zoneID string, now time.Time) {
	uid := e.UID
	if uid == "" {
		uid = e.ID + uidSuffix
	}
	loc := zone(e.TimeZone)
	// Only a series needs the zone: a single moment is the same one in UTC.
	at := func(name string, t time.Time) string {
		switch {
		case e.AllDay:
			return name + ";VALUE=DATE:" + t.In(loc).Format(icsDay)
		case e.Repeat != nil:
			return name + ";TZID=" + quoteICSParam(zoneID) + ":" + t.In(loc).Format(icsLocal)
		}
		return name + ":" + t.UTC().Format(icsUTC)
	}
	w.line("BEGIN:VEVENT")
	w.line("UID:" + escapeICS(uid))
	w.line("DTSTAMP:" + now.UTC().Format(icsUTC))
	w.line(at("DTSTART", e.StartTime))
	if e.EndTime != nil {
		w.line(at("DTEND", *e.EndTime))
	}
	if e.Repeat != nil {
		w.line("RRULE:" + e.rrule())
		hour, minute, second := e.StartTime.In(loc).Clock()
		for _, d := range e.Skipped {
			if day, err := time.Parse(dayLayout, d); err == nil {
				w.line(at("EXDATE", time.Date(day.Year(), day.Month(), day.Day(), hour, minute, second, 0, loc)))
			}
		}
	}
	w.text("SUMMARY", e.Title)
	w.text("DESCRIPTION", e.Description)
	w.text("CONTACT", e.ContactName)
	w.line("END:VEVENT")
}

func quoteICSParam(s string) string {
	if strings.ContainsAny(s, ":;,") {
		return `"` + s + `"`
	}
	return s
}

// rrule writes the repeat. RFC 5545 leaves a month without a 31st out, Memo uses
// its last day; the rule says so in a way other calendars understand.
func (e Event) rrule() string {
	r := e.Repeat
	loc := zone(e.TimeZone)
	start := e.StartTime.In(loc)
	parts := []string{"FREQ=" + strings.ToUpper(r.Freq)}
	if r.Interval > 1 {
		parts = append(parts, "INTERVAL="+strconv.Itoa(r.Interval))
	}
	switch r.Freq {
	case RepeatWeekly:
		var days []string
		for i := range 7 {
			if d := (i + 1) % 7; slices.Contains(r.Days, d) {
				days = append(days, icsDays[d])
			}
		}
		parts = append(parts, "BYDAY="+strings.Join(days, ","), "WKST=MO")
	case RepeatMonthly:
		switch start.Day() {
		case 29:
			parts = append(parts, "BYMONTHDAY=28,29", "BYSETPOS=-1")
		case 30:
			parts = append(parts, "BYMONTHDAY=28,29,30", "BYSETPOS=-1")
		case 31:
			parts = append(parts, "BYMONTHDAY=-1")
		default:
			parts = append(parts, "BYMONTHDAY="+strconv.Itoa(start.Day()))
		}
	case RepeatYearly:
		if start.Month() == time.February && start.Day() == 29 {
			parts = append(parts, "BYMONTH=2", "BYMONTHDAY=-1")
		}
	}
	if day, err := time.Parse(dayLayout, r.Until); err == nil {
		if e.AllDay {
			parts = append(parts, "UNTIL="+day.Format(icsDay))
		} else {
			end := midnight(day.AddDate(0, 0, 1), loc).Add(-time.Second)
			parts = append(parts, "UNTIL="+end.UTC().Format(icsUTC))
		}
	}
	return strings.Join(parts, ";")
}

// timeZone describes loc between from and to: one entry per change of its clock.
func (w *icsWriter) timeZone(id string, loc *time.Location, from, to time.Time) {
	w.line("BEGIN:VTIMEZONE")
	w.line("TZID:" + escapeICS(id))
	t := from
	for range 60 {
		begins, ends := t.In(loc).ZoneBounds()
		name, offset := t.In(loc).Zone()
		before, clock := offset, "19700101T000000"
		if !begins.IsZero() {
			_, before = begins.Add(-time.Second).In(loc).Zone()
			clock = begins.UTC().Add(time.Duration(before) * time.Second).Format(icsLocal)
		}
		kind := "STANDARD"
		if t.In(loc).IsDST() {
			kind = "DAYLIGHT"
		}
		w.line("BEGIN:" + kind)
		w.line("DTSTART:" + clock)
		w.line("TZOFFSETFROM:" + icsOffset(before))
		w.line("TZOFFSETTO:" + icsOffset(offset))
		w.text("TZNAME", name)
		w.line("END:" + kind)
		if ends.IsZero() || !ends.Before(to) {
			break
		}
		t = ends
	}
	w.line("END:VTIMEZONE")
}

func icsOffset(seconds int) string {
	sign := '+'
	if seconds < 0 {
		sign, seconds = '-', -seconds
	}
	return fmt.Sprintf("%c%02d%02d", sign, seconds/3600, seconds%3600/60)
}

// OwnZoneName finds the name of this computer's zone, which Go does not tell: the
// candidate whose clock agreed with it all through the last years. "" if none did.
func OwnZoneName(now time.Time, candidates ...string) string {
	if name := time.Local.String(); name != "Local" && name != "" {
		return name
	}
	for _, name := range append(candidates, usualZones()...) {
		loc, err := time.LoadLocation(name)
		if name == "" || err != nil {
			continue
		}
		same := true
		for week := -52 * 16; week < 52*3 && same; week++ {
			t := now.AddDate(0, 0, 7*week)
			_, a := t.In(time.Local).Zone()
			_, b := t.In(loc).Zone()
			same = a == b
		}
		if same {
			return name
		}
	}
	return ""
}

// ─── Reading ────────────────────────────────────────────────────

type icsProperty struct {
	name   string
	params map[string]string
	value  string
}

// parseICSLine splits NAME;PARAM=VALUE;PARAM="QUOTED: VALUE":value.
func parseICSLine(line string) icsProperty {
	p := icsProperty{params: map[string]string{}}
	var parts []string
	quoted, begin := false, 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '"' {
			quoted = !quoted
		}
		if quoted || (c != ';' && c != ':') {
			continue
		}
		parts = append(parts, line[begin:i])
		begin = i + 1
		if c == ':' {
			p.value = line[begin:]
			break
		}
	}
	if len(parts) == 0 {
		return p
	}
	p.name = strings.ToUpper(strings.TrimSpace(parts[0]))
	for _, param := range parts[1:] {
		if k, v, ok := strings.Cut(param, "="); ok {
			p.params[strings.ToUpper(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return p
}

func unescapeICS(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] == 'n' || s[i] == 'N' {
			b.WriteByte('\n')
		} else {
			b.WriteByte(s[i])
		}
	}
	return strings.TrimSpace(b.String())
}

type icsEvent struct {
	Event
	duration   time.Duration
	rule       string
	left       []time.Time // EXDATE: taken out of the series
	recurrence time.Time   // set: this one replaces that day of the series
	cancelled  bool
}

// ParseICS reads an iCalendar file. own is the person's zone, used for times that
// name none, and untitled the title of an event without one. simplified counts
// the events that repeat in a way Memo cannot: they come back with their first
// date only.
func ParseICS(data, own, untitled string) (events []Event, simplified int, err error) {
	data = strings.TrimPrefix(data, "\xef\xbb\xbf") // a byte order mark
	data = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(data)
	data = strings.NewReplacer("\n ", "", "\n\t", "").Replace(data) // unfold
	if !strings.Contains(strings.ToUpper(data), "BEGIN:VCALENDAR") {
		return nil, 0, ErrNotICS
	}
	lines := strings.Split(data, "\n")
	zones := icsZones(lines)

	var read []icsEvent
	var cur *icsEvent
	depth := 0 // inside an alarm or another part of the event
	for _, line := range lines {
		p := parseICSLine(line)
		value := strings.TrimSpace(p.value)
		switch {
		case p.name == "BEGIN" && cur != nil:
			depth++
		case p.name == "BEGIN" && strings.EqualFold(value, "VEVENT"):
			cur, depth = &icsEvent{Event: Event{Source: SourceImport}}, 0
		case p.name == "END" && cur != nil && depth > 0:
			depth--
		case p.name == "END" && cur != nil:
			if !cur.StartTime.IsZero() {
				read = append(read, *cur)
			}
			cur = nil
		case cur != nil && depth == 0:
			cur.set(p, value, own, zones)
		}
	}

	series := map[string]int{} // uid to its place in events
	for i := range read {
		e := &read[i]
		if e.cancelled || !e.recurrence.IsZero() {
			continue
		}
		e.finish(untitled)
		if e.rule != "" {
			if e.Repeat = parseRRule(e.rule, e.Event); e.Repeat == nil {
				simplified++
			} else {
				for _, day := range e.left {
					e.skip(day)
				}
				if e.UID != "" {
					series[e.UID] = len(events)
				}
			}
		}
		events = append(events, e.Event)
	}
	for i := range read {
		e := &read[i]
		if e.recurrence.IsZero() {
			continue
		}
		if at, ok := series[e.UID]; ok {
			events[at].skip(e.recurrence)
		}
		if e.cancelled {
			continue
		}
		e.finish(untitled)
		e.UID += "#" + e.recurrence.UTC().Format(icsUTC)
		events = append(events, e.Event)
	}
	return events, simplified, nil
}

func (e *icsEvent) set(p icsProperty, value, own string, zones map[string]string) {
	switch p.name {
	case "UID":
		e.UID = unescapeICS(value)
	case "SUMMARY":
		e.Title = strings.Join(strings.Fields(unescapeICS(value)), " ")
	case "DESCRIPTION":
		e.Description = unescapeICS(value) + e.Description
	case "LOCATION":
		if place := unescapeICS(value); place != "" {
			e.Description += "\n" + place
		}
	case "CONTACT":
		e.ContactName = unescapeICS(value)
	case "STATUS":
		e.cancelled = strings.EqualFold(value, "CANCELLED")
	case "RRULE":
		e.rule = value
	case "DURATION":
		e.duration = parseICSDuration(value)
	case "DTSTART":
		if t, name, allDay, ok := parseICSTime(p, value, own, zones); ok {
			e.StartTime, e.TimeZone, e.AllDay = t, name, allDay
		}
	case "DTEND":
		if t, _, _, ok := parseICSTime(p, value, own, zones); ok {
			e.EndTime = &t
		}
	case "RECURRENCE-ID":
		if t, _, _, ok := parseICSTime(p, value, own, zones); ok {
			e.recurrence = t
		}
	case "EXDATE":
		for _, one := range strings.Split(value, ",") {
			if t, _, _, ok := parseICSTime(p, one, own, zones); ok {
				e.left = append(e.left, t)
			}
		}
	}
}

func (e *icsEvent) finish(untitled string) {
	if e.Title == "" {
		e.Title = untitled
	}
	e.Description = strings.TrimSpace(e.Description)
	if e.EndTime == nil && e.duration > 0 {
		end := e.StartTime.Add(e.duration)
		e.EndTime = &end
	}
}

// parseICSTime reads a date or date-time and the zone its clock is read in.
func parseICSTime(p icsProperty, value, own string, zones map[string]string) (t time.Time, name string, allDay, ok bool) {
	name = own
	if id := p.params["TZID"]; id != "" {
		if known := findZone(id); known != "" {
			name = known
		} else if described := zones[id]; described != "" {
			name = described
		}
	}
	value = strings.ToUpper(strings.TrimSpace(value))
	if t, err := time.ParseInLocation(icsDay, value, zone(name)); err == nil {
		return t, name, true, true
	}
	if t, err := time.Parse(icsUTC, value); err == nil {
		return t, "UTC", false, true
	}
	if t, err := time.ParseInLocation(icsLocal, value, zone(name)); err == nil {
		return t, name, false, true
	}
	return time.Time{}, "", false, false
}

// icsZones reads what the file itself says about its zones, for names nobody
// else knows. Only the distance from UTC is kept, that of standard time.
func icsZones(lines []string) map[string]string {
	zones := map[string]string{}
	id, standard := "", false
	for _, line := range lines {
		p := parseICSLine(line)
		value := strings.TrimSpace(p.value)
		switch p.name {
		case "BEGIN":
			standard = strings.EqualFold(value, "STANDARD")
			if strings.EqualFold(value, "VTIMEZONE") {
				id = ""
			}
		case "TZID":
			id = unescapeICS(value)
		case "TZOFFSETTO":
			if len(value) >= 5 && (standard || zones[id] == "") {
				zones[id] = value[:3] + ":" + value[3:5]
			}
		}
	}
	return zones
}

// findZone returns the IANA name behind a TZID: the name itself, the end of a
// path ("/freeassociation.sourceforge.net/Europe/Istanbul"), or what Windows and
// Outlook call it. "" when it is none of them.
func findZone(id string) string {
	if name := windowsZoneNames[id]; name != "" {
		return name
	}
	parts := strings.Split(strings.Trim(id, "/"), "/")
	for from := range parts {
		name := strings.Join(parts[from:], "/")
		if name == "" || name == "Local" {
			continue
		}
		if _, err := time.LoadLocation(name); err == nil {
			return name
		}
	}
	return ""
}

var icsDurationRe = regexp.MustCompile(`^\+?P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

func parseICSDuration(s string) time.Duration {
	m := icsDurationRe.FindStringSubmatch(strings.ToUpper(s))
	if m == nil {
		return 0
	}
	var total time.Duration
	for i, unit := range []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute, time.Second} {
		n, _ := strconv.Atoi(m[i+1])
		total += time.Duration(n) * unit
	}
	return total
}

// parseRRule turns an RRULE into the repeat of e, or nil when Memo has none that
// means the same.
func parseRRule(rule string, e Event) *Repeat {
	loc := zone(e.TimeZone)
	start := e.StartTime.In(loc)
	parts := map[string]string{}
	for _, part := range strings.Split(strings.ToUpper(rule), ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			parts[k] = v
		}
	}
	take := func(key string) string {
		v := parts[key]
		delete(parts, key)
		return v
	}
	r := &Repeat{Interval: 1}
	switch take("FREQ") {
	case "DAILY":
		r.Freq = RepeatDaily
	case "WEEKLY":
		r.Freq = RepeatWeekly
	case "MONTHLY":
		r.Freq = RepeatMonthly
	case "YEARLY":
		r.Freq = RepeatYearly
	default:
		return nil
	}
	if v := take("INTERVAL"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil
		}
		r.Interval = n
	}
	weekStart := take("WKST")
	if v := take("BYDAY"); v != "" {
		for _, d := range strings.Split(v, ",") {
			i := slices.Index(icsDays[:], d)
			if i < 0 {
				return nil // "2TU", the second Tuesday
			}
			r.Days = append(r.Days, i)
		}
		switch {
		case r.Freq == RepeatDaily && r.Interval == 1:
			r.Freq = RepeatWeekly // "every weekday"
		case r.Freq != RepeatWeekly:
			return nil
		}
		// Every other week, Sunday and Monday: which two belong together depends
		// on the first day of the week, which is Monday here.
		if r.Interval > 1 && len(r.Days) > 1 && weekStart != "" && weekStart != "MO" && slices.Contains(r.Days, 0) {
			return nil
		}
	}
	if v := take("BYMONTH"); v != "" && (r.Freq != RepeatYearly || v != strconv.Itoa(int(start.Month()))) {
		return nil
	}
	if v := take("BYMONTHDAY"); v != "" {
		shorter := take("BYSETPOS") == "-1"
		day := strconv.Itoa(start.Day())
		longest := start.Day() == 31 || (r.Freq == RepeatYearly && start.Month() == time.February && start.Day() == 29)
		switch {
		case r.Freq != RepeatMonthly && r.Freq != RepeatYearly:
			return nil
		case v == day:
		case v == "-1" && longest:
		case shorter && start.Day() > 28 && strings.HasPrefix(v, "28,") && strings.HasSuffix(v, ","+day):
		default:
			return nil
		}
	}
	count, until := take("COUNT"), take("UNTIL")
	if len(parts) > 0 {
		return nil
	}
	if err := r.check(civil(start)); err != nil {
		return nil
	}
	if count != "" {
		n, err := strconv.Atoi(count)
		if err != nil || n < 1 {
			return nil
		}
		if n <= icsCountedUpTo {
			r.eachDay(civil(start), civil(start), func(day time.Time) bool {
				n--
				until = day.Format(icsDay)
				return n > 0
			})
		}
	}
	if until == "" {
		return r
	}
	end, _, wholeDay, ok := parseICSTime(icsProperty{}, until, e.TimeZone, nil)
	if !ok {
		return nil
	}
	day := civil(end.In(loc))
	hour, minute, second := start.Clock()
	if !wholeDay && time.Date(day.Year(), day.Month(), day.Day(), hour, minute, second, 0, loc).After(end) {
		day = day.AddDate(0, 0, -1)
	}
	r.Until = day.Format(dayLayout)
	return r
}

// windowsZoneNames are the names Windows and Outlook write for the usual zones.
var windowsZoneNames = map[string]string{
	"Turkey Standard Time":            "Europe/Istanbul",
	"GMT Standard Time":               "Europe/London",
	"Greenwich Standard Time":         "Atlantic/Reykjavik",
	"W. Europe Standard Time":         "Europe/Berlin",
	"Romance Standard Time":           "Europe/Paris",
	"Central Europe Standard Time":    "Europe/Budapest",
	"Central European Standard Time":  "Europe/Warsaw",
	"GTB Standard Time":               "Europe/Bucharest",
	"FLE Standard Time":               "Europe/Kiev",
	"E. Europe Standard Time":         "Europe/Chisinau",
	"Russian Standard Time":           "Europe/Moscow",
	"Israel Standard Time":            "Asia/Jerusalem",
	"Egypt Standard Time":             "Africa/Cairo",
	"South Africa Standard Time":      "Africa/Johannesburg",
	"W. Central Africa Standard Time": "Africa/Lagos",
	"E. Africa Standard Time":         "Africa/Nairobi",
	"Arab Standard Time":              "Asia/Riyadh",
	"Arabian Standard Time":           "Asia/Dubai",
	"Azerbaijan Standard Time":        "Asia/Baku",
	"Pakistan Standard Time":          "Asia/Karachi",
	"India Standard Time":             "Asia/Kolkata",
	"SE Asia Standard Time":           "Asia/Bangkok",
	"China Standard Time":             "Asia/Shanghai",
	"Singapore Standard Time":         "Asia/Singapore",
	"Tokyo Standard Time":             "Asia/Tokyo",
	"Korea Standard Time":             "Asia/Seoul",
	"AUS Eastern Standard Time":       "Australia/Sydney",
	"E. Australia Standard Time":      "Australia/Brisbane",
	"W. Australia Standard Time":      "Australia/Perth",
	"New Zealand Standard Time":       "Pacific/Auckland",
	"Eastern Standard Time":           "America/New_York",
	"Central Standard Time":           "America/Chicago",
	"Mountain Standard Time":          "America/Denver",
	"US Mountain Standard Time":       "America/Phoenix",
	"Pacific Standard Time":           "America/Los_Angeles",
	"Alaskan Standard Time":           "America/Anchorage",
	"Hawaiian Standard Time":          "Pacific/Honolulu",
	"Atlantic Standard Time":          "America/Halifax",
	"E. South America Standard Time":  "America/Sao_Paulo",
	"Argentina Standard Time":         "America/Buenos_Aires",
	"SA Pacific Standard Time":        "America/Bogota",
}

// usualZones are the zones OwnZoneName tries.
func usualZones() []string {
	names := make([]string, 0, len(windowsZoneNames))
	for _, name := range windowsZoneNames {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
