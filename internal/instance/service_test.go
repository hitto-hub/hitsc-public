package instance

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/store"
)

type fakeRuntime struct {
	alive   bool
	stopped bool
}

func TestNewServiceSelectsRootFSBackend(t *testing.T) {
	svc := NewService(config.Config{
		DataDir:        t.TempDir(),
		FirecrackerBin: "firecracker",
		WorkerName:     "worker-test",
		RootFSBackend:  "reflink",
	}, nil)
	if svc.RootFS.Name() != "reflink" {
		t.Fatalf("RootFS backend = %q, want reflink", svc.RootFS.Name())
	}

	fields := svc.instanceBenchFields(&model.Problem{ID: "smoke-001"}, &model.InstanceState{
		TicketID:   "tkt-test",
		InstanceID: "tkt-test-g1",
	})
	if fields["rootfs_backend"] != "reflink" {
		t.Fatalf("rootfs_backend field = %q, want reflink", fields["rootfs_backend"])
	}
}

func TestNewServiceInvalidRootFSBackendFailsOnProvision(t *testing.T) {
	svc := NewService(config.Config{
		DataDir:        t.TempDir(),
		FirecrackerBin: "firecracker",
		WorkerName:     "worker-test",
		RootFSBackend:  "overlayfs",
	}, nil)

	_, err := svc.RootFS.Provision(context.Background(), "", "")
	if err == nil {
		t.Fatal("expected invalid backend error")
	}
	if !strings.Contains(err.Error(), "unknown rootfs backend") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestApplyRuntimeDerivedFieldsPersistsSnapshotReadyPoint(t *testing.T) {
	svc := NewService(config.Config{
		DataDir:               t.TempDir(),
		FirecrackerBin:        "firecracker",
		RuntimeBackend:        "snapshot-restore",
		SnapshotID:            "snap-test",
		SnapshotProfile:       model.SnapshotProfileReunique,
		SnapshotReadyPoint:    model.SnapshotReadyPointReuniqueWaiting,
		SnapshotRootFS:        "/snap/rootfs.ext4",
		SnapshotState:         "/snap/snapshot.state",
		SnapshotMemory:        "/snap/snapshot.mem",
		SnapshotIdentityDrive: "/snap/identity.ext4",
	}, nil)
	state := &model.InstanceState{RootFSPath: filepath.Join(t.TempDir(), "rootfs.ext4")}
	svc.applyRuntimeDerivedFields(&model.Problem{}, state)

	if state.SnapshotReadyPoint != model.SnapshotReadyPointReuniqueWaiting {
		t.Fatalf("SnapshotReadyPoint = %q", state.SnapshotReadyPoint)
	}
	if state.SnapshotProfile != model.SnapshotProfileReunique {
		t.Fatalf("SnapshotProfile = %q", state.SnapshotProfile)
	}
	if state.SnapshotID != "snap-test" {
		t.Fatalf("SnapshotID = %q", state.SnapshotID)
	}
}

func (r *fakeRuntime) Start(context.Context, *model.Problem, *model.InstanceState) (int, error) {
	r.alive = true
	return 12345, nil
}

func (r *fakeRuntime) Stop(context.Context, *model.InstanceState) error {
	r.stopped = true
	r.alive = false
	return nil
}

func (r *fakeRuntime) Status(context.Context, *model.InstanceState) (bool, error) {
	return r.alive, nil
}

func (r *fakeRuntime) Cleanup(context.Context, *model.InstanceState) error {
	return r.Stop(context.Background(), nil)
}

type fakeTAP struct {
	created string
	deleted string
	bridged map[string]string
}

func (t *fakeTAP) Create(name string, _ string, _ int) error {
	t.created = name
	return nil
}

func (t *fakeTAP) CreateInNamespace(namespace, name string, _ string, _ int) error {
	t.created = namespace + "/" + name
	return nil
}

func (t *fakeTAP) CreateForBridge(name, bridgeName string) error {
	if t.bridged == nil {
		t.bridged = map[string]string{}
	}
	t.bridged[name] = bridgeName
	return nil
}

func (t *fakeTAP) CreateForBridgeInNamespace(namespace, name, bridgeName string) error {
	return t.CreateForBridge(name, namespace+"/"+bridgeName)
}

func (t *fakeTAP) Delete(name string) error {
	t.deleted = name
	return nil
}

func (t *fakeTAP) DeleteInNamespace(namespace, name string) error {
	t.deleted = namespace + "/" + name
	return nil
}

type fakeBridge struct {
	created map[string]string
	deleted string
}

func (b *fakeBridge) Create(name, hostIP string, prefix int) error {
	if b.created == nil {
		b.created = map[string]string{}
	}
	b.created[name] = hostIP
	return nil
}

func (b *fakeBridge) CreateInNamespace(namespace, name, hostIP string, prefix int) error {
	return b.Create(namespace+"/"+name, hostIP, prefix)
}

func (b *fakeBridge) Delete(name string) error {
	b.deleted = name
	return nil
}

func (b *fakeBridge) DeleteInNamespace(namespace, name string) error {
	b.deleted = namespace + "/" + name
	return nil
}

type fakeNamespace struct {
	created string
	deleted string
}

func (n *fakeNamespace) Create(name string) error {
	n.created = name
	return nil
}

func (n *fakeNamespace) Delete(name string) error {
	n.deleted = name
	return nil
}

type fakeNAT struct {
	createdNamespace string
	createdTicket    string
	createdCIDRs     []string
	deletedNamespace string
	deletedTicket    string
}

func (n *fakeNAT) Create(namespace, ticketID string, guestCIDRs []string) error {
	n.createdNamespace = namespace
	n.createdTicket = ticketID
	n.createdCIDRs = append([]string(nil), guestCIDRs...)
	return nil
}

func (n *fakeNAT) Delete(namespace, ticketID string) error {
	n.deletedNamespace = namespace
	n.deletedTicket = ticketID
	return nil
}

type fakePortForward struct {
	createdNamespace string
	createdTicket    string
	createdPorts     []model.PublishedPortState
	deletedNamespace string
	deletedTicket    string
	deletedPorts     []model.PublishedPortState
	createErr        error
	deleteErr        error
}

func (p *fakePortForward) Create(namespace, ticketID string, ports []model.PublishedPortState) error {
	p.createdNamespace = namespace
	p.createdTicket = ticketID
	p.createdPorts = append([]model.PublishedPortState(nil), ports...)
	return p.createErr
}

func (p *fakePortForward) Delete(namespace, ticketID string, ports []model.PublishedPortState) error {
	p.deletedNamespace = namespace
	p.deletedTicket = ticketID
	p.deletedPorts = append([]model.PublishedPortState(nil), ports...)
	return p.deleteErr
}

type multiRuntime struct {
	started []string
	alive   map[string]bool
}

func (r *multiRuntime) Start(_ context.Context, _ *model.Problem, state *model.InstanceState) (int, error) {
	if r.alive == nil {
		r.alive = map[string]bool{}
	}
	r.started = append(r.started, state.InstanceID)
	r.alive[state.InstanceID] = true
	return 20000 + len(r.started), nil
}

func (r *multiRuntime) Stop(_ context.Context, state *model.InstanceState) error {
	if r.alive != nil && state != nil {
		r.alive[state.InstanceID] = false
	}
	return nil
}

func (r *multiRuntime) Status(_ context.Context, state *model.InstanceState) (bool, error) {
	if r.alive == nil || state == nil {
		return false, nil
	}
	return r.alive[state.InstanceID], nil
}

func (r *multiRuntime) Cleanup(ctx context.Context, state *model.InstanceState) error {
	return r.Stop(ctx, state)
}

func TestGenerateTapNameFitsLinuxLimit(t *testing.T) {
	name := GenerateTapName("tkt-20260529-013245-a8f3c9-g1")
	if len(name) > 15 {
		t.Fatalf("tap name too long: %q", name)
	}
	if name != GenerateTapName("tkt-20260529-013245-a8f3c9-g1") {
		t.Fatalf("tap name must be deterministic")
	}
}

func TestGenerateGuestMACForIPMatchesQuickstartFcnet(t *testing.T) {
	got := GenerateGuestMACForIP("172.16.10.2", "tkt-20260529-013245-a8f3c9-g1")
	if got != "06:00:AC:10:0A:02" {
		t.Fatalf("unexpected MAC: %s", got)
	}
}

func TestLoadRejectsStatePathOutsideInstanceDir(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	instanceID := ticketID + "-g1"
	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if err := os.MkdirAll(instanceDir, 0755); err != nil {
		t.Fatal(err)
	}

	state := &model.InstanceState{
		InstanceID:  instanceID,
		TicketID:    ticketID,
		ProblemID:   "nginx-001",
		Status:      model.StatusCreated,
		Worker:      "worker-test",
		Generation:  1,
		RootFSPath:  "/etc/passwd",
		KernelPath:  filepath.Join(dataDir, "kernels", "vmlinux"),
		SocketPath:  filepath.Join(instanceDir, "firecracker.socket"),
		ConfigPath:  filepath.Join(instanceDir, "firecracker.json"),
		StdoutLog:   filepath.Join(instanceDir, "stdout.log"),
		StderrLog:   filepath.Join(instanceDir, "stderr.log"),
		MetricsFIFO: filepath.Join(instanceDir, "metrics.fifo"),
		TapName:     GenerateTapName(instanceID),
		GuestIP:     "172.16.10.2",
		HostIP:      "172.16.10.1",
		Prefix:      30,
		CreatedAt:   "2026-05-29T01:32:45Z",
	}
	if err := store.WriteState(filepath.Join(instanceDir, "state.json"), state); err != nil {
		t.Fatal(err)
	}

	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	_, err := svc.Load("nginx-001", ticketID)
	if err == nil || !strings.Contains(err.Error(), "rootfs_path") {
		t.Fatalf("expected unsafe rootfs path to be rejected, got %v", err)
	}
}

func TestLoadRejectsTamperedTapName(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	instanceID := ticketID + "-g1"
	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if err := os.MkdirAll(instanceDir, 0755); err != nil {
		t.Fatal(err)
	}

	state := &model.InstanceState{
		InstanceID:  instanceID,
		TicketID:    ticketID,
		ProblemID:   "nginx-001",
		Status:      model.StatusCreated,
		Worker:      "worker-test",
		Generation:  1,
		RootFSPath:  filepath.Join(instanceDir, "rootfs.ext4"),
		KernelPath:  filepath.Join(dataDir, "kernels", "vmlinux"),
		SocketPath:  filepath.Join(instanceDir, "firecracker.socket"),
		ConfigPath:  filepath.Join(instanceDir, "firecracker.json"),
		StdoutLog:   filepath.Join(instanceDir, "stdout.log"),
		StderrLog:   filepath.Join(instanceDir, "stderr.log"),
		MetricsFIFO: filepath.Join(instanceDir, "metrics.fifo"),
		TapName:     "eth0",
		GuestIP:     "172.16.10.2",
		HostIP:      "172.16.10.1",
		Prefix:      30,
		CreatedAt:   "2026-05-29T01:32:45Z",
	}
	if err := store.WriteState(filepath.Join(instanceDir, "state.json"), state); err != nil {
		t.Fatal(err)
	}

	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	_, err := svc.Load("nginx-001", ticketID)
	if err == nil || !strings.Contains(err.Error(), "tap_name") {
		t.Fatalf("expected tampered tap name to be rejected, got %v", err)
	}
}

func TestCleanupStartFailureRemovesCreatedArtifacts(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if err := os.MkdirAll(instanceDir, 0755); err != nil {
		t.Fatal(err)
	}
	state := &model.InstanceState{
		RootFSPath:  filepath.Join(instanceDir, "rootfs.ext4"),
		SocketPath:  filepath.Join(instanceDir, "firecracker.socket"),
		ConfigPath:  filepath.Join(instanceDir, "firecracker.json"),
		StdoutLog:   filepath.Join(instanceDir, "stdout.log"),
		StderrLog:   filepath.Join(instanceDir, "stderr.log"),
		MetricsFIFO: filepath.Join(instanceDir, "metrics.fifo"),
	}
	for _, path := range []string{state.RootFSPath, state.SocketPath, state.ConfigPath, state.StdoutLog, state.StderrLog, state.MetricsFIFO} {
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	if err := svc.cleanupStartFailure(state, true); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{state.RootFSPath, state.SocketPath, state.ConfigPath, state.MetricsFIFO} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, stat err=%v", path, err)
		}
	}
	for _, path := range []string{state.StdoutLog, state.StderrLog} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected log %s to remain: %v", path, err)
		}
	}
}

