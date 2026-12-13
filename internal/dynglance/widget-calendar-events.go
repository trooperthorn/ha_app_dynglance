package dynglance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Event sources for the calendar widget: ICS feeds and Home Assistant calendar
// entities. Events are bucketed by day in the server's time zone (TZ) and
// served alongside Sonarr/Radarr releases.

const calendarICSMaxRecurrencePeriods = 50_000

var calendarHomeAssistantEntityPattern = regexp.MustCompile(`^calendar\.[a-z0-9_]+$`)

type calendarICSSource struct {
	URL           string            `yaml:"url"`
	Name          string            `yaml:"name"`
	Color         *hslColorField    `yaml:"color"`
	Headers       map[string]string `yaml:"headers"`
	AllowInsecure bool              `yaml:"allow-insecure"`
	BasicAuth     struct {
		Username string `yaml:"username"`
		Password string `yaml:"password"`
	} `yaml:"basic-auth"`
}

type calendarHomeAssistantSource struct {
	URL           string                          `yaml:"url"`
	Token         string                          `yaml:"token"`
	AllowInsecure bool                            `yaml:"allow-insecure"`
	Calendars     []calendarHomeAssistantCalendar `yaml:"calendars"`
}

type calendarHomeAssistantCalendar struct {
	Entity string         `yaml:"entity"`
	Name   string         `yaml:"name"`
	Color  *hslColorField `yaml:"color"`
}

// calendarEvent is a single (already expanded) occurrence. end is exclusive.
type calendarEvent struct {
	title       string
	description string
	location    string
	start       time.Time
	end         time.Time
	allDay      bool
}

func (source *calendarICSSource) initialize() error {
	parsed, err := url.Parse(source.URL)
	if err != nil {
		return fmt.Errorf("invalid calendar ics url: %w", err)
	}

	// Calendar apps hand out webcal:// links for the same HTTPS feed.
	if parsed.Scheme == "webcal" {
		parsed.Scheme = "https"
		source.URL = parsed.String()
	}

	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("calendar ics url must be an http(s) or webcal url")
	}

	if source.Name == "" {
		source.Name = "Calendar"
	}

	return nil
}

func (source *calendarHomeAssistantSource) initialize() error {
	parsed, err := url.Parse(source.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("calendar home-assistant url must be an http(s) url, for example http://homeassistant:8123")
	}
	source.URL = strings.TrimRight(source.URL, "/")

	if source.Token == "" {
		source.Token = os.Getenv("HA_TOKEN")
	}
	if source.Token == "" {
		return errors.New("calendar home-assistant token is required (set token or the HA_TOKEN environment variable)")
	}

	if len(source.Calendars) == 0 {
		return errors.New("calendar home-assistant calendars must list at least one calendar entity")
	}

	for i := range source.Calendars {
		calendar := &source.Calendars[i]
		if !calendarHomeAssistantEntityPattern.MatchString(calendar.Entity) {
			return fmt.Errorf("invalid calendar entity id %q (expected calendar.<name>)", calendar.Entity)
		}
		if calendar.Name == "" {
			calendar.Name = calendar.Entity
		}
	}

	return nil
}

// UnmarshalYAML accepts either a bare entity id or a mapping with entity, name and color.
func (calendar *calendarHomeAssistantCalendar) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&calendar.Entity)
	}

	type plain calendarHomeAssistantCalendar
	return node.Decode((*plain)(calendar))
}

func calendarColorString(color *hslColorField) string {
	if color == nil {
		return ""
	}
	return color.String()
}

