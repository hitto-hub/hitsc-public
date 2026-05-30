package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
)

func TestOpenProtectsMetadataDirectoryAndDatabase(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	st, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	metaInfo, err := os.Stat(cfg.MetadataDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := metaInfo.Mode().Perm(); got != 0700 {
		t.Fatalf("metadata directory permissions = %o, want 0700", got)
	}

	dbInfo, err := os.Stat(filepath.Join(cfg.MetadataDir(), "hitsc.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	if got := dbInfo.Mode().Perm(); got != 0600 {
		t.Fatalf("database permissions = %o, want 0600", got)
	}
}

func TestOpenConfiguresSQLiteForConcurrentCLIUse(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	st, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var journalMode string
	if err := st.db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if strings.ToLower(journalMode) != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var busyTimeout int
	if err := st.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatal(err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busyTimeout)
	}

	var synchronous int
	if err := st.db.QueryRow(`PRAGMA synchronous`).Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if synchronous != 1 {
		t.Fatalf("synchronous = %d, want 1 (NORMAL)", synchronous)
	}

	var foreignKeys int
	if err := st.db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}
}

func TestPublishedPortLifecycle(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), WorkerName: "worker-test"}
	st, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	problem := &model.Problem{
		ID:    "nginx-001",
		Title: "nginx broken",
		Image: model.ImageConfig{
			Kernel:         filepath.Join(cfg.DataDir, "kernels", "vmlinux"),
			RootFSTemplate: filepath.Join(cfg.DataDir, "problems", "nginx-001", "rootfs.base.ext4"),
		},
		Runtime: model.RuntimeConfig{VCPU: 1, MemoryMiB: 256},
	}
	if err := st.UpsertProblem(problem); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260530-120000-a1b2c3"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: problem.ID,
		Status:    model.TicketActive,
		CreatedAt: "2026-05-30T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	instanceID := ticketID + "-g1"
	if err := st.UpsertInstance(&model.InstanceState{
		InstanceID:  instanceID,
		TicketID:    ticketID,
		ProblemID:   problem.ID,
		Status:      model.StatusStarting,
		Worker:      "worker-test",
		Generation:  1,
		RootFSPath:  filepath.Join(cfg.DataDir, "instances", ticketID, "rootfs.ext4"),
		KernelPath:  problem.Image.Kernel,
		SocketPath:  filepath.Join(cfg.DataDir, "instances", ticketID, "firecracker.socket"),
		ConfigPath:  filepath.Join(cfg.DataDir, "instances", ticketID, "firecracker.json"),
		StdoutLog:   filepath.Join(cfg.DataDir, "instances", ticketID, "stdout.log"),
		StderrLog:   filepath.Join(cfg.DataDir, "instances", ticketID, "stderr.log"),
		MetricsFIFO: filepath.Join(cfg.DataDir, "instances", ticketID, "metrics.fifo"),
		Namespace:   "hn1234567890",
		TapName:     "tap1234567890",
		GuestMAC:    "06:00:AC:10:0A:02",
		GuestIP:     "172.16.10.2",
		HostIP:      "172.16.10.1",
		Prefix:      30,
		SSHUser:     "root",
		SSHPort:     22,
		CreatedAt:   "2026-05-30T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	port := model.PublishedPortState{
		ID:            "pub123456789abc",
		TicketID:      ticketID,
		InstanceID:    instanceID,
		Name:          "ssh",
		Protocol:      "tcp",
		BindAddr:      "127.0.0.1",
		PublishedPort: 22001,
		TargetIP:      "172.16.10.2",
		TargetPort:    22,
		HostIP:        "172.16.10.1",
		Namespace:     "hn1234567890",
		Status:        model.PublishedPortActive,
		CreatedAt:     "2026-05-30T12:00:01Z",
	}
	if err := st.UpsertPublishedPort(port); err != nil {
		t.Fatal(err)
	}
	ports, err := st.ListPublishedPortsByTicket(ticketID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 1 || ports[0].PublishedPort != 22001 || ports[0].Status != model.PublishedPortActive {
		t.Fatalf("unexpected published ports: %+v", ports)
	}
	if err := st.SetPublishedPortsStatusByTicket(ticketID, model.PublishedPortReserved); err != nil {
		t.Fatal(err)
	}
	allocated, err := st.ListAllocatedPublishedPorts()
	if err != nil {
		t.Fatal(err)
	}
	if len(allocated) != 1 || allocated[0].Status != model.PublishedPortReserved {
		t.Fatalf("reserved port should remain allocated: %+v", allocated)
	}
	if err := st.ReleasePublishedPortsByTicket(ticketID, "2026-05-30T12:00:02Z"); err != nil {
		t.Fatal(err)
	}
	ports, err = st.ListPublishedPortsByTicket(ticketID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 0 {
		t.Fatalf("released ports should be hidden from active list: %+v", ports)
	}
}