func TestStatusMarksNetworkFailedWhenAliveNetworkVerificationFails(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusRunning)
	rt := &fakeRuntime{alive: true}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.VerifyNetwork = func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, errors.New("route mismatch")
	}

	got, err := svc.Status("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusNetworkFailed {
		t.Fatalf("expected NETWORK_FAILED, got %s", got.Status)
	}
	loaded, err := store.ReadState(filepath.Join(dataDir, "instances", ticketID, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != model.StatusNetworkFailed {
		t.Fatalf("state.json status was not persisted: %s", loaded.Status)
	}
}

func TestStatusKeepsStartingWhenAliveReadinessFailsAfterGracePeriod(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusRunning)
	state.StartedAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntime{alive: true}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.VerifyNetwork = func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}
	svc.CheckReady = func(context.Context, *model.InstanceState, time.Duration) (*model.ReadinessResult, error) {
		return &model.ReadinessResult{Address: "172.16.10.2:22"}, errors.New("ssh unreachable")
	}

	got, err := svc.Status("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusStarting {
		t.Fatalf("expected STARTING, got %s", got.Status)
	}
	loaded, err := store.ReadState(filepath.Join(dataDir, "instances", ticketID, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != model.StatusStarting {
		t.Fatalf("state.json status was not persisted: %s", loaded.Status)
	}
}

func TestStatusKeepsStartingWhenReuniqueMarkerIsMissing(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusRunning)
	state.StartedAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
	state.SnapshotReadyPoint = model.SnapshotReadyPointReuniqueWaiting
	oldLog := []byte(model.ReuniqueReadyMarker + " old-start\n")
	if err := os.WriteFile(state.StderrLog, oldLog, 0644); err != nil {
		t.Fatal(err)
	}
	state.StderrLogOffset = int64(len(oldLog))
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntime{alive: true}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.VerifyNetwork = func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}
	svc.CheckReady = func(context.Context, *model.InstanceState, time.Duration) (*model.ReadinessResult, error) {
		return &model.ReadinessResult{SSHReachable: true}, nil
	}

	got, err := svc.Status("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusStarting {
		t.Fatalf("expected STARTING, got %s", got.Status)
	}
}

