package tower

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wizard815/radiotower/internal/gateway"
	"github.com/wizard815/radiotower/internal/store"
)

func doJSON(ctx context.Context, hc *http.Client, method, u string, hdr map[string]string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 {
		return fmt.Errorf("%s answered %d: %s", req.URL.Host, res.StatusCode, clip(strings.TrimSpace(string(b)), 200))
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// ---- FAITH: her /mcp, with a household token ----

// MCPClient calls one MCP server's tool over plain JSON-RPC (POST /mcp).
type MCPClient struct {
	URL   string // e.g. http://faith:8097/mcp
	Token string // FAITH's household token: never a person's
	HTTP  *http.Client
	id    int
	mu    sync.Mutex
}

func (c *MCPClient) On() bool { return c != nil && c.URL != "" && c.Token != "" }

// Ask calls faith_ask.
func (c *MCPClient) Ask(ctx context.Context, question string) (string, error) {
	return c.Call(ctx, "faith_ask", map[string]any{"question": question})
}

func (c *MCPClient) Call(ctx context.Context, tool string, args map[string]any) (string, error) {
	c.mu.Lock()
	c.id++
	id := c.id
	c.mu.Unlock()
	var out struct {
		Result *struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	in := map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}}
	hdr := map[string]string{"Authorization": "Bearer " + c.Token, "Accept": "application/json, text/event-stream"}
	if err := doJSON(ctx, c.HTTP, "POST", c.URL, hdr, in, &out); err != nil {
		return "", err
	}
	if out.Error != nil {
		return "", errors.New(out.Error.Message)
	}
	if out.Result == nil {
		return "", errors.New("no answer")
	}
	var parts []string
	for _, p := range out.Result.Content {
		if p.Type == "text" {
			parts = append(parts, p.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if out.Result.IsError {
		return "", errors.New(text)
	}
	return text, nil
}

// ---- Argos: the house manager's model ----

// Argos calls Argos's OpenAI-compatible /v1 with an Argos name, never a real model.
type Argos struct {
	URL   string // e.g. http://argos:8080/v1
	Key   string
	Model string // Argos name, default "radio"
	HTTP  *http.Client
}

func (a *Argos) On() bool { return a != nil && a.URL != "" }

// Chat sends one system + user message at low priority (the house
// manager's work can always wait for people's chats).
func (a *Argos) Chat(ctx context.Context, system, user string) (string, error) {
	model := a.Model
	if model == "" {
		model = "radio"
	}
	hdr := map[string]string{"X-Argos-App": "radio", "X-Argos-Priority": "low"}
	if a.Key != "" {
		hdr["Authorization"] = "Bearer " + a.Key
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	in := map[string]any{"model": model, "temperature": 0.2, "max_tokens": 600,
		"messages": []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": user}}}
	if err := doJSON(ctx, a.HTTP, "POST", strings.TrimRight(a.URL, "/")+"/chat/completions", hdr, in, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", errors.New("Argos sent no answer")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

// Pick asks the model which op fits an ask. The answer is checked against
// the op list the app gave: an op or argument not on it is thrown away.
func (a *Argos) Pick(ctx context.Context, desk, ask string, ops []gateway.Op) (*gateway.Request, bool) {
	list, _ := json.Marshal(ops)
	sys := "You route a question to one operation of " + Title(desk) + ". Answer with JSON only: {\"op\": \"name\", \"args\": {\"name\": \"value\"}}. " +
		"Use only an op and argument names from this list. If none fits, answer {\"op\": \"\"}.\n" + string(list)
	out, err := a.Chat(ctx, sys, ask)
	if err != nil {
		return nil, false
	}
	out = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(out), "```json"), "```"))
	var req gateway.Request
	if json.Unmarshal([]byte(out), &req) != nil || req.Op == "" {
		return nil, false
	}
	for _, op := range ops {
		if op.Name != req.Op {
			continue
		}
		args := map[string]string{}
		for _, ar := range op.Args {
			if v := strings.TrimSpace(req.Args[ar.Name]); v != "" {
				args[ar.Name] = clip(v, 200)
			} else if ar.Required {
				return nil, false
			}
		}
		return &gateway.Request{Op: op.Name, Args: args}, true
	}
	return nil, false
}

// ---- Mattermost: the radio bot ----

// Mattermost mirrors each room to a private channel only Wizard is in, and
// reads Wizard's own replies there back into the room.
type Mattermost struct {
	URL      string            // e.g. http://mattermost:8065
	Token    string            // the radio bot's token
	Channels map[string]string // room -> channel id
	OwnerID  string            // Wizard's Mattermost user id: only these posts come back
	HTTP     *http.Client

	mu   sync.Mutex
	sent map[string]bool // ids of the bot's own posts
}

func (m *Mattermost) On() bool {
	return m != nil && m.URL != "" && m.Token != "" && len(m.Channels) > 0
}

func (m *Mattermost) hdr() map[string]string {
	return map[string]string{"Authorization": "Bearer " + m.Token}
}

func (m *Mattermost) Send(ctx context.Context, p store.Post) {
	ch := m.Channels[p.Room]
	if ch == "" {
		return
	}
	msg := fmt.Sprintf("**%s**", Title(p.Desk))
	if p.Kind != KindNews {
		msg += " _" + p.Kind + "_"
	}
	msg += ": " + p.Text
	var out struct {
		ID string `json:"id"`
	}
	in := map[string]any{"channel_id": ch, "message": msg, "props": map[string]any{"radio_post": p.ID}}
	if err := doJSON(ctx, m.HTTP, "POST", strings.TrimRight(m.URL, "/")+"/api/v4/posts", m.hdr(), in, &out); err != nil {
		return
	}
	m.mu.Lock()
	if m.sent == nil {
		m.sent = map[string]bool{}
	}
	m.sent[out.ID] = true
	m.mu.Unlock()
}

// MMPost is one Mattermost post read back.
type MMPost struct {
	ID       string `json:"id"`
	UserID   string `json:"user_id"`
	Message  string `json:"message"`
	CreateAt int64  `json:"create_at"`
	RootID   string `json:"root_id"`
}

// Since reads a channel's posts after a time (ms), oldest first, Wizard's only.
func (m *Mattermost) Since(ctx context.Context, channel string, after int64) ([]MMPost, int64, error) {
	var out struct {
		Order []string          `json:"order"`
		Posts map[string]MMPost `json:"posts"`
	}
	u := strings.TrimRight(m.URL, "/") + "/api/v4/channels/" + url.PathEscape(channel) + "/posts?since=" + strconv.FormatInt(after, 10)
	if err := doJSON(ctx, m.HTTP, "GET", u, m.hdr(), nil, &out); err != nil {
		return nil, after, err
	}
	var posts []MMPost
	last := after
	for _, p := range out.Posts {
		if p.CreateAt > last {
			last = p.CreateAt
		}
		m.mu.Lock()
		mine := m.sent[p.ID]
		m.mu.Unlock()
		if mine || p.UserID != m.OwnerID || p.CreateAt <= after || strings.TrimSpace(p.Message) == "" {
			continue
		}
		posts = append(posts, p)
	}
	for i := 1; i < len(posts); i++ {
		for j := i; j > 0 && posts[j].CreateAt < posts[j-1].CreateAt; j-- {
			posts[j], posts[j-1] = posts[j-1], posts[j]
		}
	}
	return posts, last, nil
}

// ---- Overseer: /api/ingest ----

// Ingest pushes posts to Overseer (stored as import:radio). Overseer is a
// reader: Radio Tower works the same when it is down.
type Ingest struct {
	URL   string // e.g. http://overseer:8099
	Token string // an Overseer ingest token
	HTTP  *http.Client
}

func (i *Ingest) On() bool { return i != nil && i.URL != "" && i.Token != "" }

func (i *Ingest) Send(ctx context.Context, p store.Post) {
	in := map[string]any{"id": fmt.Sprintf("radio-%d", p.ID), "ts": time.Unix(p.Created, 0).UTC().Format(time.RFC3339), "kind": "radio-" + p.Kind,
		"text": Title(p.Desk) + " in the " + p.Room + ": " + p.Text,
		"data": map[string]any{"room": p.Room, "desk": p.Desk, "kind": p.Kind, "thread": p.Thread, "ref": p.Ref, "post": p.ID}}
	doJSON(ctx, i.HTTP, "POST", strings.TrimRight(i.URL, "/")+"/api/ingest?name=radio", map[string]string{"Authorization": "Bearer " + i.Token}, in, nil)
}
