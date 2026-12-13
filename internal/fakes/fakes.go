// Package fakes are stand-ins for the apps Radio Tower talks to: T.I.T.A.N,
// A.U.T.O and Overseer (real run gateways with made-up answers), FAITH's
// /mcp, Mattermost, Overseer's ingest and Argos. Tests and demo/ use them.
// Nothing here talks to a real house.
package fakes

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/wizard815/radiotower/internal/gateway"
)

// Key is the key every fake gateway takes from Radio Tower.
const Key = "fake-radio-key-0123456789abcdef"

// ---- gateways ----

type backend struct {
	app string
	mu  sync.Mutex
	// Problems is what A.U.T.O's problems op says; tests change it.
	Problems []string
	Fixes    []gateway.Request // fix runs offered
}

func (b *backend) Ops(c gateway.Caller) []gateway.Op {
	svc := gateway.Arg{Name: "service", Title: "service", Required: true}
	m := gateway.Arg{Name: "machine", Title: "machine", Required: true}
	switch b.app {
	case "titan":
		ops := []gateway.Op{{Name: "board", Title: "the board"}, {Name: "problems", Args: []gateway.Arg{svc}}, {Name: "check", Args: []gateway.Arg{svc}}}
		if c.Can(gateway.ScopeApprove) {
			ops = append(ops, gateway.Op{Name: "fix", Changes: true, Args: []gateway.Arg{svc, {Name: "action", Required: true}}})
		}
		return ops
	case "auto":
		return []gateway.Op{{Name: "fleet"}, {Name: "problems"}, {Name: "machine", Args: []gateway.Arg{m}}, {Name: "history", Args: []gateway.Arg{m}},
			{Name: "look", Args: []gateway.Arg{m, {Name: "action", Required: true}, {Name: "target"}}},
			{Name: "fix", Changes: true, Args: []gateway.Arg{m, {Name: "action", Required: true}, {Name: "target"}, {Name: "why", Required: true}}}}
	case "overseer":
		return []gateway.Op{{Name: "status"}, {Name: "search", Args: []gateway.Arg{{Name: "q", Required: true}}}}
	}
	return nil
}

func (b *backend) Check(ctx context.Context, c gateway.Caller, req gateway.Request) error {
	if req.Op == "fix" && b.app == "auto" && req.Args["action"] == "format_disk" {
		return gateway.NotAllowed("format_disk isn't a fix on %s's list", req.Args["machine"])
	}
	return nil
}

func (b *backend) Do(ctx context.Context, c gateway.Caller, r *gateway.Run) (string, error) {
	switch b.app + "/" + r.Op {
	case "titan/board":
		return "Plex: down (no answer on 10.0.0.5:32400)\nFAITH: up\nHome Assistant: up", nil
	case "titan/check":
		return r.Args["service"] + ": up again", nil
	case "titan/problems":
		return r.Args["service"] + ": 3 timeouts in the last hour", nil
	case "auto/fleet":
		return "unraid: up, CPU 12%, cache 71% full\npc2: up, GPU 45C", nil
	case "auto/problems":
		b.mu.Lock()
		defer b.mu.Unlock()
		if len(b.Problems) == 0 {
			return "No open problems.", nil
		}
		return "Open problems:\n- " + strings.Join(b.Problems, "\n- "), nil
	case "auto/machine":
		return r.Args["machine"] + ": up 3 days, actions restart_service, recheck", nil
	case "auto/look":
		return r.Args["machine"] + ": " + r.Args["action"] + " done, all fine", nil
	case "auto/fix":
		b.mu.Lock()
		b.Fixes = append(b.Fixes, gateway.Request{Op: r.Op, Args: r.Args, Note: r.Note, By: r.By})
		b.mu.Unlock()
		r.Wait(gateway.Approval{ID: "p-1", Text: r.Args["action"] + " " + r.Args["target"] + " on " + r.Args["machine"], Where: "A.U.T.O's page"})
		<-ctx.Done()
		return "", gateway.Refused("stopped")
	case "overseer/search":
		return fmt.Sprintf("2 matches for %q: Plex went down Dec 9 at 21:04 (import:titan); back Dec 9 at 21:11.", r.Args["q"]), nil
	case "overseer/status":
		return "Overseer: 1.2M records, last embed 03:00", nil
	}
	return "", gateway.NotAllowed("no op %s", r.Op)
}

// App is one fake app with a run gateway.
type App struct {
	*httptest.Server
	B *backend
}

func (a *App) SetProblems(p ...string) {
	a.B.mu.Lock()
	a.B.Problems = p
	a.B.mu.Unlock()
}

func (a *App) FixesOffered() []gateway.Request {
	a.B.mu.Lock()
	defer a.B.mu.Unlock()
	return append([]gateway.Request(nil), a.B.Fixes...)
}

