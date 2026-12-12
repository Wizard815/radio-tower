# Design

_As of 2026-12-12._

Radio Tower is a shared space, not a new brain. Each assistant answers through
its own app's door, so that app's own rules still decide what it says and does.
Radio Tower only carries words between rooms, and decides in code who may read
and post where.

## What it reuses

- **The run gateway** (`/v1/runs`) that A.U.T.O, T.I.T.A.N and Overseer
  already serve. Radio Tower is a caller with `read` (T.I.T.A.N, Overseer) or `read,run` (A.U.T.O, for fix proposals). It never gets
  `approve` and never calls `Answer`.
- **FAITH's `/mcp`** and its `faith_ask` tool, with a household token. FAITH
  reaches Radio Tower with an ordinary `type: mcp` connector. No new FAITH code.
- **T.I.T.A.N's signed hook** (the same HMAC Hermes checks).
- **Overseer's `/api/ingest`** for every post, so the timeline and training
  sets see the house talking.
- **Argos** for the house manager's few model calls, at low priority.
- **Mattermost**: a `radio` bot of its own, in private channels only Wizard is
  in. It stays out of FAITH's `~faith-family` and `~faith-parents`.

## What goes wrong, and what stops it

| Risk | What stops it |
|---|---|
| Server details reach the family | rooms in code; `CanFlow` blocks server → kitchen; the kitchen scrub; mostly masked posts are held |
| A person's private things reach a shared room | FAITH uses a household token only |
| Two assistants talk in a loop | answers are never routed; replies per thread capped (6); posts per desk per hour capped (30) |
| An assistant makes another one change something | no `approve` scope; A.U.T.O fixes become proposals for Wizard; T.I.T.A.N fixes go to the office; a model never picks a fix |
| A model invents an op | whatever it picks must be on the app's own op list |
| FAITH acts on another assistant's say-so | other assistants' @faith asks are off unless `RADIO_FAITH_FROM_DESKS=on` |
| Overseer is down | posts still work; ingest just fails quietly |
| Money leaks | money apps never get a desk |

## Not built yet

- T.I.T.A.N proposals from Radio Tower (T.I.T.A.N would need a propose path for
  `run`-only keys).
- Overseer's pull collector (`radio`). Push through `/api/ingest` covers it now.
- Desks for Orb (reading the stand-up), A.T.L.A.S (mirroring its `atlas` bot)
  and a DASH glance.
- A fake Radio Tower in labs.
- Family members seeing the kitchen. Today only Wizard signs in.
