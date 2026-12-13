package tower

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/wizard815/radiotower/internal/gateway"
	"github.com/wizard815/radiotower/internal/store"
)

// answer is how a desk answers an @mention. Each desk answers through its
// own app's door (the run gateway, or FAITH's /mcp), so that app's own
// rules decide what it says and does. Radio Tower only carries the words.
func (t *Tower) answer(ctx context.Context, ask store.Post, desk string) {
	thread := ask.ID
	if ask.Thread > 0 {
		thread = ask.Thread
	}
	reply := func(text, ref string) {
		t.say(ctx, desk, In{Room: ask.Room, Thread: thread, Kind: KindAnswer, Text: clip(text, t.Cfg.MaxText-200), Ref: ref})
	}
	note := func(text string) {
		t.say(ctx, Self, In{Room: ask.Room, Thread: thread, Kind: KindNote, Text: text})
	}
	if desk == "center" {
		// C.E.N.T.E.R is public help: Radio Tower answers from it in any room.
		text, why := t.answerCenter(ctx, strings.TrimSpace(mentionRe.ReplaceAllString(" "+ask.Text, " ")))
		if text == "" {
			note(why)
			return
		}
		t.say(ctx, Self, In{Room: ask.Room, Thread: thread, Kind: KindAnswer, Text: clip(text, t.Cfg.MaxText-200), Ref: "center"})
		return
	}
	acc, _ := t.House.Access(desk)
	if !acc.CanPost(ask.Room) {
		note(fmt.Sprintf("%s doesn't answer in the %s. Ask in %s.", Title(desk), t.House.RoomTitle(ask.Room), t.House.roomWords(t.House.PostRooms(acc))))
		return
	}
	q := strings.TrimSpace(mentionRe.ReplaceAllString(" "+ask.Text, " "))
	switch desk {
	case "faith":
		if !t.Cfg.Faith.On() {
			note("FAITH isn't connected to Radio Tower yet (RADIO_FAITH_URL and RADIO_FAITH_TOKEN_ENV).")
			return
		}
		if ask.Desk != Wizard && !t.Cfg.FaithFromDesks {
			note(fmt.Sprintf("FAITH takes asks from people here, not from %s. %s can ask her, or turn on RADIO_FAITH_FROM_DESKS.", Title(ask.Desk), Owner()))
			return
		}
		text, err := t.Cfg.Faith.Ask(ctx, q)
		if err != nil {
			note("FAITH isn't answering: " + plainErr(err))
			return
		}
		reply(text, "")
	case "titan", "auto", "overseer":
		c := t.client(desk)
		if !c.On() {
			note(fmt.Sprintf("%s isn't connected to Radio Tower yet (RADIO_%s_URL and RADIO_%s_KEY).", Title(desk), strings.ToUpper(desk), strings.ToUpper(desk)))
			return
		}
		req, why := t.pick(ctx, desk, ask, q)
		if req == nil {
			note(why)
			return
		}
		req.By = Title(ask.Desk)
		text, ref, err := t.run(ctx, c, *req)
		if err != nil {
			note(fmt.Sprintf("%s couldn't do that: %s", Title(desk), plainErr(err)))
			return
		}
		reply(text, ref)
	}
}

func (t *Tower) client(desk string) *gateway.Client {
	switch desk {
	case "titan":
		return t.Cfg.Titan
	case "auto":
		return t.Cfg.Auto
	case "overseer":
		return t.Cfg.Overseer
	}
	return nil
}

// fixers are the desks whose fix asks Radio Tower passes on to A.U.T.O as a
// proposal. The proposal still waits for Wizard's Yes on A.U.T.O's page.
var fixers = map[string]bool{Wizard: true, "titan": true, "hermes": true}

var fieldsRe = regexp.MustCompile(`\s+`)