func fetchICSEvents(ctx context.Context, source *calendarICSSource, rangeStart, rangeEnd time.Time) ([]calendarEvent, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source.URL, nil)
	if err != nil {
		return nil, err
	}

	for key, value := range source.Headers {
		request.Header.Set(key, value)
	}
	if source.BasicAuth.Username != "" || source.BasicAuth.Password != "" {
		request.SetBasicAuth(source.BasicAuth.Username, source.BasicAuth.Password)
	}

	client := ternary[requestDoer](source.AllowInsecure, defaultInsecureHTTPClient, defaultHTTPClient)
	status, body, err := fetchRequestBody(client, request)
	if err != nil {
		// Feed URLs often carry a private token; keep it out of the logs.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return nil, urlErr.Err
		}
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code %d", status)
	}

	return expandICSEvents(parseICSEvents(string(body)), rangeStart, rangeEnd), nil
}

type calendarHomeAssistantTime struct {
	DateTime string `json:"dateTime"`
	Date     string `json:"date"`
}

func (t calendarHomeAssistantTime) parse() (time.Time, bool, error) {
	if t.DateTime != "" {
		parsed, err := time.Parse(time.RFC3339, t.DateTime)
		return parsed, false, err
	}

	parsed, err := time.ParseInLocation(time.DateOnly, t.Date, time.Local)
	return parsed, true, err
}

type calendarHomeAssistantEvent struct {
	Start       calendarHomeAssistantTime `json:"start"`
	End         calendarHomeAssistantTime `json:"end"`
	Summary     string                    `json:"summary"`
	Description string                    `json:"description"`
	Location    string                    `json:"location"`
}

// fetchHomeAssistantCalendarEvents reads GET /api/calendars/<entity_id>?start=&end=,
// which returns events overlapping the period with all-day end dates exclusive.
func fetchHomeAssistantCalendarEvents(ctx context.Context, source *calendarHomeAssistantSource, entity string, rangeStart, rangeEnd time.Time) ([]calendarEvent, error) {
	params := url.Values{}
	params.Set("start", rangeStart.Format(time.RFC3339))
	params.Set("end", rangeEnd.Format(time.RFC3339))

	endpoint := source.URL + "/api/calendars/" + url.PathEscape(entity) + "?" + params.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+source.Token)
	request.Header.Set("Accept", "application/json")

	client := ternary[requestDoer](source.AllowInsecure, defaultInsecureHTTPClient, defaultHTTPClient)
	response, err := decodeJsonFromRequest[[]calendarHomeAssistantEvent](client, request)
	if err != nil {
		return nil, err
	}

	events := make([]calendarEvent, 0, len(response))
	for _, raw := range response {
		start, allDay, err := raw.Start.parse()
		if err != nil {
			slog.Debug("calendar: skipping home assistant event with an unreadable start", "entity", entity, "error", err)
			continue
		}

		end, _, err := raw.End.parse()
		if err != nil || end.Before(start) {
			end = start
		}

		events = append(events, calendarEvent{
			title:       raw.Summary,
			description: raw.Description,
			location:    raw.Location,
			start:       start,
			end:         end,
			allDay:      allDay,
		})
	}

	return events, nil
}

// addCalendarEventItems places each event on every visible day it covers.
func addCalendarEventItems(data map[string][]calendarReleaseItem, events []calendarEvent, source, color string, rangeStart, rangeEnd time.Time) {
	slices.SortStableFunc(events, func(a, b calendarEvent) int {
		return a.start.Compare(b.start)
	})

	for _, event := range events {
		start := event.start.In(time.Local)
		last := event.end.In(time.Local).Add(-time.Nanosecond)
		if last.Before(start) {
			last = start
		}

		title := event.title
		if title == "" {
			title = "(No title)"
		}

		item := calendarReleaseItem{
			Source:      source,
			Title:       title,
			Description: event.description,
			Location:    event.location,
			Color:       color,
		}
		if !event.allDay {
			item.Start = start.Format(time.RFC3339)
		}

		day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.Local)
		if day.Before(rangeStart) {
			day = rangeStart
		}

		for ; !day.After(last) && day.Before(rangeEnd); day = day.AddDate(0, 0, 1) {
			key := day.Format(calendarReleaseDateLayout)
			data[key] = append(data[key], item)
		}
	}
}

// ICS (RFC 5545) parsing: only the subset needed to place VEVENTs on a month grid.

