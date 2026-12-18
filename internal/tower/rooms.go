package tower

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/wizard815/radiotower/internal/store"
)

// The rooms of the house. Who may read and post in each is decided here, in
// code, on every call; never by a model. Wizard can add rooms and change who
// sits where on the Rooms page; the rules below still hold for every room.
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

// Who a room is for. Bigger means more people may read it, and news only
// flows to the same or a smaller audience (CanFlow).
const (
	ForWizard     = 1 // Wizard and the assistants he trusts most
	ForAssistants = 2 // the assistants that look after the house
	ForFamily     = 3 // news that may reach the family: always scrubbed
)

// MaxRooms keeps the sidebar and the stand-up readable.
const MaxRooms = 20

type Room struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	About    string `json:"about"`
	Icon     string `json:"icon"`
	Scrub    bool   `json:"scrubbed"`
	Rank     int    `json:"rank"` // ForWizard, ForAssistants or ForFamily
	Builtin  bool   `json:"builtin"`
	Archived bool   `json:"archived"`
}

// BuiltinRooms are the four rooms the house always has. Their names, who
// they're for and their scrubbing are fixed: the watchers, the stand-up and
// FAITH rely on them. Titles, notes, icons and seats can change.
var BuiltinRooms = []Room{
	{Name: Kitchen, Title: "Kitchen", About: "Family and house news", Icon: "🍳", Scrub: true, Rank: ForFamily, Builtin: true},
	{Name: Server, Title: "Server room", About: "Outages, disks, updates, fix proposals", Icon: "🖥️", Rank: ForAssistants, Builtin: true},
	{Name: Office, Title: "{owner}'s office", About: "Stand-up, hand-offs, anything that needs {owner}", Icon: "🗂️", Rank: ForWizard, Builtin: true},
	{Name: Basement, Title: "Basement", About: "Overseer's records: lookups", Icon: "📦", Rank: ForWizard, Builtin: true},
}

// Desks are the assistants that can have a seat. Money apps never get one.
var Desks = []string{"faith", "titan", "auto", "overseer", "hermes", "omi"}

// postOnly desks post news and never read a room: Omi only tells about the
// pendant (battery, offline, firmware), and nothing said in the house should
// flow back into someone's notes.
var postOnly = map[string]bool{"omi": true}

// Access is what one desk may do in each room.
type Access struct {
	Read map[string]bool
	Post map[string]bool
}

func (a Access) CanRead(room string) bool { return a.Read[room] }
func (a Access) CanPost(room string) bool { return a.Post[room] }

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func noAccess() Access { return Access{Read: map[string]bool{}, Post: map[string]bool{}} }

// Default seats, until Wizard changes them on the Rooms page: every
// assistant sits in every room, except
//   - a room for Wizard only starts empty (the office and the basement keep
//     the seats below, so hand-offs, stand-ups and lookups work);
//   - FAITH sits only in family rooms: what she reads can reach the family.
var wizardRoomSeats = map[string]Access{
	Office:   {Read: set("overseer", "hermes"), Post: set("titan", "auto", "overseer", "hermes", "omi")},
	Basement: {Read: set("overseer"), Post: set("overseer")},
}

// defaultSeat says whether a desk reads and posts in a room by default.
func defaultSeat(desk string, r Room) (read, post bool) {
	if !isDesk(desk) {
		return false, false
	}
	if desk == "faith" && r.Rank != ForFamily {
		return false, false
	}
	if postOnly[desk] {
		// Pendant news goes to Wizard's office only, until he seats it elsewhere.
		return false, r.Builtin && r.Name == Office
	}
	if r.Rank == ForWizard {
		if s, ok := wizardRoomSeats[r.Name]; ok && r.Builtin {
			return s.Read[desk], s.Post[desk]
		}
		return false, false
	}
	return true, true
}

// DeskTitle is how a desk is written for people.
var DeskTitle = map[string]string{
	"faith": "FAITH", "titan": "T.I.T.A.N", "auto": "A.U.T.O", "overseer": "Overseer",
	"hermes": "Hermes", "omi": "Omi", Self: "Radio Tower", "center": "C.E.N.T.E.R",
}

