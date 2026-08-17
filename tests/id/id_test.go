package id_test

import (
	"regexp"
	"testing"

	"opencode-ai-free-proxy-golang/internal/id"
)

var idRe = regexp.MustCompile(`^(msg|ses)_[0-9a-zA-Z]{24}$`)

const charset = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

func inCharset(c byte) bool {
	for i := 0; i < len(charset); i++ {
		if charset[i] == c {
			return true
		}
	}
	return false
}

func TestGenerateIDMsgPrefix(t *testing.T) {
	got := id.GenerateID("msg")
	if !idRe.MatchString(got) {
		t.Fatalf("GenerateID(\"msg\") = %q, want match %v", got, idRe)
	}
}

func TestGenerateIDSesPrefix(t *testing.T) {
	got := id.GenerateID("ses")
	if !idRe.MatchString(got) {
		t.Fatalf("GenerateID(\"ses\") = %q, want match %v", got, idRe)
	}
}

func TestGenerateIDTwoCallsDiffer(t *testing.T) {
	if id.GenerateID("msg") == id.GenerateID("msg") {
		t.Fatal("two GenerateID(\"msg\") calls produced identical IDs")
	}
	if id.GenerateID("ses") == id.GenerateID("ses") {
		t.Fatal("two GenerateID(\"ses\") calls produced identical IDs")
	}
}

// Bonus: 1000 calls — no collisions, every ID matches the format, every
// character lies in the base62 charset, and the union of all emitted
// characters covers the entire charset (a modulo-bias defect would make some
// characters statistically dominant and others missing).
func TestGenerateIDNoCollisionsAndCharset(t *testing.T) {
	const n = 1000
	seen := make(map[string]bool, n)
	charSeen := make(map[byte]bool)
	const bodyOffset = len("msg_")
	for i := 0; i < n; i++ {
		got := id.GenerateID("msg")
		if !idRe.MatchString(got) {
			t.Fatalf("GenerateID output %q does not match %v", got, idRe)
		}
		if seen[got] {
			t.Fatalf("collision: %q generated twice in %d calls", got, n)
		}
		seen[got] = true
		for j := 0; j < 24; j++ {
			c := got[bodyOffset+j]
			if !inCharset(c) {
				t.Fatalf("ID %q contains %q outside base62 charset", got, c)
			}
			charSeen[c] = true
		}
	}
	for i := 0; i < len(charset); i++ {
		if !charSeen[charset[i]] {
			t.Fatalf("charset char %q never appeared in %d IDs (suspicious bias)", charset[i], n)
		}
	}
}