type icsProperty struct {
	name   string
	params map[string]string
	value  string
}

type icsEvent struct {
	calendarEvent
	uid          string
	rrule        string
	exdates      []time.Time
	recurrenceID time.Time
	hasEnd       bool
	cancelled    bool
}

func unfoldICSLines(data string) []string {
	var lines []string
	var current strings.Builder

	for i, raw := range strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n") {
		if raw != "" && (raw[0] == ' ' || raw[0] == '\t') {
			current.WriteString(raw[1:])
			continue
		}
		if i > 0 {
			lines = append(lines, current.String())
		}
		current.Reset()
		current.WriteString(raw)
	}

	return append(lines, current.String())
}

func parseICSProperty(line string) (icsProperty, bool) {
	colon := -1
	inQuotes := false
	for i := 0; i < len(line) && colon < 0; i++ {
		switch line[i] {
		case '"':
			inQuotes = !inQuotes
		case ':':
			if !inQuotes {
				colon = i
			}
		}
	}
	if colon <= 0 {
		return icsProperty{}, false
	}

	parts := strings.Split(line[:colon], ";")
	prop := icsProperty{
		name:   strings.ToUpper(parts[0]),
		params: make(map[string]string, len(parts)-1),
		value:  line[colon+1:],
	}
	for _, param := range parts[1:] {
		if key, value, ok := strings.Cut(param, "="); ok {
			prop.params[strings.ToUpper(key)] = strings.Trim(value, `"`)
		}
	}

	return prop, true
}

