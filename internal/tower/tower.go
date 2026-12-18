// Package tower is Radio Tower: the house the assistants work in. Desks
// (FAITH, T.I.T.A.N, A.U.T.O, Overseer, Hermes, Wizard) post into rooms,
// ask each other things with @mentions and hand work over. Talk is never a
// command: a fix ask becomes a proposal in the app that owns the fix, and
// it still waits for a person's Yes there.
package tower

import (
	"context"
	"errors"
	"fmt"
	"github.com/wizard815/radiotower/internal/auth"
	"github.com/wizard815/radiotower/internal/tags"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/wizard815/radiotower/internal/gateway"
	"github.com/wizard815/radiotower/internal/store"
)

// Kinds of post.
const (
	KindNews    = "news"
	KindAsk     = "ask"
	KindAnswer  = "answer"
	KindHandoff = "handoff"
	KindNote    = "note"
	KindStandup = "standup"
)

var kinds = map[string]bool{KindNews: true, KindAsk: true, KindAnswer: true, KindHandoff: true, KindNote: true, KindStandup: true}

// Config is everything Radio Tower is told at startup.
type Config struct {
	Name       string            // shown on the page
	OwnerName  string            // the leader's name (RADIO_OWNER_NAME); the page can change it
	DeskKeys   map[string]string // sha256 hex of a key -> desk
	ScrubTerms string            // extra exact words the kitchen never shows
	HoldOver   float64           // a kitchen post more masked than this waits for Wizard (default 0.6)
	PerHour    int               // posts per desk per hour (default 30)
	ThreadMax  int               // assistant replies in one thread before it stops (default 6)
	MaxText    int               // longest post in characters (default 4000)

	FaithFromDesks bool // let other assistants' @faith asks reach FAITH (default off: only Wizard's)

	Titan    *gateway.Client // T.I.T.A.N's run gateway (read)
	Auto     *gateway.Client // A.U.T.O's run gateway (read,run)
	Overseer *gateway.Client // Overseer's run gateway
	Faith    *MCPClient      // FAITH's /mcp with a household token

	// The wiki's /family-mcp with Wizard's own member token: each stand-up
	// becomes a source in his private folder. WikiHousehold also logs family
	// room news in the household's daily note (household/ is tracked in the
	// vault's public git repo, so it is off unless Wizard turns it on).
	// Help is C.E.N.T.E.R, read-only built-in help (@center, the Help view, radio_help_*).
	Help *Help

	Wiki          *MCPClient
	WikiHousehold bool
	// StandupTokens: sha256 hex of read tokens for GET /v1/standups (the Orb).
	StandupTokens map[string]bool

	Argos      *Argos // the house manager's model (optional)
	ModelsOff  bool   // RADIO_MODEL_CALLS=off: forced off
	Mattermost *Mattermost
	Ingest     *Ingest // Overseer /api/ingest (optional)

	TitanHookSecret string // HMAC secret T.I.T.A.N signs its hook with
	// Authentik header sign-in: behind the gated reverse proxy, Wizard's
	// Authentik login opens the page without the Radio Tower password.
	// Off unless RADIO_AUTHENTIK_GATE_SECRET is set.
	Authentik auth.Authentik
	Owner     string // the account an Authentik sign-in becomes (RADIO_OWNER)
	AutoEvery time.Duration
	StandupAt string // "08:00", local time; "" = no stand-up
	Location  *time.Location
	// Tags: the apps and places [[plex]] and #kitchen point at
	// (RADIO_TAG_APPS, RADIO_TAG_PLACES, on top of tags.HouseApps).
	Tags tags.Vocab
	Log  *slog.Logger
}

type Tower struct {
	Cfg   Config
	DB    *store.DB
	scrub *Scrubber
	House *House

	mu      sync.Mutex
	waiters []chan struct{} // woken on every new post (SSE, long polls)
	wg      sync.WaitGroup
}

func New(cfg Config, db *store.DB) *Tower {
	if cfg.HoldOver <= 0 {
		cfg.HoldOver = 0.6
	}
	if cfg.PerHour <= 0 {
		cfg.PerHour = 30
	}
	if cfg.ThreadMax <= 0 {
		cfg.ThreadMax = 6
	}
	if cfg.MaxText <= 0 {
		cfg.MaxText = 4000
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Name == "" {
		cfg.Name = "Radio Tower"
	}
	name := cfg.OwnerName
	if db != nil {
		if s := db.Setting(context.Background(), "owner_name"); s != "" {
			name = s
		}
	}
	setOwner(name)
	h, err := LoadHouse(context.Background(), db)
	if err != nil {
		cfg.Log.Error("rooms", "err", err)
	}
	return &Tower{Cfg: cfg, DB: db, scrub: NewScrubber(cfg.ScrubTerms), House: h}
}

// Wait waits for background work (answers, mirrors) to finish. Tests use it.
func (t *Tower) Wait() { t.wg.Wait() }

func (t *Tower) goBG(f func(ctx context.Context)) {
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		f(ctx)
	}()
}

