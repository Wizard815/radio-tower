package tags

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The words a time is made of. A day alone ("tomorrow") is a time only in
// {braces}; in plain words it needs a clock too, so "Plex went down today"
// stays plain text.
const (
	dayWords  = `today|tonight|tomorrow|tmrw|(?:(?:next|this|on)\s+)?(?:monday|tuesday|wednesday|thursday|friday|saturday|sunday|mon|tues?|wed|thu(?:rs?)?|fri|sat|sun)`
	months    = `jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?`
	dateWords = `\d{4}-\d{2}-\d{2}|(?:` + months + `)\.?\s+\d{1,2}(?:st|nd|rd|th)?`
	clockAP   = `\d{1,2}(?::\d{2})?\s?(?:am|pm|a\.m\.|p\.m\.)`
	clockAny  = clockAP + `|\d{1,2}:\d{2}|noon|midnight`
	dayAny    = dateWords + `|` + dayWords
)

// plainRe finds a time in plain words. Group 1 is a time that reads as
// one on its own ("7pm", "tomorrow 6pm"); group 2 is a clock that needs an
// "at" in front ("at 18:30", "at noon"), so "version 5:30" stays text.
var plainRe = regexp.MustCompile(`(?i)(?:^|[^\w:])(?:at\s+)?(` +
	`(?:` + dayAny + `)\s+(?:at\s+)?(?:` + clockAny + `)` + // tomorrow 6pm, friday at 8:15 pm
	`|(?:` + clockAny + `)\s+(?:on\s+)?(?:` + dayAny + `)` + // 6:30pm tomorrow
	`|tonight\s+(?:at\s+)?\d{1,2}` + // tonight at 7
	`|` + clockAP + // 7pm
	`)(?:$|[^\w:])` +
	`|(?:^|[^\w:])at\s+(\d{1,2}:\d{2}|noon|midnight)(?:$|[^\w:])`)

var (
	dayRe   = regexp.MustCompile(`(?i)^(?:(next|this|on)\s+)?(today|tonight|tomorrow|tmrw|monday|tuesday|wednesday|thursday|friday|saturday|sunday|mon|tues?|wed|thu(?:rs?)?|fri|sat|sun)\b`)
	isoRe   = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})\b`)
	monthRe = regexp.MustCompile(`(?i)^(` + months + `)\.?\s+(\d{1,2})(?:st|nd|rd|th)?\b`)
	clockRe = regexp.MustCompile(`(?i)^(?:(\d{1,2})(?::(\d{2}))?\s?(am|pm|a\.m\.|p\.m\.)|(\d{1,2}):(\d{2})|(noon)|(midnight)|(\d{1,2}))(?:$|[^\w])`)
)

var weekdays = map[string]time.Weekday{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// When reads a time like "6:30pm", "tomorrow 6pm", "friday at 7:30pm",
// "Dec 24 5pm" or "tomorrow" against the house clock. It gives RFC 3339
// for a time and YYYY-MM-DD for a day alone. A clock alone is today; a
// weekday is the next one (today counts, "next" skips today); a month and
// day is the next one too.
func When(s string, now time.Time, loc *time.Location) (string, bool) {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	s = strings.ToLower(strings.TrimSpace(s))
	y, mo, d := now.Date()
	haveDay, tonight := false, false
	hour, min, haveClock := 0, 0, false
	eat := func(n int) { s = strings.TrimSpace(s[n:]) }
	skip := func(words ...string) {
		for _, w := range words {
			if strings.HasPrefix(s, w+" ") {
				eat(len(w))
			}
		}
	}
	readDay := func() bool {
		if m := isoRe.FindStringSubmatch(s); m != nil {
			yy, _ := strconv.Atoi(m[1])
			mm, _ := strconv.Atoi(m[2])
			dd, _ := strconv.Atoi(m[3])
			if mm < 1 || mm > 12 || dd < 1 || dd > 31 {
				return false
			}
			y, mo, d = yy, time.Month(mm), dd
			eat(len(m[0]))
			return true
		}
		if m := monthRe.FindStringSubmatch(s); m != nil {
			mm := monthNum(m[1])
			dd, _ := strconv.Atoi(m[2])
			if dd < 1 || dd > 31 {
				return false
			}
			yy := y
			if time.Date(yy, mm, dd, 0, 0, 0, 0, loc).Before(time.Date(y, mo, d, 0, 0, 0, 0, loc)) {
				yy++
			}
			y, mo, d = yy, mm, dd
			eat(len(m[0]))
			return true
		}
		if m := dayRe.FindStringSubmatch(s); m != nil {
			w := m[2]
			switch w {
			case "today":
			case "tonight":
				tonight = true
			case "tomorrow", "tmrw":
				d++
			default:
				wd := weekdays[w[:3]]
				n := (int(wd) - int(now.Weekday()) + 7) % 7
				if m[1] == "next" && n == 0 {
					n = 7
				}
				d += n
			}
			eat(len(m[0]))
			return true
		}
		return false
	}
	readClock := func() bool {
		m := clockRe.FindStringSubmatch(s)
		if m == nil {
			return false
		}
		switch {
		case m[1] != "":
			h, _ := strconv.Atoi(m[1])
			mi, _ := strconv.Atoi(m[2])
			if h < 1 || h > 12 || mi > 59 {
				return false
			}
			if h == 12 {
				h = 0
			}
			if strings.HasPrefix(m[3], "p") {
				h += 12
			}
			hour, min = h, mi
		case m[4] != "":
			h, _ := strconv.Atoi(m[4])
			mi, _ := strconv.Atoi(m[5])
			if h > 23 || mi > 59 {
				return false
			}
			hour, min = h, mi
		case m[6] != "":
			hour = 12
		case m[7] != "":
			hour = 0
		case m[8] != "":
			// A bare hour is a time only after "tonight" ("tonight at 7").
			h, _ := strconv.Atoi(m[8])
			if !tonight || h < 1 || h > 12 {
				return false
			}
			if h < 12 {
				h += 12
			}
			hour = h
		}
		haveClock = true
		eat(len(strings.TrimRight(m[0], " ,.;!?)")))
		return true
	}
	skip("on", "at")
	if readDay() {
		haveDay = true
		skip("at", "on")
		readClock()
	} else if readClock() {
		skip("on", "at")
		if readDay() {
			haveDay = true
		}
	}
	s = strings.Trim(s, " .,")
	if s != "" || !haveDay && !haveClock {
		return "", false
	}
	if !haveClock {
		return time.Date(y, mo, d, 0, 0, 0, 0, loc).Format("2006-01-02"), true
	}
	return time.Date(y, mo, d, hour, min, 0, 0, loc).Format(time.RFC3339), true
}

func monthNum(s string) time.Month {
	for i, m := range []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"} {
		if strings.HasPrefix(s, m) {
			return time.Month(i + 1)
		}
	}
	return 0
}
