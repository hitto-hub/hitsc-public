package config

import "testing"

func TestDefaultFirecrackerBinFindsLocalInstall(t *testing.T) {
	got := defaultFirecrackerBin()
	if got == "" {
		t.Fatal("defaultFirecrackerBin returned empty path")
	}
}

func TestFromEnvReadsRootFSBackend(t *testing.T) {
	t.Setenv("HITSC_ROOTFS_BACKEND", "reflink")

	cfg := FromEnv()
	if cfg.RootFSBackend != "reflink" {
		t.Fatalf("RootFSBackend = %q, want reflink", cfg.RootFSBackend)
	}
}

func TestFromEnvDefaultsRootFSBackendToCurrent(t *testing.T) {
	t.Setenv("HITSC_ROOTFS_BACKEND", "")

	cfg := FromEnv()
	if cfg.RootFSBackend != "current" {
		t.Fatalf("RootFSBackend = %q, want current", cfg.RootFSBackend)
	}
}

func TestFromEnvDefaultsRuntimeBackendToDirect(t *testing.T) {
	t.Setenv("HITSC_RUNTIME_BACKEND", "")

	cfg := FromEnv()
	if cfg.RuntimeBackend != "direct" {
		t.Fatalf("RuntimeBackend = %q, want direct", cfg.RuntimeBackend)
	}
}

func TestFromEnvReadsSnapshotRuntimeConfig(t *testing.T) {
	t.Setenv("HITSC_RUNTIME_BACKEND", "snapshot-restore")
	t.Setenv("HITSC_SNAPSHOT_ID", "snap-test")
	t.Setenv("HITSC_SNAPSHOT_PROFILE", "snapshot-reunique")
	t.Setenv("HITSC_SNAPSHOT_READY_POINT", "reunique_waiting")
	t.Setenv("HITSC_SNAPSHOT_ROOTFS", "/tmp/hitsc-snapshot/rootfs.ext4")
	t.Setenv("HITSC_SNAPSHOT_STATE", "/tmp/hitsc-snapshot/state")
	t.Setenv("HITSC_SNAPSHOT_MEM", "/tmp/hitsc-snapshot/mem")
	t.Setenv("HITSC_SNAPSHOT_IDENTITY_DRIVE", "/tmp/hitsc-snapshot/identity.ext4")

	cfg := FromEnv()
	if cfg.RuntimeBackend != "snapshot-restore" {
		t.Fatalf("RuntimeBackend = %q, want snapshot-restore", cfg.RuntimeBackend)
	}
	if cfg.SnapshotID != "snap-test" {
		t.Fatalf("SnapshotID = %q, want snap-test", cfg.SnapshotID)
	}
	if cfg.SnapshotProfile != "snapshot-reunique" {
		t.Fatalf("SnapshotProfile = %q", cfg.SnapshotProfile)
	}
	if cfg.SnapshotReadyPoint != "reunique_waiting" {
		t.Fatalf("SnapshotReadyPoint = %q", cfg.SnapshotReadyPoint)
	}
	if cfg.SnapshotRootFS != "/tmp/hitsc-snapshot/rootfs.ext4" {
		t.Fatalf("SnapshotRootFS = %q", cfg.SnapshotRootFS)
	}
	if cfg.SnapshotState != "/tmp/hitsc-snapshot/state" {
		t.Fatalf("SnapshotState = %q", cfg.SnapshotState)
	}
	if cfg.SnapshotMemory != "/tmp/hitsc-snapshot/mem" {
		t.Fatalf("SnapshotMemory = %q", cfg.SnapshotMemory)
	}
	if cfg.SnapshotIdentityDrive != "/tmp/hitsc-snapshot/identity.ext4" {
		t.Fatalf("SnapshotIdentityDrive = %q", cfg.SnapshotIdentityDrive)
	}
}
