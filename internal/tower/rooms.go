package tower

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// The rooms of the house. Who may read and post in each is decided here, in
// code, on every call; never by a model.
const (
	Kitchen  = "kitchen"  // family and house news; scrubbed of hosts, IPs, paths and tokens
	Server   = "server"   // outages, disks, updates, fix proposals
	Office   = "office"   // Wizard's: stand-up, hand-offs, anything that needs Wizard
	Basement = "basement" // Overseer's records: lookups
)

// Wizard is the desk name for the one person who signs in.
const Wizard = "wizard"

// Self is Radio Tower's own desk (the house manager: stand-up, routing notes).
const Self = "radio-tower"

type Room struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	About   string `json:"about"`
	Scrub   bool   `json:"scrubbed"`
	Rank    int    `json:"-"` // how wide the audience is: bigger = more people may read it
	ordinal int
}

var Rooms = map[string]Room{
	Kitchen:  {Name: Kitchen, Title: "Kitchen", About: "Family and house news", Scrub: true, Rank: 3, ordinal: 0},
	Server:   {Name: Server, Title: "Server room", About: "Outages, disks, updates, fix proposals", Rank: 2, ordinal: 1},
	Office:   {Name: Office, Title: "Wizard's office", About: "Stand-up, hand-offs, anything that needs Wizard", Rank: 1, ordinal: 2},
	Basement: {Name: Basement, Title: "Basement", About: "Overseer's records: lookups", Rank: 1, ordinal: 3},
}

// RoomList is the rooms in house order.
func RoomList() []Room {
	out := make([]Room, 0, len(Rooms))
	for _, r := range Rooms {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ordinal < out[j].ordinal })
	return out
}

// CanFlow says whether a post may be passed on from one room to another:
// only to the same or a smaller audience. Server room to office is fine;
// server room to kitchen is not.
func CanFlow(from, to string) bool {
	a, ok1 := Rooms[from]
	b, ok2 := Rooms[to]
	return ok1 && ok2 && b.Rank <= a.Rank
}

// Access is what one desk may do in each room.
type Access struct {
	Read map[string]bool
	Post map[string]bool
}

func (a Access) CanRead(room string) bool { return a.Read[room] }
func (a Access) CanPost(room string) bool { return a.Post[room] }

// ReadRooms lists the rooms a desk may read, in house order.
func (a Access) ReadRooms() []string {
	var out []string
	for _, r := range RoomList() {
		if a.Read[r.Name] {
			out = append(out, r.Name)
		}
	}
	return out
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// DefaultAccess is each known desk's place in the house.
//   - FAITH speaks for the family: kitchen only, with household tokens.
//   - T.I.T.A.N bridges the server room and the kitchen (its kitchen posts are scrubbed).
//   - A.U.T.O is Wizard's: server room and office, never the kitchen.
//   - Overseer reads every room and answers in the basement and office. It starts nothing.
//   - Hermes is Wizard's helper: server room and office.
var DefaultAccess = map[string]Access{
	"faith":    {Read: set(Kitchen), Post: set(Kitchen)},
	"titan":    {Read: set(Kitchen, Server), Post: set(Kitchen, Server, Office)},
	"auto":     {Read: set(Server), Post: set(Server, Office)},
	"overseer": {Read: set(Kitchen, Server, Office, Basement), Post: set(Basement, Office)},
	"hermes":   {Read: set(Server, Office), Post: set(Server, Office)},
	Self:       {Read: set(Kitchen, Server, Office, Basement), Post: set(Kitchen, Server, Office, Basement)},
	Wizard:     {Read: set(Kitchen, Server, Office, Basement), Post: set(Kitchen, Server, Office, Basement)},
}

// DeskTitle is how a desk is written for people.
var DeskTitle = map[string]string{
	"faith": "FAITH", "titan": "T.I.T.A.N", "auto": "A.U.T.O", "overseer": "Overseer",
	"hermes": "Hermes", Self: "Radio Tower", Wizard: "Wizard",
}

func Title(desk string) string {
	if t, ok := DeskTitle[desk]; ok {
		return t
	}
	return desk
}

// ParseAccess reads RADIO_ROOMS_<DESK>, e.g. "kitchen:rw,office:w".
// Rooms it doesn't know are an error, so a typo can't open a room by accident.
func ParseAccess(s string) (Access, error) {
	a := Access{Read: map[string]bool{}, Post: map[string]bool{}}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		room, mode, _ := strings.Cut(part, ":")
		if _, ok := Rooms[room]; !ok {
			return a, fmt.Errorf("no room called %q", room)
		}
		if mode == "" {
			mode = "r"
		}
		for _, c := range mode {
			switch c {
			case 'r':
				a.Read[room] = true
			case 'w':
				a.Post[room] = true
			default:
				return a, fmt.Errorf("%s: mode is r, w or rw", part)
			}
		}
	}
	return a, nil
}

// AccessFor gives a desk's access: the env override, else the default, else nothing.
func AccessFor(desk string) (Access, error) {
	if desk == Wizard {
		return DefaultAccess[Wizard], nil // Wizard's own access can't be changed from env
	}
	if v := strings.TrimSpace(os.Getenv("RADIO_ROOMS_" + strings.ToUpper(strings.ReplaceAll(desk, "-", "_")))); v != "" {
		return ParseAccess(v)
	}
	if a, ok := DefaultAccess[desk]; ok {
		return a, nil
	}
	return Access{Read: map[string]bool{}, Post: map[string]bool{}}, nil
}
