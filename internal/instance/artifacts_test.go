package instance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hitto/hitsc/internal/firecracker"
	"github.com/hitto/hitsc/internal/model"
)

func TestWriteFirecrackerConfigIncludesExtraDrives(t *testing.T) {
	dir := t.TempDir()
	state := &model.InstanceState{
		KernelPath:      "/kernels/vmlinux",
		RootFSPath:      filepath.Join(dir, "rootfs.ext4"),
		DrivePathOnHost: "rootfs.ext4",
		ConfigPath:      filepath.Join(dir, "firecracker.json"),
		TapName:         "tap-test",
		GuestMAC:        "06:00:00:00:00:01",
		ExtraDrives: []model.InstanceDriveState{{
			ID:         model.IdentityDriveID,
			Path:       filepath.Join(dir, model.IdentityDriveName),
			PathOnHost: model.IdentityDriveName,
			ReadOnly:   true,
		}},
	}
	problem := &model.Problem{
		Runtime: model.RuntimeConfig{
			VCPU:       1,
			MemoryMiB:  128,
			KernelArgs: "console=ttyS0",
		},
	}

	if err := WriteFirecrackerConfig(problem, state); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(state.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg firecracker.ConfigFile
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Drives) != 2 {
		t.Fatalf("drives len = %d, want 2: %+v", len(cfg.Drives), cfg.Drives)
	}
	if cfg.Drives[1].DriveID != model.IdentityDriveID {
		t.Fatalf("extra drive id = %q", cfg.Drives[1].DriveID)
	}
	if cfg.Drives[1].PathOnHost != model.IdentityDriveName || !cfg.Drives[1].IsReadOnly {
		t.Fatalf("identity drive = %+v", cfg.Drives[1])
	}
}
