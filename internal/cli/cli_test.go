package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hitto/hitsc/internal/model"
)

func TestCompletionBashDoesNotOpenStore(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "completion", "bash"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("completion returned %d, stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "complete -F _hitsc_completion hitsc") {
		t.Fatalf("bash completion output missing registration: %s", out)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("completion should not create metadata dir, stat err=%v", err)
	}
}

func TestCompletionRejectsUnknownShell(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code := Main([]string{"completion", "powershell"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("completion returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "unknown completion shell") {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}
}

func TestDoctorDoesNotOpenStore(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "doctor", "--json"}, &stdout, &stderr)
	if code != 0 && code != 1 {
		t.Fatalf("doctor returned %d, stderr=%s", code, stderr.String())
	}
	var doc struct {
		Checks  []map[string]any `json:"checks"`
		Summary map[string]any   `json:"summary"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("doctor did not print JSON: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if len(doc.Checks) == 0 {
		t.Fatalf("doctor printed no checks: %s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("doctor should not create metadata dir, stat err=%v", err)
	}
}

func TestDoctorStrictKeepsWarnStatus(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "doctor", "--strict", "--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor --strict returned %d, stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	var doc struct {
		Checks []struct {
			Status string `json:"status"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("doctor did not print JSON: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	for _, check := range doc.Checks {
		if check.Status == "WARN" {
			return
		}
	}
	t.Fatalf("doctor --strict should keep WARN status in output: %s", stdout.String())
}

func TestSSHCommandTextIncludesNonDefaultPort(t *testing.T) {
	state := &model.InstanceState{
		Namespace: "hn0123456789",
		SSHUser:   "root",
		SSHPort:   22001,
		GuestIP:   "10.30.1.2",
	}
	got := sshCommandText(state)
	want := "ip netns exec hn0123456789 ssh -p 22001 root@10.30.1.2"
	if got != want {
		t.Fatalf("unexpected ssh command: got %q want %q", got, want)
	}
}

func TestSSHCommandTextOmitsDefaultPort(t *testing.T) {
	state := &model.InstanceState{
		SSHUser: "root",
		SSHPort: 22,
		GuestIP: "172.16.10.2",
	}
	got := sshCommandText(state)
	want := "ssh root@172.16.10.2"
	if got != want {
		t.Fatalf("unexpected ssh command: got %q want %q", got, want)
	}
}

func TestTicketIssueAndList(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "nginx-001")
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	problemYAML := `
id: nginx-001
title: nginx broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: /bin/true
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Main([]string{"--data-dir", dataDir, "ticket", "issue", "nginx-001", "--assign-to", "hitto"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ticket issue returned %d, stderr=%s", code, stderr.String())
	}
	var ticket model.Ticket
	if err := json.Unmarshal(stdout.Bytes(), &ticket); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ticket.ID, "tkt-") || ticket.AssignedUserID != "hitto" {
		t.Fatalf("unexpected ticket: %+v", ticket)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "tickets", ticket.ID, "ticket.json")); err != nil {
		t.Fatalf("ticket.json was not written: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = Main([]string{"--data-dir", dataDir, "ticket", "list", "--user", "hitto"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ticket list returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), ticket.ID) {
		t.Fatalf("ticket list did not include issued ticket:\n%s", stdout.String())
	}
}
