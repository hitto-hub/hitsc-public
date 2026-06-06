package config

import (
	"os"
	"path/filepath"

	"github.com/hitto/hitsc/internal/rootfs"
)

const DefaultDataDir = "/var/lib/hitsc-firecracker"

type Config struct {
	DataDir               string
	FirecrackerBin        string
	WorkerName            string
	RootFSBackend         string
	RuntimeBackend        string
	SnapshotID            string
	SnapshotProfile       string
	SnapshotReadyPoint    string
	SnapshotRootFS        string
	SnapshotState         string
	SnapshotMemory        string
	SnapshotIdentityDrive string
	SnapshotNodes         map[string]SnapshotNodePaths
	SnapshotStrictHash    bool
}

type SnapshotNodePaths struct {
	RootFS        string
	State         string
	Memory        string
	IdentityDrive string
}

func FromEnv() Config {
	hostname, _ := os.Hostname()
	return Config{
		DataDir:               envOr("HITSC_DATA_DIR", DefaultDataDir),
		FirecrackerBin:        envOr("HITSC_FIRECRACKER_BIN", defaultFirecrackerBin()),
		WorkerName:            envOr("HITSC_WORKER_NAME", hostname),
		RootFSBackend:         envOr("HITSC_ROOTFS_BACKEND", rootfs.BackendCurrent),
		RuntimeBackend:        envOr("HITSC_RUNTIME_BACKEND", "direct"),
		SnapshotID:            envOr("HITSC_SNAPSHOT_ID", "latest"),
		SnapshotProfile:       os.Getenv("HITSC_SNAPSHOT_PROFILE"),
		SnapshotReadyPoint:    os.Getenv("HITSC_SNAPSHOT_READY_POINT"),
		SnapshotRootFS:        os.Getenv("HITSC_SNAPSHOT_ROOTFS"),
		SnapshotState:         os.Getenv("HITSC_SNAPSHOT_STATE"),
		SnapshotMemory:        os.Getenv("HITSC_SNAPSHOT_MEM"),
		SnapshotIdentityDrive: os.Getenv("HITSC_SNAPSHOT_IDENTITY_DRIVE"),
		SnapshotStrictHash:    os.Getenv("HITSC_SNAPSHOT_STRICT_HASH") == "1",
	}
}

func (c Config) ProblemsDir() string {
	return filepath.Join(c.DataDir, "problems")
}

func (c Config) InstancesDir() string {
	return filepath.Join(c.DataDir, "instances")
}

func (c Config) TicketsDir() string {
	return filepath.Join(c.DataDir, "tickets")
}

func (c Config) MetadataDir() string {
	return filepath.Join(c.DataDir, "metadata")
}

func (c Config) SnapshotsDir() string {
	return filepath.Join(c.DataDir, "snapshots")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func defaultFirecrackerBin() string {
	for _, path := range []string{
		"/usr/local/bin/firecracker",
		"/usr/bin/firecracker",
	} {
		if isExecutable(path) {
			return path
		}
	}
	return "firecracker"
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0111 != 0
}
