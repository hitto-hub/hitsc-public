package webui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/store"
)

func TestReadOnlyPagesRender(t *testing.T) {
	cfg := config.Config{
		DataDir:        t.TempDir(),
		WorkerName:     "test-worker",
		FirecrackerBin: "firecracker",
		RootFSBackend:  "current",
		RuntimeBackend: "direct",
	}
	writeProblem(t, cfg, "smoke-001", "Smoke Test")
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ticket := &model.Ticket{
		ID:             "tkt-20260606-120000-abcdef",
		ProblemID:      "smoke-001",
		ProblemVersion: "0.1.0",
		AssignedUserID: "hitto",
		Status:         model.TicketActive,
		CreatedAt:      "2026-06-06T12:00:00+09:00",
		AssignedAt:     "2026-06-06T12:00:00+09:00",
	}
	if err := st.UpsertProblem(&model.Problem{ID: "smoke-001", Title: "Smoke Test", Version: "0.1.0", ProblemDir: filepath.Join(cfg.ProblemsDir(), "smoke-001"), Image: model.ImageConfig{Kernel: "/tmp/vmlinux", RootFSTemplate: "/tmp/rootfs.ext4"}, Runtime: model.RuntimeConfig{VCPU: 1, MemoryMiB: 256}}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertUser(model.User{ID: "hitto", DisplayName: "hitto", CreatedAt: ticket.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertTicket(ticket); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertInstance(&model.InstanceState{
		InstanceID:  "tkt-20260606-120000-abcdef-g1",
		TicketID:    ticket.ID,
		ProblemID:   ticket.ProblemID,
		Status:      model.StatusRunning,
		Worker:      "test-worker",
		Generation:  1,
		RootFSPath:  "/tmp/rootfs.ext4",
		KernelPath:  "/tmp/vmlinux",
		SocketPath:  "/tmp/firecracker.socket",
		ConfigPath:  "/tmp/firecracker.json",
		StdoutLog:   "/tmp/stdout.log",
		StderrLog:   "/tmp/stderr.log",
		Namespace:   "hn0123456789",
		TapName:     "tap0123456789",
		GuestMAC:    "06:00:AC:10:14:02",
		GuestIP:     "172.16.20.2",
		HostIP:      "172.16.20.1",
		Prefix:      30,
		SSHUser:     "root",
		SSHPort:     22,
		SSHPassword: "hitsc",
		PID:         999999,
		CreatedAt:   ticket.CreatedAt,
		StartedAt:   ticket.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	web := NewServer(cfg, st)
	srv := web.Routes()

	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "/", want: "Worker Overview"},
		{path: "/problems", want: "Smoke Test"},
		{path: "/problems/smoke-001", want: "Issue Ticket"},
		{path: "/tickets", want: "tkt-20260606-120000-abcdef"},
		{path: "/tickets/tkt-20260606-120000-abcdef", want: "Refresh Status"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("body missing %q: %s", tc.want, rec.Body.String())
			}
		})
	}

	req := httptest.NewRequest(http.MethodPost, "/tickets/tkt-20260606-120000-abcdef/score", strings.NewReader("csrf=bad"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("score without CSRF status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid CSRF token") {
		t.Fatalf("score without CSRF body missing error: %s", rec.Body.String())
	}

	form := url.Values{"csrf": {web.csrf}}
	req = httptest.NewRequest(http.MethodPost, "/problems/smoke-001/issue", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("issue ticket status=%d body=%s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "/tickets/tkt-") || !strings.Contains(location, "notice=ticket-issued") {
		t.Fatalf("unexpected issue redirect: %q", location)
	}
	tickets, err := st.ListTickets("")
	if err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 2 {
		t.Fatalf("expected 2 tickets after issue, got %d: %+v", len(tickets), tickets)
	}

	req = httptest.NewRequest(http.MethodPost, "/tickets/tkt-20260606-120000-abcdef/destroy", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("destroy without confirm status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "confirm destroy") {
		t.Fatalf("destroy without confirm body missing error: %s", rec.Body.String())
	}
}

func writeProblem(t *testing.T, cfg config.Config, id, title string) {
	t.Helper()
	dir := filepath.Join(cfg.ProblemsDir(), id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	body := `id: ` + id + `
title: "` + title + `"
description: "test problem"
difficulty: smoke
version: "0.1.0"
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
runtime:
  vcpu: 1
  memory_mib: 256
  kernel_args: "console=ttyS0"
network:
  mode: tap
  guest_ip: "172.16.20.2"
  host_ip: "172.16.20.1"
  prefix: 30
  ssh_user: root
  ssh_port: 22
scoring:
  type: command
  command: scripts/check.sh
  timeout_seconds: 10
reset:
  strategy: rootfs_copy
security:
  use_jailer: false
  use_netns: true
`
	if err := os.WriteFile(filepath.Join(dir, "problem.yaml"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}
