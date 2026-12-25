package config

import (
	"testing"
	"time"
)

func TestParseBool(t *testing.T) {
	for _, s := range []string{"1", "t", "T", "true", "TRUE", "True", "tRuE"} {
		if b, err := ParseBool(s); err != nil || !b {
			t.Errorf("ParseBool(%q) = %v, %v; want true", s, b, err)
		}
	}
	for _, s := range []string{"0", "f", "F", "false", "FALSE", "fAlSe"} {
		if b, err := ParseBool(s); err != nil || b {
			t.Errorf("ParseBool(%q) = %v, %v; want false", s, b, err)
		}
	}
	for _, s := range []string{"", "yes", "no", "on", "off", "2", " true", "true "} {
		if _, err := ParseBool(s); err == nil {
			t.Errorf("ParseBool(%q) should fail", s)
		}
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("T_BOOL", "1")
	t.Setenv("T_BAD_BOOL", "yes")
	t.Setenv("T_INT", "-5")
	t.Setenv("T_BAD_INT", "4.2")
	t.Setenv("T_LOW_INT", "-1")
	t.Setenv("T_DUR", "0")
	t.Setenv("T_BAD_DUR", "30")
	t.Setenv("T_EMPTY", "")

	env := &Env{}
	if !env.Bool("T_BOOL", false) || !env.Bool("T_EMPTY", true) || !env.Bool("T_BAD_BOOL", true) {
		t.Error("Bool: wrong value")
	}
	if env.Int("T_INT", 9, -5) != -5 || env.Int("T_EMPTY", 9, 0) != 9 || env.Int("T_BAD_INT", 9, 0) != 9 || env.Int("T_LOW_INT", 9, 0) != 9 {
		t.Error("Int: wrong value")
	}
	if env.Duration("T_DUR", time.Hour) != 0 || env.Duration("T_EMPTY", time.Hour) != time.Hour || env.Duration("T_BAD_DUR", time.Hour) != time.Hour {
		t.Error("Duration: wrong value")
	}
	env.OneOf("T_MODE", "server", "server", "client")
	env.OneOf("T_MODE", "srv", "server", "client")

	want := `T_BAD_BOOL="yes" is not a boolean (expected true or false, also 1 or 0); ` +
		`T_BAD_INT="4.2" is not an integer; ` +
		`T_LOW_INT=-1 is too small (minimum 0); ` +
		`T_BAD_DUR="30" is not a duration (expected e.g. 30s, 5m or 1h); ` +
		`unknown T_MODE "srv" (expected server or client)`
	if err := env.Err(); err == nil || err.Error() != want {
		t.Errorf("Err() =\n%v\nwant\n%s", err, want)
	}
	if err := (&Env{}).Err(); err != nil {
		t.Errorf("an Env without failures: Err() = %v", err)
	}
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"http://bridge:8080":            "http://bridge:8080",
		"https://user:s3cret@kuma.lan/": "https://user:xxxxx@kuma.lan/",
		"http://[::1":                   "(invalid URL)",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}
