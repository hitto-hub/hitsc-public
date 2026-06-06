package cli

import (
	"bytes"
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
	if !strings.Contains(out, "_hitsc_sudo_completion") {
		t.Fatalf("bash completion output missing sudo fallback: %s", out)
	}
	if !strings.Contains(out, "doctor problem server snapshot ticket") {
		t.Fatalf("bash completion output missing snapshot command: %s", out)
	}
	if !strings.Contains(out, "list show build validate init") {
		t.Fatalf("bash completion output missing problem init command: %s", out)
	}
	if !strings.Contains(out, "--json --strict") {
		t.Fatalf("bash completion output missing problem validate options: %s", out)
	}
	if !strings.Contains(out, "--template --title --difficulty --kernel --base-rootfs --output") {
		t.Fatalf("bash completion output missing problem init options: %s", out)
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

func TestSnapshotUsageDoesNotOpenStore(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "snapshot", "list"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("snapshot list usage returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "usage: hitsc snapshot list <problem-id>") {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("snapshot usage should not create metadata dir, stat err=%v", err)
	}
}

func TestProblemListDoesNotOpenStore(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "problem", "list"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("problem list returned %d, stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("problem list should not create metadata dir, stat err=%v", err)
	}
}

func TestServerHelpDoesNotOpenStore(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "server", "--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("server help returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "usage: hitsc server") {
		t.Fatalf("help output missing server usage: %s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("server help should not create metadata dir, stat err=%v", err)
	}
}

func TestProblemHelpDoesNotOpenStore(t *testing.T) {
	dataDir := t.TempDir()
	cases := [][]string{
		{"--data-dir", dataDir, "problem", "--help"},
		{"--data-dir", dataDir, "problem", "list", "--help"},
		{"--data-dir", dataDir, "problem", "show", "--help"},
		{"--data-dir", dataDir, "problem", "build", "--help"},
		{"--data-dir", dataDir, "problem", "init", "--help"},
		{"--data-dir", dataDir, "problem", "validate", "--help"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args[2:], "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Main(args, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("help returned %d, stderr=%s", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), "usage: hitsc problem") {
				t.Fatalf("help output missing problem usage: %s", stdout.String())
			}
			if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
				t.Fatalf("problem help should not create metadata dir, stat err=%v", err)
			}
		})
	}
}

