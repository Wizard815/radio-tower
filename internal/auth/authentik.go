package auth

// Authentik header sign-in. The reverse proxy (NPM) asks Authentik about every
// request to a gated host and passes who is signed in as X-authentik-* headers,
// plus a shared secret, X-Authentik-Gate, that only NPM knows. Headers without
// the right secret are ignored, so another container can't pose as the proxy.

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// Authentik checks the proxy's headers. Zero value: header sign-in is off.
type Authentik struct {
	Secret string   // RADIO_AUTHENTIK_GATE_SECRET; "" turns header sign-in off
	Users  []string // Authentik usernames allowed in; empty = anyone in group Group
	Group  string   // required Authentik group (default "admin")
}

// AuthentikUser is who the proxy says is signed in.
type AuthentikUser struct {
	Username, Email, Name string
	Groups                []string
}

// In reports whether the user is in group g.
func (u AuthentikUser) In(g string) bool {
	for _, x := range u.Groups {
		if x == g {
			return true
		}
	}
	return false
}

// From returns the signed-in Authentik user, if the request really came
// through the gate.
func (a Authentik) From(r *http.Request) (AuthentikUser, bool) {
	if a.Secret == "" {
		return AuthentikUser{}, false
	}
	got := r.Header.Get("X-Authentik-Gate")
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(a.Secret)) != 1 {
		return AuthentikUser{}, false
	}
	u := AuthentikUser{
		Username: strings.TrimSpace(r.Header.Get("X-Authentik-Username")),
		Email:    strings.TrimSpace(r.Header.Get("X-Authentik-Email")),
		Name:     strings.TrimSpace(r.Header.Get("X-Authentik-Name")),
	}
	if u.Username == "" {
		return AuthentikUser{}, false
	}
	for _, g := range strings.Split(r.Header.Get("X-Authentik-Groups"), "|") {
		if g = strings.TrimSpace(g); g != "" {
			u.Groups = append(u.Groups, g)
		}
	}
	return u, true
}

// Owner reports whether the proxy says the owner is signed in: the right
// group, and the username on the list when there is one.
func (a Authentik) Owner(r *http.Request) bool {
	u, ok := a.From(r)
	if !ok {
		return false
	}
	g := a.Group
	if g == "" {
		g = "admin"
	}
	if !u.In(g) {
		return false
	}
	if len(a.Users) == 0 {
		return true
	}
	for _, n := range a.Users {
		if strings.EqualFold(n, u.Username) {
			return true
		}
	}
	return false
}