func TestStatusMarksRunningWhenReuniqueMarkerExists(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusStarting)
	state.StartedAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
	state.SnapshotReadyPoint = model.SnapshotReadyPointReuniqueWaiting
	if err := os.WriteFile(state.StdoutLog, []byte(model.ReuniqueReadyMarker+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntime{alive: true}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.VerifyNetwork = func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}
	svc.CheckReady = func(context.Context, *model.InstanceState, time.Duration) (*model.ReadinessResult, error) {
		return &model.ReadinessResult{SSHReachable: true}, nil
	}

	got, err := svc.Status("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusRunning {
		t.Fatalf("expected RUNNING, got %s", got.Status)
	}
}

func TestStatusKeepsStartingDuringReadinessGracePeriod(t *testing.T) {
	dataDir := t.TempDir()
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusStarting)
	state.StartedAt = time.Now().Format(time.RFC3339)
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntime{alive: true}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.VerifyNetwork = func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}
	svc.CheckReady = func(context.Context, *model.InstanceState, time.Duration) (*model.ReadinessResult, error) {
		return &model.ReadinessResult{Address: "172.16.10.2:22"}, errors.New("still booting")
	}

	got, err := svc.Status("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusStarting {
		t.Fatalf("expected STARTING during readiness grace period, got %s", got.Status)
	}
}

