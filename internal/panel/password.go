package panel

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// hashParams are the argon2id cost settings.
type hashParams struct {
	time, memory uint32
	threads      uint8
}

var defaultParams = hashParams{time: 3, memory: 64 << 10, threads: 2}

var b64 = base64.RawStdEncoding

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system random source is gone
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashPassword(password string, p hashParams) string {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	key := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, 32)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.memory, p.time, p.threads,
		b64.EncodeToString(salt), b64.EncodeToString(key))
}

func checkPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var p hashParams
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil {
		return false
	}
	salt, err1 := b64.DecodeString(parts[4])
	want, err2 := b64.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func passwordRules(password string) error {
	if len(password) < 10 {
		return errors.New("the password must be at least 10 characters")
	}
	if len(password) > 200 {
		return errors.New("the password is too long")
	}
	return nil
}

// limiter blocks an address or account after too many failed secrets.
type limiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
	swept    time.Time
}

const (
	maxFailures = 8
	// An account allows more than one address does, so that a single device
	// cannot lock its owner out.
	maxUserFailures = 3 * maxFailures
	failureWindow   = 5 * time.Minute
)

// limit is how many failures one key may collect within the window.
type limit struct {
	key string
	max int
}

func (l *limiter) recent(key string, now time.Time) []time.Time {
	list := l.failures[key]
	for len(list) > 0 && now.Sub(list[0]) > failureWindow {
		list = list[1:]
	}
	if len(list) == 0 {
		delete(l.failures, key)
	} else {
		l.failures[key] = list
	}
	return list
}

// attempt reserves a try against every limit, reporting false if one of them is
// used up. Call release after a success; otherwise the try counts as a failure.
// A success takes back only its own try, so it cannot clear earlier failures.
func (l *limiter) attempt(now time.Time, limits ...limit) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		l.failures = map[string][]time.Time{}
	}
	// Forget keys that nobody has tried again.
	if now.Sub(l.swept) > failureWindow {
		for key := range l.failures {
			l.recent(key, now)
		}
		l.swept = now
	}
	for _, m := range limits {
		if len(l.recent(m.key, now)) >= m.max {
			return nil, false
		}
	}
	for _, m := range limits {
		l.failures[m.key] = append(l.failures[m.key], now)
	}
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, m := range limits {
			l.remove(m.key, now)
		}
	}, true
}

func (l *limiter) remove(key string, at time.Time) {
	list := l.failures[key]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Equal(at) {
			list = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(l.failures, key)
	} else {
		l.failures[key] = list
	}
}
