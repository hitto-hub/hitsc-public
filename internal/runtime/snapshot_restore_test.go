package runtime

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/hitto/hitsc/internal/model"
)

func TestSnapshotLoadPayloadUsesNetworkOverrides(t *testing.T) {
	rt := NewSnapshotRestoreRuntime("firecracker", "/snap/state", "/snap/mem")
	instance := &model.InstanceState{
		NICs: []model.InstanceNICState{
			{Name: "eth0", TapName: "tap-mgmt"},
			{Name: "eth1", TapName: "tap-lan"},
		},
	}

	statePath, memoryPath := rt.snapshotPaths(instance)
	got := rt.snapshotLoadPayload(instance, statePath, memoryPath)
	if got.SnapshotPath != "/snap/state" {
		t.Fatalf("SnapshotPath = %q", got.SnapshotPath)
	}
	if got.MemBackend.BackendType != "File" || got.MemBackend.BackendPath != "/snap/mem" {
		t.Fatalf("MemBackend = %#v", got.MemBackend)
	}
	if !got.ResumeVM {
		t.Fatal("ResumeVM = false, want true")
	}
	if got.ClockRealtime {
		t.Fatal("ClockRealtime = true, want false unless snapshot state supports it")
	}
	if len(got.NetworkOverrides) != 2 {
		t.Fatalf("NetworkOverrides len = %d, want 2", len(got.NetworkOverrides))
	}
	if got.NetworkOverrides[0].IfaceID != "eth0" || got.NetworkOverrides[0].HostDevName != "tap-mgmt" {
		t.Fatalf("first override = %#v", got.NetworkOverrides[0])
	}
	if got.NetworkOverrides[1].IfaceID != "eth1" || got.NetworkOverrides[1].HostDevName != "tap-lan" {
		t.Fatalf("second override = %#v", got.NetworkOverrides[1])
	}
}

func TestSnapshotLoadPayloadFallsBackToTopLevelTap(t *testing.T) {
	rt := NewSnapshotRestoreRuntime("firecracker", "/snap/state", "/snap/mem")
	instance := &model.InstanceState{TapName: "tap-single"}
	statePath, memoryPath := rt.snapshotPaths(instance)
	got := rt.snapshotLoadPayload(instance, statePath, memoryPath)

	if len(got.NetworkOverrides) != 1 {
		t.Fatalf("NetworkOverrides len = %d, want 1", len(got.NetworkOverrides))
	}
	if got.NetworkOverrides[0].IfaceID != "eth0" || got.NetworkOverrides[0].HostDevName != "tap-single" {
		t.Fatalf("override = %#v", got.NetworkOverrides[0])
	}
}

func TestSnapshotRestoreStartRequiresSnapshotPaths(t *testing.T) {
	rt := NewSnapshotRestoreRuntime("firecracker", "", "")
	_, err := rt.Start(context.Background(), nil, &model.InstanceState{})
	if err == nil || !strings.Contains(err.Error(), "HITSC_SNAPSHOT_STATE") {
		t.Fatalf("Start error = %v, want HITSC_SNAPSHOT_STATE error", err)
	}
}

func TestSnapshotRestoreValidateArtifacts(t *testing.T) {
	dir := t.TempDir()
	state := dir + "/state"
	mem := dir + "/mem"
	if err := os.WriteFile(state, []byte("state"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mem, []byte("mem"), 0644); err != nil {
		t.Fatal(err)
	}

	rt := NewSnapshotRestoreRuntime("firecracker", state, mem)
	if err := validateSnapshotArtifacts(rt.SnapshotPath, rt.MemoryPath); err != nil {
		t.Fatalf("validateSnapshotArtifacts() error = %v", err)
	}
}

func TestSnapshotRestoreUsesInstanceSnapshotPaths(t *testing.T) {
	rt := NewSnapshotRestoreRuntime("firecracker", "/runtime/state", "/runtime/mem")
	instance := &model.InstanceState{
		SnapshotPath:   "/instance/state",
		SnapshotMemory: "/instance/mem",
		TapName:        "tap-single",
	}
	statePath, memoryPath := rt.snapshotPaths(instance)
	got := rt.snapshotLoadPayload(instance, statePath, memoryPath)

	if got.SnapshotPath != "/instance/state" {
		t.Fatalf("SnapshotPath = %q, want instance path", got.SnapshotPath)
	}
	if got.MemBackend.BackendPath != "/instance/mem" {
		t.Fatalf("MemBackend.BackendPath = %q, want instance path", got.MemBackend.BackendPath)
	}
}

func TestNewBackendSelectsSnapshotRestore(t *testing.T) {
	got := NewBackend(BackendSnapshotRestore, "firecracker", "/snap/state", "/snap/mem")
	rt, ok := got.(*SnapshotRestoreRuntime)
	if !ok {
		t.Fatalf("NewBackend returned %T, want *SnapshotRestoreRuntime", got)
	}
	if rt.SnapshotPath != "/snap/state" || rt.MemoryPath != "/snap/mem" {
		t.Fatalf("snapshot paths = %q %q", rt.SnapshotPath, rt.MemoryPath)
	}
}

func TestNewBackendRejectsUnknownBackend(t *testing.T) {
	got := NewBackend("bogus", "firecracker", "", "")
	_, err := got.Start(context.Background(), nil, &model.InstanceState{})
	if err == nil || !strings.Contains(err.Error(), "unknown runtime backend: bogus") {
		t.Fatalf("Start error = %v, want unknown backend error", err)
	}
}