func TestStartAliveFastPathDoesNotReportRunningWhenNetworkVerificationFails(t *testing.T) {
	dataDir := t.TempDir()
	writeMinimalProblem(t, dataDir, "nginx-001")
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusRunning)
	rt := &fakeRuntime{alive: true}
	tap := &fakeTAP{}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.TAP = tap
	svc.VerifyNetwork = func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, errors.New("tap route missing")
	}

	_, err := svc.Start("nginx-001", ticketID)
	if err == nil || !strings.Contains(err.Error(), "network verify failed") {
		t.Fatalf("expected network verify error, got %v", err)
	}
	if !rt.stopped {
		t.Fatalf("expected live Firecracker process to be stopped")
	}
	if tap.deleted != state.TapName {
		t.Fatalf("expected TAP %s to be deleted, got %q", state.TapName, tap.deleted)
	}
	loaded, err := store.ReadState(filepath.Join(dataDir, "instances", ticketID, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != model.StatusNetworkFailed || loaded.PID != 0 {
		t.Fatalf("unexpected persisted state: %+v", loaded)
	}
}

func TestStartAliveFastPathReturnsStartingWithoutWaitingForReadiness(t *testing.T) {
	dataDir := t.TempDir()
	writeMinimalProblem(t, dataDir, "nginx-001")
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusRunning)
	rt := &fakeRuntime{alive: true}
	tap := &fakeTAP{}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.TAP = tap
	svc.VerifyNetwork = func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}
	svc.CheckReady = func(context.Context, *model.InstanceState, time.Duration) (*model.ReadinessResult, error) {
		return &model.ReadinessResult{Address: "172.16.10.2:22"}, errors.New("ssh unreachable")
	}

	got, err := svc.Start("nginx-001", ticketID)
	if err != nil {
		t.Fatalf("expected start to return without readiness wait, got %v", err)
	}
	if got.Status != model.StatusStarting {
		t.Fatalf("expected STARTING, got %s", got.Status)
	}
	if rt.stopped {
		t.Fatalf("did not expect live Firecracker process to be stopped")
	}
	if tap.deleted != "" {
		t.Fatalf("did not expect TAP to be deleted, got %q", tap.deleted)
	}
	loaded, err := store.ReadState(filepath.Join(dataDir, "instances", ticketID, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != model.StatusStarting || loaded.PID != state.PID {
		t.Fatalf("unexpected persisted state: %+v", loaded)
	}
}

func TestStartSingleVMUsesTicketNamespace(t *testing.T) {
	dataDir := t.TempDir()
	writeMinimalProblem(t, dataDir, "nginx-001")
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusCreated)
	state.Namespace = ""
	state.PID = 0
	if err := os.WriteFile(state.RootFSPath, []byte("rootfs"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}

	rt := &fakeRuntime{}
	tap := &fakeTAP{}
	ns := &fakeNamespace{}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.TAP = tap
	svc.Namespace = ns
	svc.VerifyNetwork = func(_ context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
		if state.Namespace != GenerateNamespaceName(ticketID) {
			t.Fatalf("single VM state was not moved into ticket namespace: %+v", state)
		}
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}

	got, err := svc.Start("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	namespace := GenerateNamespaceName(ticketID)
	if got.Namespace != namespace {
		t.Fatalf("unexpected namespace: got %q want %q", got.Namespace, namespace)
	}
	if ns.created != namespace {
		t.Fatalf("namespace was not created: got %q want %q", ns.created, namespace)
	}
	if tap.created != namespace+"/"+state.TapName {
		t.Fatalf("tap was not created in namespace: got %q", tap.created)
	}
}

func TestStartSingleVMCreatesNATWhenEnabled(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "nginx-001")
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	problemYAML := `
id: nginx-001
title: nginx broken
image:
  kernel: ` + filepath.Join(dataDir, "kernels", "vmlinux") + `
  rootfs_template: ` + filepath.Join(problemDir, "rootfs.base.ext4") + `
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
  prefix: 30
  nat: true
scoring:
  command: /bin/true
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusCreated)
	state.Namespace = ""
	state.PID = 0
	if err := os.WriteFile(state.RootFSPath, []byte("rootfs"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}

	nat := &fakeNAT{}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = &fakeRuntime{}
	svc.TAP = &fakeTAP{}
	svc.Namespace = &fakeNamespace{}
	svc.NAT = nat
	svc.VerifyNetwork = func(_ context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}

	if _, err := svc.Start("nginx-001", ticketID); err != nil {
		t.Fatal(err)
	}
	if nat.createdNamespace != GenerateNamespaceName(ticketID) || nat.createdTicket != ticketID {
		t.Fatalf("NAT was not created for ticket namespace: %+v", nat)
	}
	if len(nat.createdCIDRs) != 1 || nat.createdCIDRs[0] != "172.16.10.0/30" {
		t.Fatalf("unexpected NAT CIDRs: %+v", nat.createdCIDRs)
	}
}

func TestStartSingleVMPublishesConfiguredPort(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "nginx-001")
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	problemYAML := `
id: nginx-001
title: nginx broken
image:
  kernel: ` + filepath.Join(dataDir, "kernels", "vmlinux") + `
  rootfs_template: ` + filepath.Join(problemDir, "rootfs.base.ext4") + `
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
  prefix: 30
scoring:
  command: /bin/true
publish:
  ports:
    - name: ssh
      guest_port: 22
      published_port: 22022
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusCreated)
	state.Namespace = ""
	state.PID = 0
	if err := os.WriteFile(state.RootFSPath, []byte("rootfs"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}

	pf := &fakePortForward{}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = &fakeRuntime{}
	svc.TAP = &fakeTAP{}
	svc.Namespace = &fakeNamespace{}
	svc.PortForward = pf
	svc.VerifyNetwork = func(_ context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}

	got, err := svc.Start("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	namespace := GenerateNamespaceName(ticketID)
	if pf.createdNamespace != namespace || pf.createdTicket != ticketID {
		t.Fatalf("port forward was not created for ticket namespace: %+v", pf)
	}
	if len(pf.createdPorts) != 1 {
		t.Fatalf("expected one published port, got %+v", pf.createdPorts)
	}
	port := pf.createdPorts[0]
	if port.BindAddr != "127.0.0.1" || port.PublishedPort != 22022 || port.TargetIP != "172.16.10.2" || port.TargetPort != 22 || port.HostIP != "172.16.10.1" {
		t.Fatalf("unexpected published port: %+v", port)
	}
	if len(got.PublishedPorts) != 1 || got.PublishedPorts[0].Status != model.PublishedPortActive {
		t.Fatalf("published port state was not persisted on instance: %+v", got.PublishedPorts)
	}

	stopped, err := svc.Stop("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if pf.deletedNamespace != namespace || pf.deletedTicket != ticketID || len(pf.deletedPorts) != 1 {
		t.Fatalf("port forward was not deleted on stop: %+v", pf)
	}
	if len(stopped.PublishedPorts) != 1 || stopped.PublishedPorts[0].Status != model.PublishedPortReserved {
		t.Fatalf("published port was not reserved after stop: %+v", stopped.PublishedPorts)
	}
}

func TestStartSingleVMReportsPortForwardCleanupFailure(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "nginx-001")
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	problemYAML := `
id: nginx-001
title: nginx broken
image:
  kernel: ` + filepath.Join(dataDir, "kernels", "vmlinux") + `
  rootfs_template: ` + filepath.Join(problemDir, "rootfs.base.ext4") + `
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
  prefix: 30
scoring:
  command: /bin/true
publish:
  ports:
    - name: ssh
      guest_port: 22
      published_port: 22022
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260529-013245-a8f3c9"
	state := writeTestState(t, dataDir, ticketID, model.StatusCreated)
	state.Namespace = ""
	state.PID = 0
	if err := os.WriteFile(state.RootFSPath, []byte("rootfs"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}

	pf := &fakePortForward{
		createErr: errors.New("create dnat failed"),
		deleteErr: errors.New("delete dnat failed"),
	}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = &fakeRuntime{}
	svc.TAP = &fakeTAP{}
	svc.Namespace = &fakeNamespace{}
	svc.PortForward = pf
	svc.VerifyNetwork = func(_ context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName}, nil
	}

	_, err := svc.Start("nginx-001", ticketID)
	if err == nil {
		t.Fatal("expected start to fail")
	}
	for _, want := range []string{"create dnat failed", "cleanup failed", "delete dnat failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("expected error to contain %q, got %v", want, err)
		}
	}
	if len(pf.deletedPorts) != 1 {
		t.Fatalf("expected failed publish to attempt cleanup, got %+v", pf)
	}
	loaded, readErr := store.ReadState(filepath.Join(dataDir, "instances", ticketID, "state.json"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if loaded.Status != model.StatusError {
		t.Fatalf("expected failed start to leave ERROR state, got %s", loaded.Status)
	}
}

func TestReleasePublishedPortsUpdatesStateJSON(t *testing.T) {
	dataDir := t.TempDir()
	writeMinimalProblem(t, dataDir, "nginx-001")
	cfg := config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p, err := model.LoadProblem(filepath.Join(dataDir, "problems", "nginx-001", "problem.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProblem(p); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260529-013245-a8f3c9"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: "nginx-001",
		Status:    model.TicketActive,
		CreatedAt: "2026-05-29T01:32:45Z",
	}); err != nil {
		t.Fatal(err)
	}
	state := writeTestState(t, dataDir, ticketID, model.StatusStopped)
	state.Namespace = GenerateNamespaceName(ticketID)
	port := model.PublishedPortState{
		ID:            "pub123456789abc",
		TicketID:      ticketID,
		InstanceID:    state.InstanceID,
		Name:          "ssh",
		Protocol:      "tcp",
		BindAddr:      "127.0.0.1",
		PublishedPort: 22022,
		TargetIP:      "172.16.10.2",
		TargetPort:    22,
		HostIP:        "172.16.10.1",
		Namespace:     state.Namespace,
		Status:        model.PublishedPortActive,
		CreatedAt:     "2026-05-29T01:32:46Z",
	}
	state.PublishedPorts = []model.PublishedPortState{port}
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertInstance(state); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPublishedPort(port); err != nil {
		t.Fatal(err)
	}

	pf := &fakePortForward{}
	svc := NewService(cfg, st)
	svc.PortForward = pf
	if err := svc.ReleasePublishedPorts(ticketID); err != nil {
		t.Fatal(err)
	}
	if len(pf.deletedPorts) != 1 {
		t.Fatalf("expected port-forward delete, got %+v", pf.deletedPorts)
	}
	loaded, err := store.ReadState(filepath.Join(dataDir, "instances", ticketID, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.PublishedPorts) != 1 || loaded.PublishedPorts[0].Status != model.PublishedPortReleased || loaded.PublishedPorts[0].ReleasedAt == "" {
		t.Fatalf("state.json published port was not released: %+v", loaded.PublishedPorts)
	}
	active, err := st.ListPublishedPortsByTicket(ticketID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("released port should not remain active in DB: %+v", active)
	}
}

func TestDestroySingleVMRemovesArtifactsWithoutRecreatingStateJSON(t *testing.T) {
	dataDir := t.TempDir()
	writeMinimalProblem(t, dataDir, "nginx-001")
	cfg := config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := model.LoadProblem(filepath.Join(dataDir, "problems", "nginx-001", "problem.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProblem(p); err != nil {
		t.Fatal(err)
	}

	ticketID := "tkt-20260529-013245-a8f3c9"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: "nginx-001",
		Status:    model.TicketActive,
		CreatedAt: "2026-05-29T01:32:45Z",
	}); err != nil {
		t.Fatal(err)
	}
	state := writeTestState(t, dataDir, ticketID, model.StatusRunning)
	state.Namespace = GenerateNamespaceName(ticketID)
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertInstance(state); err != nil {
		t.Fatal(err)
	}

	rt := &fakeRuntime{alive: true}
	svc := NewService(cfg, st)
	svc.Runtime = rt
	svc.TAP = &fakeTAP{}
	svc.Namespace = &fakeNamespace{}
	svc.NAT = &fakeNAT{}
	svc.PortForward = &fakePortForward{}

	if err := svc.Destroy("nginx-001", ticketID, false); err != nil {
		t.Fatal(err)
	}
	if !rt.stopped {
		t.Fatalf("expected runtime stop to be called")
	}
	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if _, err := os.Stat(instanceDir); !os.IsNotExist(err) {
		t.Fatalf("instance dir should stay removed after destroy, stat err=%v", err)
	}
	got, err := st.GetInstance(state.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusDestroyed || got.PID != 0 || got.DestroyedAt == "" {
		t.Fatalf("instance DB record was not finalized as DESTROYED: %+v", got)
	}
}

func TestDestroySingleVMKeepLogsRemovesStateJSONAndKeepsLogs(t *testing.T) {
	dataDir := t.TempDir()
	writeMinimalProblem(t, dataDir, "nginx-001")
	cfg := config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := model.LoadProblem(filepath.Join(dataDir, "problems", "nginx-001", "problem.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProblem(p); err != nil {
		t.Fatal(err)
	}

	ticketID := "tkt-20260529-013245-a8f3c9"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: "nginx-001",
		Status:    model.TicketActive,
		CreatedAt: "2026-05-29T01:32:45Z",
	}); err != nil {
		t.Fatal(err)
	}
	state := writeTestState(t, dataDir, ticketID, model.StatusRunning)
	state.Namespace = GenerateNamespaceName(ticketID)
	for _, path := range []string{state.RootFSPath, state.SocketPath, state.ConfigPath, state.StdoutLog, state.StderrLog, state.MetricsFIFO} {
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.WriteState(filepath.Join(dataDir, "instances", ticketID, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertInstance(state); err != nil {
		t.Fatal(err)
	}

	svc := NewService(cfg, st)
	svc.Runtime = &fakeRuntime{alive: true}
	svc.TAP = &fakeTAP{}
	svc.Namespace = &fakeNamespace{}
	svc.NAT = &fakeNAT{}
	svc.PortForward = &fakePortForward{}

	if err := svc.Destroy("nginx-001", ticketID, true); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{state.RootFSPath, state.SocketPath, state.ConfigPath, state.MetricsFIFO, filepath.Join(dataDir, "instances", ticketID, "state.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, stat err=%v", path, err)
		}
	}
	for _, path := range []string{state.StdoutLog, state.StderrLog} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected log %s to remain: %v", path, err)
		}
	}
	got, err := st.GetInstance(state.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusDestroyed || got.PID != 0 || got.DestroyedAt == "" {
		t.Fatalf("instance DB record was not finalized as DESTROYED: %+v", got)
	}
}

func TestDestroyAllRemovesTopologyArtifactsWithoutRecreatingStateJSON(t *testing.T) {
	dataDir := t.TempDir()
	problemID := "web-client-001"
	problemDir := filepath.Join(dataDir, "problems", problemID)
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	problemYAML := `
id: web-client-001
title: web client broken
image:
  kernel: ` + filepath.Join(dataDir, "kernels", "vmlinux") + `
  rootfs_template: ` + filepath.Join(problemDir, "rootfs.base.ext4") + `
network:
  guest_ip: 172.16.30.2
  host_ip: 172.16.30.1
scoring:
  command: /bin/true
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.30.1.0/24
      host_ip: 10.30.1.1
  nodes:
    - name: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.2
          management: true
    - name: client
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.3
          management: true
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := model.LoadProblem(filepath.Join(problemDir, "problem.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProblem(p); err != nil {
		t.Fatal(err)
	}

	ticketID := "tkt-20260529-013245-a8f3c9"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: problemID,
		Status:    model.TicketActive,
		CreatedAt: "2026-05-29T01:32:45Z",
	}); err != nil {
		t.Fatal(err)
	}
	states := []*model.InstanceState{
		writeTestNodeState(t, dataDir, problemID, ticketID, "server", "10.30.1.2"),
		writeTestNodeState(t, dataDir, problemID, ticketID, "client", "10.30.1.3"),
	}
	for _, state := range states {
		if err := st.UpsertInstance(state); err != nil {
			t.Fatal(err)
		}
	}

	svc := NewService(cfg, st)
	svc.Runtime = &fakeRuntime{alive: true}
	svc.TAP = &fakeTAP{}
	svc.Bridge = &fakeBridge{}
	svc.Namespace = &fakeNamespace{}
	svc.NAT = &fakeNAT{}
	svc.PortForward = &fakePortForward{}

	if err := svc.DestroyAll(problemID, ticketID, false); err != nil {
		t.Fatal(err)
	}
	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if _, err := os.Stat(instanceDir); !os.IsNotExist(err) {
		t.Fatalf("topology instance dir should stay removed after destroy, stat err=%v", err)
	}
	for _, state := range states {
		got, err := st.GetInstance(state.InstanceID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != model.StatusDestroyed || got.PID != 0 || got.DestroyedAt == "" {
			t.Fatalf("node DB record was not finalized as DESTROYED: %+v", got)
		}
	}
}

func TestCreateCopiesRootFSAndWritesState(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "nginx-001")
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	kernel := filepath.Join(dataDir, "kernels", "vmlinux")
	rootfs := filepath.Join(problemDir, "rootfs.base.ext4")
	if err := os.MkdirAll(filepath.Dir(kernel), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kernel, []byte("kernel"), 0644); err != nil {
		t.Fatal(err)
	}
	createTestExt4RootFS(t, rootfs)
	problemYAML := `
id: nginx-001
title: nginx broken
image:
  kernel: ` + kernel + `
  rootfs_template: ` + rootfs + `
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: /bin/true
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}
	st, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	svc := NewService(cfg, st)
	p, err := model.LoadProblem(filepath.Join(problemDir, "problem.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProblem(p); err != nil {
		t.Fatal(err)
	}
	ticketID := "tkt-20260529-013245-a8f3c9"
	if err := st.InsertTicket(&model.Ticket{
		ID:        ticketID,
		ProblemID: "nginx-001",
		Status:    model.TicketActive,
		CreatedAt: "2026-05-29T01:32:45Z",
	}); err != nil {
		t.Fatal(err)
	}
	state, err := svc.Create("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if state.TicketID != ticketID || state.InstanceID != ticketID+"-g1" {
		t.Fatalf("unexpected ticket/instance ids: %+v", state)
	}
	if state.Status != "CREATED" {
		t.Fatalf("unexpected status: %s", state.Status)
	}
	if state.Namespace != GenerateNamespaceName(ticketID) {
		t.Fatalf("namespace was not generated: %+v", state)
	}
	if _, err := os.Stat(state.RootFSPath); err != nil {
		t.Fatalf("rootfs was not copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(state.RootFSPath), "state.json")); err != nil {
		t.Fatalf("state.json was not written: %v", err)
	}
	if _, err := os.Stat(state.ConfigPath); err != nil {
		t.Fatalf("firecracker.json was not written: %v", err)
	}

	if err := os.Remove(filepath.Join(filepath.Dir(state.RootFSPath), "state.json")); err != nil {
		t.Fatal(err)
	}
	loaded, err := svc.Load("nginx-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.KernelPath != kernel || loaded.StdoutLog == "" || loaded.StderrLog == "" {
		t.Fatalf("DB roundtrip lost paths: %+v", loaded)
	}
	if loaded.Prefix != 30 || loaded.GuestMAC != "06:00:AC:10:0A:02" {
		t.Fatalf("DB roundtrip lost network fields: %+v", loaded)
	}
	if loaded.Namespace != GenerateNamespaceName(ticketID) {
		t.Fatalf("DB roundtrip lost namespace: %+v", loaded)
	}
}

func TestStartAllStartsTwoTopologyNodesOnBridge(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "web-client-001")
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	kernel := filepath.Join(dataDir, "kernels", "vmlinux")
	rootfs := filepath.Join(problemDir, "rootfs.base.ext4")
	if err := os.MkdirAll(filepath.Dir(kernel), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kernel, []byte("kernel"), 0644); err != nil {
		t.Fatal(err)
	}
	createTestExt4RootFS(t, rootfs)
	problemYAML := `
id: web-client-001
title: web client broken
image:
  kernel: ` + kernel + `
  rootfs_template: ` + rootfs + `
network:
  guest_ip: 172.16.30.2
  host_ip: 172.16.30.1
  prefix: 24
scoring:
  command: /bin/true
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.30.1.0/24
      host_ip: 10.30.1.1
      purpose: management
      nat: true
    - name: lan
      mode: bridge
      cidr: 172.16.30.0/24
  nodes:
    - name: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.2
          management: true
        - name: eth1
          network: lan
          guest_ip: 172.16.30.2
    - name: client
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.3
          management: true
        - name: eth1
          network: lan
          guest_ip: 172.16.30.3
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}

	rt := &multiRuntime{}
	tap := &fakeTAP{}
	bridge := &fakeBridge{}
	ns := &fakeNamespace{}
	nat := &fakeNAT{}
	svc := NewService(config.Config{DataDir: dataDir, FirecrackerBin: "firecracker", WorkerName: "worker-test"}, nil)
	svc.Runtime = rt
	svc.TAP = tap
	svc.Bridge = bridge
	svc.Namespace = ns
	svc.NAT = nat
	svc.VerifyNetwork = func(_ context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
		if state.BridgeName == "" || state.NodeName == "" {
			t.Fatalf("topology state missing node/bridge fields: %+v", state)
		}
		return &model.NetworkVerifyResult{ExpectedTapName: state.TapName, BridgeName: state.BridgeName}, nil
	}

	ticketID := "tkt-20260530-020900-7eb50f"
	states, err := svc.StartAll("web-client-001", ticketID)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 || len(rt.started) != 2 {
		t.Fatalf("expected two started nodes, states=%+v started=%+v", states, rt.started)
	}
	mgmtBridge := GenerateBridgeNameForNetwork(ticketID, "mgmt")
	lanBridge := GenerateBridgeNameForNetwork(ticketID, "lan")
	namespace := GenerateNamespaceName(ticketID)
	if ns.created != namespace {
		t.Fatalf("namespace was not created: got %q want %q", ns.created, namespace)
	}
	if bridge.created[namespace+"/"+mgmtBridge] != "10.30.1.1" || bridge.created[namespace+"/"+lanBridge] != "" {
		t.Fatalf("bridge was not created with host IP: %+v", bridge.created)
	}
	if nat.createdNamespace != namespace || nat.createdTicket != ticketID {
		t.Fatalf("NAT was not created in namespace: %+v", nat)
	}
	if len(nat.createdCIDRs) != 1 || nat.createdCIDRs[0] != "10.30.1.0/24" {
		t.Fatalf("unexpected NAT CIDRs: %+v", nat.createdCIDRs)
	}
	for _, state := range states {
		if state.BridgeName != mgmtBridge {
			t.Fatalf("unexpected bridge for %s: %+v", state.NodeName, state)
		}
		if state.Namespace != namespace {
			t.Fatalf("unexpected namespace for %s: %+v", state.NodeName, state)
		}
		if tap.bridged[state.TapName] != namespace+"/"+mgmtBridge {
			t.Fatalf("tap was not attached to bridge: taps=%+v state=%+v", tap.bridged, state)
		}
		if len(state.NICs) != 2 {
			t.Fatalf("expected two NICs: %+v", state)
		}
		if _, err := os.Stat(filepath.Join(dataDir, "instances", ticketID, "nodes", state.NodeName, "state.json")); err != nil {
			t.Fatalf("node state was not written: %v", err)
		}
	}
}

