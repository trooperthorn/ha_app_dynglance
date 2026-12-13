package dynglance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func newTestCalendarWidget(t *testing.T, doc string) *calendarWidget {
	t.Helper()

	widget := &calendarWidget{}
	if err := yaml.Unmarshal([]byte(doc), widget); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	return widget
}

// February 2022 starts on a Tuesday, so with Monday first the grid shows one
// January day and 13 March days (up to March 13).
func TestCalendarReleaseRangeCoversNextMonthSpillover(t *testing.T) {
	var gotStart, gotEnd string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotStart = r.URL.Query().Get("start")
		gotEnd = r.URL.Query().Get("end")
		w.Write([]byte(`[]`))
	}))
	defer server.Close()

	widget := newTestCalendarWidget(t, `
first-day-of-week: monday
hosts:
  - url: sonarr:`+server.URL+`
    token: key
`)

	widget.getReleasesForMonth(context.Background(), 2022, time.February)

	if gotStart != "2022-01-31" || gotEnd != "2022-03-14" {
		t.Fatalf("requested %s to %s, want 2022-01-31 to 2022-03-14 (exclusive end after the last visible day)", gotStart, gotEnd)
	}
}

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func localDate(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

const testICSFeed = "BEGIN:VCALENDAR\r\n" +
	"VERSION:2.0\r\n" +
	"BEGIN:VTIMEZONE\r\n" +
	"TZID:America/New_York\r\n" +
	"BEGIN:STANDARD\r\n" +
	"DTSTART:19701101T020000\r\n" +
	"END:STANDARD\r\n" +
	"END:VTIMEZONE\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:holiday\r\n" +
	"DTSTART;VALUE=DATE:20261224\r\n" +
	"DTEND;VALUE=DATE:20261227\r\n" +
	"SUMMARY:Holiday\\, family\r\n" +
	"DESCRIPTION:Line one\\nline \r\n" +
	" two\r\n" +
	"BEGIN:VALARM\r\n" +
	"DESCRIPTION:Reminder text\r\n" +
	"END:VALARM\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:dinner\r\n" +
	"DTSTART;TZID=\"America/New_York\":20261224T200000\r\n" +
	"DTEND;TZID=America/New_York:20261224T220000\r\n" +
	"SUMMARY:Dinner\r\n" +
	"LOCATION:Home\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:call\r\n" +
	"DTSTART:20261215T120000Z\r\n" +
	"DTEND:20261215T130000Z\r\n" +
	"SUMMARY:Call\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:cancelled\r\n" +
	"DTSTART:20261216T120000Z\r\n" +
	"STATUS:CANCELLED\r\n" +
	"SUMMARY:Gone\r\n" +
	"END:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

func TestParseICSEvents(t *testing.T) {
	events := expandICSEvents(parseICSEvents(testICSFeed), localDate(2026, 11, 30), localDate(2027, 1, 11))
	if len(events) != 3 {
		t.Fatalf("got %d events, want 3: %+v", len(events), events)
	}

	holiday := events[0]
	if !holiday.allDay || !holiday.start.Equal(localDate(2026, 12, 24)) || !holiday.end.Equal(localDate(2026, 12, 27)) {
		t.Fatalf("all-day event: %+v", holiday)
	}
	if holiday.title != "Holiday, family" || holiday.description != "Line one\nline two" {
		t.Fatalf("text not unescaped/unfolded, or VALARM leaked: %q %q", holiday.title, holiday.description)
	}

	dinner := events[1]
	wantStart := time.Date(2026, 12, 24, 20, 0, 0, 0, mustLoadLocation(t, "America/New_York"))
	if dinner.allDay || !dinner.start.Equal(wantStart) || dinner.end.Sub(dinner.start) != 2*time.Hour || dinner.location != "Home" {
		t.Fatalf("TZID event: %+v", dinner)
	}
	if !dinner.start.Equal(time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("TZID start not converted: %v", dinner.start)
	}

	if call := events[2]; !call.start.Equal(time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("UTC event: %+v", call)
	}
}

func TestCalendarAllDayEventCoversEachDay(t *testing.T) {
	data := map[string][]calendarReleaseItem{}
	events := []calendarEvent{{title: "Trip", start: localDate(2026, 12, 30), end: localDate(2027, 1, 2), allDay: true}}

	addCalendarEventItems(data, events, "Family", "hsl(200.0, 50.0%, 50.0%)", localDate(2026, 11, 30), localDate(2027, 1, 11))

	for _, day := range []string{"2026-12-30", "2026-12-31", "2027-01-01"} {
		if len(data[day]) != 1 || data[day][0].Title != "Trip" || data[day][0].Start != "" || data[day][0].Color == "" {
			t.Fatalf("day %s: %+v", day, data[day])
		}
	}
	if len(data) != 3 {
		t.Fatalf("exclusive DTEND not honoured: %v", data)
	}
}

func icsOccurrenceDays(t *testing.T, feed string, rangeStart, rangeEnd time.Time, loc *time.Location) []string {
	t.Helper()
	var days []string
	for _, event := range expandICSEvents(parseICSEvents(feed), rangeStart, rangeEnd) {
		days = append(days, event.start.In(loc).Format(time.DateOnly))
	}
	return days
}

func TestICSWeeklyRRuleWithUntil(t *testing.T) {
	feed := "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:standup\n" +
		"DTSTART;TZID=Europe/Berlin:20261201T090000\nDTEND;TZID=Europe/Berlin:20261201T093000\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=TU,TH;UNTIL=20261215T235959Z;BYSETPOS=1\n" +
		"EXDATE;TZID=Europe/Berlin:20261208T090000\n" +
		"SUMMARY:Standup\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:standup\nRECURRENCE-ID;TZID=Europe/Berlin:20261210T090000\n" +
		"DTSTART;TZID=Europe/Berlin:20261211T090000\nDTEND;TZID=Europe/Berlin:20261211T093000\n" +
		"SUMMARY:Standup (moved)\nEND:VEVENT\nEND:VCALENDAR\n"

	berlin := mustLoadLocation(t, "Europe/Berlin")
	got := icsOccurrenceDays(t, feed, localDate(2026, 11, 30), localDate(2027, 1, 11), berlin)
	// Tue 1, Thu 3, (Tue 8 excluded), Thu 10 moved to Fri 11, Tue 15; UNTIL stops Thu 17.
	want := []string{"2026-12-01", "2026-12-03", "2026-12-15", "2026-12-11"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	events := expandICSEvents(parseICSEvents(feed), localDate(2026, 11, 30), localDate(2027, 1, 11))
	if !events[0].start.Equal(time.Date(2026, 12, 1, 9, 0, 0, 0, berlin)) || events[0].end.Sub(events[0].start) != 30*time.Minute {
		t.Fatalf("occurrence time: %+v", events[0])
	}
}

func TestICSRRuleVariants(t *testing.T) {
	cases := []struct {
		name  string
		event string
		start time.Time
		end   time.Time
		want  []string
	}{
		{
			name:  "daily count started long ago",
			event: "DTSTART;VALUE=DATE:20261228\nRRULE:FREQ=DAILY;COUNT=3",
			start: localDate(2026, 11, 30), end: localDate(2027, 1, 11),
			want: []string{"2026-12-28", "2026-12-29", "2026-12-30"},
		},
		{
			name:  "weekly interval fast-forwarded from an old start",
			event: "DTSTART;VALUE=DATE:20000103\nRRULE:FREQ=WEEKLY;INTERVAL=2",
			start: localDate(2026, 11, 30), end: localDate(2027, 1, 11),
			// 2000-01-03 is a Monday, 1404 weeks before 2026-11-30.
			want: []string{"2026-11-30", "2026-12-14", "2026-12-28"},
		},
		{
			name:  "monthly last friday",
			event: "DTSTART;VALUE=DATE:20260130\nRRULE:FREQ=MONTHLY;BYDAY=-1FR",
			start: localDate(2026, 11, 30), end: localDate(2027, 1, 11),
			want: []string{"2026-12-25"},
		},
		{
			name:  "monthly on the 31st skips short months",
			event: "DTSTART;VALUE=DATE:20260131\nRRULE:FREQ=MONTHLY",
			start: localDate(2026, 10, 26), end: localDate(2027, 1, 11),
			want: []string{"2026-10-31", "2026-12-31"},
		},
		{
			name:  "yearly with interval",
			event: "DTSTART;VALUE=DATE:20201224\nRRULE:FREQ=YEARLY;INTERVAL=2",
			start: localDate(2026, 11, 30), end: localDate(2027, 1, 11),
			want: []string{"2026-12-24"},
		},
		{
			name:  "unsupported FREQ shows the first occurrence only",
			event: "DTSTART;VALUE=DATE:20261201\nRRULE:FREQ=HOURLY",
			start: localDate(2026, 11, 30), end: localDate(2027, 1, 11),
			want: []string{"2026-12-01"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			feed := "BEGIN:VEVENT\nUID:x\nSUMMARY:x\n" + tc.event + "\nEND:VEVENT\n"
			if got := icsOccurrenceDays(t, feed, tc.start, tc.end, time.Local); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// setLocalZone sets the server time zone for one test; Go on Windows ignores TZ.
func setLocalZone(t *testing.T, name string) {
	t.Helper()
	previous := time.Local
	time.Local = mustLoadLocation(t, name)
	t.Cleanup(func() { time.Local = previous })
}

func TestICSWindowsTZID(t *testing.T) {
	setLocalZone(t, "America/Chicago")
	feed := "BEGIN:VEVENT\nUID:x\nSUMMARY:x\nDTSTART;TZID=\"Pacific Standard Time\":20261215T090000\nEND:VEVENT\n"

	events := expandICSEvents(parseICSEvents(feed), localDate(2026, 11, 30), localDate(2027, 1, 11))
	if len(events) != 1 || !events[0].start.Equal(time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %+v, want a start of 2026-12-15 17:00 UTC", events)
	}
}

func TestICSWindowsZonesLoad(t *testing.T) {
	for windows, iana := range icsWindowsZones {
		if _, err := time.LoadLocation(iana); err != nil {
			t.Errorf("%s -> %s: %v", windows, iana, err)
		}
	}
}

// RFC 5545 wants a DATE UNTIL for all-day rules, but some producers write a UTC date-time.
func TestICSAllDayRuleWithUTCUntil(t *testing.T) {
	setLocalZone(t, "America/Chicago")
	feed := "BEGIN:VEVENT\nUID:x\nSUMMARY:x\nDTSTART;VALUE=DATE:20261201\nRRULE:FREQ=WEEKLY;UNTIL=20261222T000000Z\nEND:VEVENT\n"

	got := icsOccurrenceDays(t, feed, localDate(2026, 11, 30), localDate(2027, 1, 11), time.Local)
	want := []string{"2026-12-01", "2026-12-08", "2026-12-15", "2026-12-22"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCalendarICSSourceThroughWidget(t *testing.T) {
	var gotAuth, gotHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotHeader = r.Header.Get("X-Test")
		w.Write([]byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:a\r\nDTSTART;VALUE=DATE:20220313\r\nSUMMARY:Last visible day\r\nEND:VEVENT\r\n" +
			"BEGIN:VEVENT\r\nUID:b\r\nDTSTART;VALUE=DATE:20220314\r\nSUMMARY:Not visible\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
	}))
	defer server.Close()

	widget := newTestCalendarWidget(t, `
ics:
  - url: `+server.URL+`/feed.ics
    name: Family
    color: 200 50 50
    headers:
      X-Test: yes
    basic-auth:
      username: user
      password: pass
`)

	if !widget.HasReleases() {
		t.Fatal("ics source should enable fetching")
	}

	data := widget.getReleasesForMonth(context.Background(), 2022, time.February)

	if gotAuth == "" || gotHeader != "yes" {
		t.Fatalf("auth %q header %q", gotAuth, gotHeader)
	}
	items := data["2022-03-13"]
	if len(items) != 1 || items[0].Source != "Family" || items[0].Color != "hsl(200.0, 50.0%, 50.0%)" {
		t.Fatalf("spillover day: %+v", data)
	}
	if _, ok := data["2022-03-14"]; ok {
		t.Fatalf("event past the grid was included: %+v", data)
	}
}

func TestCalendarHomeAssistantSource(t *testing.T) {
	var gotPath, gotAuth, gotStart, gotEnd string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotStart = r.URL.Query().Get("start")
		gotEnd = r.URL.Query().Get("end")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[
			{"start":{"date":"2022-03-12"},"end":{"date":"2022-03-14"},"summary":"Weekend away","description":null,"location":null,"uid":"1","recurrence_id":null,"rrule":null},
			{"start":{"dateTime":"2022-02-15T12:00:00+00:00"},"end":{"dateTime":"2022-02-15T13:30:00+00:00"},"summary":"Dentist","description":"Checkup","location":"Clinic"}
		]`))
	}))
	defer server.Close()

	t.Setenv("HA_TOKEN", "secret-token")
	widget := newTestCalendarWidget(t, `
home-assistant:
  url: `+server.URL+`/
  calendars:
    - calendar.family
    - entity: calendar.work
      name: Work
`)

	if widget.HomeAssistant.Calendars[0].Name != "calendar.family" || widget.HomeAssistant.Calendars[1].Name != "Work" {
		t.Fatalf("calendars: %+v", widget.HomeAssistant.Calendars)
	}

	data := widget.getReleasesForMonth(context.Background(), 2022, time.February)

	if gotPath != "/api/calendars/calendar.work" || gotAuth != "Bearer secret-token" {
		t.Fatalf("path %q auth %q", gotPath, gotAuth)
	}
	start, err1 := time.Parse(time.RFC3339, gotStart)
	end, err2 := time.Parse(time.RFC3339, gotEnd)
	if err1 != nil || err2 != nil || !start.Equal(localDate(2022, 1, 31)) || !end.Equal(localDate(2022, 3, 14)) {
		t.Fatalf("range %q to %q", gotStart, gotEnd)
	}

	// Both calendars return the same events; the all-day end date is exclusive.
	if len(data["2022-03-12"]) != 2 || len(data["2022-03-13"]) != 2 || len(data["2022-03-14"]) != 0 {
		t.Fatalf("all-day placement: %+v", data)
	}
	// Timed events land on the server's local day.
	dentist := data[time.Date(2022, 2, 15, 12, 0, 0, 0, time.UTC).In(time.Local).Format(time.DateOnly)]
	if len(dentist) != 2 || dentist[0].Start == "" || dentist[0].Location != "Clinic" || dentist[0].Description != "Checkup" {
		t.Fatalf("timed event: %+v", dentist)
	}
}

func TestCalendarSourceConfigValidation(t *testing.T) {
	t.Setenv("HA_TOKEN", "")

	for name, doc := range map[string]string{
		"ics non-http":      "ics:\n  - url: file:///etc/passwd\n",
		"ha missing token":  "home-assistant:\n  url: http://homeassistant:8123\n  calendars: [calendar.a]\n",
		"ha missing url":    "home-assistant:\n  token: x\n  calendars: [calendar.a]\n",
		"ha bad entity":     "home-assistant:\n  url: http://homeassistant:8123\n  token: x\n  calendars: [sensor.a]\n",
		"ha path in entity": "home-assistant:\n  url: http://homeassistant:8123\n  token: x\n  calendars: [\"calendar.a/../x\"]\n",
		"ha no calendars":   "home-assistant:\n  url: http://homeassistant:8123\n  token: x\n",
	} {
		widget := &calendarWidget{}
		if err := yaml.Unmarshal([]byte(doc), widget); err != nil {
			t.Fatalf("%s: yaml: %v", name, err)
		}
		if err := widget.initialize(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}

	widget := newTestCalendarWidget(t, "ics:\n  - url: webcal://example.com/cal.ics\n")
	if widget.ICS[0].URL != "https://example.com/cal.ics" || widget.ICS[0].Name != "Calendar" {
		t.Fatalf("webcal not normalised: %+v", widget.ICS[0])
	}
}

func TestCalendarReleaseHostHeaders(t *testing.T) {
	var gotHeader, gotKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("CF-Access-Client-Id")
		gotKey = r.Header.Get("X-Api-Key")
		w.Write([]byte(`[]`))
	}))
	defer server.Close()

	widget := newTestCalendarWidget(t, `
hosts:
  - url: radarr:`+server.URL+`
    token: key
    headers:
      CF-Access-Client-Id: client
`)
	widget.getReleasesForMonth(context.Background(), 2022, time.February)

	if gotHeader != "client" || gotKey != "key" {
		t.Fatalf("header %q key %q", gotHeader, gotKey)
	}
}
