package tower

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var centerPages = map[string]string{
	"README.md":         "# C.E.N.T.E.R\n\nThe map of the house.\n",
	"docs/overview.md":  "# Overview\n\nEverything on one page.\n",
	"docs/ports.md":     "# Ports\n\n| App | Port |\n|---|---|\n| Radio Tower | 8170 |\n| T.I.T.A.N | 8130 |\n",
	"systems/titan.md":  "# T.I.T.A.N\n\nStatus board for friends and family.\n\n## Talks to\n\nRadio Tower over the run gateway.\n",
	"systems/notes.txt": "not markdown",
}

func centerDir(t *testing.T) string {
	dir := t.TempDir()
	for p, s := range centerPages {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(dir, p), []byte(s), 0o644)
	}
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.WriteFile(filepath.Join(dir, ".git", "secret.md"), []byte("# hidden"), 0o644)
	return dir
}

func TestHelp_LoadsCenterFromAFolder(t *testing.T) {
	h := &Help{Dir: centerDir(t)}
	if err := h.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	list := h.List()
	if len(list) != 4 || list[0].Path != "README.md" || list[0].Group != "Start here" || list[len(list)-1].Group != "Systems" {
		t.Fatalf("list: %+v", list)
	}
	if _, _, ok := h.Page(".git/secret.md"); ok {
		t.Fatal("dot folders are never read")
	}
	for _, bad := range []string{"../etc/passwd.md", "/etc/x.md", "systems/notes.txt"} {
		if _, _, ok := h.Page(bad); ok {
			t.Errorf("%s should not be a page", bad)
		}
	}
	hits := h.Search("who does titan talk to", 3)
	if len(hits) == 0 || hits[0].Path != "systems/titan.md" {
		t.Fatalf("search: %+v", hits)
	}
	if hits := h.Search("what port is radio tower on", 3); len(hits) == 0 || hits[0].Path != "docs/ports.md" || !strings.Contains(hits[0].Snippet, "8170") {
		t.Fatalf("search ports: %+v", hits)
	}
}

func TestHelp_LoadsCenterFromTheArchive(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for p, s := range centerPages {
		tw.WriteHeader(&tar.Header{Name: "C.E.N.T.E.R-main/" + p, Mode: 0o644, Size: int64(len(s)), Typeflag: tar.TypeReg})
		tw.Write([]byte(s))
	}
	tw.WriteHeader(&tar.Header{Name: "C.E.N.T.E.R-main/../../escape.md", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(buf.Bytes()) }))
	defer srv.Close()
	h := &Help{Archive: srv.URL}
	if err := h.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.List()) != 4 {
		t.Fatalf("pages: %+v", h.List())
	}
	// A failed refresh keeps what it had.
	srv.Close()
	if err := h.Load(context.Background()); err == nil || len(h.List()) != 4 || h.Status()["error"] == "" {
		t.Fatalf("a failed refresh keeps the pages: %v %+v", err, h.Status())
	}
}

func TestTower_AtCenterAnswersInAnyRoom(t *testing.T) {
	h := &Help{Dir: centerDir(t)}
	h.Load(context.Background())
	w := newWorld(t, func(c *Config) { c.Help = h })
	ctx := context.Background()
	w.T.SetModels(ctx, false) // the plain list; with model calls on, Argos writes it from the pages
	w.T.Post(ctx, "faith", In{Room: Kitchen, Text: "@center what port is titan on?"})
	ps := w.posts(t, Kitchen)
	if len(ps) != 2 || ps[1].Desk != Self || ps[1].Kind != KindAnswer || !strings.Contains(ps[1].Text, "systems/titan.md") {
		t.Fatalf("@center answer: %+v", ps)
	}
	// An answer that mentions @center is never routed again.
	if ps := w.posts(t, Kitchen); len(ps) != 2 {
		t.Fatalf("no loops: %+v", ps)
	}
	w.T.Post(ctx, Wizard, In{Room: Office, Text: "@center zzzz qqqq"})
	if ps := w.posts(t, Office); ps[len(ps)-1].Kind != KindNote || !strings.Contains(ps[len(ps)-1].Text, "nothing on that") {
		t.Fatalf("no match: %+v", ps)
	}
}

func TestHTTP_HelpForDesksAndTheLeader(t *testing.T) {
	h := &Help{Dir: centerDir(t)}
	h.Load(context.Background())
	w := newWorld(t, func(c *Config) { c.Help = h })
	hd := w.T.Handler()
	if r := do(t, hd, "GET", "/v1/help", "", nil); r.Code != 401 {
		t.Fatalf("help needs a key or a sign-in: %d", r.Code)
	}
	if r := do(t, hd, "GET", "/v1/help/search?q=ports", "faith-key-0123456789abcdef", nil); r.Code != 200 || !strings.Contains(r.Body.String(), "docs/ports.md") {
		t.Fatalf("search: %d %s", r.Code, r.Body)
	}
	if r := do(t, hd, "GET", "/v1/help/page?path=../../etc/passwd", "faith-key-0123456789abcdef", nil); r.Code != 404 {
		t.Fatalf("no paths outside: %d", r.Code)
	}
	call := func(tool string, args map[string]any) string {
		r := do(t, hd, "POST", "/mcp", "auto-key-0123456789abcdefgh", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		return r.Body.String()
	}
	if s := call("radio_help_search", map[string]any{"query": "titan"}); !strings.Contains(s, "systems/titan.md") {
		t.Fatalf("mcp search: %s", s)
	}
	if s := call("radio_help_read", map[string]any{"path": "systems/titan.md"}); !strings.Contains(s, "Status board") {
		t.Fatalf("mcp read: %s", s)
	}
}