func writeTestState(t *testing.T, dataDir, ticketID string, status model.InstanceStatus) *model.InstanceState {
	t.Helper()
	instanceDir := filepath.Join(dataDir, "instances", ticketID)
	if err := os.MkdirAll(instanceDir, 0755); err != nil {
		t.Fatal(err)
	}
	instanceID := ticketID + "-g1"
	state := &model.InstanceState{
		InstanceID:  instanceID,
		TicketID:    ticketID,
		ProblemID:   "nginx-001",
		Status:      status,
		Worker:      "worker-test",
		Generation:  1,
		RootFSPath:  filepath.Join(instanceDir, "rootfs.ext4"),
		KernelPath:  filepath.Join(dataDir, "kernels", "vmlinux"),
		SocketPath:  filepath.Join(instanceDir, "firecracker.socket"),
		ConfigPath:  filepath.Join(instanceDir, "firecracker.json"),
		StdoutLog:   filepath.Join(instanceDir, "stdout.log"),
		StderrLog:   filepath.Join(instanceDir, "stderr.log"),
		MetricsFIFO: filepath.Join(instanceDir, "metrics.fifo"),
		TapName:     GenerateTapName(instanceID),
		GuestMAC:    "06:00:AC:10:0A:02",
		GuestIP:     "172.16.10.2",
		HostIP:      "172.16.10.1",
		Prefix:      30,
		SSHUser:     "root",
		SSHPort:     22,
		PID:         12345,
		CreatedAt:   "2026-05-29T01:32:45Z",
	}
	if err := store.WriteState(filepath.Join(instanceDir, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	return state
}

func writeTestNodeState(t *testing.T, dataDir, problemID, ticketID, nodeName, guestIP string) *model.InstanceState {
	t.Helper()
	nodeDir := filepath.Join(dataDir, "instances", ticketID, "nodes", nodeName)
	if err := os.MkdirAll(nodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	instanceID := InstanceIDForNode(ticketID, nodeName, 1)
	bridgeName := GenerateBridgeNameForNetwork(ticketID, "mgmt")
	tapName := GenerateTapName(instanceID + "-eth0")
	hostIP := "10.30.1.1"
	state := &model.InstanceState{
		InstanceID:  instanceID,
		TicketID:    ticketID,
		ProblemID:   problemID,
		NodeName:    nodeName,
		Status:      model.StatusRunning,
		Worker:      "worker-test",
		Generation:  1,
		RootFSPath:  filepath.Join(nodeDir, "rootfs.ext4"),
		KernelPath:  filepath.Join(dataDir, "kernels", "vmlinux"),
		SocketPath:  filepath.Join(nodeDir, "firecracker.socket"),
		ConfigPath:  filepath.Join(nodeDir, "firecracker.json"),
		StdoutLog:   filepath.Join(nodeDir, "stdout.log"),
		StderrLog:   filepath.Join(nodeDir, "stderr.log"),
		MetricsFIFO: filepath.Join(nodeDir, "metrics.fifo"),
		Namespace:   GenerateNamespaceName(ticketID),
		BridgeName:  bridgeName,
		TapName:     tapName,
		GuestMAC:    GenerateGuestMACForIP(guestIP, instanceID),
		GuestIP:     guestIP,
		HostIP:      hostIP,
		Prefix:      24,
		SSHUser:     "root",
		SSHPort:     22,
		PID:         12345,
		CreatedAt:   "2026-05-29T01:32:45Z",
		NICs: []model.InstanceNICState{
			{
				Name:       "eth0",
				Network:    "mgmt",
				BridgeName: bridgeName,
				TapName:    tapName,
				GuestMAC:   GenerateGuestMACForIP(guestIP, instanceID+"-eth0"),
				GuestIP:    guestIP,
				HostIP:     hostIP,
				CIDR:       guestIP + "/24",
				Prefix:     24,
				Management: true,
			},
		},
	}
	state.GuestMAC = state.NICs[0].GuestMAC
	if err := store.WriteState(filepath.Join(nodeDir, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	return state
}

func writeMinimalProblem(t *testing.T, dataDir, problemID string) {
	t.Helper()
	problemDir := filepath.Join(dataDir, "problems", problemID)
	if err := os.MkdirAll(problemDir, 0755); err != nil {
		t.Fatal(err)
	}
	problemYAML := `
id: ` + problemID + `
title: nginx broken
image:
  kernel: ` + filepath.Join(dataDir, "kernels", "vmlinux") + `
  rootfs_template: ` + filepath.Join(problemDir, "rootfs.base.ext4") + `
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: /bin/true
`
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(problemYAML), 0644); err != nil {
		t.Fatal(err)
	}
}

func createTestExt4RootFS(t *testing.T, path string) {
	t.Helper()
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		t.Skip("mkfs.ext4 is required for rootfs injection test")
	}
	if _, err := exec.LookPath("debugfs"); err != nil {
		t.Skip("debugfs is required for rootfs injection test")
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(16 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("mkfs.ext4", "-F", "-q", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mkfs.ext4 failed: %v: %s", err, output)
	}
}
