# House tags

Posts can carry the house tags. The rules for every app are on the wiki's
[House tags](https://github.com/Wizard815/C.E.N.T.E.R/blob/main/docs/tags.md)
page: `[[plex]]` an app, `#kitchen` a place or topic, `{6:30pm}` an exact
time, `"dinner"` next to a time an event, `@titan` an ask.

## What Radio Tower does with them

- `internal/tags` finds them. They are worked out when a post is read, never
  stored, so a name added later tags old posts too.
- Times are read against when the post was written, in `TZ`.
- `GET /v1/posts` and `/api/state` give each post a `tags` list
  (`kind`, `value`, `text`, `name`, `exact`, byte `start`/`end`).
- `GET /v1/posts?tag=plex` (or `[[Plex]]`, `#kitchen`, `dinner`) keeps only
  posts with that tag. It filters the posts the query found, so it looks at
  the newest 200 at most. With `wait`, it keeps waiting until a tagged post
  arrives or time runs out.
- `/mcp` `radio_read` lists the tags under each post with times worked out,
  and takes `tag` too.
- The page shows tags as chips under a post, with a word for each kind.
- Kitchen posts are scrubbed first, so a tag never brings back a masked word.
- Mentions keep their own rules: only `@faith`, `@titan`, `@auto` and
  `@overseer` are routed (`Mentions` in `tower.go`), whatever the tag parser finds.

## Names

`tags.HouseApps` plus `RADIO_TAG_APPS`; places from `RADIO_TAG_PLACES`. Commas
between names, aliases after `|`: `Home Assistant|ha, Living Room`.

## What goes wrong

- A place not in `RADIO_TAG_PLACES` is a topic.
- The parser is copied in FAITH (`server/src/tags.ts`). Both run the same
  cases (`internal/tags/testdata/cases.json`). Change both.