var icsTextUnescaper = strings.NewReplacer(`\\`, `\`, `\;`, `;`, `\,`, `,`, `\n`, "\n", `\N`, "\n")

type icsTimeParser struct {
	locations map[string]*time.Location
}

func (p *icsTimeParser) location(tzid string) *time.Location {
	if tzid == "" {
		return time.Local
	}
	if loc, ok := p.locations[tzid]; ok {
		return loc
	}

	loc, err := time.LoadLocation(tzid)
	if iana, ok := icsWindowsZones[tzid]; err != nil && ok {
		loc, err = time.LoadLocation(iana)
	}
	if err != nil {
		slog.Warn("calendar: unknown ICS TZID, using the server time zone", "tzid", tzid)
		loc = time.Local
	}
	p.locations[tzid] = loc

	return loc
}

// parse reads a DATE or DATE-TIME value: UTC ("Z"), TZID or floating (local).
func (p *icsTimeParser) parse(value string, params map[string]string) (time.Time, bool, error) {
	value = strings.TrimSpace(value)

	if params["VALUE"] == "DATE" || len(value) == 8 {
		t, err := time.ParseInLocation("20060102", value, time.Local)
		return t, true, err
	}

	if strings.HasSuffix(value, "Z") {
		t, err := time.Parse("20060102T150405Z", value)
		return t, false, err
	}

	t, err := time.ParseInLocation("20060102T150405", value, p.location(params["TZID"]))
	return t, false, err
}

func parseICSEvents(data string) []icsEvent {
	var events []icsEvent
	var current *icsEvent
	var validStart bool
	nested := 0
	times := &icsTimeParser{locations: make(map[string]*time.Location)}

	for _, line := range unfoldICSLines(data) {
		prop, ok := parseICSProperty(line)
		if !ok {
			continue
		}

		if current == nil {
			if prop.name == "BEGIN" && strings.EqualFold(prop.value, "VEVENT") {
				current = &icsEvent{}
				validStart = false
				nested = 0
			}
			continue
		}

		// Skip components nested in the event, such as VALARM.
		if nested > 0 {
			switch prop.name {
			case "BEGIN":
				nested++
			case "END":
				nested--
			}
			continue
		}

		switch prop.name {
		case "BEGIN":
			nested++
		case "END":
			if strings.EqualFold(prop.value, "VEVENT") {
				if validStart {
					events = append(events, finishICSEvent(*current))
				}
				current = nil
			}
		case "SUMMARY":
			current.title = icsTextUnescaper.Replace(prop.value)
		case "DESCRIPTION":
			current.description = icsTextUnescaper.Replace(prop.value)
		case "LOCATION":
			current.location = icsTextUnescaper.Replace(prop.value)
		case "UID":
			current.uid = prop.value
		case "STATUS":
			current.cancelled = strings.EqualFold(prop.value, "CANCELLED")
		case "RRULE":
			current.rrule = prop.value
		case "DTSTART":
			start, allDay, err := times.parse(prop.value, prop.params)
			validStart = err == nil
			current.start, current.allDay = start, allDay
		case "DTEND":
			if end, _, err := times.parse(prop.value, prop.params); err == nil {
				current.end, current.hasEnd = end, true
			}
		case "RECURRENCE-ID":
			if t, _, err := times.parse(prop.value, prop.params); err == nil {
				current.recurrenceID = t
			}
		case "EXDATE":
			for _, value := range strings.Split(prop.value, ",") {
				if t, _, err := times.parse(value, prop.params); err == nil {
					current.exdates = append(current.exdates, t)
				}
			}
		}
	}

	return events
}

func finishICSEvent(event icsEvent) icsEvent {
	if !event.hasEnd || event.end.Before(event.start) {
		event.end = event.start
		if event.allDay {
			event.end = event.start.AddDate(0, 0, 1)
		}
	}

	return event
}

func icsInstanceKey(uid string, start time.Time) string {
	return uid + "|" + strconv.FormatInt(start.Unix(), 10)
}

// expandICSEvents returns the occurrences overlapping [rangeStart, rangeEnd).
// Instances moved or cancelled by a RECURRENCE-ID override are taken from the override.
func expandICSEvents(events []icsEvent, rangeStart, rangeEnd time.Time) []calendarEvent {
	overridden := make(map[string]struct{})
	for _, event := range events {
		if !event.recurrenceID.IsZero() {
			overridden[icsInstanceKey(event.uid, event.recurrenceID)] = struct{}{}
		}
	}

	overlaps := func(start, end time.Time) bool {
		if !end.After(start) {
			return !start.Before(rangeStart) && start.Before(rangeEnd)
		}
		return start.Before(rangeEnd) && end.After(rangeStart)
	}

	var result []calendarEvent

	for _, event := range events {
		if event.cancelled {
			continue
		}

		if event.rrule == "" || !event.recurrenceID.IsZero() {
			if overlaps(event.start, event.end) {
				result = append(result, event.calendarEvent)
			}
			continue
		}

		rule, err := parseICSRule(event.rrule, event.start, event.allDay)
		if err != nil {
			slog.Debug("calendar: unsupported RRULE, showing the first occurrence only", "rrule", event.rrule, "error", err)
			if overlaps(event.start, event.end) {
				result = append(result, event.calendarEvent)
			}
			continue
		}

		days := int(event.end.Sub(event.start).Round(24*time.Hour) / (24 * time.Hour))
		duration := event.end.Sub(event.start)
		windowStart := rangeStart.Add(-duration)

		for _, start := range rule.occurrences(event.start, windowStart, rangeEnd) {
			if _, ok := overridden[icsInstanceKey(event.uid, start)]; ok {
				continue
			}
			if slices.ContainsFunc(event.exdates, start.Equal) {
				continue
			}

			occurrence := event.calendarEvent
			occurrence.start = start
			if event.allDay {
				occurrence.end = start.AddDate(0, 0, days)
			} else {
				occurrence.end = start.Add(duration)
			}

			if overlaps(occurrence.start, occurrence.end) {
				result = append(result, occurrence)
			}
		}
	}

	return result
}

type icsByDay struct {
	ordinal int
	weekday time.Weekday
}

type icsRule struct {
	freq      string
	interval  int
	count     int
	until     time.Time
	byDay     []icsByDay
	weekStart time.Weekday
}

var icsWeekdays = map[string]time.Weekday{
	"SU": time.Sunday, "MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday,
	"TH": time.Thursday, "FR": time.Friday, "SA": time.Saturday,
}

func parseICSRule(value string, dtstart time.Time, allDay bool) (icsRule, error) {
	rule := icsRule{interval: 1, weekStart: time.Monday}

	for _, part := range strings.Split(value, ";") {
		key, val, _ := strings.Cut(part, "=")
		key = strings.ToUpper(strings.TrimSpace(key))
		val = strings.ToUpper(strings.TrimSpace(val))

		switch key {
		case "FREQ":
			rule.freq = val
		case "INTERVAL":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 {
				return rule, fmt.Errorf("invalid INTERVAL %q", val)
			}
			rule.interval = n
		case "COUNT":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 {
				return rule, fmt.Errorf("invalid COUNT %q", val)
			}
			rule.count = n
		case "UNTIL":
			until, err := parseICSUntil(val, dtstart.Location(), allDay)
			if err != nil {
				return rule, fmt.Errorf("invalid UNTIL %q", val)
			}
			rule.until = until
		case "BYDAY":
			for _, day := range strings.Split(val, ",") {
				if len(day) < 2 {
					return rule, fmt.Errorf("invalid BYDAY %q", val)
				}
				weekday, ok := icsWeekdays[day[len(day)-2:]]
				if !ok {
					return rule, fmt.Errorf("invalid BYDAY %q", val)
				}
				ordinal := 0
				if prefix := day[:len(day)-2]; prefix != "" {
					n, err := strconv.Atoi(prefix)
					if err != nil || n == 0 || n < -5 || n > 5 {
						return rule, fmt.Errorf("invalid BYDAY %q", val)
					}
					ordinal = n
				}
				rule.byDay = append(rule.byDay, icsByDay{ordinal: ordinal, weekday: weekday})
			}
		case "WKST":
			if weekday, ok := icsWeekdays[val]; ok {
				rule.weekStart = weekday
			}
		case "":
		default:
			slog.Debug("calendar: ignoring unsupported RRULE part", "part", key)
		}
	}

	switch rule.freq {
	case "DAILY", "WEEKLY", "MONTHLY":
	case "YEARLY":
		if len(rule.byDay) > 0 {
			slog.Debug("calendar: ignoring BYDAY in a YEARLY RRULE")
			rule.byDay = nil
		}
	default:
		return rule, fmt.Errorf("unsupported FREQ %q", rule.freq)
	}

	return rule, nil
}

func parseICSUntil(value string, loc *time.Location, allDay bool) (time.Time, error) {
	// A date-time UNTIL on an all-day rule is read as its date, so the last
	// day does not depend on the server's offset from UTC.
	if allDay && len(value) > 8 {
		value = value[:8]
	}

	switch {
	case len(value) == 8:
		date, err := time.ParseInLocation("20060102", value, loc)
		return date.AddDate(0, 0, 1).Add(-time.Nanosecond), err
	case strings.HasSuffix(value, "Z"):
		return time.Parse("20060102T150405Z", value)
	default:
		return time.ParseInLocation("20060102T150405", value, loc)
	}
}

// periodStart is the first day of the k-th FREQ period counted from DTSTART's period.
func (rule icsRule) periodStart(dtstart time.Time, k int) time.Time {
	y, m, d := dtstart.Date()
	loc := dtstart.Location()
	step := k * rule.interval

	switch rule.freq {
	case "DAILY":
		return time.Date(y, m, d+step, 0, 0, 0, 0, loc)
	case "WEEKLY":
		offset := (int(dtstart.Weekday()) - int(rule.weekStart) + 7) % 7
		return time.Date(y, m, d-offset+7*step, 0, 0, 0, 0, loc)
	case "MONTHLY":
		return time.Date(y, m+time.Month(step), 1, 0, 0, 0, 0, loc)
	default:
		return time.Date(y+step, time.January, 1, 0, 0, 0, 0, loc)
	}
}

// firstPeriodBefore returns a period index whose start is at or before t, so
// rules without COUNT do not have to walk every period since DTSTART.
func (rule icsRule) firstPeriodBefore(dtstart, t time.Time) int {
	first := rule.periodStart(dtstart, 0)
	if !t.After(first) {
		return 0
	}

	var periods int
	switch rule.freq {
	case "DAILY":
		periods = int(t.Sub(first).Hours() / 24)
	case "WEEKLY":
		periods = int(t.Sub(first).Hours() / (24 * 7))
	case "MONTHLY":
		periods = (t.Year()-first.Year())*12 + int(t.Month()-first.Month())
	default:
		periods = t.Year() - first.Year()
	}

	return max(0, periods/rule.interval-1)
}

func (rule icsRule) hasWeekday(weekday time.Weekday) bool {
	return slices.ContainsFunc(rule.byDay, func(b icsByDay) bool { return b.weekday == weekday })
}

// candidates lists the instance starts in the k-th period, in order.
func (rule icsRule) candidates(dtstart time.Time, k int) []time.Time {
	period := rule.periodStart(dtstart, k)
	y, m, d := period.Date()
	hour, minute, second := dtstart.Clock()
	loc := dtstart.Location()
	at := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, hour, minute, second, 0, loc)
	}

	var result []time.Time

	switch rule.freq {
	case "DAILY":
		if len(rule.byDay) == 0 || rule.hasWeekday(period.Weekday()) {
			result = append(result, at(y, m, d))
		}
	case "WEEKLY":
		for i := range 7 {
			day := at(y, m, d+i)
			if (len(rule.byDay) == 0 && day.Weekday() == dtstart.Weekday()) || rule.hasWeekday(day.Weekday()) {
				result = append(result, day)
			}
		}
	case "MONTHLY":
		daysInMonth := time.Date(y, m+1, 0, 0, 0, 0, 0, loc).Day()
		if len(rule.byDay) == 0 {
			if dtstart.Day() <= daysInMonth {
				result = append(result, at(y, m, dtstart.Day()))
			}
			break
		}
		for day := 1; day <= daysInMonth; day++ {
			weekday := time.Date(y, m, day, 0, 0, 0, 0, loc).Weekday()
			nth := (day-1)/7 + 1
			nthFromEnd := -((daysInMonth-day)/7 + 1)
			for _, b := range rule.byDay {
				if b.weekday == weekday && (b.ordinal == 0 || b.ordinal == nth || b.ordinal == nthFromEnd) {
					result = append(result, at(y, m, day))
					break
				}
			}
		}
	default:
		if candidate := at(y, dtstart.Month(), dtstart.Day()); candidate.Month() == dtstart.Month() {
			result = append(result, candidate)
		}
	}

	return result
}

// occurrences returns instance starts in [windowStart, windowEnd), honouring COUNT and UNTIL.
func (rule icsRule) occurrences(dtstart, windowStart, windowEnd time.Time) []time.Time {
	var result []time.Time
	emitted := 0

	first := 0
	if rule.count == 0 {
		first = rule.firstPeriodBefore(dtstart, windowStart)
	}

	for k := first; k < first+calendarICSMaxRecurrencePeriods; k++ {
		if !rule.periodStart(dtstart, k).Before(windowEnd) {
			return result
		}

		for _, start := range rule.candidates(dtstart, k) {
			if start.Before(dtstart) {
				continue
			}
			if !rule.until.IsZero() && start.After(rule.until) {
				return result
			}
			if !start.Before(windowEnd) {
				return result
			}
			emitted++
			if rule.count > 0 && emitted > rule.count {
				return result
			}
			if !start.Before(windowStart) {
				result = append(result, start)
			}
		}
	}

	slog.Debug("calendar: stopped expanding a long RRULE", "periods", calendarICSMaxRecurrencePeriods)
	return result
}
