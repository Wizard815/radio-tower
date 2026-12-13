package tower

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wizard815/radiotower/internal/gateway"
	"github.com/wizard815/radiotower/internal/store"
)

// ---- T.I.T.A.N's hook ----

// TitanEvent is the body T.I.T.A.N's notify hook sends (names of people never go in it).
type TitanEvent struct {
	Kind    string `json:"kind"` // needs_owner, self_fix, back_up, needs_look
	Service string `json:"service"`
	Name    string `json:"name"`
	Detail  string `json:"detail"`
	Why     string `json:"why"`
	At      int64  `json:"at"`
}

// TitanHook takes T.I.T.A.N's signed hook: HMAC-SHA256 of "<ts>.<body>" in
// X-Webhook-Signature-V2, the same signature Hermes checks. The full event
// goes to the server room; a plain line goes to the kitchen for outages
// and recoveries, which the kitchen scrub cleans again.
func (t *Tower) TitanHook(w http.ResponseWriter, r *http.Request) {
	if t.Cfg.TitanHookSecret == "" {
		http.Error(w, "the T.I.T.A.N hook is off (RADIO_TITAN_HOOK_SECRET)", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, "can't read the body", http.StatusBadRequest)
		return
	}
	ts := r.Header.Get("X-Webhook-Timestamp")
	n, _ := strconv.ParseInt(ts, 10, 64)
	if n == 0 || time.Since(time.Unix(n, 0)).Abs() > 5*time.Minute {
		http.Error(w, "the timestamp is missing or too old", http.StatusUnauthorized)
		return
	}
	m := hmac.New(sha256.New, []byte(t.Cfg.TitanHookSecret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	want := hex.EncodeToString(m.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(r.Header.Get("X-Webhook-Signature-V2"))) {
		http.Error(w, "the signature doesn't match", http.StatusUnauthorized)
		return
	}
	var e TitanEvent
	if json.Unmarshal(body, &e) != nil || e.Kind == "" {
		http.Error(w, "that isn't a T.I.T.A.N event", http.StatusBadRequest)
		return
	}
	if err := t.TitanEvent(r.Context(), e); err != nil {
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TitanEvent posts one T.I.T.A.N event.
func (t *Tower) TitanEvent(ctx context.Context, e TitanEvent) error {
	name := e.Name
	if name == "" {
		name = e.Service
	}
	var server, kitchen string
	switch e.Kind {
	case "needs_owner":
		server = fmt.Sprintf("%s needs %s. %s", name, Owner(), e.Why)
		kitchen = fmt.Sprintf("%s is down. %s has been told.", name, Owner())
	case "self_fix":
		server = fmt.Sprintf("Fixed %s myself. %s", name, e.Why)
		kitchen = fmt.Sprintf("%s had a hiccup and is back.", name)
	case "back_up":
		server = fmt.Sprintf("%s is back up. %s", name, e.Why)
		kitchen = fmt.Sprintf("%s is back.", name)
	default:
		server = fmt.Sprintf("%s: %s %s", name, strings.ReplaceAll(e.Kind, "_", " "), e.Why)
	}
	if d := strings.TrimSpace(e.Detail); d != "" {
		server += " (" + clip(d, 400) + ")"
	}
	if _, err := t.Post(ctx, "titan", In{Room: Server, Kind: KindNews, Text: strings.TrimSpace(server), Ref: "titan:" + e.Service}); err != nil {
		return err
	}
	if kitchen != "" {
		t.say(ctx, "titan", In{Room: Kitchen, Kind: KindNews, Text: kitchen, Ref: "titan:" + e.Service})
	}
	return nil
}

// ---- A.U.T.O: poll its open problems ----

// WatchAuto asks A.U.T.O's gateway for open problems every few minutes and
// posts the lines that are new since the last look. A.U.T.O only pushes to
// Overseer, so Radio Tower comes to it (through its gateway, read only).
func (t *Tower) WatchAuto(ctx context.Context) {
	c := t.Cfg.Auto
	if !c.On() {
		return
	}
	every := t.Cfg.AutoEvery
	if every <= 0 {
		every = 5 * time.Minute
	}
	for {
		t.AutoOnce(ctx, c)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// AutoOnce is one look at A.U.T.O's problems.
func (t *Tower) AutoOnce(ctx context.Context, c *gateway.Client) {
	text, _, err := t.run(ctx, c, gateway.Request{Op: "problems", Note: "Radio Tower's regular look"})
	if err != nil {
		t.Cfg.Log.Info("auto watch", "err", err)
		return
	}
	var seen []string
	_ = json.Unmarshal([]byte(t.DB.Setting(ctx, "auto_seen")), &seen)
	old := map[string]bool{}
	for _, s := range seen {
		old[s] = true
	}
	var now, fresh []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "-*• "))
		if line == "" || strings.HasSuffix(line, ":") || strings.HasPrefix(strings.ToLower(line), "no open problems") {
			continue
		}
		now = append(now, line)
		if !old[line] {
			fresh = append(fresh, line)
		}
	}
	b, _ := json.Marshal(now)
	t.DB.SetSetting(ctx, "auto_seen", string(b))
	if len(fresh) == 0 {
		return
	}
	if len(fresh) > 8 {
		fresh = append(fresh[:8], fmt.Sprintf("and %d more", len(fresh)-8))
	}
	t.say(ctx, "auto", In{Room: Server, Kind: KindNews, Text: "New on my list:\n- " + strings.Join(fresh, "\n- ")})
}

// ---- Mattermost: Wizard's replies come back ----

// WatchMattermost reads Wizard's own posts in the radio channels and posts
// them into the room, as Wizard. Every other user is ignored.
func (t *Tower) WatchMattermost(ctx context.Context, every time.Duration) {
	m := t.Cfg.Mattermost
	if !m.On() || m.OwnerID == "" {
		return
	}
	if every <= 0 {
		every = 10 * time.Second
	}
	after := map[string]int64{}
	for room := range m.Channels {
		after[room] = time.Now().UnixMilli()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
		for room, ch := range m.Channels {
			posts, last, err := m.Since(ctx, ch, after[room])
			if err != nil {
				continue
			}
			after[room] = last
			for _, p := range posts {
				t.say(ctx, Wizard, In{Room: room, Text: p.Message, Ref: "mm:" + p.ID})
			}
		}
	}
}

// ---- the morning stand-up ----

// WatchStandup writes the stand-up into Wizard's office once a day.
func (t *Tower) WatchStandup(ctx context.Context) {
	if t.Cfg.StandupAt == "" {
		return
	}
	for {
		next := nextAt(time.Now().In(t.Cfg.Location), t.Cfg.StandupAt)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
		t.Standup(ctx, next.Add(-24*time.Hour))
	}
}

func nextAt(now time.Time, hhmm string) time.Time {
	h, m := 8, 0
	if a, b, ok := strings.Cut(hhmm, ":"); ok {
		h, _ = strconv.Atoi(a)
		m, _ = strconv.Atoi(b)
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !at.After(now) {
		at = at.Add(24 * time.Hour)
	}
	return at
}

// Standup sums up the day since a time. With model calls on, the house
// manager writes it in a few lines; off, it is a plain count and list.
func (t *Tower) Standup(ctx context.Context, since time.Time) (store.Post, error) {
	posts, err := t.DB.List(ctx, store.Query{Since: since.Unix(), Limit: 500})
	if err != nil {
		return store.Post{}, err
	}
	var lines []string
	count := map[string]int{}
	for _, p := range posts {
		if p.Kind == KindStandup {
			continue
		}
		count[p.Room]++
		if p.Kind == KindNews || p.Kind == KindHandoff {
			lines = append(lines, fmt.Sprintf("%s, %s: %s", t.House.RoomTitle(p.Room), Title(p.Desk), clip(p.Text, 240)))
		}
	}
	held, _ := t.DB.List(ctx, store.Query{OnlyHeld: true})
	var parts []string
	for _, r := range t.House.List() {
		if count[r.Name] > 0 || r.Builtin && r.Name != Basement {
			parts = append(parts, fmt.Sprintf("%d in the %s", count[r.Name], r.Title))
		}
	}
	plain := "Since yesterday: " + strings.Join(parts, ", ") + "."
	if len(held) > 0 {
		plain += fmt.Sprintf(" %d held post(s) wait for you.", len(held))
	}
	if len(lines) == 0 {
		plain += " A quiet day."
	} else {
		if len(lines) > 15 {
			lines = append(lines[len(lines)-15:], "(older ones are on the page)")
		}
		plain += "\n- " + strings.Join(lines, "\n- ")
	}
	text := plain
	if t.ModelsOn(ctx) && len(lines) > 0 {
		sys := fmt.Sprintf("You are Radio Tower, the house manager of a family homelab. Write %[1]s's morning stand-up in at most 6 short lines: what broke, what got fixed, what the family needs, what waits for %[1]s. Plain words, no greetings. Only use what is in the notes.", Owner())
		if s, err := t.Cfg.Argos.Chat(ctx, sys, plain); err == nil && s != "" {
			text = s
		}
	}
	p, err := t.Post(ctx, Self, In{Room: Office, Kind: KindStandup, Text: text})
	if err == nil && t.Cfg.Wiki.On() {
		when := time.Unix(p.Created, 0).In(t.Cfg.Location)
		t.goBG(func(ctx context.Context) {
			// A source in Wizard's own raw/sources/ (never the household's):
			// the stand-up has server-room news in it.
			_, err := t.Cfg.Wiki.Call(ctx, "memory_add_source", map[string]any{
				"title": "Radio Tower stand-up " + when.Format("1504"), "date": when.Format("2006-01-02"), "content": p.Text})
			if err != nil {
				t.Cfg.Log.Warn("wiki: stand-up not saved", "err", err)
			}
		})
	}
	return p, err
}

// toHouseholdDaily logs an assistant's news from a family room in the
// household's daily note, when Wizard turned that on. Family rooms are
// scrubbed, held posts never go, and Wizard's own words stay out.
func (t *Tower) toHouseholdDaily(p store.Post) {
	if !t.Cfg.WikiHousehold || !t.Cfg.Wiki.On() || p.Held || p.Desk == Wizard || (p.Kind != KindNews && p.Kind != KindHandoff) {
		return
	}
	r, ok := t.House.Room(p.Room)
	if !ok || r.Rank != ForFamily || !r.Scrub {
		return
	}
	line := Title(p.Desk) + ": " + strings.Join(strings.Fields(p.Text), " ")
	t.goBG(func(ctx context.Context) {
		_, err := t.Cfg.Wiki.Call(ctx, "memory_log", map[string]any{"person": "household", "section": "decisions", "source": "radio-tower", "text": clip(line, 300)})
		if err != nil {
			t.Cfg.Log.Warn("wiki: kitchen line not logged", "err", err)
		}
	})
}
