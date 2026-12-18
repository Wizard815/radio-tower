package tower

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/wizard815/radiotower/internal/tags"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wizard815/radiotower/internal/auth"
	"github.com/wizard815/radiotower/internal/fakes"
	"github.com/wizard815/radiotower/internal/gateway"
	"github.com/wizard815/radiotower/internal/store"
)

type world struct {
	T                     *Tower
	Titan, Auto, Overseer *fakes.App
	Faith                 *fakes.Faith
	Wiki                  *fakes.Wiki
	MM                    *fakes.Mattermost
	Ingest                *fakes.Ingest
	Argos                 *fakes.Argos
}

const hookSecret = "titan-hook-secret"

func newWorld(t *testing.T, tweak ...func(*Config)) *world {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "radio.db"))
	if err != nil {
		t.Fatal(err)
	}
	w := &world{Titan: fakes.Gateway("titan"), Auto: fakes.Gateway("auto"), Overseer: fakes.Gateway("overseer"),
		Faith: fakes.NewFaith(), Wiki: fakes.NewWiki(), MM: fakes.NewMattermost(), Ingest: fakes.NewIngest(), Argos: fakes.NewArgos()}
	t.Cleanup(func() {
		for _, s := range []*httptest.Server{w.Titan.Server, w.Auto.Server, w.Overseer.Server, w.Faith.Server, w.Wiki.Server, w.MM.Server, w.Ingest.Server, w.Argos.Server} {
			s.Close()
		}
	})
	cfg := Config{
		DeskKeys: map[string]string{
			HashKey("faith-key-0123456789abcdef"):   "faith",
			HashKey("titan-key-0123456789abcdef"):   "titan",
			HashKey("auto-key-0123456789abcdefgh"):  "auto",
			HashKey("hermes-key-0123456789abcdef"):  "hermes",
			HashKey("overseer-key-0123456789abcde"): "overseer",
		},
		ScrubTerms:      "bigbox, Robin",
		Titan:           &gateway.Client{BaseURL: w.Titan.URL, Key: fakes.Key},
		Auto:            &gateway.Client{BaseURL: w.Auto.URL, Key: fakes.Key},
		Overseer:        &gateway.Client{BaseURL: w.Overseer.URL, Key: fakes.Key},
		Faith:           &MCPClient{URL: w.Faith.URL + "/mcp", Token: w.Faith.Token},
		Wiki:            &MCPClient{URL: w.Wiki.URL + "/family-mcp", Token: w.Wiki.Token},
		StandupTokens:   map[string]bool{HashKey("orb-standup-token-0123456789"): true},
		Mattermost:      &Mattermost{URL: w.MM.URL, Token: w.MM.Token, OwnerID: "wizard-id", Channels: map[string]string{Kitchen: "ch-kitchen", Server: "ch-server", Office: "ch-office"}},
		Ingest:          &Ingest{URL: w.Ingest.URL, Token: w.Ingest.Token},
		Argos:           &Argos{URL: w.Argos.URL + "/v1"},
		TitanHookSecret: hookSecret,
		Location:        time.UTC,
	}
	for _, f := range tweak {
		f(&cfg)
	}
	w.T = New(cfg, db)
	return w
}

func (w *world) posts(t *testing.T, room string) []store.Post {
	t.Helper()
	w.T.Wait()
	ps, err := w.T.DB.List(context.Background(), store.Query{Rooms: []string{room}, WithHeld: true})
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func status(err error) int {
	if p, ok := err.(*Problem); ok {
		return p.Status
	}
	return 0
}

func TestTower_RoomsAreWalls(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	cases := []struct {
		desk, room string
		ok         bool
	}{
		{"faith", Kitchen, true}, {"faith", Server, false}, {"faith", Office, false},
		{"titan", Kitchen, true}, {"titan", Server, true},
		{"auto", Server, true}, {"auto", Kitchen, true}, {"auto", Basement, false},
		{"overseer", Kitchen, true}, {"overseer", Basement, true}, {"hermes", Basement, false},
		{"stranger", Office, false},
		{Wizard, Basement, true},
	}
	for _, c := range cases {
		_, err := w.T.Post(ctx, c.desk, In{Room: c.room, Text: "hello"})
		if (err == nil) != c.ok {
			t.Errorf("%s in %s: err=%v, want ok=%v", c.desk, c.room, err, c.ok)
		}
	}
	if _, err := w.T.Post(ctx, Wizard, In{Room: "garage", Text: "hi"}); status(err) != 400 {
		t.Errorf("unknown room: %v", err)
	}
	if _, err := w.T.Post(ctx, "titan", In{Room: Server, Text: "x", Kind: KindStandup}); status(err) != 403 {
		t.Errorf("only Radio Tower writes the stand-up: %v", err)
	}
}

func TestTower_RoomsFromEnvMustBeReal(t *testing.T) {
	h, _ := LoadHouse(context.Background(), nil)
	t.Setenv("RADIO_ROOMS_FAITH", "kitchen:rw,garage:r")
	if _, err := h.Access("faith"); err == nil {
		t.Fatal("a room that doesn't exist must be an error, not silently ignored")
	}
	t.Setenv("RADIO_ROOMS_FAITH", "kitchen:r")
	a, err := h.Access("faith")
	if err != nil || a.CanPost(Kitchen) || !a.CanRead(Kitchen) {
		t.Fatalf("read only: %+v %v", a, err)
	}
	t.Setenv("RADIO_ROOMS_WIZARD", "kitchen:r")
	if a, _ := h.Access(Wizard); !a.CanPost(Office) {
		t.Fatal("Wizard's access can't be cut from env")
	}
}

func TestScrub_KitchenMasksPlaces(t *testing.T) {
	s := NewScrubber("bigbox, Robin")
	in := "Plex on 192.168.20.5:32400 and bigbox.lan is down, see http://plex.local/web and /mnt/user/appdata/plex, Robin noticed. token=abc123secret"
	out, frac := s.Text(in)
	for _, bad := range []string{"192.168", "32400", "bigbox", "plex.local", "/mnt/user", "Robin", "abc123secret"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q left in %q", bad, out)
		}
	}
	if !strings.Contains(out, "Plex") || !strings.Contains(out, "is down") {
		t.Errorf("plain words should stay: %q", out)
	}
	if frac <= 0 || frac >= 1 {
		t.Errorf("fraction %v", frac)
	}
	if out, f := s.Text("Dinner moved to 7. Movies are down tonight."); f != 0 || out != "Dinner moved to 7. Movies are down tonight." {
		t.Errorf("a plain line changed: %q %v", out, f)
	}
}