// The leader is the one person who signs in (desk id "wizard" in the API).
// Their name is shown everywhere: set it like FAITH's admin name, with
// RADIO_OWNER_NAME or on the Rooms page. It defaults to "Wizard".
var ownerName atomic.Value

// Owner is the leader's name as people see it.
func Owner() string {
	if s, _ := ownerName.Load().(string); s != "" {
		return s
	}
	return "Wizard"
}

func setOwner(name string) { ownerName.Store(strings.TrimSpace(name)) }

// fill puts the leader's name into a built-in room's title or note.
func fill(s string) string { return strings.ReplaceAll(s, "{owner}", Owner()) }

func Title(desk string) string {
	if desk == Wizard {
		return Owner()
	}
	if t, ok := DeskTitle[desk]; ok {
		return t
	}
	return desk
}

func isDesk(d string) bool {
	for _, x := range Desks {
		if x == d {
			return true
		}
	}
	return false
}

// ParseAccess reads RADIO_ROOMS_<DESK>, e.g. "kitchen:rw,office:w".
// Rooms it doesn't know are an error, so a typo can't open a room by accident.
func ParseAccess(s string, known func(string) bool) (Access, error) {
	a := noAccess()
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		room, mode, _ := strings.Cut(part, ":")
		if !known(room) {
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

func envAccess(desk string) string {
	return strings.TrimSpace(os.Getenv("RADIO_ROOMS_" + strings.ToUpper(strings.ReplaceAll(desk, "-", "_"))))
}

// Seats is one desk's rooms as saved: room names it reads and posts in.
type Seats struct {
	Read []string `json:"read"`
	Post []string `json:"post"`
}

// HousePlan is what the Rooms page saves.
type HousePlan struct {
	Rooms []Room           `json:"rooms"`
	Seats map[string]Seats `json:"seats"`
}

// House holds the rooms and seats. It's saved in the settings table as JSON
// and kept in memory; every check reads it under a lock.
type House struct {
	db    *store.DB
	mu    sync.RWMutex
	rooms []Room
	seats map[string]Seats // only desks Wizard has changed; others sit by defaultSeat
}

const houseKey = "house"

// LoadHouse reads the saved house. A missing or broken plan means the
// built-in rooms with the default seats.
func LoadHouse(ctx context.Context, db *store.DB) (*House, error) {
	h := &House{db: db}
	h.rooms = append([]Room(nil), BuiltinRooms...)
	h.seats = map[string]Seats{}
	if db == nil {
		return h, nil
	}
	raw := db.Setting(ctx, houseKey)
	if raw == "" {
		return h, nil
	}
	var p HousePlan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return h, fmt.Errorf("the saved rooms can't be read (%v); using the built-in rooms", err)
	}
	p, err := cleanPlan(p)
	if err != nil {
		return h, fmt.Errorf("the saved rooms are wrong (%v); using the built-in rooms", err)
	}
	h.rooms, h.seats = p.Rooms, p.Seats
	return h, nil
}

// Plan is the house as the Rooms page shows it: every room (archived too)
// and every desk's seats as they apply now.
func (h *House) Plan() HousePlan {
	h.mu.RLock()
	defer h.mu.RUnlock()
	p := HousePlan{Rooms: filled(h.rooms), Seats: map[string]Seats{}}
	for _, d := range Desks {
		a, _ := h.accessLocked(d)
		p.Seats[d] = seatsOf(a, h.rooms)
	}
	return p
}

func seatsOf(a Access, rooms []Room) Seats {
	s := Seats{Read: []string{}, Post: []string{}}
	for _, r := range rooms {
		if a.Read[r.Name] {
			s.Read = append(s.Read, r.Name)
		}
		if a.Post[r.Name] {
			s.Post = append(s.Post, r.Name)
		}
	}
	return s
}

func (h *House) savedSeats() map[string]Seats {
	h.mu.RLock()
	defer h.mu.RUnlock()
	m := map[string]Seats{}
	for k, v := range h.seats {
		m[k] = v
	}
	return m
}

// EnvLocked lists the desks whose seats come from RADIO_ROOMS_<DESK>; the
// page can't change those.
func EnvLocked() map[string]bool {
	m := map[string]bool{}
	for _, d := range Desks {
		if envAccess(d) != "" {
			m[d] = true
		}
	}
	return m
}

var roomName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

func oneLine(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	return s, !strings.ContainsAny(s, "\r\n") && utf8.RuneCountInString(s) <= max
}

// cleanPlan checks a plan and fixes what's fixed: the built-in rooms are
// always there with their names, audience and scrubbing; a family room is
// always scrubbed; FAITH sits only in family rooms.
func cleanPlan(p HousePlan) (HousePlan, error) {
	out := HousePlan{Seats: map[string]Seats{}}
	seen := map[string]bool{}
	byName := map[string]Room{}
	for _, b := range BuiltinRooms {
		byName[b.Name] = b
	}
	for _, r := range p.Rooms {
		r.Name = strings.TrimSpace(strings.ToLower(r.Name))
		if !roomName.MatchString(r.Name) {
			return out, fmt.Errorf("room name %q: use 2 to 24 lowercase letters, digits or dashes, starting with a letter", r.Name)
		}
		if seen[r.Name] {
			return out, fmt.Errorf("two rooms are called %q", r.Name)
		}
		seen[r.Name] = true
		var ok bool
		if r.Title, ok = oneLine(r.Title, 40); !ok || r.Title == "" {
			return out, fmt.Errorf("%s: the title must be one line of 1 to 40 characters", r.Name)
		}
		if r.About, ok = oneLine(r.About, 120); !ok {
			return out, fmt.Errorf("%s: the note must be one line of 120 characters or less", r.Name)
		}
		if r.Icon, ok = oneLine(r.Icon, 4); !ok {
			return out, fmt.Errorf("%s: the icon is one emoji", r.Name)
		}
		if b, isBuiltin := byName[r.Name]; isBuiltin {
			// Unchanged built-in words keep the {owner} slot, so a new name shows everywhere.
			if r.Title == fill(b.Title) {
				r.Title = b.Title
			}
			if r.About == fill(b.About) {
				r.About = b.About
			}
			r.Builtin, r.Rank, r.Scrub, r.Archived = true, b.Rank, b.Scrub, false
		} else {
			r.Builtin = false
			if r.Rank < ForWizard || r.Rank > ForFamily {
				return out, fmt.Errorf("%s: who the room is for must be the leader only (1), the assistants (2) or the family (3)", r.Name)
			}
			if r.Rank == ForFamily {
				r.Scrub = true
			}
		}
		out.Rooms = append(out.Rooms, r)
	}
	for _, b := range BuiltinRooms {
		if !seen[b.Name] {
			out.Rooms = append(out.Rooms, b)
		}
	}
	if len(out.Rooms) > MaxRooms {
		return out, fmt.Errorf("the house has room for %d rooms", MaxRooms)
	}
	live := map[string]Room{}
	for _, r := range out.Rooms {
		if !r.Archived {
			live[r.Name] = r
		}
	}
	for desk, s := range p.Seats {
		if !isDesk(desk) {
			return out, fmt.Errorf("%q isn't a desk that can have a seat", desk)
		}
		if postOnly[desk] && len(s.Read) > 0 {
			return out, fmt.Errorf("%s only posts news; it never reads a room", Title(desk))
		}
		clean := Seats{Read: []string{}, Post: []string{}}
		for _, list := range []struct {
			in  []string
			out *[]string
		}{{s.Read, &clean.Read}, {s.Post, &clean.Post}} {
			dup := map[string]bool{}
			for _, n := range list.in {
				r, ok := live[n]
				if !ok {
					if seen[n] {
						continue // archived: the seat goes with it
					}
					return out, fmt.Errorf("%s: no room called %q", Title(desk), n)
				}
				if desk == "faith" && r.Rank != ForFamily {
					return out, fmt.Errorf("FAITH only sits in family rooms: what she reads can reach the family, and the %s isn't one", r.Title)
				}
				if !dup[n] {
					dup[n] = true
					*list.out = append(*list.out, n)
				}
			}
		}
		out.Seats[desk] = clean
	}
	return out, nil
}

// Save checks and stores a new plan, then uses it straight away.
func (h *House) Save(ctx context.Context, p HousePlan) (HousePlan, error) {
	clean, err := cleanPlan(p)
	if err != nil {
		return HousePlan{}, bad(400, "%v", err)
	}
	b, _ := json.Marshal(clean)
	if h.db != nil {
		if err := h.db.SetSetting(ctx, houseKey, string(b)); err != nil {
			return HousePlan{}, err
		}
	}
	h.mu.Lock()
	h.rooms, h.seats = clean.Rooms, clean.Seats
	h.mu.Unlock()
	return h.Plan(), nil
}

// List is the open rooms in the order Wizard put them.
func (h *House) List() []Room {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []Room
	for _, r := range filled(h.rooms) {
		if !r.Archived {
			out = append(out, r)
		}
	}
	return out
}

func filled(rooms []Room) []Room {
	out := make([]Room, len(rooms))
	for i, r := range rooms {
		r.Title, r.About = fill(r.Title), fill(r.About)
		out[i] = r
	}
	return out
}

// Room finds an open room.
func (h *House) Room(name string) (Room, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.roomLocked(name)
}

func (h *House) roomLocked(name string) (Room, bool) {
	for _, r := range h.rooms {
		if r.Name == name && !r.Archived {
			r.Title, r.About = fill(r.Title), fill(r.About)
			return r, true
		}
	}
	return Room{}, false
}

// RoomTitle is a room's title, or its name when it's gone.
func (h *House) RoomTitle(name string) string {
	if r, ok := h.Room(name); ok {
		return r.Title
	}
	return name
}

// CanFlow says whether a post may be passed on from one room to another:
// only to the same or a smaller audience. Server room to office is fine;
// server room to kitchen is not.
func (h *House) CanFlow(from, to string) bool {
	a, ok1 := h.Room(from)
	b, ok2 := h.Room(to)
	return ok1 && ok2 && b.Rank <= a.Rank
}

// Access gives a desk's rooms: Wizard and Radio Tower sit everywhere; then
// the env override; then what Wizard saved; then the default; else nothing.
func (h *House) Access(desk string) (Access, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.accessLocked(desk)
}

func (h *House) accessLocked(desk string) (Access, error) {
	a, err := h.seatLocked(desk)
	if err == nil && postOnly[desk] {
		a.Read = map[string]bool{}
	}
	return a, err
}

func (h *House) seatLocked(desk string) (Access, error) {
	if desk == Wizard || desk == Self {
		a := noAccess()
		for _, r := range h.rooms {
			if !r.Archived {
				a.Read[r.Name], a.Post[r.Name] = true, true
			}
		}
		return a, nil
	}
	open := func(n string) bool { _, ok := h.roomLocked(n); return ok }
	if v := envAccess(desk); v != "" {
		return ParseAccess(v, open)
	}
	if s, ok := h.seats[desk]; ok {
		a := noAccess()
		for _, n := range s.Read {
			if open(n) {
				a.Read[n] = true
			}
		}
		for _, n := range s.Post {
			if open(n) {
				a.Post[n] = true
			}
		}
		return a, nil
	}
	a := noAccess()
	for _, r := range h.rooms {
		if r.Archived {
			continue
		}
		rd, po := defaultSeat(desk, r)
		a.Read[r.Name], a.Post[r.Name] = rd, po
	}
	return a, nil
}

// ReadRooms lists the rooms a desk may read, in house order.
func (h *House) ReadRooms(a Access) []string {
	var out []string
	for _, r := range h.List() {
		if a.Read[r.Name] {
			out = append(out, r.Name)
		}
	}
	return out
}

// PostRooms lists the rooms a desk may post in, in house order.
func (h *House) PostRooms(a Access) []string {
	var out []string
	for _, r := range h.List() {
		if a.Post[r.Name] {
			out = append(out, r.Name)
		}
	}
	return out
}

// roomWords is "the Kitchen or the Basement" for notes, in house order.
func (h *House) roomWords(names []string) string {
	var t []string
	for _, n := range names {
		t = append(t, "the "+h.RoomTitle(n))
	}
	switch len(t) {
	case 0:
		return "no room"
	case 1:
		return t[0]
	}
	return strings.Join(t[:len(t)-1], ", ") + " or " + t[len(t)-1]
}