// Gateway starts a fake app ("titan", "auto", "overseer") whose gateway
// takes Key with the given scopes (default read,run).
func Gateway(app string, scopes ...string) *App {
	b := &backend{app: app}
	g := gateway.New(gateway.Options{App: app}, []gateway.Key{gateway.NewKey("radio", Key, scopes...)}, b)
	mux := http.NewServeMux()
	g.Register(mux)
	return &App{Server: httptest.NewServer(mux), B: b}
}

// ---- FAITH's /mcp ----

type Faith struct {
	*httptest.Server
	Token string
	mu    sync.Mutex
	Asked []string
}

func NewFaith() *Faith {
	f := &Faith{Token: "fake-household-token"}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.Token {
			http.Error(w, `{"error":"bad token"}`, 401)
			return
		}
		var m struct {
			ID     any `json:"id"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&m)
		q, _ := m.Params.Arguments["question"].(string)
		f.mu.Lock()
		f.Asked = append(f.Asked, q)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
			"content": []map[string]string{{"type": "text", "text": "From the household view: nobody is home, dinner is at 6."}}}})
	}))
	return f
}

// Wiki is the wiki's /family-mcp: it records each tool call.
type Wiki struct {
	*httptest.Server
	Token string
	mu    sync.Mutex
	calls []WikiCall
}

type WikiCall struct {
	Tool string
	Args map[string]any
}

func NewWiki() *Wiki {
	f := &Wiki{Token: "fake-wizard-member-token"}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.Token {
			http.Error(w, `{"error":"bad token"}`, 401)
			return
		}
		var m struct {
			ID     any `json:"id"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&m)
		f.mu.Lock()
		f.calls = append(f.calls, WikiCall{m.Params.Name, m.Params.Arguments})
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
			"content": []map[string]string{{"type": "text", "text": "Done."}}}})
	}))
	return f
}

func (f *Wiki) Calls() []WikiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WikiCall(nil), f.calls...)
}

func (f *Faith) Questions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Asked...)
}

// ---- Mattermost ----

type MMPost struct {
	ID       string `json:"id"`
	UserID   string `json:"user_id"`
	Channel  string `json:"channel_id"`
	Message  string `json:"message"`
	CreateAt int64  `json:"create_at"`
}

type Mattermost struct {
	*httptest.Server
	Token string
	mu    sync.Mutex
	Posts []MMPost
	n     int
}

const BotID = "bot-radio"

func NewMattermost() *Mattermost {
	m := &Mattermost{Token: "fake-mm-token"}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+m.Token {
			http.Error(w, "{}", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v4/posts":
			var in MMPost
			json.NewDecoder(r.Body).Decode(&in)
			p := m.Add(BotID, in.Channel, in.Message)
			json.NewEncoder(w).Encode(p)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v4/channels/"):
			ch := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v4/channels/"), "/posts")
			var since int64
			fmt.Sscan(r.URL.Query().Get("since"), &since)
			out := map[string]any{"order": []string{}, "posts": map[string]MMPost{}}
			m.mu.Lock()
			for _, p := range m.Posts {
				if p.Channel == ch && p.CreateAt > since {
					out["posts"].(map[string]MMPost)[p.ID] = p
				}
			}
			m.mu.Unlock()
			json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	return m
}

// Add puts a post in a channel, as a user.
func (m *Mattermost) Add(user, channel, msg string) MMPost {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.n++
	p := MMPost{ID: fmt.Sprintf("mm%d", m.n), UserID: user, Channel: channel, Message: msg, CreateAt: time.Now().UnixMilli() + int64(m.n)}
	m.Posts = append(m.Posts, p)
	return p
}

func (m *Mattermost) In(channel string) []MMPost {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MMPost
	for _, p := range m.Posts {
		if p.Channel == channel {
			out = append(out, p)
		}
	}
	return out
}

// ---- Overseer ingest ----

type Ingest struct {
	*httptest.Server
	Token string
	mu    sync.Mutex
	Got   []map[string]any
}

func NewIngest() *Ingest {
	i := &Ingest{Token: "fake-ingest-token"}
	i.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+i.Token || r.URL.Path != "/api/ingest" {
			http.Error(w, "{}", 401)
			return
		}
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		i.mu.Lock()
		i.Got = append(i.Got, in)
		i.mu.Unlock()
		w.Write([]byte(`{"new":1}`))
	}))
	return i
}

func (i *Ingest) Records() []map[string]any {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]map[string]any(nil), i.Got...)
}

// ---- Argos ----

// Argos answers every chat with Answer (or, for a routing prompt, Route).
type Argos struct {
	*httptest.Server
	mu     sync.Mutex
	Route  string
	Answer string
	Calls  []http.Header
}

func NewArgos() *Argos {
	a := &Argos{Answer: "Plex went down and came back. Nothing waits for you."}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		a.Calls = append(a.Calls, r.Header.Clone())
		out := a.Answer
		if strings.Contains(string(b), "You route a question") && a.Route != "" {
			out = a.Route
		}
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": out}}}})
	}))
	return a
}

func (a *Argos) Headers() []http.Header {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]http.Header(nil), a.Calls...)
}
