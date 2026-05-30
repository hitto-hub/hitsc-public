package safety

import (
	"path/filepath"
	"testing"
)

func TestValidateID(t *testing.T) {
	valid := []string{"nginx-001", "user_a", "A.1"}
	for _, id := range valid {
		if err := ValidateID("id", id); err != nil {
			t.Fatalf("expected %q to be valid: %v", id, err)
		}
	}
	invalid := []string{"", "../x", "x/../y", "-bad", "bad/slash"}
	for _, id := range invalid {
		if err := ValidateID("id", id); err == nil {
			t.Fatalf("expected %q to be invalid", id)
		}
	}
}

func TestSafeJoinRejectsEscape(t *testing.T) {
	base := t.TempDir()
	if _, err := SafeJoin(base, "ok", "child"); err != nil {
		t.Fatalf("safe join failed: %v", err)
	}
	target := filepath.Join(base, "..", "escape")
	if err := EnsureUnder(target, base); err == nil {
		t.Fatalf("expected escape to be rejected")
	}
}