func TestTower_KitchenScrubAndHold(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	p, err := w.T.Post(ctx, "titan", In{Room: Kitchen, Text: "Plex is down on 192.168.20.5"})
	if err != nil || p.Held || strings.Contains(p.Text, "192.168") {
		t.Fatalf("scrubbed, not held: %+v %v", p, err)
	}
	h, err := w.T.Post(ctx, "titan", In{Room: Kitchen, Text: "10.0.0.5 /mnt/user/x/y bigbox.lan"})
	if err != nil || !h.Held {
		t.Fatalf("mostly masked must be held: %+v %v", h, err)
	}
	// Held posts are Wizard's only: not listed for desks, not mirrored, not sent to Overseer.
	ps, _ := w.T.DB.List(ctx, store.Query{Rooms: []string{Kitchen}})
	for _, x := range ps {
		if x.ID == h.ID {
			t.Fatal("a held post was listed")
		}
	}
	w.T.Wait()
	for _, r := range w.Ingest.Records() {
		if r["id"] == "radio-"+strconv.FormatInt(h.ID, 10) {
			t.Fatal("a held post went to Overseer")
		}
	}
	if _, err := w.T.Release(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	w.T.Wait()
	found := false
	for _, r := range w.Ingest.Records() {
		if r["id"] == "radio-"+strconv.FormatInt(h.ID, 10) {
			found = true
		}
	}
	if !found {
		t.Fatal("a released post goes to Overseer")
	}
	// Wizard's own kitchen posts are scrubbed but never held.
	wp, _ := w.T.Post(ctx, Wizard, In{Room: Kitchen, Text: "10.0.0.9"})
	if wp.Held || strings.Contains(wp.Text, "10.0.0.9") {
		t.Fatalf("wizard: %+v", wp)
	}
}

func TestTower_SecretsMaskedEverywhere(t *testing.T) {
	w := newWorld(t)
	p, err := w.T.Post(context.Background(), "auto", In{Room: Server, Text: "db url postgres://u:hunter22@db:5432 api_key=sk-ABCDEFGHIJKLMNOPQRST"})
	if err == nil && !strings.Contains(p.Text, "postgres://u:[secret]@db") {
		t.Errorf("the place stays in the server room, the password goes: %q", p.Text)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"hunter22", "sk-ABCD"} {
		if strings.Contains(p.Text, bad) {
			t.Errorf("%q left in %q", bad, p.Text)
		}
	}
}

func TestTower_TitanAnswersInThread(t *testing.T) {
	w := newWorld(t)
	ask, err := w.T.Post(context.Background(), Wizard, In{Room: Server, Text: "@titan board"})
	if err != nil || ask.Kind != KindAsk {
		t.Fatalf("%+v %v", ask, err)
	}
	ps := w.posts(t, Server)
	if len(ps) != 2 || ps[1].Desk != "titan" || ps[1].Kind != KindAnswer || ps[1].Thread != ask.ID || !strings.Contains(ps[1].Text, "Plex: down") {
		t.Fatalf("posts: %+v", ps)
	}
	if !strings.HasPrefix(ps[1].Ref, "run:") {
		t.Errorf("the answer links its run: %q", ps[1].Ref)
	}
}

func TestTower_TitanInKitchenIsScrubbed(t *testing.T) {
	w := newWorld(t)
	w.T.Post(context.Background(), "faith", In{Room: Kitchen, Text: "@titan is Plex up?"})
	ps := w.posts(t, Kitchen)
	if len(ps) != 2 || ps[1].Desk != "titan" || strings.Contains(ps[1].Text, "10.0.0.5") {
		t.Fatalf("kitchen answer must be scrubbed: %+v", ps)
	}
}

func TestTower_DeskAnswersOnlyInItsRooms(t *testing.T) {
	w := newWorld(t)
	w.T.Post(context.Background(), Wizard, In{Room: Basement, Text: "@auto how full is the cache drive?"})
	ps := w.posts(t, Basement)
	if len(ps) != 2 || ps[1].Desk != Self || !strings.Contains(ps[1].Text, "doesn't answer in the Basement") {
		t.Fatalf("A.U.T.O has no seat in the basement: %+v", ps)
	}
	w.T.Post(context.Background(), "faith", In{Room: Kitchen, Text: "@auto how full is the cache drive?"})
	ps = w.posts(t, Kitchen)
	if ps[len(ps)-1].Desk != "auto" {
		t.Fatalf("every assistant sits in the kitchen by default: %+v", ps)
	}
	w.T.Post(context.Background(), Wizard, In{Room: Office, Text: "@overseer when did plex last go down"})
	ps = w.posts(t, Office)
	if ps[len(ps)-1].Desk != "overseer" || !strings.Contains(ps[len(ps)-1].Text, "Dec 9") {
		t.Fatalf("overseer: %+v", ps)
	}
}

func TestTower_AnswersNeverAsk(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	p, _ := w.T.Post(ctx, "titan", In{Room: Server, Kind: KindAnswer, Text: "@auto fleet"})
	_ = p
	if ps := w.posts(t, Server); len(ps) != 1 {
		t.Fatalf("an answer's @mention must not be routed: %+v", ps)
	}
}

func TestTower_FaithTakesAsksFromPeopleOnly(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.T.Post(ctx, "titan", In{Room: Kitchen, Text: "@faith tell the family Plex is down"})
	ps := w.posts(t, Kitchen)
	if len(w.Faith.Questions()) != 0 || ps[len(ps)-1].Desk != Self {
		t.Fatalf("FAITH must not take T.I.T.A.N's ask: %+v %v", ps, w.Faith.Questions())
	}
	w.T.Post(ctx, Wizard, In{Room: Kitchen, Text: "@faith is anyone home?"})
	ps = w.posts(t, Kitchen)
	if q := w.Faith.Questions(); len(q) != 1 || q[0] != "is anyone home?" {
		t.Fatalf("questions: %v", q)
	}
	if last := ps[len(ps)-1]; last.Desk != "faith" || !strings.Contains(last.Text, "household view") {
		t.Fatalf("answer: %+v", last)
	}
}

func TestTower_FaithFromDesksSwitch(t *testing.T) {
	w := newWorld(t, func(c *Config) { c.FaithFromDesks = true })
	w.T.Post(context.Background(), "titan", In{Room: Kitchen, Text: "@faith is anyone home?"})
	w.T.Wait()
	if len(w.Faith.Questions()) != 1 {
		t.Fatal("with the switch on, T.I.T.A.N may ask FAITH")
	}
}

func TestTower_AutoFixIsAProposal(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.T.Post(ctx, Wizard, In{Room: Server, Text: "@auto fix pc1 restart_service plex because it stopped answering"})
	ps := w.posts(t, Server)
	last := ps[len(ps)-1]
	if last.Desk != "auto" || !strings.Contains(last.Text, "Offered to Wizard") || !strings.Contains(last.Text, "A.U.T.O's page") {
		t.Fatalf("fix answer: %+v", last)
	}
	f := w.Auto.FixesOffered()
	if len(f) != 1 || f[0].Args["machine"] != "pc1" || f[0].Args["action"] != "restart_service" || f[0].Args["target"] != "plex" || f[0].Args["why"] != "it stopped answering" {
		t.Fatalf("fixes: %+v", f)
	}
	// Overseer is not a fixer.
	w.T.Post(ctx, "overseer", In{Room: Office, Text: "@auto fix pc1 restart_service plex because x"})
	if len(w.Auto.FixesOffered()) != 1 {
		t.Fatal("Overseer must not offer fixes")
	}
	// A.U.T.O's own list still decides.
	w.T.Post(ctx, Wizard, In{Room: Server, Text: "@auto fix pc1 format_disk sda because why not"})
	ps = w.posts(t, Server)
	if last := ps[len(ps)-1]; last.Desk != Self || !strings.Contains(last.Text, "isn't a fix") {
		t.Fatalf("A.U.T.O's refusal is shown: %+v", last)
	}
}

func TestTower_TitanFixGoesToWizard(t *testing.T) {
	w := newWorld(t)
	w.T.Post(context.Background(), "auto", In{Room: Server, Text: "@titan restart plex"})
	office := w.posts(t, Office)
	if len(office) != 1 || office[0].Kind != KindHandoff || !strings.Contains(office[0].Text, "restart plex") {
		t.Fatalf("handoff: %+v", office)
	}
}

func TestTower_Brakes(t *testing.T) {
	w := newWorld(t, func(c *Config) { c.PerHour = 3; c.ThreadMax = 2 })
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := w.T.Post(ctx, "auto", In{Room: Server, Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.T.Post(ctx, "auto", In{Room: Server, Text: "x"}); status(err) != 429 {
		t.Fatalf("hourly cap: %v", err)
	}
	root, _ := w.T.Post(ctx, Wizard, In{Room: Server, Text: "thread"})
	w.T.Post(ctx, "titan", In{Room: Server, Thread: root.ID, Text: "a"})
	w.T.Post(ctx, "hermes", In{Room: Server, Thread: root.ID, Text: "b"})
	if _, err := w.T.Post(ctx, "titan", In{Room: Server, Thread: root.ID, Text: "c"}); status(err) != 429 {
		t.Fatalf("thread cap: %v", err)
	}
	if _, err := w.T.Post(ctx, Wizard, In{Room: Server, Thread: root.ID, Text: "Wizard can always reply"}); err != nil {
		t.Fatal(err)
	}
}

func TestTower_ForwardOnlyToSmallerAudience(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s, _ := w.T.Post(ctx, "auto", In{Room: Server, Text: "cache 95% full"})
	if _, err := w.T.Forward(ctx, s.ID, Kitchen); status(err) != 403 {
		t.Fatalf("server room to kitchen must be refused: %v", err)
	}
	if p, err := w.T.Forward(ctx, s.ID, Office); err != nil || p.Room != Office {
		t.Fatalf("server room to office: %+v %v", p, err)
	}
	k, _ := w.T.Post(ctx, "faith", In{Room: Kitchen, Text: "power cut at 6"})
	if _, err := w.T.Forward(ctx, k.ID, Server); err != nil {
		t.Fatalf("kitchen to server room: %v", err)
	}
}

func sign(body []byte, ts string) string {
	m := hmac.New(sha256.New, []byte(hookSecret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func TestTower_TitanHook(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	body := []byte(`{"source":"titan","kind":"needs_owner","service":"plex","name":"Plex","detail":"no answer on 10.0.0.5:32400","why":"Still down after a restart."}`)
	send := func(ts, sig string) int {
		req := httptest.NewRequest("POST", "/hooks/titan", bytes.NewReader(body))
		req.Header.Set("X-Webhook-Timestamp", ts)
		req.Header.Set("X-Webhook-Signature-V2", sig)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	if c := send(now, "deadbeef"); c != 401 {
		t.Fatalf("bad signature: %d", c)
	}
	old := strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)
	if c := send(old, sign(body, old)); c != 401 {
		t.Fatalf("old timestamp: %d", c)
	}
	if c := send(now, sign(body, now)); c != 204 {
		t.Fatalf("good hook: %d", c)
	}
	srv, kit := w.posts(t, Server), w.posts(t, Kitchen)
	if len(srv) != 1 || !strings.Contains(srv[0].Text, "needs Wizard") || srv[0].Desk != "titan" {
		t.Fatalf("server: %+v", srv)
	}
	if len(kit) != 1 || kit[0].Text != "Plex is down. Wizard has been told." {
		t.Fatalf("kitchen: %+v", kit)
	}
}

func TestTower_AutoWatchPostsOnlyNew(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.Auto.SetProblems("unraid: cache 91% full", "pc2: GPU fan slow")
	w.T.AutoOnce(ctx, w.T.Cfg.Auto)
	w.T.AutoOnce(ctx, w.T.Cfg.Auto)
	ps := w.posts(t, Server)
	if len(ps) != 1 || ps[0].Desk != "auto" || !strings.Contains(ps[0].Text, "cache 91%") {
		t.Fatalf("first look: %+v", ps)
	}
	w.Auto.SetProblems("unraid: cache 91% full", "pc2: GPU fan slow", "pi: disk read errors")
	w.T.AutoOnce(ctx, w.T.Cfg.Auto)
	ps = w.posts(t, Server)
	if len(ps) != 2 || strings.Contains(ps[1].Text, "cache") || !strings.Contains(ps[1].Text, "disk read errors") {
		t.Fatalf("only the new line: %+v", ps)
	}
	w.Auto.SetProblems()
	w.T.AutoOnce(ctx, w.T.Cfg.Auto)
	if ps := w.posts(t, Server); len(ps) != 2 {
		t.Fatal("no open problems is not news")
	}
}

func TestTower_MattermostMirrorAndReplies(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.T.Post(ctx, "faith", In{Room: Kitchen, Text: "Dinner moved to 7"})
	w.T.Wait()
	in := w.MM.In("ch-kitchen")
	if len(in) != 1 || !strings.Contains(in[0].Message, "**FAITH**") || !strings.Contains(in[0].Message, "Dinner moved to 7") {
		t.Fatalf("mirror: %+v", in)
	}
	stopped := make(chan struct{})
	go func() { w.T.WatchMattermost(ctx, 20*time.Millisecond); close(stopped) }()
	time.Sleep(60 * time.Millisecond)
	w.MM.Add("someone-else", "ch-server", "@auto fleet")
	w.MM.Add("wizard-id", "ch-server", "@auto fleet")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ps, _ := w.T.DB.List(ctx, store.Query{Rooms: []string{Server}}); len(ps) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-stopped
	ps := w.posts(t, Server)
	if len(ps) != 2 || ps[0].Desk != Wizard || ps[1].Desk != "auto" || !strings.Contains(ps[1].Text, "cache 71%") {
		t.Fatalf("Wizard's reply comes back and is answered; others are ignored: %+v", ps)
	}
	// Wizard's own words aren't echoed back into Mattermost; A.U.T.O's answer is.
	srv := w.MM.In("ch-server")
	var msgs []string
	for _, p := range srv {
		msgs = append(msgs, p.UserID+": "+p.Message)
	}
	if len(srv) != 3 || srv[2].UserID != fakes.BotID || !strings.Contains(srv[2].Message, "**A.U.T.O**") {
		t.Fatalf("someone else, Wizard, then A.U.T.O's answer; no echo of Wizard: %v", msgs)
	}
}

func TestTower_IngestGetsPosts(t *testing.T) {
	w := newWorld(t)
	w.T.Post(context.Background(), "auto", In{Room: Server, Text: "pc2 back online"})
	w.T.Wait()
	r := w.Ingest.Records()
	if len(r) != 1 || r[0]["kind"] != "radio-news" || !strings.Contains(r[0]["text"].(string), "A.U.T.O in the server") {
		t.Fatalf("ingest: %+v", r)
	}
}

func TestTower_Standup(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.T.Post(ctx, "auto", In{Room: Server, Text: "cache 91% full"})
	w.T.DB.SetSetting(ctx, "model_calls", "off")
	p, err := w.T.Standup(ctx, time.Now().Add(-time.Hour))
	if err != nil || p.Room != Office || p.Kind != KindStandup || !strings.Contains(p.Text, "cache 91% full") {
		t.Fatalf("plain stand-up: %+v %v", p, err)
	}
	if len(w.Argos.Headers()) != 0 {
		t.Fatal("model calls are off: no call to Argos")
	}
	w.T.SetModels(ctx, true)
	p, _ = w.T.Standup(ctx, time.Now().Add(-time.Hour))
	if p.Text != w.Argos.Answer {
		t.Fatalf("model stand-up: %q", p.Text)
	}
	h := w.Argos.Headers()
	if len(h) != 1 || h[0].Get("X-Argos-Priority") != "low" || h[0].Get("X-Argos-App") != "radio" {
		t.Fatalf("headers: %+v", h)
	}
	w.T.Cfg.ModelsOff = true
	if err := w.T.SetModels(ctx, true); status(err) != 409 || w.T.ModelsOn(ctx) {
		t.Fatal("RADIO_MODEL_CALLS=off wins")
	}
}

func TestTower_ModelPickStaysOnTheList(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.Argos.Route = `{"op":"fix","args":{"machine":"pc1","action":"reboot","why":"x"}}`
	w.T.Post(ctx, "titan", In{Room: Server, Text: "@auto could you sort out pc1 please"})
	if len(w.Auto.FixesOffered()) != 0 {
		t.Fatal("a model must never pick a fix")
	}
	w.Argos.Route = `{"op":"machine","args":{"machine":"pc1"}}`
	w.T.Post(ctx, "titan", In{Room: Server, Text: "@auto how is pc1 doing"})
	ps := w.posts(t, Server)
	if last := ps[len(ps)-1]; !strings.Contains(last.Text, "pc1: up 3 days") {
		t.Fatalf("model-picked op: %+v", last)
	}
	w.Argos.Route = `{"op":"shell","args":{"cmd":"rm -rf /"}}`
	w.T.Post(ctx, "titan", In{Room: Server, Text: "@auto do the thing"})
	ps = w.posts(t, Server)
	if last := ps[len(ps)-1]; !strings.Contains(last.Text, "No open problems") {
		t.Fatalf("an op not on the list falls back to problems: %+v", last)
	}
}

func do(t *testing.T, h http.Handler, method, path, key string, body any, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTP_DeskKeys(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	if r := do(t, h, "GET", "/v1/posts", "", nil); r.Code != 401 {
		t.Fatalf("no key: %d", r.Code)
	}
	if r := do(t, h, "GET", "/v1/posts", "wrong-key-0123456789abcdef", nil); r.Code != 401 {
		t.Fatalf("wrong key: %d", r.Code)
	}
	if r := do(t, h, "POST", "/v1/posts", "auto-key-0123456789abcdefgh", In{Room: Server, Text: "disk ok"}); r.Code != 201 {
		t.Fatalf("auto posts: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "GET", "/v1/posts?room=server", "faith-key-0123456789abcdef", nil); r.Code != 403 {
		t.Fatalf("FAITH can't read the server room: %d", r.Code)
	}
	r := do(t, h, "GET", "/v1/posts", "faith-key-0123456789abcdef", nil)
	if r.Code != 200 || strings.Contains(r.Body.String(), "disk ok") {
		t.Fatalf("FAITH's list has no server posts: %s", r.Body)
	}
	r = do(t, h, "GET", "/v1/me", "titan-key-0123456789abcdef", nil)
	if !strings.Contains(r.Body.String(), `"reads":["kitchen","server"]`) {
		t.Fatalf("me: %s", r.Body)
	}
}

func TestHTTP_LongPoll(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	done := make(chan *httptest.ResponseRecorder)
	go func() {
		done <- do(t, h, "GET", "/v1/posts?room=kitchen&after=0&wait=5", "faith-key-0123456789abcdef", nil)
	}()
	time.Sleep(100 * time.Millisecond)
	w.T.Post(context.Background(), "titan", In{Room: Kitchen, Text: "Movies are back"})
	select {
	case r := <-done:
		if !strings.Contains(r.Body.String(), "Movies are back") {
			t.Fatalf("long poll: %s", r.Body)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the long poll didn't wake")
	}
}

func TestHTTP_PageNeedsWizard(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	ctx := context.Background()
	if err := auth.SetPassword(ctx, w.T.DB, "wizard", "a-long-password-here"); err != nil {
		t.Fatal(err)
	}
	if r := do(t, h, "GET", "/api/state", "", nil); r.Code != 401 {
		t.Fatalf("state needs a sign-in: %d", r.Code)
	}
	if r := do(t, h, "GET", "/api/state", "auto-key-0123456789abcdefgh", nil); r.Code != 401 {
		t.Fatalf("a desk key is not Wizard: %d", r.Code)
	}
	if r := do(t, h, "POST", "/api/login", "", map[string]string{"name": "wizard", "password": "wrong-password-x"}); r.Code != 401 {
		t.Fatalf("wrong password: %d", r.Code)
	}
	r := do(t, h, "POST", "/api/login", "", map[string]string{"name": "wizard", "password": "a-long-password-here"})
	if r.Code != 200 {
		t.Fatalf("login: %d %s", r.Code, r.Body)
	}
	ck := r.Result().Cookies()[0]
	withCookie := func(method, path string, body any, radio bool) *httptest.ResponseRecorder {
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.AddCookie(ck)
		if radio {
			req.Header.Set("X-Radio", "1")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if r := withCookie("GET", "/api/state", nil, false); r.Code != 200 {
		t.Fatalf("state: %d", r.Code)
	}
	if r := withCookie("POST", "/api/posts", In{Room: Office, Text: "hi"}, false); r.Code != 403 {
		t.Fatalf("a page write needs X-Radio: %d", r.Code)
	}
	if r := withCookie("POST", "/api/posts", In{Room: Office, Text: "hi"}, true); r.Code != 201 {
		t.Fatalf("post: %d %s", r.Code, r.Body)
	}
	if r := withCookie("PUT", "/api/model-calls", map[string]bool{"on": false}, true); r.Code != 200 || !strings.Contains(r.Body.String(), `"on":false`) {
		t.Fatalf("model calls: %d %s", r.Code, r.Body)
	}
	for i := 0; i < 5; i++ {
		do(t, h, "POST", "/api/login", "", map[string]string{"name": "wizard", "password": "wrong-password-x"})
	}
	if r := do(t, h, "POST", "/api/login", "", map[string]string{"name": "wizard", "password": "a-long-password-here"}); r.Code != 401 {
		t.Fatalf("locked out after 5 tries: %d", r.Code)
	}
}

func TestHTTP_MCP(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	call := func(key, tool string, args map[string]any) string {
		r := do(t, h, "POST", "/mcp", key, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		return r.Body.String()
	}
	if s := call("faith-key-0123456789abcdef", "radio_post", map[string]any{"room": "kitchen", "text": "Front door open 20 minutes"}); !strings.Contains(s, "Posted #") {
		t.Fatalf("faith posts: %s", s)
	}
	if s := call("faith-key-0123456789abcdef", "radio_post", map[string]any{"room": "server", "text": "x"}); !strings.Contains(s, `"isError":true`) {
		t.Fatalf("faith can't post in the server room: %s", s)
	}
	if s := call("faith-key-0123456789abcdef", "radio_read", map[string]any{"room": "office"}); !strings.Contains(s, "don't read") {
		t.Fatalf("faith can't read the office: %s", s)
	}
	if s := call("titan-key-0123456789abcdef", "radio_read", map[string]any{"room": "kitchen"}); !strings.Contains(s, "Front door open") {
		t.Fatalf("titan reads the kitchen: %s", s)
	}
	if s := call("faith-key-0123456789abcdef", "radio_rooms", nil); !strings.Contains(s, "kitchen (Kitchen)") || strings.Contains(s, "server") {
		t.Fatalf("rooms: %s", s)
	}
}

func TestTower_Mentions(t *testing.T) {
	got := Mentions("@titan and @Auto, also email me@faith.com and @titan again; @someone")
	if strings.Join(got, ",") != "titan,auto" {
		t.Fatalf("mentions: %v", got)
	}
}

func TestTower_CanFlow(t *testing.T) {
	h, _ := LoadHouse(context.Background(), nil)
	for _, c := range []struct {
		from, to string
		ok       bool
	}{{Kitchen, Office, true}, {Kitchen, Server, true}, {Server, Office, true}, {Server, Kitchen, false}, {Office, Kitchen, false}, {Office, Server, false}, {Basement, Office, true}} {
		if h.CanFlow(c.from, c.to) != c.ok {
			t.Errorf("%s -> %s", c.from, c.to)
		}
	}
}

func TestTower_RoomsPageAddsRoomsThatAreStillWalls(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	p := w.T.House.Plan()
	p.Rooms = append(p.Rooms, Room{Name: "garage", Title: "Garage", About: "Truck and Atlas", Icon: "🛻", Rank: ForAssistants})
	s := p.Seats["titan"]
	s.Read, s.Post = append(s.Read, "garage"), append(s.Post, "garage")
	p.Seats["titan"] = s
	if _, err := w.T.House.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := w.T.Post(ctx, "titan", In{Room: "garage", Text: "Atlas is home"}); err != nil {
		t.Fatalf("titan has a seat in the garage: %v", err)
	}
	if _, err := w.T.Post(ctx, "auto", In{Room: "garage", Text: "hi"}); status(err) != 403 {
		t.Fatalf("auto has no seat in the garage: %v", err)
	}
	g := w.posts(t, "garage")[0]
	if _, err := w.T.Forward(ctx, g.ID, Kitchen); status(err) != 403 {
		t.Fatalf("assistants' room to the kitchen is a wider audience: %v", err)
	}
	if _, err := w.T.Forward(ctx, g.ID, Office); err != nil {
		t.Fatalf("garage to office is fine: %v", err)
	}
	// It's saved, not only in memory.
	h, err := LoadHouse(ctx, w.T.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.Room("garage"); !ok {
		t.Fatal("the garage should survive a restart")
	}
	// Archived: nobody posts or reads there, posts stay in the database.
	p = w.T.House.Plan()
	for i := range p.Rooms {
		if p.Rooms[i].Name == "garage" {
			p.Rooms[i].Archived = true
		}
	}
	if _, err := w.T.House.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := w.T.Post(ctx, "titan", In{Room: "garage", Text: "x"}); status(err) != 400 {
		t.Fatalf("archived room: %v", err)
	}
	if a, _ := w.T.House.Access("titan"); a.CanRead("garage") {
		t.Fatal("no one reads an archived room")
	}
}

func TestTower_DefaultSeats(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	p := w.T.House.Plan()
	p.Seats = nil // nobody changed: defaults
	p.Rooms = append(p.Rooms, Room{Name: "den", Title: "Den", Rank: ForWizard}, Room{Name: "garage", Title: "Garage", Rank: ForAssistants}, Room{Name: "porch", Title: "Porch", Rank: ForFamily})
	if _, err := w.T.House.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		desk, room string
		in         bool
	}{
		{"titan", "garage", true}, {"hermes", "porch", true}, {"auto", Kitchen, true},
		{"titan", "den", false}, {"overseer", "den", false},
		{"faith", "garage", false}, {"faith", "porch", true}, {"faith", Server, false},
		{"overseer", Basement, true}, {"auto", Basement, false}, {"auto", Office, true},
	} {
		a, _ := w.T.House.Access(c.desk)
		if a.CanPost(c.room) != c.in {
			t.Errorf("%s in the %s: got %v, want %v", c.desk, c.room, a.CanPost(c.room), c.in)
		}
	}
}

func TestTower_RoomsPageKeepsTheRules(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	bad := func(name string, change func(p *HousePlan)) {
		t.Helper()
		p := w.T.House.Plan()
		change(&p)
		if _, err := w.T.House.Save(ctx, p); status(err) != 400 {
			t.Errorf("%s: want 400, got %v", name, err)
		}
	}
	bad("faith outside family rooms", func(p *HousePlan) { p.Seats["faith"] = Seats{Read: []string{Kitchen, Server}} })
	bad("unknown desk", func(p *HousePlan) { p.Seats["coinpile"] = Seats{Read: []string{Kitchen}} })
	bad("unknown room", func(p *HousePlan) { p.Seats["titan"] = Seats{Read: []string{"attic"}} })
	bad("bad name", func(p *HousePlan) { p.Rooms = append(p.Rooms, Room{Name: "Big Room!", Title: "x", Rank: 1}) })
	bad("two lines", func(p *HousePlan) { p.Rooms = append(p.Rooms, Room{Name: "attic", Title: "a\nb", Rank: 1}) })
	bad("no audience", func(p *HousePlan) { p.Rooms = append(p.Rooms, Room{Name: "attic", Title: "Attic"}) })
	bad("same name twice", func(p *HousePlan) { p.Rooms = append(p.Rooms, Room{Name: Kitchen, Title: "Kitchen 2", Rank: 3}) })

	// Built-ins can be renamed but not archived, widened or unscrubbed.
	p := w.T.House.Plan()
	for i := range p.Rooms {
		switch p.Rooms[i].Name {
		case Kitchen:
			p.Rooms[i].Title, p.Rooms[i].Scrub = "Living room", false
		case Server:
			p.Rooms[i].Archived, p.Rooms[i].Rank = true, ForFamily
		}
	}
	p.Rooms = append(p.Rooms, Room{Name: "porch", Title: "Porch", Rank: ForFamily, Scrub: false})
	p.Seats["faith"] = Seats{Read: []string{Kitchen, "porch"}, Post: []string{"porch"}}
	if _, err := w.T.House.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	k, _ := w.T.House.Room(Kitchen)
	srv, ok := w.T.House.Room(Server)
	porch, _ := w.T.House.Room("porch")
	if k.Title != "Living room" || !k.Scrub || !ok || srv.Rank != ForAssistants || !porch.Scrub {
		t.Fatalf("kitchen %+v server %+v porch %+v", k, srv, porch)
	}
	// A family room is scrubbed like the kitchen.
	if p, err := w.T.Post(ctx, "faith", In{Room: "porch", Text: "Plex at 10.0.0.5 is back"}); err != nil || strings.Contains(p.Text, "10.0.0.5") {
		t.Fatalf("porch scrub: %+v %v", p, err)
	}
	if _, err := w.T.Post(ctx, "faith", In{Room: Kitchen, Text: "hi"}); status(err) != 403 {
		t.Fatalf("faith's kitchen seat is read-only now: %v", err)
	}
	// Wizard always sits everywhere.
	if a, _ := w.T.House.Access(Wizard); !a.CanPost("porch") {
		t.Fatal("Wizard posts in every room")
	}
}

func TestHTTP_RoomsPageAndStandupLog(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	ctx := context.Background()
	t.Setenv("RADIO_ROOMS_HERMES", "server:rw")
	auth.SetPassword(ctx, w.T.DB, "wizard", "a-long-password-here")
	r := do(t, h, "POST", "/api/login", "", map[string]string{"name": "wizard", "password": "a-long-password-here"})
	ck := r.Result().Cookies()[0]
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.AddCookie(ck)
		req.Header.Set("X-Radio", "1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if r := do(t, h, "PUT", "/api/house", "titan-key-0123456789abcdef", HousePlan{}, "X-Radio", "1"); r.Code != 401 {
		t.Fatalf("a desk can't change the rooms: %d", r.Code)
	}
	r = call("GET", "/api/house", nil)
	var page struct {
		HousePlan
		Locked map[string]bool `json:"locked"`
	}
	json.Unmarshal(r.Body.Bytes(), &page)
	if r.Code != 200 || len(page.Rooms) != 4 || !page.Locked["hermes"] {
		t.Fatalf("house: %d %s", r.Code, r.Body)
	}
	page.Rooms = append(page.Rooms, Room{Name: "garage", Title: "Garage", Rank: ForWizard})
	page.Seats["hermes"] = Seats{Read: []string{"garage"}, Post: []string{"garage"}}
	page.Seats["auto"] = Seats{Read: []string{Server, "garage"}, Post: []string{Server}}
	if r := call("PUT", "/api/house", page.HousePlan); r.Code != 200 {
		t.Fatalf("save: %d %s", r.Code, r.Body)
	}
	if a, _ := w.T.House.Access("hermes"); a.CanRead("garage") || !a.CanPost(Server) {
		t.Fatal("RADIO_ROOMS_HERMES wins over the page")
	}
	if a, _ := w.T.House.Access("auto"); !a.CanRead("garage") {
		t.Fatal("auto's new seat")
	}
	if r := call("PUT", "/api/house", map[string]any{"seats": map[string]any{"faith": map[string]any{"read": []string{"server"}}}}); r.Code != 400 || !strings.Contains(r.Body.String(), "family rooms") {
		t.Fatalf("faith in the server room: %d %s", r.Code, r.Body)
	}

	w.T.Post(ctx, "auto", In{Room: Server, Text: "cache 91% full"})
	w.T.Standup(ctx, time.Now().Add(-time.Hour))
	w.T.Wait()
	r = call("GET", "/api/standups", nil)
	var log struct {
		Standups []store.Post `json:"standups"`
	}
	json.Unmarshal(r.Body.Bytes(), &log)
	if r.Code != 200 || len(log.Standups) != 1 || log.Standups[0].Kind != KindStandup {
		t.Fatalf("stand-up log: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "GET", "/api/standups", "overseer-key-0123456789abcde", nil); r.Code != 401 {
		t.Fatalf("the log is Wizard's page: %d", r.Code)
	}
}

func TestTower_StandupGoesToWizardsWikiOnly(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.T.Post(ctx, "titan", In{Room: Kitchen, Text: "Movies are back"})
	w.T.Post(ctx, "auto", In{Room: Server, Text: "cache 91% full"})
	p, err := w.T.Standup(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	w.T.Wait()
	calls := w.Wiki.Calls()
	if len(calls) != 1 || calls[0].Tool != "memory_add_source" || calls[0].Args["person"] != nil || calls[0].Args["content"] != p.Text {
		t.Fatalf("one source in Wizard's own folder, nothing in the household's daily note (off by default): %+v", calls)
	}
}

func TestTower_HouseholdDailyGetsFamilyRoomNewsOnly(t *testing.T) {
	w := newWorld(t, func(c *Config) { c.WikiHousehold = true })
	ctx := context.Background()
	w.T.Post(ctx, "titan", In{Room: Kitchen, Text: "Plex is back on 10.0.0.5"})
	w.T.Post(ctx, "titan", In{Room: Kitchen, Text: "10.0.0.5 /mnt/user/x/y bigbox.lan"}) // held
	w.T.Post(ctx, Wizard, In{Room: Kitchen, Text: "my own words"})
	w.T.Post(ctx, "auto", In{Room: Server, Text: "cache 91% full"})
	w.T.Wait()
	calls := w.Wiki.Calls()
	if len(calls) != 1 || calls[0].Tool != "memory_log" || calls[0].Args["person"] != "household" {
		t.Fatalf("only the assistant's released kitchen news: %+v", calls)
	}
	if txt, _ := calls[0].Args["text"].(string); strings.Contains(txt, "10.0.0.5") || !strings.HasPrefix(txt, "T.I.T.A.N: Plex is back") {
		t.Fatalf("the scrubbed line: %q", txt)
	}
}

func TestHTTP_StandupsForTheOrb(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	w.T.Standup(context.Background(), time.Now().Add(-time.Hour))
	w.T.Wait()
	if r := do(t, h, "GET", "/v1/standups", "", nil); r.Code != 401 {
		t.Fatalf("needs the token: %d", r.Code)
	}
	if r := do(t, h, "GET", "/v1/standups", "titan-key-0123456789abcdef", nil); r.Code != 401 {
		t.Fatalf("a desk key isn't a stand-up token: %d", r.Code)
	}
	if r := do(t, h, "GET", "/api/state", "orb-standup-token-0123456789", nil); r.Code != 401 {
		t.Fatalf("the stand-up token reads nothing else: %d", r.Code)
	}
	if r := do(t, h, "GET", "/v1/posts", "orb-standup-token-0123456789", nil); r.Code != 401 {
		t.Fatalf("the stand-up token reads no rooms: %d", r.Code)
	}
	r := do(t, h, "GET", "/v1/standups?limit=3", "orb-standup-token-0123456789", nil)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "Since yesterday") {
		t.Fatalf("standups: %d %s", r.Code, r.Body)
	}
}

func TestTower_LeaderNameShowsEverywhere(t *testing.T) {
	w := newWorld(t, func(c *Config) { c.OwnerName = "Sam" })
	t.Cleanup(func() { setOwner("") })
	ctx := context.Background()
	if Title(Wizard) != "Sam" || w.T.House.RoomTitle(Office) != "Sam's office" {
		t.Fatalf("name from config: %q %q", Title(Wizard), w.T.House.RoomTitle(Office))
	}
	// Saving the rooms page keeps the name slot, so a new name still shows.
	if _, err := w.T.House.Save(ctx, w.T.House.Plan()); err != nil {
		t.Fatal(err)
	}
	if err := w.T.SetOwner(ctx, "Alex"); err != nil {
		t.Fatal(err)
	}
	if r, _ := w.T.House.Room(Office); r.Title != "Alex's office" || !strings.Contains(r.About, "needs Alex") {
		t.Fatalf("office after a rename: %+v", r)
	}
	w.T.Post(ctx, Wizard, In{Room: Server, Text: "@auto fix pc1 restart_service plex because it stopped answering"})
	ps := w.posts(t, Server)
	if !strings.Contains(ps[len(ps)-1].Text, "Offered to Alex") {
		t.Fatalf("A.U.T.O's answer names the leader: %+v", ps[len(ps)-1])
	}
	for _, bad := range []string{"", "two\nlines", "{owner}", strings.Repeat("x", 40)} {
		if err := w.T.SetOwner(ctx, bad); status(err) != 400 {
			t.Errorf("name %q: %v", bad, err)
		}
	}
	// It's kept: a restart reads it back.
	if New(Config{}, w.T.DB); Owner() != "Alex" {
		t.Fatalf("after restart: %q", Owner())
	}
}

// Tags come back on every read, survive the kitchen scrub, and filter.
func TestHTTP_Tags(t *testing.T) {
	w := newWorld(t, func(c *Config) {
		c.Tags = tags.Vocab{Apps: tags.HouseApps, Places: tags.ParseList("Kitchen, Living Room")}
	})
	h := w.T.Handler()
	call := func(key, tool string, args map[string]any) string {
		r := do(t, h, "POST", "/mcp", key, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		return r.Body.String()
	}
	faith := "faith-key-0123456789abcdef"
	call(faith, "radio_post", map[string]any{"room": "kitchen", "text": `"dinner" in the #kitchen {6:30pm}`})
	call(faith, "radio_post", map[string]any{"room": "kitchen", "text": "[PLEX] is slow tonight, movie at 8pm"})
	w.T.Wait()
	r := do(t, h, "GET", "/v1/posts?room=kitchen", "titan-key-0123456789abcdef", nil)
	var got struct{ Posts []store.Post }
	json.Unmarshal(r.Body.Bytes(), &got)
	if len(got.Posts) != 2 {
		t.Fatalf("posts: %s", r.Body)
	}
	var dinner store.Post
	for _, p := range got.Posts {
		if strings.Contains(p.Text, "dinner") {
			dinner = p
		}
	}
	if !tags.Has(dinner.Tags, tags.Event, "dinner") || !tags.Has(dinner.Tags, tags.Place, "kitchen") || len(dinner.Tags) != 3 {
		t.Fatalf("dinner tags after the scrub: %q %+v", dinner.Text, dinner.Tags)
	}
	r = do(t, h, "GET", "/v1/posts?room=kitchen&tag=[[Plex]]", "titan-key-0123456789abcdef", nil)
	json.Unmarshal(r.Body.Bytes(), &got)
	if len(got.Posts) != 1 || !strings.Contains(got.Posts[0].Text, "PLEX") {
		t.Fatalf("tag filter: %s", r.Body)
	}
	s := call("titan-key-0123456789abcdef", "radio_read", map[string]any{"room": "kitchen", "tag": "#kitchen"})
	if !strings.Contains(s, "Tags: event") || !strings.Contains(s, "marked exact") || strings.Contains(s, "PLEX") {
		t.Fatalf("mcp read with tag: %s", s)
	}
	if s := call("titan-key-0123456789abcdef", "radio_read", map[string]any{"room": "kitchen", "tag": "argos"}); !strings.Contains(s, "Nothing tagged argos") {
		t.Fatalf("no match: %s", s)
	}
}

// A long poll with a tag waits past posts without it.
func TestHTTP_TagLongPoll(t *testing.T) {
	w := newWorld(t)
	h := w.T.Handler()
	key := "titan-key-0123456789abcdef"
	w.T.Post(context.Background(), "faith", In{Room: "kitchen", Text: "nothing tagged"})
	w.T.Wait()
	go func() {
		time.Sleep(300 * time.Millisecond)
		w.T.Post(context.Background(), "faith", In{Room: "kitchen", Text: "still nothing"})
		time.Sleep(300 * time.Millisecond)
		w.T.Post(context.Background(), "faith", In{Room: "kitchen", Text: "[[plex]] is back"})
	}()
	r := do(t, h, "GET", "/v1/posts?room=kitchen&after=0&tag=plex&wait=5", key, nil)
	var got struct{ Posts []store.Post }
	json.Unmarshal(r.Body.Bytes(), &got)
	if len(got.Posts) != 1 || got.Posts[0].Text != "[[plex]] is back" {
		t.Fatalf("long poll with a tag: %s", r.Body)
	}
}

func TestHTTP_AuthentikSignIn(t *testing.T) {
	const gate = "gate-secret-0123456789abcdef"
	w := newWorld(t, func(c *Config) {
		c.Authentik = auth.Authentik{Secret: gate, Group: "admin"}
		c.Owner = "wizard"
	})
	h := w.T.Handler()
	ctx := context.Background()
	if err := auth.SetPassword(ctx, w.T.DB, "wizard", "a-long-password-here"); err != nil {
		t.Fatal(err)
	}
	page := func(hdr ...string) *http.Cookie {
		r := do(t, h, "GET", "/", "", nil, hdr...)
		for _, c := range r.Result().Cookies() {
			if c.Name == cookie && c.Value != "" {
				return c
			}
		}
		return nil
	}
	if page("X-Authentik-Username", "blake", "X-Authentik-Groups", "admin") != nil {
		t.Fatal("headers without the gate secret must not sign anyone in")
	}
	if page("X-Authentik-Gate", "wrong", "X-Authentik-Username", "blake", "X-Authentik-Groups", "admin") != nil {
		t.Fatal("a wrong gate secret must not sign anyone in")
	}
	if page("X-Authentik-Gate", gate, "X-Authentik-Username", "kid", "X-Authentik-Groups", "kid-pro|parent") != nil {
		t.Fatal("only the admin group signs in")
	}
	c := page("X-Authentik-Gate", gate, "X-Authentik-Username", "blake", "X-Authentik-Groups", "authentik Admins|admin")
	if c == nil {
		t.Fatal("admin through the gate gets a session")
	}
	req := httptest.NewRequest("GET", "/api/state", nil)
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("the Authentik session opens the API: %d %s", rec.Code, rec.Body)
	}
	off := newWorld(t, func(c *Config) { c.Owner = "wizard" })
	if r := do(t, off.T.Handler(), "GET", "/", "", nil, "X-Authentik-Gate", "", "X-Authentik-Username", "blake", "X-Authentik-Groups", "admin"); len(r.Result().Cookies()) != 0 {
		t.Fatal("no secret configured = header sign-in off")
	}
}

func TestTower_OmiOnlyPostsPendantNews(t *testing.T) {
	w := newWorld(t, func(c *Config) { c.DeskKeys[HashKey("omi-key-0123456789abcdefgh")] = "omi" })
	ctx := context.Background()
	a, _ := w.T.House.Access("omi")
	if !a.CanPost(Office) || a.CanPost(Server) || a.CanPost(Kitchen) {
		t.Fatalf("omi starts in the office only: %+v", a.Post)
	}
	for _, r := range []string{Kitchen, Server, Office, Basement} {
		if a.CanRead(r) {
			t.Fatalf("omi reads the %s", r)
		}
	}
	if _, err := w.T.Post(ctx, "omi", In{Room: Office, Text: "Pendant battery at 10%"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.T.Post(ctx, "omi", In{Room: Kitchen, Text: "hi"}); err == nil {
		t.Fatal("omi posted in the kitchen without a seat")
	}
	// Wizard can seat it elsewhere to post, never to read.
	p := w.T.House.Plan()
	p.Seats["omi"] = Seats{Read: []string{Office}, Post: []string{Office}}
	if _, err := w.T.House.Save(ctx, p); err == nil {
		t.Fatal("omi given a read seat")
	}
	p.Seats["omi"] = Seats{Read: []string{}, Post: []string{Office, Server}}
	if _, err := w.T.House.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if a, _ := w.T.House.Access("omi"); !a.CanPost(Server) || a.CanRead(Server) {
		t.Fatalf("seat: %+v", a)
	}
	t.Setenv("RADIO_ROOMS_OMI", "office:rw")
	if a, _ := w.T.House.Access("omi"); a.CanRead(Office) {
		t.Fatal("env gave omi a read seat")
	}
	if len(Mentions("@omi hello")) != 0 {
		t.Fatal("omi answers no asks")
	}
}
