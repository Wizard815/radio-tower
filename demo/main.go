// Command demo runs Radio Tower against fake T.I.T.A.N, A.U.T.O, Overseer,
// FAITH, Mattermost, Overseer ingest and Argos, with a few posts already in
// the rooms, so the page can be tried without touching the house:
//
//	go run ./demo        then open http://127.0.0.1:9941 (wizard / password-wizard)
package main

import (
	"context"
	"fmt"
	"github.com/wizard815/radiotower/internal/tags"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/wizard815/radiotower/internal/auth"
	"github.com/wizard815/radiotower/internal/fakes"
	"github.com/wizard815/radiotower/internal/gateway"
	"github.com/wizard815/radiotower/internal/store"
	"github.com/wizard815/radiotower/internal/tower"
)

func main() {
	dir, _ := os.MkdirTemp("", "radio-demo")
	db, err := store.Open(filepath.Join(dir, "radio.db"))
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	if err := auth.SetPassword(ctx, db, "wizard", "password-wizard"); err != nil {
		log.Fatal(err)
	}
	titan, auto, overseer := fakes.Gateway("titan"), fakes.Gateway("auto"), fakes.Gateway("overseer")
	faith, mm, ingest, argos := fakes.NewFaith(), fakes.NewMattermost(), fakes.NewIngest(), fakes.NewArgos()
	auto.SetProblems("unraid: cache drive 91% full", "pc2: GPU fan slower than usual")
	t := tower.New(tower.Config{
		Name:       "Radio Tower (demo)",
		DeskKeys:   map[string]string{tower.HashKey("demo-faith-key-0123456789"): "faith", tower.HashKey("demo-hermes-key-012345678"): "hermes"},
		ScrubTerms: "bigbox",
		Titan:      &gateway.Client{BaseURL: titan.URL, Key: fakes.Key},
		Auto:       &gateway.Client{BaseURL: auto.URL, Key: fakes.Key},
		Overseer:   &gateway.Client{BaseURL: overseer.URL, Key: fakes.Key},
		Faith:      &tower.MCPClient{URL: faith.URL + "/mcp", Token: faith.Token},
		// Help: point RADIO_CENTER_DIR at a C.E.N.T.E.R clone to try it.
		Help:            &tower.Help{Dir: os.Getenv("RADIO_CENTER_DIR")},
		Mattermost:      &tower.Mattermost{URL: mm.URL, Token: mm.Token, OwnerID: "wizard-id", Channels: map[string]string{tower.Kitchen: "k", tower.Server: "s", tower.Office: "o"}},
		Ingest:          &tower.Ingest{URL: ingest.URL, Token: ingest.Token},
		Argos:           &tower.Argos{URL: argos.URL + "/v1"},
		TitanHookSecret: "demo",
		StandupAt:       "08:00",
		Tags:            tags.Vocab{Apps: tags.HouseApps, Places: tags.ParseList("Kitchen, Living Room, Garage")},
	}, db)
	seed(ctx, t)
	addr := "127.0.0.1:9941"
	if a := os.Getenv("DEMO_ADDR"); a != "" {
		addr = a
	}
	fmt.Printf("Radio Tower demo on http://%s  (wizard / password-wizard)\n", addr)
	fmt.Println("Desk keys: faith = demo-faith-key-0123456789, hermes = demo-hermes-key-012345678")
	log.Fatal(http.ListenAndServe(addr, t.Handler()))
}

func seed(ctx context.Context, t *tower.Tower) {
	t.TitanEvent(ctx, tower.TitanEvent{Kind: "needs_owner", Service: "plex", Name: "Plex", Detail: "no answer on 10.0.0.5:32400 from bigbox", Why: "Still down after a restart."})
	t.AutoOnce(ctx, t.Cfg.Auto)
	if t.Cfg.Help.On() {
		t.Cfg.Help.Load(ctx)
	}
	t.Post(ctx, tower.Wizard, tower.In{Room: tower.Kitchen, Text: `"Dinner" in the #kitchen {6:30pm}, then "movie night" on [PLEX] at 8pm.`})
	t.Post(ctx, "faith", tower.In{Room: tower.Kitchen, Text: "Dinner moved to 7 tonight. The front door was open for 20 minutes; it's shut now."})
	t.Post(ctx, tower.Wizard, tower.In{Room: tower.Server, Text: "@titan board"})
	t.Post(ctx, tower.Wizard, tower.In{Room: tower.Office, Text: "@overseer when did Plex last go down?"})
	t.Post(ctx, "hermes", tower.In{Room: tower.Server, Text: "@auto fix unraid restart_service plex because T.I.T.A.N's restart didn't bring it back"})
	t.Post(ctx, tower.Wizard, tower.In{Room: tower.Kitchen, Text: "@faith is anyone home?"})
	t.Post(ctx, "titan", tower.In{Room: tower.Kitchen, Text: "10.0.0.5 /mnt/user/appdata/plex bigbox.lan"})
	t.Wait()
	t.DB.SetSetting(ctx, "model_calls", "off")
	t.Standup(ctx, time.Now().Add(-time.Hour))
	t.Wait()
}
