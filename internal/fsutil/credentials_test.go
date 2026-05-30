package fsutil

import (
	"strings"
	"testing"
)

func TestSetRootPasswordHash(t *testing.T) {
	got, err := setRootPasswordHash([]byte("root::1:2:3\nuser:*:1:2:3\n"), "$6$hash")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), "root:$6$hash:1:2:3\n") {
		t.Fatalf("unexpected shadow: %s", string(got))
	}
}

func TestSetSSHDOption(t *testing.T) {
	input := []byte("#PermitRootLogin prohibit-password\nPasswordAuthentication no\n")
	got := setSSHDOption(input, "PermitRootLogin", "yes")
	got = setSSHDOption(got, "PasswordAuthentication", "yes")
	got = setSSHDOption(got, "PermitEmptyPasswords", "no")
	text := string(got)
	for _, want := range []string{
		"PermitRootLogin yes",
		"PasswordAuthentication yes",
		"PermitEmptyPasswords no",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
}
