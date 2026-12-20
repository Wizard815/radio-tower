// Package store is Radio Tower's SQLite: posts, Wizard's login, sessions,
// settings and the small cursors the watchers keep.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/wizard815/radiotower/internal/tags"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type DB struct{ *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS posts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  room TEXT NOT NULL,
  thread INTEGER NOT NULL DEFAULT 0,
  desk TEXT NOT NULL,
  kind TEXT NOT NULL,
  text TEXT NOT NULL,
  held INTEGER NOT NULL DEFAULT 0,
  hold_why TEXT NOT NULL DEFAULT '',
  ref TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS posts_room ON posts(room, id);
CREATE INDEX IF NOT EXISTS posts_thread ON posts(thread);
CREATE TABLE IF NOT EXISTS users (name TEXT PRIMARY KEY, hash TEXT NOT NULL,
  failed INTEGER NOT NULL DEFAULT 0, locked_until INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS sessions (hash TEXT PRIMARY KEY, name TEXT NOT NULL, expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`

func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	d, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if _, err := d.Exec(schema); err != nil {
		return nil, fmt.Errorf("setting up %s: %v", path, err)
	}
	return &DB{d}, nil
}

// Post is one message in a room.
type Post struct {
	ID      int64  `json:"id"`
	Room    string `json:"room"`
	Thread  int64  `json:"thread,omitempty"` // the first post of its thread; 0 = starts one
	Desk    string `json:"desk"`             // who said it: faith, titan, auto, overseer, hermes, omi, radio-tower, wizard
	Kind    string `json:"kind"`             // news, ask, answer, handoff, note, standup
	Text    string `json:"text"`
	Held    bool   `json:"held,omitempty"` // waiting for Wizard: only Wizard sees it
	HoldWhy string `json:"hold_why,omitempty"`
	Ref     string `json:"ref,omitempty"` // a link to the thing it is about (a run id, a proposal)
	Created int64  `json:"created"`       // unix seconds

	// Tags are worked out from the text when a post is read (Tower.Tagged),
	// never stored: a new app or place name tags old posts too.
	Tags []tags.Tag `json:"tags,omitempty"`
}

const cols = `id, room, thread, desk, kind, text, held, hold_why, ref, created`

func scan(r interface{ Scan(...any) error }) (Post, error) {
	var p Post
	var held int
	err := r.Scan(&p.ID, &p.Room, &p.Thread, &p.Desk, &p.Kind, &p.Text, &held, &p.HoldWhy, &p.Ref, &p.Created)
	p.Held = held == 1
	return p, err
}

func (d *DB) Add(ctx context.Context, p Post) (Post, error) {
	if p.Created == 0 {
		p.Created = time.Now().Unix()
	}
	held := 0
	if p.Held {
		held = 1
	}
	res, err := d.ExecContext(ctx, `INSERT INTO posts(room, thread, desk, kind, text, held, hold_why, ref, created) VALUES(?,?,?,?,?,?,?,?,?)`,
		p.Room, p.Thread, p.Desk, p.Kind, p.Text, held, p.HoldWhy, p.Ref, p.Created)
	if err != nil {
		return p, err
	}
	p.ID, _ = res.LastInsertId()
	return p, nil
}

func (d *DB) Get(ctx context.Context, id int64) (Post, error) {
	p, err := scan(d.QueryRowContext(ctx, `SELECT `+cols+` FROM posts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// Query picks posts. Rooms empty = every room.
type Query struct {
	Rooms     []string
	After     int64 // posts with a larger id
	Since     int64 // unix seconds
	Thread    int64
	Kind      string
	WithHeld  bool
	OnlyHeld  bool
	Limit     int
	NewestTop bool
}

func (d *DB) List(ctx context.Context, q Query) ([]Post, error) {
	var where []string
	var args []any
	if len(q.Rooms) > 0 {
		where = append(where, "room IN ("+strings.TrimSuffix(strings.Repeat("?,", len(q.Rooms)), ",")+")")
		for _, r := range q.Rooms {
			args = append(args, r)
		}
	}
	if q.After > 0 {
		where = append(where, "id > ?")
		args = append(args, q.After)
	}
	if q.Since > 0 {
		where = append(where, "created >= ?")
		args = append(args, q.Since)
	}
	if q.Thread > 0 {
		where = append(where, "(id = ? OR thread = ?)")
		args = append(args, q.Thread, q.Thread)
	}
	if q.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, q.Kind)
	}
	switch {
	case q.OnlyHeld:
		where = append(where, "held = 1")
	case !q.WithHeld:
		where = append(where, "held = 0")
	}
	s := `SELECT ` + cols + ` FROM posts`
	if len(where) > 0 {
		s += " WHERE " + strings.Join(where, " AND ")
	}
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 200
	}
	if q.NewestTop {
		s += fmt.Sprintf(" ORDER BY id DESC LIMIT %d", q.Limit)
	} else {
		s += fmt.Sprintf(" ORDER BY id ASC LIMIT %d", q.Limit)
	}
	rows, err := d.QueryContext(ctx, s, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Post
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// CountBy counts a desk's posts since a time (the hourly brake).
func (d *DB) CountBy(ctx context.Context, desk string, since int64) (n int) {
	d.QueryRowContext(ctx, `SELECT COUNT(*) FROM posts WHERE desk=? AND created >= ?`, desk, since).Scan(&n)
	return
}

// DeskReplies counts posts by assistants (not Wizard) in a thread.
func (d *DB) DeskReplies(ctx context.Context, thread int64) (n int) {
	d.QueryRowContext(ctx, `SELECT COUNT(*) FROM posts WHERE thread=? AND desk <> 'wizard'`, thread).Scan(&n)
	return
}

// Release lets a held post out; Drop deletes it.
func (d *DB) Release(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `UPDATE posts SET held=0, hold_why='' WHERE id=? AND held=1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (d *DB) Drop(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `DELETE FROM posts WHERE id=? AND held=1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- settings ----

func (d *DB) Setting(ctx context.Context, key string) string {
	var v string
	d.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	return v
}

func (d *DB) SetSetting(ctx context.Context, key, value string) error {
	_, err := d.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// ---- users and sessions (one account: Wizard's) ----

type User struct {
	Name        string
	Hash        string
	Failed      int
	LockedUntil int64
}

func (d *DB) SetUser(ctx context.Context, name, hash string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM users WHERE name <> ?`, name); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `INSERT INTO users(name, hash) VALUES(?, ?) ON CONFLICT(name) DO UPDATE SET hash=excluded.hash, failed=0, locked_until=0`, name, hash)
	return err
}

func (d *DB) GetUser(ctx context.Context, name string) (*User, error) {
	u := &User{}
	err := d.QueryRowContext(ctx, `SELECT name, hash, failed, locked_until FROM users WHERE name=?`, name).Scan(&u.Name, &u.Hash, &u.Failed, &u.LockedUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (d *DB) SetFailed(ctx context.Context, name string, failed int, until int64) {
	d.ExecContext(ctx, `UPDATE users SET failed=?, locked_until=? WHERE name=?`, failed, until, name)
}

func (d *DB) AddSession(ctx context.Context, hash, name string, exp time.Time) error {
	d.ExecContext(ctx, `DELETE FROM sessions WHERE expires < ?`, time.Now().Unix())
	_, err := d.ExecContext(ctx, `INSERT INTO sessions(hash, name, expires) VALUES(?, ?, ?)`, hash, name, exp.Unix())
	return err
}

func (d *DB) SessionUser(ctx context.Context, hash string) (string, error) {
	var name string
	err := d.QueryRowContext(ctx, `SELECT name FROM sessions WHERE hash=? AND expires > ?`, hash, time.Now().Unix()).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

func (d *DB) DropSession(ctx context.Context, hash string) {
	d.ExecContext(ctx, `DELETE FROM sessions WHERE hash=?`, hash)
}

func (d *DB) DropSessions(ctx context.Context) {
	d.ExecContext(ctx, `DELETE FROM sessions`)
}
