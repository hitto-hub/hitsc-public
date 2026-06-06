package runtime

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/hitto/hitsc/internal/bench"
	"github.com/hitto/hitsc/internal/firecracker"
	"github.com/hitto/hitsc/internal/model"
)

const BackendSnapshotRestore = "snapshot-restore"

type SnapshotRestoreRuntime struct {
	BinaryPath   string
	SnapshotPath string
	MemoryPath   string
	APITimeout   time.Duration
	process      *DirectFirecrackerRuntime
}

func NewSnapshotRestoreRuntime(binaryPath, snapshotPath, memoryPath string) *SnapshotRestoreRuntime {
	process := NewDirectFirecrackerRuntime(binaryPath)
	process.BenchBackend = BackendSnapshotRestore
	return &SnapshotRestoreRuntime{
		BinaryPath:   binaryPath,
		SnapshotPath: snapshotPath,
		MemoryPath:   memoryPath,
		APITimeout:   5 * time.Second,
		process:      process,
	}
}

func (r *SnapshotRestoreRuntime) Start(ctx context.Context, problem *model.Problem, instance *model.InstanceState) (int, error) {
	snapshotPath, memoryPath := r.snapshotPaths(instance)
	if err := validateSnapshotArtifacts(snapshotPath, memoryPath); err != nil {
		return 0, err
	}
	_ = os.Remove(instance.SocketPath)
	fields := runtimeBenchFields(BackendSnapshotRestore, problem, instance)

	pid, err := spawnFirecracker(ctx, r.BinaryPath, instance, fields)
	if err != nil {
		return 0, err
	}
	if err := bench.Do("firecracker_api_ready", fields, func() error {
		return waitForSocket(ctx, instance.SocketPath, 5*time.Second)
	}); err != nil {
		_ = signalPID(pid, killSignal)
		return 0, err
	}

	api := firecracker.NewAPIClient(instance.SocketPath, r.APITimeout)
	if err := bench.Do("snapshot_load_api", fields, func() error {
		return api.Put("/snapshot/load", r.snapshotLoadPayload(instance, snapshotPath, memoryPath))
	}); err != nil {
		_ = signalPID(pid, killSignal)
		return 0, err
	}
	return pid, nil
}

func (r *SnapshotRestoreRuntime) Stop(ctx context.Context, instance *model.InstanceState) error {
	return r.process.Stop(ctx, instance)
}

func (r *SnapshotRestoreRuntime) Status(ctx context.Context, instance *model.InstanceState) (bool, error) {
	return r.process.Status(ctx, instance)
}

func (r *SnapshotRestoreRuntime) Cleanup(ctx context.Context, instance *model.InstanceState) error {
	return r.process.Cleanup(ctx, instance)
}

func (r *SnapshotRestoreRuntime) snapshotPaths(instance *model.InstanceState) (string, string) {
	if instance != nil && instance.SnapshotPath != "" && instance.SnapshotMemory != "" {
		return instance.SnapshotPath, instance.SnapshotMemory
	}
	return r.SnapshotPath, r.MemoryPath
}

func validateSnapshotArtifacts(snapshotPath, memoryPath string) error {
	if snapshotPath == "" {
		return fmt.Errorf("snapshot-restore runtime requires HITSC_SNAPSHOT_STATE")
	}
	if memoryPath == "" {
		return fmt.Errorf("snapshot-restore runtime requires HITSC_SNAPSHOT_MEM")
	}
	if err := requireRegularFile("snapshot state", snapshotPath); err != nil {
		return err
	}
	if err := requireRegularFile("snapshot memory", memoryPath); err != nil {
		return err
	}
	return nil
}

func (r *SnapshotRestoreRuntime) snapshotLoadPayload(instance *model.InstanceState, snapshotPath, memoryPath string) firecracker.SnapshotLoad {
	return firecracker.SnapshotLoad{
		SnapshotPath: snapshotPath,
		MemBackend: firecracker.MemoryBackend{
			BackendType: "File",
			BackendPath: memoryPath,
		},
		ResumeVM:         true,
		NetworkOverrides: snapshotNetworkOverrides(instance),
	}
}

func snapshotNetworkOverrides(instance *model.InstanceState) []firecracker.NetworkOverride {
	nics := instance.NICs
	if len(nics) == 0 {
		nics = []model.InstanceNICState{{
			Name:    "eth0",
			TapName: instance.TapName,
		}}
	}
	overrides := make([]firecracker.NetworkOverride, 0, len(nics))
	for _, nic := range nics {
		overrides = append(overrides, firecracker.NetworkOverride{
			IfaceID:     nic.Name,
			HostDevName: nic.TapName,
		})
	}
	return overrides
}

func requireRegularFile(label, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s is not readable: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file: %s", label, path)
	}
	return nil
}