func TestProblemInitCreatesScaffold(t *testing.T) {
	dataDir := t.TempDir()
	output := filepath.Join(dataDir, "problems")
	var stdout, stderr bytes.Buffer

	code := Main([]string{
		"--data-dir", dataDir,
		"problem", "init", "demo-001",
		"--output", output,
		"--template", "single-node-topology",
		"--title", "Demo Problem",
		"--kernel", "/tmp/vmlinux",
		"--base-rootfs", "/tmp/base.ext4",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("problem init returned %d, stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("problem init should not create metadata dir, stat err=%v", err)
	}

	var result struct {
		ProblemID  string   `json:"problem_id"`
		Template   string   `json:"template"`
		ProblemDir string   `json:"problem_dir"`
		Files      []string `json:"files"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("problem init did not print JSON: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	problemDir := filepath.Join(output, "demo-001")
	if result.ProblemID != "demo-001" || result.Template != "single-node-topology" || result.ProblemDir != problemDir {
		t.Fatalf("unexpected init result: %+v", result)
	}
	for _, rel := range []string{
		"problem.yaml",
		"README.md",
		filepath.Join("scripts", "build.sh"),
		filepath.Join("scripts", "check.sh"),
		filepath.Join("scripts", "cleanup.sh"),
	} {
		path := filepath.Join(problemDir, rel)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("generated file missing %s: %v", rel, err)
		}
		if strings.HasSuffix(rel, ".sh") && info.Mode()&0111 == 0 {
			t.Fatalf("generated script is not executable: %s mode=%s", rel, info.Mode())
		}
	}

	p, err := model.LoadProblem(filepath.Join(problemDir, "problem.yaml"))
	if err != nil {
		t.Fatalf("generated problem.yaml is not valid: %v", err)
	}
	if p.ID != "demo-001" || p.Title != "Demo Problem" || !p.IsMultiVM() {
		t.Fatalf("unexpected generated problem: %+v", p)
	}

	stdout.Reset()
	stderr.Reset()
	code = Main([]string{"--data-dir", dataDir, "problem", "show", "demo-001"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("generated problem was not readable by problem show: code=%d stderr=%s", code, stderr.String())
	}

	assertScriptFails(t, filepath.Join(problemDir, "scripts", "build.sh"), problemDir)
	assertScriptFails(t, filepath.Join(problemDir, "scripts", "check.sh"))
}

func TestProblemInitTemplatesAreValid(t *testing.T) {
	dataDir := t.TempDir()
	output := filepath.Join(dataDir, "problems")
	for _, tt := range []struct {
		template  string
		isMultiVM bool
	}{
		{template: "single-vm", isMultiVM: false},
		{template: "single-node-topology", isMultiVM: true},
		{template: "multi-vm", isMultiVM: true},
	} {
		t.Run(tt.template, func(t *testing.T) {
			problemID := strings.ReplaceAll(tt.template, "_", "-") + "-demo"
			var stdout, stderr bytes.Buffer
			code := Main([]string{
				"--data-dir", dataDir,
				"problem", "init", problemID,
				"--output", output,
				"--template", tt.template,
				"--kernel", "/tmp/vmlinux",
			}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("problem init returned %d, stderr=%s", code, stderr.String())
			}
			p, err := model.LoadProblem(filepath.Join(output, problemID, "problem.yaml"))
			if err != nil {
				t.Fatalf("generated %s problem.yaml is not valid: %v", tt.template, err)
			}
			if p.IsMultiVM() != tt.isMultiVM {
				t.Fatalf("unexpected topology mode for %s: isMultiVM=%v", tt.template, p.IsMultiVM())
			}
		})
	}
}

func TestProblemInitRejectsExistingDirectory(t *testing.T) {
	dataDir := t.TempDir()
	output := filepath.Join(dataDir, "problems")
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "problem", "init", "demo-001", "--output", output}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("first problem init returned %d, stderr=%s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = Main([]string{"--data-dir", dataDir, "problem", "init", "demo-001", "--output", output}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("second problem init returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "already exists") {
		t.Fatalf("existing directory error should be explicit: %s", stderr.String())
	}
}

func TestProblemInitRejectsUnsafeID(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "problem", "init", "../bad"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("unsafe problem init returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "invalid") {
		t.Fatalf("unsafe id error should be explicit: %s", stderr.String())
	}
}

func TestProblemInitRejectsUnknownTemplate(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "problem", "init", "demo-001", "--template", "wat"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("unknown template returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "unknown problem template") {
		t.Fatalf("unknown template error should be explicit: %s", stderr.String())
	}
}

func TestProblemValidateScaffoldAndReadyProblem(t *testing.T) {
	dataDir := t.TempDir()
	output := filepath.Join(dataDir, "problems")
	kernelPath := filepath.Join(dataDir, "kernels", "vmlinux")
	if err := os.MkdirAll(filepath.Dir(kernelPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kernelPath, []byte("kernel"), 0644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Main([]string{
		"--data-dir", dataDir,
		"problem", "init", "demo-001",
		"--output", output,
		"--template", "single-vm",
		"--kernel", kernelPath,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("problem init returned %d, stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("problem init should not create metadata dir, stat err=%v", err)
	}

	problemDir := filepath.Join(output, "demo-001")
	stdout.Reset()
	stderr.Reset()
	code = Main([]string{"--data-dir", dataDir, "problem", "validate", problemDir, "--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("placeholder problem validate returned %d, want 1; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var report struct {
		Summary struct {
			OK   int `json:"ok"`
			Warn int `json:"warn"`
			Fail int `json:"fail"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("validate did not print JSON: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if report.Summary.Fail == 0 {
		t.Fatalf("placeholder problem should have validation failures: %s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("problem validate should not create metadata dir, stat err=%v", err)
	}

	rootfsPath := filepath.Join(problemDir, "rootfs.base.ext4")
	if err := os.WriteFile(rootfsPath, []byte("rootfs"), 0644); err != nil {
		t.Fatal(err)
	}
	checkPath := filepath.Join(problemDir, "scripts", "check.sh")
	if err := os.WriteFile(checkPath, []byte("#!/usr/bin/env bash\nset -euo pipefail\necho PASS\n"), 0755); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = Main([]string{"--data-dir", dataDir, "problem", "validate", "demo-001"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ready-enough problem validate returned %d, stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "summary:") {
		t.Fatalf("validate table missing summary: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Main([]string{"--data-dir", dataDir, "problem", "validate", "demo-001", "--strict"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("strict validate should fail on scaffold warnings, got %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestProblemValidateRejectsNonRegularFiles(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "demo-001")
	scriptsDir := filepath.Join(problemDir, "scripts")
	kernelPath := filepath.Join(dataDir, "kernels", "vmlinux")
	rootfsPath := filepath.Join(problemDir, "rootfs.base.ext4")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(kernelPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kernelPath, []byte("kernel"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rootfsPath, []byte("rootfs"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(`
id: demo-001
title: Demo
description: Demo
image:
  kernel: `+kernelPath+`
  rootfs_template: `+rootfsPath+`
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: scripts/check.sh
`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(problemDir, "README.md"), 0644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if err := syscall.Mkfifo(filepath.Join(scriptsDir, "check.sh"), 0755); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := Main([]string{"--data-dir", dataDir, "problem", "validate", problemDir, "--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("non-regular problem validate returned %d, want 1; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "not a regular file") {
		t.Fatalf("validate output should mention non-regular files: %s", stdout.String())
	}
}

func TestProblemValidateRejectsProblemYAMLSymlinkToDevice(t *testing.T) {
	if _, err := os.Stat("/dev/zero"); err != nil {
		t.Skip("/dev/zero is not available")
	}
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "demo-001")
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/zero", filepath.Join(problemDir, "problem.yaml")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := Main([]string{"--data-dir", dataDir, "problem", "validate", problemDir, "--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("device symlink validate returned %d, want 1; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "not a regular file") {
		t.Fatalf("validate output should reject device symlink before loading YAML: %s", stdout.String())
	}
}

func assertScriptFails(t *testing.T, path string, args ...string) {
	t.Helper()
	cmd := osexec.Command(path, args...)
	err := cmd.Run()
	if err == nil {
		t.Fatalf("placeholder script should fail: %s", path)
	}
	exitErr, ok := err.(*osexec.ExitError)
	if !ok {
		t.Fatalf("unexpected script error for %s: %v", path, err)
	}
	if exitErr.ExitCode() != 1 {
		t.Fatalf("placeholder script should exit 1: %s exit=%d", path, exitErr.ExitCode())
	}
}

func TestUnknownCommandDoesNotOpenStore(t *testing.T) {
	dataDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Main([]string{"--data-dir", dataDir, "wat"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("unknown command returned %d, stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "metadata")); !os.IsNotExist(err) {
		t.Fatalf("unknown command should not create metadata dir, stat err=%v", err)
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
	want := "ip netns exec hn0123456789 ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o GlobalKnownHostsFile=/dev/null -o LogLevel=ERROR -p 22001 root@10.30.1.2"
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
	want := "ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o GlobalKnownHostsFile=/dev/null -o LogLevel=ERROR root@172.16.10.2"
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
