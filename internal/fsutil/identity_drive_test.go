package fsutil

import (
	"os/exec"
	"strings"
	"testing"
)

func TestRenderIdentityEnvSortsAndRejectsUnsafeInput(t *testing.T) {
	got, err := RenderIdentityEnv(map[string]string{
		"HITSC_TICKET_ID": "tkt-1",
		"HITSC_NODE_NAME": "server",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "HITSC_NODE_NAME=server\nHITSC_TICKET_ID=tkt-1\n"
	if got != want {
		t.Fatalf("RenderIdentityEnv() = %q, want %q", got, want)
	}

	if _, err := RenderIdentityEnv(map[string]string{"bad-key": "x"}); err == nil {
		t.Fatal("RenderIdentityEnv() accepted unsafe key")
	}
	if _, err := RenderIdentityEnv(map[string]string{"HITSC_TICKET_ID": "bad\nvalue"}); err == nil {
		t.Fatal("RenderIdentityEnv() accepted unsafe value")
	}
}

func TestCreateIdentityDriveWritesEnv(t *testing.T) {
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		t.Skip("mkfs.ext4 is required for identity drive test")
	}
	if _, err := exec.LookPath("debugfs"); err != nil {
		t.Skip("debugfs is required for identity drive test")
	}

	path := t.TempDir() + "/identity.ext4"
	if err := CreateIdentityDrive(path, map[string]string{"HITSC_TICKET_ID": "tkt-test"}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("debugfs", "-R", "cat /identity.env", path).CombinedOutput()
	if err != nil {
		t.Fatalf("debugfs cat failed: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "HITSC_TICKET_ID=tkt-test") {
		t.Fatalf("identity.env not written: %s", out)
	}
}
