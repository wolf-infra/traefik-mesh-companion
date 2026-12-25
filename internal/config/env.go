package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ParseBool is the one boolean parser for settings: strconv.ParseBool (1, t, true, 0, f, false)
// in any case.
func ParseBool(s string) (bool, error) {
	return strconv.ParseBool(strings.ToLower(s))
}

// Env reads typed environment variables. An unset or empty variable takes the fallback; one that
// cannot be read is collected, so startup reports every bad variable at once through Err.
type Env struct{ problems []string }

// Err returns every problem seen so far on one line, or nil.
func (e *Env) Err() error {
	if len(e.problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(e.problems, "; "))
}

// Fail records a problem with a variable that was readable but not valid.
func (e *Env) Fail(format string, args ...any) {
	e.problems = append(e.problems, fmt.Sprintf(format, args...))
}

// Bool reads key with ParseBool.
func (e *Env) Bool(key string, fallback bool) bool {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	b, err := ParseBool(raw)
	if err != nil {
		e.Fail("%s=%q is not a boolean (expected true or false, also 1 or 0)", key, raw)
		return fallback
	}
	return b
}

// Int reads key as a base-10 integer no smaller than minimum.
func (e *Env) Int(key string, fallback, minimum int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		e.Fail("%s=%q is not an integer", key, raw)
		return fallback
	}
	if n < minimum {
		e.Fail("%s=%d is too small (minimum %d)", key, n, minimum)
		return fallback
	}
	return n
}

// Duration reads key as a non-negative Go duration (30s, 5m, 1h; a bare 0 is allowed).
func (e *Env) Duration(key string, fallback time.Duration) time.Duration {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		e.Fail("%s=%q is not a duration (expected e.g. 30s, 5m or 1h)", key, raw)
		return fallback
	}
	return d
}

// OneOf records an error unless value, read from key, is one of valid.
func (e *Env) OneOf(key, value string, valid ...string) {
	if slices.Contains(valid, value) {
		return
	}
	expected := strings.Join(valid[:len(valid)-1], ", ") + " or " + valid[len(valid)-1]
	e.Fail("unknown %s %q (expected %s)", key, value, expected)
}

// Redact hides the password of a URL for the startup summary.
func Redact(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "(invalid URL)"
	}
	return u.Redacted()
}
