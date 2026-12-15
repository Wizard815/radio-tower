// Package auth is Radio Tower's one login (Wizard's): scrypt password
// hashes, a lockout after failed tries, and sessions kept as hashes.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wizard815/radiotower/internal/store"
	"golang.org/x/crypto/scrypt"
)

const sN, sR, sP, keyLen = 1 << 15, 8, 1, 32

// SessionLife is how long a sign-in lasts.
const SessionLife = 14 * 24 * time.Hour

const maxFails, lockFor = 5, 15 * time.Minute

func Hash(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k, err := scrypt.Key([]byte(pw), salt, sN, sR, sP, keyLen)
	if err != nil {
		return "", err
	}
	e := base64.RawStdEncoding
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s", sN, sR, sP, e.EncodeToString(salt), e.EncodeToString(k)), nil
}

func Verify(hash, pw string) bool {
	p := strings.Split(hash, "$")
	if len(p) != 6 || p[0] != "scrypt" {
		return false
	}
	n, _ := strconv.Atoi(p[1])
	r, _ := strconv.Atoi(p[2])
	q, _ := strconv.Atoi(p[3])
	e := base64.RawStdEncoding
	salt, err1 := e.DecodeString(p[4])
	want, err2 := e.DecodeString(p[5])
	if err1 != nil || err2 != nil || n == 0 {
		return false
	}
	got, err := scrypt.Key([]byte(pw), salt, n, r, q, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

var dummy, _ = Hash("not-a-real-password")

// CheckPassword is the one rule: at least 12 characters.
func CheckPassword(pw string) error {
	if len([]rune(pw)) < 12 {
		return errors.New("use at least 12 characters")
	}
	return nil
}

// SetPassword makes (or replaces) Wizard's account and signs out every session.
func SetPassword(ctx context.Context, db *store.DB, name, pw string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("give a name")
	}
	if err := CheckPassword(pw); err != nil {
		return err
	}
	h, err := Hash(pw)
	if err != nil {
		return err
	}
	if err := db.SetUser(ctx, name, h); err != nil {
		return err
	}
	db.DropSessions(ctx)
	return nil
}

var errLogin = errors.New("that name and password don't match")

// Login checks a password and returns a new session token.
func Login(ctx context.Context, db *store.DB, name, pw string) (string, error) {
	u, err := db.GetUser(ctx, strings.TrimSpace(name))
	if err != nil {
		Verify(dummy, pw)
		return "", errLogin
	}
	now := time.Now()
	if u.LockedUntil > now.Unix() {
		return "", fmt.Errorf("too many tries; wait until %s", time.Unix(u.LockedUntil, 0).Format("15:04"))
	}
	if !Verify(u.Hash, pw) {
		f := u.Failed + 1
		var until int64
		if f >= maxFails {
			until, f = now.Add(lockFor).Unix(), 0
		}
		db.SetFailed(ctx, u.Name, f, until)
		return "", errLogin
	}
	db.SetFailed(ctx, u.Name, 0, 0)
	tok := NewToken()
	if err := db.AddSession(ctx, HashToken(tok), u.Name, now.Add(SessionLife)); err != nil {
		return "", err
	}
	return tok, nil
}

// SessionFor starts a session for an existing account without a password.
// Only for a caller already proven by Authentik (see Authentik.Owner).
func SessionFor(ctx context.Context, db *store.DB, name string) (string, error) {
	u, err := db.GetUser(ctx, strings.TrimSpace(name))
	if err != nil {
		return "", errLogin
	}
	tok := NewToken()
	if err := db.AddSession(ctx, HashToken(tok), u.Name, time.Now().Add(SessionLife)); err != nil {
		return "", err
	}
	return tok, nil
}

func NewToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func HashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}
