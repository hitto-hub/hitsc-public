package snapshot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hitto/hitsc/internal/config"
)

func TestResolveUsesLatestSnapshot(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), SnapshotID: LatestID}
	dir, err := SnapshotDir(cfg, "smoke-001", "snap-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	meta := Metadata{
		SnapshotID:              "snap-test",
		ProblemID:               "smoke-001",
		ReadyPoint:              DefaultReadyPoint,
		RootFSSnapshotPath:      filepath.Join(dir, RootFSName),
		DrivePathOnHost:         RootFSName,
		IdentityDrivePath:       filepath.Join(dir, "identity.ext4"),
		IdentityDrivePathOnHost: "identity.ext4",
		SnapshotPath:            filepath.Join(dir, StateName),
		MemoryPath:              filepath.Join(dir, MemoryName),
		RootFSSnapshotSHA256:    "rootfs-hash",
	}
	if err := WriteMetadata(filepath.Join(dir, MetadataName), meta); err != nil {
		t.Fatal(err)
	}
	if err := WriteLatest(cfg, "smoke-001", "snap-test"); err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(cfg, "smoke-001")
	if err != nil {
		t.Fatal(err)
	}
	if got.Metadata.SnapshotID != "snap-test" {
		t.Fatalf("SnapshotID = %q, want snap-test", got.Metadata.SnapshotID)
	}
	if got.Metadata.Profile != ProfileFast {
		t.Fatalf("Profile = %q, want %q", got.Metadata.Profile, ProfileFast)
	}
	if got.RootFS != filepath.Join(dir, RootFSName) {
		t.Fatalf("RootFS = %q", got.RootFS)
	}
	if got.State != filepath.Join(dir, StateName) {
		t.Fatalf("State = %q", got.State)
	}
	if got.Memory != filepath.Join(dir, MemoryName) {
		t.Fatalf("Memory = %q", got.Memory)
	}
	if got.IdentityDrive != filepath.Join(dir, "identity.ext4") {
		t.Fatalf("IdentityDrive = %q", got.IdentityDrive)
	}
}

func TestResolveManualArtifactsRequireAllPaths(t *testing.T) {
	cfg := config.Config{
		DataDir:        t.TempDir(),
		SnapshotRootFS: "/tmp/rootfs.ext4",
		SnapshotState:  "/tmp/snapshot.state",
	}
	if _, err := Resolve(cfg, "smoke-001"); err == nil {
		t.Fatal("Resolve() error = nil, want missing memory path error")
	}

	cfg.SnapshotMemory = "/tmp/snapshot.mem"
	got, err := Resolve(cfg, "smoke-001")
	if err != nil {
		t.Fatal(err)
	}
	if got.Metadata.SnapshotID != "manual" {
		t.Fatalf("SnapshotID = %q, want manual", got.Metadata.SnapshotID)
	}
	if got.Metadata.Profile != "manual" {
		t.Fatalf("Profile = %q, want manual", got.Metadata.Profile)
	}
	if got.RootFS != cfg.SnapshotRootFS || got.State != cfg.SnapshotState || got.Memory != cfg.SnapshotMemory {
		t.Fatalf("manual paths not preserved: %+v", got)
	}
}

func TestResolveRejectsRequestedProfileMismatch(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), SnapshotID: "snap-test", SnapshotProfile: ProfileReunique}
	dir, err := SnapshotDir(cfg, "smoke-001", "snap-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	meta := Metadata{
		SnapshotID: "snap-test",
		ProblemID:  "smoke-001",
		Profile:    ProfileFast,
		ReadyPoint: ReadyPointSSH,
	}
	if err := WriteMetadata(filepath.Join(dir, MetadataName), meta); err != nil {
		t.Fatal(err)
	}

	if _, err := Resolve(cfg, "smoke-001"); err == nil {
		t.Fatal("Resolve() accepted snapshot profile mismatch")
	}
}

func TestListNormalizesProfile(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	dir, err := SnapshotDir(cfg, "smoke-001", "snap-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	meta := Metadata{
		SnapshotID: "snap-test",
		ProblemID:  "smoke-001",
		ReadyPoint: ReadyPointReuniqueWaiting,
	}
	if err := WriteMetadata(filepath.Join(dir, MetadataName), meta); err != nil {
		t.Fatal(err)
	}

	items, err := NewService(cfg, nil).List("smoke-001")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(items))
	}
	if items[0].Profile != ProfileReunique {
		t.Fatalf("Profile = %q, want %q", items[0].Profile, ProfileReunique)
	}
}

func TestResolveMultiVMNodes(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), SnapshotID: "snap-multi"}
	dir, err := SnapshotDir(cfg, "docker-iptables-001", "snap-multi")
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"server", "client1"} {
		nodeDir := filepath.Join(dir, node)
		if err := os.MkdirAll(nodeDir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{RootFSName, StateName, MemoryName, "identity.ext4"} {
			if err := os.WriteFile(filepath.Join(nodeDir, name), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	meta := Metadata{
		SnapshotID: "snap-multi",
		ProblemID:  "docker-iptables-001",
		ReadyPoint: DefaultReadyPoint,
		Nodes: []NodeMetadata{
			{
				Name:               "server",
				RootFSSnapshotPath: filepath.Join(dir, "server", RootFSName),
				SnapshotPath:       filepath.Join(dir, "server", StateName),
				MemoryPath:         filepath.Join(dir, "server", MemoryName),
				IdentityDrivePath:  filepath.Join(dir, "server", "identity.ext4"),
			},
			{
				Name:               "client1",
				RootFSSnapshotPath: filepath.Join(dir, "client1", RootFSName),
				SnapshotPath:       filepath.Join(dir, "client1", StateName),
				MemoryPath:         filepath.Join(dir, "client1", MemoryName),
				IdentityDrivePath:  filepath.Join(dir, "client1", "identity.ext4"),
			},
		},
	}
	if err := WriteMetadata(filepath.Join(dir, MetadataName), meta); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(cfg, "docker-iptables-001")
	if err != nil {
		t.Fatal(err)
	}
	if got.Nodes["server"].RootFS != filepath.Join(dir, "server", RootFSName) {
		t.Fatalf("server RootFS = %q", got.Nodes["server"].RootFS)
	}
	if got.Nodes["client1"].State != filepath.Join(dir, "client1", StateName) {
		t.Fatalf("client1 State = %q", got.Nodes["client1"].State)
	}
	if got.Nodes["server"].IdentityDrive != filepath.Join(dir, "server", "identity.ext4") {
		t.Fatalf("server IdentityDrive = %q", got.Nodes["server"].IdentityDrive)
	}
}
