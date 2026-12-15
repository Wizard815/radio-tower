// Command radio-tower is Radio Tower: the house where Wizard's assistants
// (FAITH, T.I.T.A.N, A.U.T.O, Overseer) talk.
//
//	radio-tower serve     run it (the container's default)
//	radio-tower passwd    set Wizard's name and password (name as the argument, password from stdin)
//	radio-tower key DESK  make a desk key and print it with the env line to set
package main

import (
	"bufio"
	"context"
	"fmt"
	"github.com/wizard815/radiotower/internal/tags"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wizard815/radiotower/internal/auth"
	"github.com/wizard815/radiotower/internal/gateway"
	"github.com/wizard815/radiotower/internal/store"
	"github.com/wizard815/radiotower/internal/tower"
)

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// secret reads a secret from the env variable a *_ENV setting names, or
// straight from NAME when no *_ENV is set.
func secret(name string) string {
	if v := env(name+"_ENV", ""); v != "" {
		return env(v, "")
	}
	return env(name, "")
}

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	data := env("RADIO_DATA", "/data")
	switch cmd {
	case "key":
		if len(os.Args) < 3 {
			log.Fatal("say which desk: radio-tower key faith")
		}
		d := strings.ToLower(os.Args[2])
		fmt.Printf("RADIO_KEY_%s=%s\n", strings.ToUpper(strings.ReplaceAll(d, "-", "_")), tower.NewToken())
		return
	case "passwd":
		db, err := store.Open(filepath.Join(data, "radio.db"))
		if err != nil {
			log.Fatal(err)
		}
		name := env("RADIO_OWNER", "wizard")
		if len(os.Args) > 2 {
			name = os.Args[2]
		}
		fmt.Fprint(os.Stderr, "Password (12 characters or more): ")
		pw, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if err := auth.SetPassword(context.Background(), db, name, strings.TrimRight(pw, "\r\n")); err != nil {
			log.Fatal(err)
		}
		fmt.Fprintln(os.Stderr, "Saved. Every open session was signed out.")
		return
	case "serve":
	default:
		log.Fatalf("radio-tower serve | passwd [name] | key DESK")
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	db, err := store.Open(filepath.Join(data, "radio.db"))
	if err != nil {
		log.Fatalf("can't open the database in %s: %v", data, err)
	}
	ctx := context.Background()
	if pw := secret("RADIO_OWNER_PASSWORD"); pw != "" {
		// First start only: set Wizard's password from the env, if no one is set.
		if _, err := db.GetUser(ctx, env("RADIO_OWNER", "wizard")); err != nil {
			if err := auth.SetPassword(ctx, db, env("RADIO_OWNER", "wizard"), pw); err != nil {
				log.Fatalf("RADIO_OWNER_PASSWORD: %v", err)
			}
		}
	}
	cfg, err := config()
	if err != nil {
		log.Fatal(err)
	}
	cfg.Log = logger
	t := tower.New(cfg, db)
	for _, desk := range cfg.DeskKeys {
		if _, err := t.House.Access(desk); err != nil {
			log.Fatalf("RADIO_ROOMS_%s: %v", strings.ToUpper(strings.ReplaceAll(desk, "-", "_")), err)
		}
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go t.WatchAuto(ctx)
	go t.WatchMattermost(ctx, 0)
	go t.WatchStandup(ctx)
	go cfg.Help.Watch(ctx, 0, func(err error) { logger.Warn("C.E.N.T.E.R help", "err", err) })

	addr := env("RADIO_ADDR", ":8170")
	srv := &http.Server{Addr: addr, Handler: t.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	logger.Info("Radio Tower is on the air", "addr", addr, "desks", len(cfg.DeskKeys))
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	t.Wait()
}

func config() (tower.Config, error) {
	c := tower.Config{
		Name:            env("RADIO_NAME", "Radio Tower"),
		OwnerName:       env("RADIO_OWNER_NAME", titleCase(env("RADIO_OWNER", "wizard"))),
		DeskKeys:        map[string]string{},
		ScrubTerms:      env("RADIO_SCRUB_TERMS", ""),
		FaithFromDesks:  env("RADIO_FAITH_FROM_DESKS", "") == "on",
		ModelsOff:       strings.EqualFold(env("RADIO_MODEL_CALLS", ""), "off"),
		TitanHookSecret: secret("RADIO_TITAN_HOOK_SECRET"),
		Authentik: auth.Authentik{Secret: secret("RADIO_AUTHENTIK_GATE_SECRET"), Users: splitList(env("RADIO_AUTHENTIK_USERS", "")),
			Group: env("RADIO_AUTHENTIK_GROUP", "admin")},
		Owner:     env("RADIO_OWNER", "wizard"),
		StandupAt: env("RADIO_STANDUP_AT", "08:00"),
	}
	c.Tags = tags.Vocab{
		Apps:   tags.Merge(tags.HouseApps, tags.ParseList(env("RADIO_TAG_APPS", ""))),
		Places: tags.ParseList(env("RADIO_TAG_PLACES", "")),
	}
	if c.StandupAt == "off" {
		c.StandupAt = ""
	}
	if tz := env("TZ", ""); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			c.Location = loc
		}
	}
	c.PerHour, _ = strconv.Atoi(env("RADIO_POSTS_PER_HOUR", "30"))
	c.ThreadMax, _ = strconv.Atoi(env("RADIO_THREAD_MAX", "6"))
	if m, err := time.ParseDuration(env("RADIO_AUTO_EVERY", "5m")); err == nil {
		c.AutoEvery = m
	}
	// Desk keys: RADIO_KEY_<DESK>, at least 24 characters, kept as hashes.
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(k, "RADIO_KEY_") || strings.TrimSpace(v) == "" {
			continue
		}
		desk := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(k, "RADIO_KEY_"), "_", "-"))
		if desk == tower.Wizard || desk == tower.Self {
			return c, fmt.Errorf("%s: %s isn't a desk a key can be for", k, desk)
		}
		if len(strings.TrimSpace(v)) < 24 {
			return c, fmt.Errorf("%s is shorter than 24 characters; make one with `radio-tower key %s`", k, desk)
		}
		c.DeskKeys[tower.HashKey(strings.TrimSpace(v))] = desk
	}
	gw := func(app string) *gateway.Client {
		return &gateway.Client{BaseURL: env("RADIO_"+app+"_URL", ""), Key: secret("RADIO_" + app + "_KEY")}
	}
	c.Titan, c.Auto, c.Overseer = gw("TITAN"), gw("AUTO"), gw("OVERSEER")
	c.Faith = &tower.MCPClient{URL: env("RADIO_FAITH_URL", ""), Token: secret("RADIO_FAITH_TOKEN")}
	c.Help = &tower.Help{Dir: env("RADIO_CENTER_DIR", ""), Archive: env("RADIO_CENTER_URL", "")}
	c.Wiki = &tower.MCPClient{URL: env("RADIO_WIKI_URL", ""), Token: secret("RADIO_WIKI_TOKEN")}
	c.WikiHousehold = env("RADIO_WIKI_HOUSEHOLD", "") == "on"
	c.StandupTokens = map[string]bool{}
	for _, tok := range strings.Split(secret("RADIO_STANDUP_TOKEN"), ",") {
		if tok = strings.TrimSpace(tok); tok != "" {
			if len(tok) < 24 {
				return c, fmt.Errorf("RADIO_STANDUP_TOKEN is shorter than 24 characters; make one with `radio-tower key orb`")
			}
			c.StandupTokens[tower.HashKey(tok)] = true
		}
	}
	c.Argos = &tower.Argos{URL: env("RADIO_ARGOS_URL", ""), Key: secret("RADIO_ARGOS_KEY"), Model: env("RADIO_MODEL", "radio")}
	c.Ingest = &tower.Ingest{URL: env("RADIO_OVERSEER_INGEST_URL", env("RADIO_OVERSEER_URL", "")), Token: secret("RADIO_OVERSEER_INGEST_TOKEN")}
	mm := &tower.Mattermost{URL: env("RADIO_MM_URL", ""), Token: secret("RADIO_MM_TOKEN"), OwnerID: env("RADIO_MM_OWNER_ID", ""), Channels: map[string]string{}}
	// RADIO_MM_CHANNEL_<ROOM>: any room, built-in or added on the Rooms page
	// (dashes in the room name become underscores).
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "RADIO_MM_CHANNEL_") && strings.TrimSpace(v) != "" {
			room := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(k, "RADIO_MM_CHANNEL_"), "_", "-"))
			mm.Channels[room] = strings.TrimSpace(v)
		}
	}
	c.Mattermost = mm
	return c, nil
}

// titleCase turns a sign-in name like "wizard" into "Wizard" for people.
func titleCase(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// splitList: "a, b" -> [a b]
func splitList(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}
