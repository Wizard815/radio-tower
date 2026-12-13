// Package tags finds the house tags in a piece of text. The rules are the
// same in every app that reads them (docs/tags.md; the cases in
// testdata/cases.json are shared with FAITH's copy):
//
//	[plex] [PLEX]       an app or service (any case), or a place; only names the lists know
//	[[Some Note]]       the same, and an unknown name is a link (wiki style)
//	#kitchen            a place when the place list has it, else a topic
//	{6:30pm}            an exact time; the app works out the date and zone
//	at 6:30pm, 7pm, tomorrow 6pm   plain-word times, found too
//	"dinner" 'dinner'   an event, only when its sentence also has a time
//	@faith              asks an assistant or a person (never a time)
//
// Tags are read, never obeyed: a tag names a thing, it doesn't run anything.
package tags

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Kinds of tag.
const (
	App     = "app"     // [[plex]] that the app list knows
	Link    = "link"    // [[anything else]]: a wiki page, a note
	Place   = "place"   // #kitchen or [[Kitchen]] that the place list knows
	Topic   = "topic"   // #anything else
	Time    = "time"    // {6:30pm} (Exact) or a plain-word time
	Event   = "event"   // "dinner" in a sentence with a time
	Mention = "mention" // @faith
)

// Tag is one tag found in a text.
type Tag struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`           // id (plex, living-room), event words, or time: RFC 3339, or YYYY-MM-DD for a day; "" when a {time} can't be read
	Text  string `json:"text"`            // as written
	Name  string `json:"name,omitempty"`  // the list's name for it (Plex, Living Room)
	Exact bool   `json:"exact,omitempty"` // a time in {braces}
	Start int    `json:"start"`           // byte offsets into the text
	End   int    `json:"end"`
}

// Entry is one app or place a list knows.
type Entry struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
}

// Vocab is what the tags can point at.
type Vocab struct {
	Apps   []Entry
	Places []Entry
}

// HouseApps are the house's own apps and the common services; every app
// adds its own (T.I.T.A.N services, Argos models, Unraid containers).
// Money apps are left out on purpose.
var HouseApps = []Entry{
	{ID: "argos", Name: "Argos"},
	{ID: "faith", Name: "FAITH", Aliases: []string{"F.A.I.T.H"}},
	{ID: "titan", Name: "T.I.T.A.N"},
	{ID: "auto", Name: "A.U.T.O"},
	{ID: "overseer", Name: "Overseer"},
	{ID: "radio-tower", Name: "Radio Tower"},
	{ID: "hermes", Name: "Hermes", Aliases: []string{"hermes-agent"}},
	{ID: "hermes-studio", Name: "Hermes Studio", Aliases: []string{"studio"}},
	{ID: "workshop", Name: "Workshop"},
	{ID: "bmo", Name: "B.M.O"},
	{ID: "alexandria", Name: "Alexandria"},
	{ID: "orb", Name: "Pondering Orb", Aliases: []string{"pondering-orb"}},
	{ID: "allglance", Name: "ALLGlance"},
	{ID: "center", Name: "C.E.N.T.E.R", Aliases: []string{"wiki"}},
	{ID: "plex", Name: "Plex"},
	{ID: "home-assistant", Name: "Home Assistant", Aliases: []string{"ha", "hass"}},
	{ID: "unraid", Name: "Unraid"},
	{ID: "immich", Name: "Immich"},
	{ID: "mattermost", Name: "Mattermost"},
	{ID: "forgejo", Name: "Forgejo"},
	{ID: "uptime-kuma", Name: "Uptime Kuma", Aliases: []string{"kuma"}},
}

// ID turns a name into an id: lower case, words joined by "-".
// "T.I.T.A.N" is "titan", "Living Room" is "living-room".
func ID(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r == '.' || r == '\'':
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127:
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	return b.String()
}

func key(s string) string { return strings.ReplaceAll(ID(s), "-", "") }

// ParseList reads "Plex, Home Assistant|ha|hass, Living Room": entries by
// commas, aliases after "|". The id comes from the name.
func ParseList(s string) []Entry {
	var out []Entry
	for _, part := range strings.Split(s, ",") {
		bits := strings.Split(part, "|")
		name := strings.TrimSpace(bits[0])
		if ID(name) == "" {
			continue
		}
		e := Entry{ID: ID(name), Name: name}
		for _, a := range bits[1:] {
			if a = strings.TrimSpace(a); a != "" {
				e.Aliases = append(e.Aliases, a)
			}
		}
		out = append(out, e)
	}
	return out
}

// Merge adds entries to a list; a later entry with the same id adds its
// aliases to the first.
func Merge(lists ...[]Entry) []Entry {
	var out []Entry
	at := map[string]int{}
	for _, l := range lists {
		for _, e := range l {
			if i, ok := at[e.ID]; ok {
				out[i].Aliases = append(out[i].Aliases, e.Aliases...)
				if e.Name != "" && !strings.EqualFold(e.Name, out[i].Name) {
					out[i].Aliases = append(out[i].Aliases, e.Name)
				}
				continue
			}
			at[e.ID] = len(out)
			e.Aliases = append([]string(nil), e.Aliases...)
			out = append(out, e)
		}
	}
	return out
}

func lookup(list []Entry, s string) (Entry, bool) {
	k := key(s)
	if k == "" {
		return Entry{}, false
	}
	for _, e := range list {
		if key(e.ID) == k || key(e.Name) == k {
			return e, true
		}
		for _, a := range e.Aliases {
			if key(a) == k {
				return e, true
			}
		}
	}
	return Entry{}, false
}

var (
	codeRe = regexp.MustCompile("`[^`\n]*`")
	urlRe  = regexp.MustCompile(`(?i)\b(?:https?|ftp)://\S+|\b[\w.+-]+@[\w-]+(?:\.[\w-]+)+`)
	wikiRe = regexp.MustCompile(`\[\[([^\[\]\n|]{1,80})(?:\|[^\[\]\n]{0,80})?\]\]`)
	// [plex]: not [[, not a markdown link [text](url) or [text][ref].
	squareRe  = regexp.MustCompile(`(?:^|[^\[\]])\[([A-Za-z][^\[\]\n]{0,59})\](?:$|[^\[\]\(])`)
	braceRe   = regexp.MustCompile(`\{([^{}\n]{1,40})\}`)
	braceOK   = regexp.MustCompile(`^[\w\s:.,/-]+$`)
	hashRe    = regexp.MustCompile(`(?:^|[^\w&#/])(#([A-Za-z][\w-]{0,40}))`)
	mentionRe = regexp.MustCompile(`(?:^|[^\w@./])(@([A-Za-z][\w-]{0,40}))`)
	quoteRe   = regexp.MustCompile(`(?:^|[\s(\[])(["“'‘]([^"“”'‘’\n]{1,40})["”'’])(?:$|[\s.,!?;:)\]])`)
)

