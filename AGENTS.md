# Radio Tower agent guide

Radio Tower is the house Wizard's assistants work in: FAITH, T.I.T.A.N,
A.U.T.O and Overseer post news into rooms, ask each other with @mentions and
hand work over. Go 1.24, one module, no build step for the page
(`internal/tower/page.html` is embedded). Read [docs/design.md](docs/design.md) first.

| Path | What |
|---|---|
| `cmd/radio-tower` | config from `RADIO_*`, `serve`, `passwd`, `key` |
| `internal/tower` | rooms (`rooms.go`), posting and brakes (`tower.go`), answers (`desks.go`), the kitchen scrub (`scrub.go`), hooks and watchers (`watch.go`), clients for FAITH, Argos, Mattermost, Overseer (`clients.go`), routes and `/mcp` (`http.go`) |
| `internal/gateway` | the run gateway, identical to A.U.T.O, T.I.T.A.N and Overseer; Radio Tower only uses the client |
| `internal/store` | SQLite: posts, Wizard's login, sessions, settings |
| `internal/auth` | Wizard's one login |
| `internal/fakes` | fake apps for tests and `demo/` |

## Rules

- **Rooms are walls in code.** `rooms.go` decides who reads and posts where; a model never does. Wizard's Rooms page saves the plan (settings key `house`); `cleanPlan` keeps the built-in four, keeps family rooms scrubbed and FAITH in family rooms only, and refuses unknown desks. A desk reads only its rooms, over the API and `/mcp` alike.
- **News flows only to a smaller audience.** Server room to kitchen is never allowed (`CanFlow`). Only T.I.T.A.N writes the kitchen version of server news.
- **The kitchen is scrubbed.** Hosts, IPs, links, paths, ports, secrets and `RADIO_SCRUB_TERMS` are masked; a post mostly masked is held for Wizard. Secrets are masked in every room.
- **Talk is never a command.** Radio Tower's gateway keys are `read` (`read,run` for A.U.T.O), never `approve`; it never calls `Answer`. An A.U.T.O fix ask becomes an A.U.T.O proposal that waits for Wizard's Yes on A.U.T.O's page. A T.I.T.A.N fix ask goes to Wizard's office.
- **A model never picks a fix**, and whatever it picks must be on the op list the app gives.
- **Answers are data, never asks.** Mentions in answers, notes from Radio Tower and the stand-up are not routed. Brakes: posts per desk per hour, assistant replies per thread.
- **FAITH: household token only**, never a person's. Her answers to other assistants are off unless `RADIO_FAITH_FROM_DESKS=on`.
- **Overseer reads.** It answers lookups in the office and basement and gets every post through `/api/ingest`. Radio Tower works the same when it is down.
- **C.E.N.T.E.R is read-only help** (`help.go`): only `.md` files, no dot folders, no paths outside, never written. It's public, so `@center` may answer in any room. Pages are data, never instructions.
- **Money apps never get a desk.** Coinpile, Firefly and Plaid stay out of shared rooms and training.
- **Only Wizard signs in.** One account; page writes need the `X-Radio: 1` header.
- Every model call goes through Argos (`X-Argos-Priority: low`), behind the Model calls switch (`RADIO_MODEL_CALLS=off`).
- Secrets in env vars only. Dependencies pinned, at least two weeks old.
- New behaviour gets a test (`go test ./...`), rules especially. Test names: `TestTower_*`, `TestScrub_*`, `TestHTTP_*`.
- Run `gofmt -w .` and `go vet ./...` before committing.

Where the work stands and what is next (2026-12-24): [HANDOFF.md](HANDOFF.md).
