package auth

import (
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestPasswordHash(t *testing.T) {
	if _, err := HashPassword(""); err == nil {
		t.Fatal("empty password accepted")
	}
	old, _ := bcrypt.GenerateFromPassword([]byte("dari 9router"), 4)
	if !VerifyPassword(string(old), "dari 9router") || VerifyPassword(string(old), "lain") {
		t.Fatal("bcrypt hashes of 9router must work")
	}
	h, err := HashPassword("correct horse")
	if err != nil || !PortableHash(h) {
		t.Fatalf("%q %v", h, err)
	}
	if !VerifyPassword(h, "correct horse") || VerifyPassword(h, "correct horsE") || VerifyPassword("garbage", "x") {
		t.Fatal("verify")
	}
	h2, _ := HashPassword("correct horse")
	if h == h2 {
		t.Fatal("salt must differ")
	}
	// Written by an older 9FlowGo.
	if older := "pbkdf2-sha256$600000$AAECAwQFBgcICQoLDA0ODw$lqWQTC4IyNpCMF28xdfPGOrSY21J9ZUmtgbyZpYoFHM"; !VerifyPassword(older, "correct horse") || VerifyPassword(older, "x") {
		t.Fatal("older hashes must keep working")
	}

}

func TestLimiterSteps(t *testing.T) {
	l, now := NewLimiter(), time.Unix(1_000_000, 0)
	lock := func() time.Duration {
		for i := 0; i < 5; i++ {
			l.Fail("ip", now)
		}
		return l.Locked("ip", now)
	}
	for _, want := range []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		if got := lock(); got != want {
			t.Fatalf("lock %v, want %v", got, want)
		}
		now = now.Add(want)
	}
	now = now.Add(2 * time.Hour)
	if got := lock(); got != 30*time.Second {
		t.Fatalf("an hour without failures must reset the steps, got %v", got)
	}
	l.Success("ip")
	if l.Locked("ip", now) != 0 {
		t.Fatal("success clears")
	}
}

func TestEmailAllowed(t *testing.T) {
	o := OIDCConfig{AllowedEmails: "boss@x.com, @team.org"}
	cases := []struct {
		email    string
		verified bool
		want     bool
	}{{"boss@x.com", true, true}, {"BOSS@x.com", true, true}, {"a@team.org", true, true},
		{"a@team.org", false, false}, {"a@evilteam.org.com", true, false}, {"", true, false}}
	for _, c := range cases {
		if o.EmailAllowed(c.email, c.verified) != c.want {
			t.Fatalf("%+v", c)
		}
	}
	if !(OIDCConfig{}).EmailAllowed("", false) {
		t.Fatal("empty list allows all")
	}
	if (Config{Mode: ModeOIDC}).PasswordEnabled() != true {
		t.Fatal("oidc mode without OIDC configured must keep password login (no lockout)")
	}
}