// Find lists the tags in text, in the order they appear. now and loc are
// the house clock: they turn {6:30pm} into a date and time.
func Find(text string, v Vocab, now time.Time, loc *time.Location) []Tag {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	work := []byte(text)
	blank := func(a, b int) {
		for i := a; i < b; i++ {
			if work[i] != '\n' {
				work[i] = ' '
			}
		}
	}
	for _, re := range []*regexp.Regexp{codeRe, urlRe} {
		for _, m := range re.FindAllIndex(work, -1) {
			blank(m[0], m[1])
		}
	}
	var out []Tag
	add := func(t Tag) {
		t.Text = text[t.Start:t.End]
		out = append(out, t)
		blank(t.Start, t.End)
	}
	for _, m := range wikiRe.FindAllSubmatchIndex(work, -1) {
		name := strings.TrimSpace(text[m[2]:m[3]])
		t := Tag{Kind: Link, Value: ID(name), Start: m[0], End: m[1]}
		if e, ok := lookup(v.Apps, name); ok {
			t.Kind, t.Value, t.Name = App, e.ID, e.Name
		} else if e, ok := lookup(v.Places, name); ok {
			t.Kind, t.Value, t.Name = Place, e.ID, e.Name
		}
		if t.Value != "" {
			add(t)
		}
	}
	// [plex]: single brackets are common in plain writing ([sic], [INFO],
	// [x]), so only names the lists know are tags.
	for _, m := range squareRe.FindAllSubmatchIndex(work, -1) {
		name := strings.TrimSpace(text[m[2]:m[3]])
		t := Tag{Start: m[2] - 1, End: m[3] + 1}
		if e, ok := lookup(v.Apps, name); ok {
			t.Kind, t.Value, t.Name = App, e.ID, e.Name
		} else if e, ok := lookup(v.Places, name); ok {
			t.Kind, t.Value, t.Name = Place, e.ID, e.Name
		} else {
			continue
		}
		add(t)
	}
	for _, m := range braceRe.FindAllSubmatchIndex(work, -1) {
		in := text[m[2]:m[3]]
		if !braceOK.MatchString(in) || !hasLetterOrDigit(in) {
			continue
		}
		val, _ := When(in, now, loc)
		add(Tag{Kind: Time, Value: val, Exact: true, Start: m[0], End: m[1]})
	}
	for _, m := range hashRe.FindAllSubmatchIndex(work, -1) {
		name := text[m[4]:m[5]]
		t := Tag{Kind: Topic, Value: ID(name), Start: m[2], End: m[3]}
		if e, ok := lookup(v.Places, name); ok {
			t.Kind, t.Value, t.Name = Place, e.ID, e.Name
		}
		add(t)
	}
	for _, m := range mentionRe.FindAllSubmatchIndex(work, -1) {
		add(Tag{Kind: Mention, Value: strings.ToLower(text[m[4]:m[5]]), Start: m[2], End: m[3]})
	}
	for _, m := range plainRe.FindAllSubmatchIndex(work, -1) {
		s, e := m[2], m[3]
		if s < 0 {
			s, e = m[4], m[5]
		}
		if val, ok := When(text[s:e], now, loc); ok {
			add(Tag{Kind: Time, Value: val, Start: s, End: e})
		}
	}
	// Events: quoted words in a sentence that has a time.
	var times [][2]int
	for _, t := range out {
		if t.Kind == Time {
			times = append(times, [2]int{t.Start, t.End})
		}
	}
	if len(times) > 0 {
		for _, m := range quoteRe.FindAllSubmatchIndex(work, -1) {
			words := strings.TrimSpace(text[m[4]:m[5]])
			if words == "" || words != text[m[4]:m[5]] {
				continue
			}
			a, b := sentence(text, m[2])
			for _, tm := range times {
				if tm[0] >= a && tm[1] <= b {
					out = append(out, Tag{Kind: Event, Value: strings.ToLower(words), Text: text[m[2]:m[3]], Start: m[2], End: m[3]})
					break
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func hasLetterOrDigit(s string) bool {
	for _, r := range s {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return true
		}
	}
	return false
}

// sentence gives the bounds of the sentence around i. A sentence ends at a
// new line, ! or ?, or a full stop followed by a space and a capital.
func sentence(s string, i int) (int, int) {
	end := func(j int) bool {
		switch s[j] {
		case '\n', '!', '?':
			return true
		case '.':
			k := j + 1
			if k < len(s) && s[k] != ' ' {
				return false
			}
			for k < len(s) && s[k] == ' ' {
				k++
			}
			return k < len(s) && s[k] >= 'A' && s[k] <= 'Z'
		}
		return false
	}
	a := 0
	for j := i - 1; j >= 0; j-- {
		if end(j) {
			a = j + 1
			break
		}
	}
	b := len(s)
	for j := i; j < len(s); j++ {
		if end(j) {
			b = j
			break
		}
	}
	return a, b
}

// Note writes the tags as one line a model can read next to the text,
// with the times worked out. Empty when there are none.
func Note(ts []Tag) string {
	var bits []string
	for _, t := range ts {
		switch t.Kind {
		case Time:
			v := t.Value
			if v == "" {
				v = "not a time I can read"
			}
			x := ""
			if t.Exact {
				x = ", marked exact"
			}
			bits = append(bits, fmt.Sprintf("time %s = %s%s", t.Text, v, x))
		case Event:
			bits = append(bits, fmt.Sprintf("event %q", t.Value))
		case Mention:
			bits = append(bits, "asks @"+t.Value)
		default:
			s := t.Kind + " " + t.Value
			if t.Name != "" && t.Name != t.Value {
				s += " (" + t.Name + ")"
			}
			bits = append(bits, s)
		}
	}
	if len(bits) == 0 {
		return ""
	}
	return "Tags: " + strings.Join(bits, "; ")
}

// Has reports whether ts has a tag of this kind and value (any case; for
// apps and places the value is an id, so "T.I.T.A.N" finds "titan").
func Has(ts []Tag, kind, value string) bool {
	for _, t := range ts {
		if t.Kind == kind && (t.Value == value || key(t.Value) == key(value) && key(value) != "") {
			return true
		}
	}
	return false
}
