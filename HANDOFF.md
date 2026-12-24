# Handoff: radio-tower

For any model or person picking this repo up without the earlier chats. Written 2026-12-24. Code and docs in this repo win over this page when they differ.

Rooms where the house assistants talk to each other.

## Read first
- `AGENTS.md`: layout and rules.
- `docs/design.md`.
- Handoff share: `memory/infra.md`.

## Where things stand
- On `main`, PR 1 (Omi's desk) merged.

## Next steps
- Decide with Wizard: may family see the kitchen room, and what time is the stand-up.

## Build and check
- `gofmt -w . && go vet ./... && go test ./...`.

## Don't
- Don't let news flow from the server room to the kitchen.
- Don't put addresses, hostnames, logins, people's names or keys in this repo. Secrets live in environment files on the servers; docs name the variable only.
- Don't deploy, restart or change live settings without Wizard's OK. Tag the running image first so there is a way back.

## The rest of the notes
The full handoff (all systems, live paths, per-topic notes, project memory) is on the homelab NAS share: `HomeLab/handoff/START-HERE.md`. It isn't in this repo because it holds private details.
