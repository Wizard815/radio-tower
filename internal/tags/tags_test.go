package tags

import (
	"encoding/json"
	"os"
	"testing"
	"time"
	_ "time/tzdata"
)

type sharedCases struct {
	Now    string `json:"now"`
	TZ     string `json:"tz"`
	Apps   string `json:"apps"`
	Places string `json:"places"`
	Cases  []struct {
		Text string `json:"text"`
		Want []struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
			Text  string `json:"text"`
			Exact bool   `json:"exact"`
		} `json:"want"`
	} `json:"cases"`
}

// The cases file is shared with FAITH (server/test/tags-cases.json).
func TestTags_SharedCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c sharedCases
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocation(c.TZ)
	if err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339, c.Now)
	if err != nil {
		t.Fatal(err)
	}
	v := Vocab{Apps: ParseList(c.Apps), Places: ParseList(c.Places)}
	if len(c.Cases) < 30 {
		t.Fatalf("only %d cases", len(c.Cases))
	}
	for _, tc := range c.Cases {
		got := Find(tc.Text, v, now, loc)
		bad := len(got) != len(tc.Want)
		for i := 0; !bad && i < len(got); i++ {
			w := tc.Want[i]
			g := got[i]
			if g.Kind != w.Kind || g.Value != w.Value || w.Text != "" && g.Text != w.Text || g.Exact != w.Exact {
				bad = true
			}
			if tc.Text[g.Start:g.End] != g.Text {
				bad = true
			}
		}
		if bad {
			t.Errorf("%q\n got  %+v\n want %+v", tc.Text, got, tc.Want)
		}
	}
}

func TestTags_NoteAndHas(t *testing.T) {
	loc, _ := time.LoadLocation("America/Chicago")
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, loc)
	ts := Find(`"dinner" #kitchen {6:30pm} [[PLEX]]`, Vocab{Apps: HouseApps, Places: ParseList("Kitchen")}, now, loc)
	n := Note(ts)
	want := `Tags: event "dinner"; place kitchen (Kitchen); time {6:30pm} = 2026-12-12T18:30:00-06:00, marked exact; app plex (Plex)`
	if n != want {
		t.Fatalf("note\n got  %s\n want %s", n, want)
	}
	if !Has(ts, App, "Plex") || Has(ts, App, "argos") || !Has(ts, Place, "kitchen") {
		t.Fatal("Has")
	}
	if Note(nil) != "" {
		t.Fatal("empty note")
	}
}

func TestTags_ListsAndIDs(t *testing.T) {
	for in, want := range map[string]string{"T.I.T.A.N": "titan", "Living Room": "living-room", "living_room": "living-room", " PLEX ": "plex", "Radio-Tower": "radio-tower"} {
		if got := ID(in); got != want {
			t.Errorf("ID(%q) = %q, want %q", in, got, want)
		}
	}
	l := Merge(HouseApps, ParseList("Plex|plex media server, Sonarr"))
	if e, ok := lookup(l, "Plex Media Server"); !ok || e.ID != "plex" {
		t.Fatal("merged alias", e, ok)
	}
	if _, ok := lookup(l, "sonarr"); !ok {
		t.Fatal("added app")
	}
	if len(l) != len(HouseApps)+1 {
		t.Fatal("merge kept a duplicate")
	}
}

// A tag names a thing; a long hostile text must not blow up or tag inside code.
func TestTags_Rough(t *testing.T) {
	for _, s := range []string{"", "{", "}}{{", "[[", "[[]]", "#", "@", "\"", "'''", "{}", "{ }", "```[[x]]```", "éé #café [[été]]"} {
		for _, g := range Find(s, Vocab{}, time.Now(), time.UTC) {
			if s[g.Start:g.End] != g.Text {
				t.Fatalf("%q: bad span %+v", s, g)
			}
		}
	}
}
