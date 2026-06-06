package ticket

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/store"
)

func TestSSHCommandForStateIncludesNonDefaultPort(t *testing.T) {
	state := &model.InstanceState{
		Namespace: "hn0123456789",
		SSHUser:   "root",
		SSHPort:   22001,
		GuestIP:   "10.30.1.2",
	}
	got := sshCommandForState(state)
	want := "ip netns exec hn0123456789 ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o GlobalKnownHostsFile=/dev/null -o LogLevel=ERROR -p 22001 root@10.30.1.2"
	if got != want {
		t.Fatalf("unexpected ssh command: got %q want %q", got, want)
	}
}

func TestSSHCommandForStateOmitsDefaultPort(t *testing.T) {
	state := &model.InstanceState{
		SSHUser: "root",
		SSHPort: 22,
		GuestIP: "172.16.10.2",
	}
	got := sshCommandForState(state)
	want := "ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o GlobalKnownHostsFile=/dev/null -o LogLevel=ERROR root@172.16.10.2"
	if got != want {
		t.Fatalf("unexpected ssh command: got %q want %q", got, want)
	}
}

func TestCloseStopsInstanceAndKeepsArtifacts(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	problem := &model.Problem{
		ID:    "nginx-001",
		Title: "nginx broken",
		Image: model.ImageConfig{
			Kernel:         filepath.Join(dataDir, "kernels", "vmlinux"),
			RootFSTemplate: filepath.Join(dataDir, "problems", "nginx-001", "rootfs.base.ext4"),
		},
	}
	if err := st.UpsertProblem(problem); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260529-013245-a8f3c9"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: problem.ID,
		Status:    model.TicketActive,
		CreatedAt: "2026-05-29T01:32:45Z",
	}); err != nil {
		t.Fatal(err)
	}

	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if err := os.MkdirAll(instanceDir, 0755); err != nil {
		t.Fatal(err)
	}
	state := &model.InstanceState{
		InstanceID:  ticketID + "-g1",
		TicketID:    ticketID,
		ProblemID:   problem.ID,
		Status:      model.StatusRunning,
		Worker:      "worker-test",
		Generation:  1,
		RootFSPath:  filepath.Join(instanceDir, "rootfs.ext4"),
		KernelPath:  problem.Image.Kernel,
		SocketPath:  filepath.Join(instanceDir, "firecracker.socket"),
		ConfigPath:  filepath.Join(instanceDir, "firecracker.json"),
		StdoutLog:   filepath.Join(instanceDir, "stdout.log"),
		StderrLog:   filepath.Join(instanceDir, "stderr.log"),
		MetricsFIFO: filepath.Join(instanceDir, "metrics.fifo"),
		TapName:     "tape6653583d5",
		GuestIP:     "172.16.10.2",
		HostIP:      "172.16.10.1",
		Prefix:      30,
		CreatedAt:   "2026-05-29T01:32:45Z",
	}
	for _, path := range []string{state.RootFSPath, state.SocketPath, state.ConfigPath, state.StdoutLog, state.StderrLog, state.MetricsFIFO} {
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.WriteState(filepath.Join(instanceDir, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertInstance(state); err != nil {
		t.Fatal(err)
	}

	closed, err := NewService(cfg, st).Close(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if closed.Status != model.TicketClosed || closed.ClosedAt == "" {
		t.Fatalf("ticket was not closed: %+v", closed)
	}
	for _, path := range []string{state.RootFSPath, state.ConfigPath, state.MetricsFIFO, filepath.Join(instanceDir, "state.json"), state.StdoutLog, state.StderrLog} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s to remain: %v", path, err)
		}
	}
	if _, err := os.Stat(state.SocketPath); !os.IsNotExist(err) {
		t.Fatalf("expected runtime socket to be removed, stat err=%v", err)
	}
	loaded, err := st.GetInstance(state.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != model.StatusStopped {
		t.Fatalf("expected instance to be STOPPED after close, got %s", loaded.Status)
	}
}

func TestDestroyMarksTicketDestroyedAndDefaultListHidesIt(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	problem := &model.Problem{
		ID:    "nginx-001",
		Title: "nginx broken",
		Image: model.ImageConfig{
			Kernel:         filepath.Join(dataDir, "kernels", "vmlinux"),
			RootFSTemplate: filepath.Join(dataDir, "problems", "nginx-001", "rootfs.base.ext4"),
		},
	}
	if err := st.UpsertProblem(problem); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260529-013245-a8f3c9"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: problem.ID,
		Status:    model.TicketActive,
		CreatedAt: "2026-05-29T01:32:45Z",
	}); err != nil {
		t.Fatal(err)
	}

	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if err := os.MkdirAll(instanceDir, 0755); err != nil {
		t.Fatal(err)
	}
	state := &model.InstanceState{
		InstanceID:  ticketID + "-g1",
		TicketID:    ticketID,
		ProblemID:   problem.ID,
		Status:      model.StatusStopped,
		Worker:      "worker-test",
		Generation:  1,
		RootFSPath:  filepath.Join(instanceDir, "rootfs.ext4"),
		KernelPath:  problem.Image.Kernel,
		SocketPath:  filepath.Join(instanceDir, "firecracker.socket"),
		ConfigPath:  filepath.Join(instanceDir, "firecracker.json"),
		StdoutLog:   filepath.Join(instanceDir, "stdout.log"),
		StderrLog:   filepath.Join(instanceDir, "stderr.log"),
		MetricsFIFO: filepath.Join(instanceDir, "metrics.fifo"),
		TapName:     "tape6653583d5",
		GuestIP:     "172.16.10.2",
		HostIP:      "172.16.10.1",
		Prefix:      30,
		CreatedAt:   "2026-05-29T01:32:45Z",
	}
	for _, path := range []string{state.RootFSPath, state.SocketPath, state.ConfigPath, state.StdoutLog, state.StderrLog, state.MetricsFIFO} {
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.WriteState(filepath.Join(instanceDir, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertInstance(state); err != nil {
		t.Fatal(err)
	}

	svc := NewService(cfg, st)
	if err := svc.Destroy(ticketID, false); err != nil {
		t.Fatal(err)
	}
	destroyed, err := svc.Load(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if destroyed.Status != model.TicketDestroyed {
		t.Fatalf("ticket was not marked DESTROYED: %+v", destroyed)
	}
	active, err := svc.List("", ListActiveOnly)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("destroyed ticket should be hidden from default list: %+v", active)
	}
	all, err := svc.List("", ListAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].ID != ticketID {
		t.Fatalf("destroyed ticket should remain in --all list: %+v", all)
	}
}