// pick turns an ask into one gateway request. Plain commands first
// ("@auto machine pc1"); then, if the house manager may call a model, it
// picks from the op list; then a safe default. Whatever is picked must be
// on the list the app itself gives Radio Tower's key.
func (t *Tower) pick(ctx context.Context, desk string, ask store.Post, q string) (*gateway.Request, string) {
	w := fieldsRe.Split(strings.TrimSpace(q), -1)
	first := ""
	if len(w) > 0 {
		first = strings.ToLower(strings.Trim(w[0], ",.:;!?"))
	}
	arg := func(i int) string {
		if i < len(w) {
			return strings.Trim(w[i], ",.;!?")
		}
		return ""
	}
	switch desk {
	case "overseer":
		if q == "" {
			return nil, "Ask Overseer something to look up, like \"@overseer when did Plex last go down?\""
		}
		return &gateway.Request{Op: "search", Args: map[string]string{"q": q}}, ""
	case "titan":
		switch first {
		case "board", "":
			return &gateway.Request{Op: "board"}, ""
		case "check", "problems":
			if arg(1) == "" {
				return nil, fmt.Sprintf("Say which service: \"@titan %s plex\".", first)
			}
			return &gateway.Request{Op: first, Args: map[string]string{"service": arg(1)}}, ""
		case "fix", "restart", "start":
			// T.I.T.A.N gives fixes only to keys that may say Yes, and Radio
			// Tower never holds one. So a fix ask is handed to Wizard.
			t.say(ctx, Self, In{Room: Office, Kind: KindHandoff, Ref: fmt.Sprintf("post:%d", ask.ID),
				Text: fmt.Sprintf("%s asked T.I.T.A.N to %s in the %s. T.I.T.A.N takes fixes from its own page: have a look there.", Title(ask.Desk), q, ask.Room)})
			return nil, "T.I.T.A.N takes fixes only on its own page. I've put it in the " + t.House.RoomTitle(Office) + "."
		}
	case "auto":
		switch first {
		case "fleet", "problems", "":
			if first == "" {
				first = "problems"
			}
			return &gateway.Request{Op: first}, ""
		case "machine", "history":
			if arg(1) == "" {
				return nil, fmt.Sprintf("Say which machine: \"@auto %s pc1\".", first)
			}
			return &gateway.Request{Op: first, Args: map[string]string{"machine": arg(1)}}, ""
		case "look":
			if arg(2) == "" {
				return nil, "Say the machine and the look: \"@auto look pc1 recheck\"."
			}
			a := map[string]string{"machine": arg(1), "action": arg(2)}
			if arg(3) != "" {
				a["target"] = arg(3)
			}
			return &gateway.Request{Op: "look", Args: a}, ""
		case "fix":
			if !fixers[ask.Desk] {
				return nil, fmt.Sprintf("%s can't offer A.U.T.O fixes from here.", Title(ask.Desk))
			}
			// @auto fix <machine> <action> [target] because <why>
			head, why, _ := strings.Cut(q, " because ")
			hw := fieldsRe.Split(strings.TrimSpace(head), -1)
			if len(hw) < 3 || strings.TrimSpace(why) == "" {
				return nil, "Say it like \"@auto fix pc1 restart_service plex because it stopped answering\"."
			}
			a := map[string]string{"machine": hw[1], "action": hw[2], "why": strings.TrimSpace(why)}
			if len(hw) > 3 {
				a["target"] = hw[3]
			}
			return &gateway.Request{Op: "fix", Args: a, Note: strings.TrimSpace(why)}, ""
		}
	}
	// Free words: let the house manager pick, if it may.
	if t.ModelsOn(ctx) {
		ops, err := t.client(desk).Ops(ctx)
		if err == nil {
			if req, ok := t.Cfg.Argos.Pick(ctx, desk, q, ops.Ops); ok && req.Op != "fix" {
				return req, ""
			}
		}
	}
	if desk == "titan" {
		return &gateway.Request{Op: "board"}, ""
	}
	return &gateway.Request{Op: "problems"}, ""
}

// run starts a gateway run and waits for its answer. A run that waits for a
// Yes is not waited on: the answer says where the Yes happens.
func (t *Tower) run(ctx context.Context, c *gateway.Client, req gateway.Request) (string, string, error) {
	r, err := c.Start(ctx, req, "")
	if err != nil {
		return "", "", err
	}
	ref := "run:" + r.ID
	for i := 0; ; i++ {
		switch {
		case r.Status == gateway.Waiting:
			s := "Offered to " + Owner() + "; it runs after the Yes"
			if r.Approval != nil {
				s = "Offered to " + Owner() + ": " + r.Approval.Text + ". It runs after the Yes"
				if r.Approval.Where != "" {
					s += " on " + r.Approval.Where
				}
			}
			return s + ".", ref, nil
		case gateway.Terminal(r.Status):
			if r.Status != gateway.Completed {
				msg := r.Status
				if r.Error != nil && r.Error.Message != "" {
					msg = r.Error.Message
				}
				return "", ref, errors.New(msg)
			}
			out := strings.TrimSpace(r.Output)
			if out == "" {
				out = "Done."
			}
			return out, ref, nil
		}
		select {
		case <-ctx.Done():
			return "Still working on it (" + ref + ").", ref, nil
		case <-time.After(pollGap(i)):
		}
		if r, err = c.Get(ctx, r.ID); err != nil {
			return "", ref, err
		}
	}
}

func pollGap(i int) time.Duration {
	if i < 10 {
		return 200 * time.Millisecond
	}
	return 2 * time.Second
}

func plainErr(err error) string {
	var ae *gateway.APIError
	if errors.As(err, &ae) && ae.Message != "" {
		return ae.Message
	}
	s := err.Error()
	if strings.Contains(s, "connection refused") || strings.Contains(s, "no such host") {
		return "it isn't reachable. Check that its container is running."
	}
	return s
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " …"
}