// Problem is an error a caller can show as it is.
type Problem struct {
	Status int
	Msg    string
}

func (p *Problem) Error() string { return p.Msg }

func bad(status int, format string, a ...any) error {
	return &Problem{Status: status, Msg: fmt.Sprintf(format, a...)}
}

// In is a new post.
type In struct {
	Room   string `json:"room"`
	Text   string `json:"text"`
	Kind   string `json:"kind,omitempty"`
	Thread int64  `json:"thread,omitempty"` // reply in this thread
	Ref    string `json:"ref,omitempty"`
}

// Post checks and saves a desk's post. The rules here are the walls:
// rooms, kinds, length, brakes, scrubbing. Then it mirrors the post and
// routes any @mentions.
func (t *Tower) Post(ctx context.Context, desk string, in In) (store.Post, error) {
	p, err := t.check(ctx, desk, in)
	if err != nil {
		return p, err
	}
	p, err = t.DB.Add(ctx, p)
	if err != nil {
		return p, err
	}
	t.after(p)
	return p, nil
}

func (t *Tower) check(ctx context.Context, desk string, in In) (store.Post, error) {
	var p store.Post
	acc, err := t.House.Access(desk)
	if err != nil {
		return p, bad(500, "%s's rooms are set wrong: %v", desk, err)
	}
	room, ok := t.House.Room(in.Room)
	if !ok {
		var names []string
		for _, r := range t.House.List() {
			names = append(names, r.Name)
		}
		return p, bad(400, "no room called %q; rooms are %s", in.Room, strings.Join(names, ", "))
	}
	if !acc.CanPost(room.Name) {
		return p, bad(403, "%s doesn't post in the %s", Title(desk), strings.ToLower(room.Title))
	}
	kind := in.Kind
	if kind == "" {
		kind = KindNews
		if mentionRe.MatchString(in.Text) {
			kind = KindAsk
		}
	}
	if !kinds[kind] {
		return p, bad(400, "kind is news, ask, answer, handoff or note")
	}
	if kind == KindStandup && desk != Self {
		return p, bad(403, "only Radio Tower writes the stand-up")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return p, bad(400, "say something")
	}
	if n := len([]rune(text)); n > t.Cfg.MaxText {
		return p, bad(400, "that's %d characters; posts are at most %d", n, t.Cfg.MaxText)
	}
	thread := int64(0)
	if in.Thread > 0 {
		root, err := t.DB.Get(ctx, in.Thread)
		if err != nil || root.Held {
			return p, bad(404, "no post %d", in.Thread)
		}
		if root.Room != room.Name {
			return p, bad(400, "post %d is in the %s; reply there", root.ID, root.Room)
		}
		thread = root.ID
		if root.Thread > 0 {
			thread = root.Thread
		}
	}
	if desk != Wizard {
		if n := t.DB.CountBy(ctx, desk, time.Now().Add(-time.Hour).Unix()); n >= t.Cfg.PerHour {
			return p, bad(429, "%s has posted %d times this hour; that's the limit", Title(desk), n)
		}
		if thread > 0 && t.DB.DeskReplies(ctx, thread) >= t.Cfg.ThreadMax {
			return p, bad(429, "that thread has %d replies from assistants; it waits for %s now", t.Cfg.ThreadMax, Owner())
		}
	}
	text = Secrets(text)
	p = store.Post{Room: room.Name, Thread: thread, Desk: desk, Kind: kind, Text: text, Ref: strings.TrimSpace(in.Ref)}
	if room.Scrub {
		clean, frac := t.scrub.Text(text)
		p.Text = clean
		if frac > t.Cfg.HoldOver && desk != Wizard {
			p.Held = true
			p.HoldWhy = fmt.Sprintf("%.0f%% of it was hosts, addresses, paths or secrets", frac*100)
		}
	}
	if len(p.Ref) > 200 {
		p.Ref = p.Ref[:200]
	}
	return p, nil
}

// after runs once a post is out (not held): wake listeners, mirror it,
// send it to Overseer, and route @mentions.
func (t *Tower) after(p store.Post) {
	if p.Held {
		t.wake()
		return
	}
	t.wake()
	if t.Cfg.Mattermost.On() && !strings.HasPrefix(p.Ref, "mm:") { // Wizard's own Mattermost words are there already
		t.goBG(func(ctx context.Context) { t.Cfg.Mattermost.Send(ctx, p) })
	}
	if t.Cfg.Ingest.On() {
		t.goBG(func(ctx context.Context) { t.Cfg.Ingest.Send(ctx, p) })
	}
	t.toHouseholdDaily(p)
	if p.Kind == KindAnswer || p.Kind == KindStandup || p.Desk == Self {
		return // answers are data, never asks: this is what stops loops
	}
	for _, m := range Mentions(p.Text) {
		if m == p.Desk {
			continue
		}
		m := m
		t.goBG(func(ctx context.Context) { t.answer(ctx, p, m) })
	}
}

