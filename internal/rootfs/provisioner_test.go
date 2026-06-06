package rootfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewSelectsProvisioners(t *testing.T) {
	tests := []struct {
		backend string
		want    string
	}{
		{"", BackendCurrent},
		{"current", BackendCurrent},
		{"copy", BackendCopy},
		{"reflink", BackendReflink},
		{" ReFlInK ", BackendReflink},
	}
	for _, tt := range tests {
		p, err := New(tt.backend)
		if err != nil {
			t.Fatalf("New(%q): %v", tt.backend, err)
		}
		if p.Name() != tt.want {
			t.Fatalf("New(%q).Name() = %q, want %q", tt.backend, p.Name(), tt.want)
		}
	}
}

func TestNewRejectsUnknownBackend(t *testing.T) {
	if _, err := New("overlayfs"); err == nil {
		t.Fatal("expected unknown backend error")
	}
}

func TestCurrentProvisionerUsesReflinkWhenAvailable(t *testing.T) {
	src, dst := testFiles(t)
	var commands []string
	p := &currentProvisioner{runner: func(ctx context.Context, timeout time.Duration, name string, args ...string) error {
		commands = append(commands, name+" "+strings.Join(args, " "))
		if len(args) >= 3 && args[0] == "--reflink=always" {
			return os.WriteFile(dst, []byte("reflink"), 0644)
		}
		return errors.New("unexpected command")
	}}

	result, err := p.Provision(context.Background(), src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if result.Backend != BackendCurrent || result.Method != MethodReflink {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(commands) != 1 || !strings.Contains(commands[0], "--reflink=always") {
		t.Fatalf("unexpected commands: %v", commands)
	}
}

func TestCurrentProvisionerFallsBackToCopy(t *testing.T) {
	src, dst := testFiles(t)
	var commands []string
	p := &currentProvisioner{runner: func(ctx context.Context, timeout time.Duration, name string, args ...string) error {
		commands = append(commands, name+" "+strings.Join(args, " "))
		if len(args) >= 3 && args[0] == "--reflink=always" {
			return errors.New("reflink unsupported")
		}
		if len(args) >= 3 && args[0] == "--reflink=never" {
			return os.WriteFile(dst, []byte("copy"), 0644)
		}
		return errors.New("unexpected command")
	}}

	result, err := p.Provision(context.Background(), src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if result.Backend != BackendCurrent || result.Method != MethodCopy {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(commands) != 2 || !strings.Contains(commands[1], "--reflink=never") {
		t.Fatalf("unexpected commands: %v", commands)
	}
}

func TestCopyProvisionerUsesReflinkNever(t *testing.T) {
	src, dst := testFiles(t)
	var commands []string
	p := &copyProvisioner{runner: func(ctx context.Context, timeout time.Duration, name string, args ...string) error {
		commands = append(commands, name+" "+strings.Join(args, " "))
		if len(args) >= 3 && args[0] == "--reflink=never" {
			return os.WriteFile(dst, []byte("copy"), 0644)
		}
		return errors.New("unexpected command")
	}}

	result, err := p.Provision(context.Background(), src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if result.Backend != BackendCopy || result.Method != MethodCopy {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(commands) != 1 || !strings.Contains(commands[0], "--reflink=never") {
		t.Fatalf("unexpected commands: %v", commands)
	}
}

func TestCopyProvisionerFallsBackToGoCopy(t *testing.T) {
	src, dst := testFiles(t)
	p := &copyProvisioner{runner: func(context.Context, time.Duration, string, ...string) error {
		return errors.New("cp unavailable")
	}}

	result, err := p.Provision(context.Background(), src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if result.Backend != BackendCopy || result.Method != MethodGoCopy {
		t.Fatalf("unexpected result: %+v", result)
	}
	body, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "rootfs" {
		t.Fatalf("unexpected copied content: %q", body)
	}
}

func TestReflinkProvisionerFailsFast(t *testing.T) {
	src, dst := testFiles(t)
	p := &reflinkProvisioner{runner: func(context.Context, time.Duration, string, ...string) error {
		return errors.New("operation not supported")
	}}

	_, err := p.Provision(context.Background(), src, dst)
	if err == nil {
		t.Fatal("expected reflink failure")
	}
	if !strings.Contains(err.Error(), "rootfs reflink backend failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestProvisionExistingDestinationIsIdempotent(t *testing.T) {
	src, dst := testFiles(t)
	if err := os.WriteFile(dst, []byte("existing"), 0644); err != nil {
		t.Fatal(err)
	}
	p := &copyProvisioner{runner: func(context.Context, time.Duration, string, ...string) error {
		t.Fatal("runner should not be called for existing destination")
		return nil
	}}

	result, err := p.Provision(context.Background(), src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if result.Backend != BackendCopy || result.Method != MethodExisting {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func testFiles(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "rootfs.base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	if err := os.WriteFile(src, []byte("rootfs"), 0644); err != nil {
		t.Fatal(err)
	}
	return src, dst
}