// Release lets a held post out, as Wizard.
func (t *Tower) Release(ctx context.Context, id int64) (store.Post, error) {
	if err := t.DB.Release(ctx, id); err != nil {
		return store.Post{}, err
	}
	p, err := t.DB.Get(ctx, id)
	if err == nil {
		t.after(p)
	}
	return p, err
}

// Forward passes a post on to another room, as Wizard: only to the same or
// a smaller audience (CanFlow), and scrubbed again on the way.
func (t *Tower) Forward(ctx context.Context, id int64, to string) (store.Post, error) {
	src, err := t.DB.Get(ctx, id)
	if err != nil || src.Held {
		return store.Post{}, bad(404, "no post %d", id)
	}
	if !t.House.CanFlow(src.Room, to) {
		return store.Post{}, bad(403, "news from the %s can't go to the %s: it only flows to a smaller audience", src.Room, to)
	}
	return t.Post(ctx, Wizard, In{Room: to, Kind: KindHandoff, Text: fmt.Sprintf("From the %s, %s said: %s", src.Room, Title(src.Desk), src.Text), Ref: fmt.Sprintf("post:%d", src.ID)})
}

// Listen returns a channel closed at the next post.
func (t *Tower) Listen() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := make(chan struct{})
	t.waiters = append(t.waiters, c)
	return c
}

func (t *Tower) wake() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.waiters {
		close(c)
	}
	t.waiters = nil
}

// ModelsOn says whether the house manager may call a model now.
func (t *Tower) ModelsOn(ctx context.Context) bool {
	if t.Cfg.ModelsOff || t.Cfg.Argos == nil || !t.Cfg.Argos.On() {
		return false
	}
	return t.DB.Setting(ctx, "model_calls") != "off"
}

// SetOwner changes the leader's name everywhere and keeps it.
func (t *Tower) SetOwner(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 32 || strings.ContainsAny(name, "\r\n{}") {
		return bad(400, "the name must be one line of 1 to 32 characters")
	}
	if err := t.DB.SetSetting(ctx, "owner_name", name); err != nil {
		return err
	}
	setOwner(name)
	return nil
}

// SetModels saves the page's Model calls switch.
func (t *Tower) SetModels(ctx context.Context, on bool) error {
	if on && t.Cfg.ModelsOff {
		return bad(409, "model calls are forced off by RADIO_MODEL_CALLS=off")
	}
	v := "on"
	if !on {
		v = "off"
	}
	return t.DB.SetSetting(ctx, "model_calls", v)
}

var mentionRe = regexp.MustCompile(`(?i)(?:^|[^\w@])@(faith|titan|auto|overseer|center)\b`)

// Mentions lists the desks a text calls, once each, in order.
func Mentions(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mentionRe.FindAllStringSubmatch(text, -1) {
		d := strings.ToLower(m[1])
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// say posts as a desk from inside Radio Tower (answers, notes). Errors are
// logged: a brake that stops an answer is working as meant.
func (t *Tower) say(ctx context.Context, desk string, in In) {
	if _, err := t.Post(ctx, desk, in); err != nil {
		var pr *Problem
		if errors.As(err, &pr) && pr.Status == 429 {
			t.Cfg.Log.Info("brake", "desk", desk, "why", pr.Msg)
			return
		}
		t.Cfg.Log.Warn("post", "desk", desk, "err", err)
	}
}

// Tagged fills in each post's tags. Times are read against the post's own
// time, so "tomorrow" means the day after it was written.
func (t *Tower) Tagged(ps []store.Post) []store.Post {
	if ps == nil {
		ps = []store.Post{} // JSON [] not null: the page reads .length (state.held, empty rooms)
	}
	for i := range ps {
		ps[i].Tags = tags.Find(ps[i].Text, t.Cfg.Tags, time.Unix(ps[i].Created, 0), t.Cfg.Location)
	}
	return ps
}

// TagFilter keeps the posts with a tag: "plex", "[[Plex]]", "#kitchen" or
// "dinner" (an event). "" keeps them all.
func TagFilter(ps []store.Post, want string) []store.Post {
	want = strings.TrimSpace(want)
	want = strings.TrimSuffix(strings.TrimPrefix(want, "[["), "]]")
	want = strings.Trim(strings.TrimLeft(want, "#@"), `"'`)
	if want == "" {
		return ps
	}
	out := []store.Post{}
	for _, p := range ps {
		for _, k := range []string{tags.App, tags.Link, tags.Place, tags.Topic, tags.Event, tags.Mention} {
			if tags.Has(p.Tags, k, want) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// Keyed says whether a desk has a key, so it can post.
func (c Config) Keyed(desk string) bool {
	for _, d := range c.DeskKeys {
		if d == desk {
			return true
		}
	}
	return false
}
