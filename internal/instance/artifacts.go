package instance

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hitto/hitsc/internal/bench"
	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/firecracker"
	"github.com/hitto/hitsc/internal/fsutil"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/runtime"
	"github.com/hitto/hitsc/internal/safety"
)

func (s Service) ensureRootFS(p *model.Problem, state *model.InstanceState) error {
	if state.RootFSPath == "" {
		return fmt.Errorf("rootfs path is empty")
	}
	if st, err := os.Stat(state.RootFSPath); err == nil {
		if !st.Mode().IsRegular() {
			return fmt.Errorf("rootfs path is not a regular file: %s", state.RootFSPath)
		}
		return s.ensureIdentityDriveForCurrentRuntime(state)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(state.RootFSPath), 0755); err != nil {
		return err
	}
	if err := s.provisionRootFS(context.Background(), p, state); err != nil {
		return err
	}
	if err := s.configureRootFSForCurrentRuntime(state); err != nil {
		_ = safety.RemoveAllUnder(state.RootFSPath, s.Config.InstancesDir())
		return err
	}
	return s.ensureIdentityDriveForCurrentRuntime(state)
}

func (s Service) provisionRootFS(ctx context.Context, p *model.Problem, state *model.InstanceState) error {
	fields := s.instanceBenchFields(p, state)
	span := bench.Start("rootfs_provision", fields)
	source := p.Image.RootFSTemplate
	if s.Config.RuntimeBackend == runtime.BackendSnapshotRestore && snapshotRootFSForState(s.Config, state) != "" {
		source = snapshotRootFSForState(s.Config, state)
		span.Set("rootfs_source", "snapshot")
	} else {
		span.Set("rootfs_source", "problem")
	}
	result, err := s.rootFSProvisioner().Provision(ctx, source, state.RootFSPath)
	if result != nil {
		span.Set("rootfs_backend", result.Backend)
		span.Set("rootfs_method", result.Method)
	}
	span.End(err)
	return err
}

func (s Service) configureRootFSForCurrentRuntime(state *model.InstanceState) error {
	if s.Config.RuntimeBackend == runtime.BackendSnapshotRestore && snapshotRootFSForState(s.Config, state) != "" {
		return nil
	}
	return s.configureRootFS(state)
}

func snapshotRootFSForState(cfg config.Config, state *model.InstanceState) string {
	if state != nil && state.SnapshotRootFS != "" {
		return state.SnapshotRootFS
	}
	if state != nil && state.NodeName != "" && cfg.SnapshotNodes != nil {
		return cfg.SnapshotNodes[state.NodeName].RootFS
	}
	return cfg.SnapshotRootFS
}

func (s Service) configureRootFS(state *model.InstanceState) error {
	fields := s.instanceBenchFields(nil, state)
	if err := bench.Do("credential_injection", fields, func() error {
		return fsutil.ConfigureRootSSHPassword(state.RootFSPath, state.SSHPassword)
	}); err != nil {
		return err
	}
	if len(state.NICs) > 0 {
		configs := make([]fsutil.StaticNetworkConfig, 0, len(state.NICs))
		for _, nic := range state.NICs {
			configs = append(configs, fsutil.StaticNetworkConfig{
				Name:     nic.Name,
				GuestIP:  nic.GuestIP,
				HostIP:   nic.HostIP,
				Prefix:   nic.Prefix,
				GuestMAC: nic.GuestMAC,
				Gateway:  nic.Gateway,
			})
		}
		return bench.Do("guest_network_config_injection", fields, func() error {
			return fsutil.ConfigureStaticNetworks(state.RootFSPath, configs)
		})
	}
	return bench.Do("guest_network_config_injection", fields, func() error {
		return fsutil.ConfigureStaticNetwork(state.RootFSPath, fsutil.StaticNetworkConfig{
			Name:     "eth0",
			GuestIP:  state.GuestIP,
			HostIP:   state.HostIP,
			Prefix:   state.Prefix,
			GuestMAC: state.GuestMAC,
			Gateway:  state.HostIP,
		})
	})
}

func (s Service) removeInstanceFiles(state *model.InstanceState, keepLogs bool) error {
	dir := filepath.Dir(state.RootFSPath)
	if keepLogs {
		paths := []string{
			state.RootFSPath,
			state.SocketPath,
			state.ConfigPath,
			state.MetricsFIFO,
			filepath.Join(dir, "state.json"),
		}
		paths = append(paths, extraDrivePaths(state)...)
		for _, path := range paths {
			if path == "" {
				continue
			}
			if err := safety.RemoveAllUnder(path, s.Config.InstancesDir()); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	}
	return safety.RemoveAllUnder(dir, s.Config.InstancesDir())
}

func (s Service) removeUnknownInstanceFiles(dir string, keepLogs bool, keepNames ...string) error {
	if !keepLogs {
		return safety.RemoveAllUnder(dir, s.Config.InstancesDir())
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "stdout.log", "stderr.log":
			continue
		}
		keepEntry := false
		for _, keepName := range keepNames {
			if entry.Name() == keepName {
				keepEntry = true
				break
			}
		}
		if keepEntry {
			continue
		}
		if err := safety.RemoveAllUnder(filepath.Join(dir, entry.Name()), s.Config.InstancesDir()); err != nil {
			return err
		}
	}
	return nil
}

func (s Service) cleanupStartFailure(state *model.InstanceState, removeRootFS bool) error {
	if state == nil {
		return nil
	}
	var firstErr error
	for _, tapName := range stateTapNames(state) {
		if tapName == "" {
			continue
		}
		if state.Namespace != "" {
			rememberError(&firstErr, s.deleteTAPInNamespace(state.Namespace, tapName))
		} else {
			rememberError(&firstErr, s.deleteTAP(tapName))
		}
	}
	if err := os.Remove(state.SocketPath); err != nil && !os.IsNotExist(err) {
		rememberError(&firstErr, err)
	}
	if !removeRootFS {
		return firstErr
	}
	paths := []string{
		state.RootFSPath,
		state.ConfigPath,
		state.MetricsFIFO,
	}
	paths = append(paths, extraDrivePaths(state)...)
	for _, path := range paths {
		if path == "" {
			continue
		}
		rememberError(&firstErr, safety.RemoveAllUnder(path, s.Config.InstancesDir()))
	}
	return firstErr
}

func (s Service) cleanupSingleStartFailure(state *model.InstanceState, removeRootFS bool) error {
	var firstErr error
	if state != nil && state.NodeName == "" && state.Namespace != "" {
		rememberError(&firstErr, s.deactivatePublishedPorts(state.TicketID, state.Namespace, state.PublishedPorts, true))
		rememberError(&firstErr, s.deleteNAT(state.Namespace, state.TicketID))
	}
	rememberError(&firstErr, s.cleanupStartFailure(state, removeRootFS))
	if state != nil && state.NodeName == "" && state.Namespace != "" {
		rememberError(&firstErr, s.deleteNamespace(state.Namespace))
	}
	return firstErr
}

func rootFSMissing(state *model.InstanceState) (bool, error) {
	if state.RootFSPath == "" {
		return false, fmt.Errorf("rootfs path is empty")
	}
	info, err := os.Stat(state.RootFSPath)
	if err == nil {
		if !info.Mode().IsRegular() {
			return false, fmt.Errorf("rootfs path is not a regular file: %s", state.RootFSPath)
		}
		return false, nil
	}
	if os.IsNotExist(err) {
		return true, nil
	}
	return false, err
}

func WriteFirecrackerConfig(p *model.Problem, state *model.InstanceState) error {
	networkInterfaces := []firecracker.NetworkInterface{{
		IfaceID:     "eth0",
		GuestMAC:    state.GuestMAC,
		HostDevName: state.TapName,
	}}
	if len(state.NICs) > 0 {
		networkInterfaces = make([]firecracker.NetworkInterface, 0, len(state.NICs))
		for _, nic := range state.NICs {
			networkInterfaces = append(networkInterfaces, firecracker.NetworkInterface{
				IfaceID:     nic.Name,
				GuestMAC:    nic.GuestMAC,
				HostDevName: nic.TapName,
			})
		}
	}
	drives, err := stateDrives(state)
	if err != nil {
		return err
	}
	cfg := firecracker.ConfigFile{
		BootSource: firecracker.BootSource{
			KernelImagePath: state.KernelPath,
			BootArgs:        p.Runtime.KernelArgs,
		},
		Drives: drives,
		MachineConfig: firecracker.MachineConfig{
			VCPUCount:  problemRuntimeVCPU(p),
			MemSizeMiB: p.Runtime.MemoryMiB,
			SMT:        false,
		},
		NetworkInterfaces: networkInterfaces,
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(state.ConfigPath)
	tmp, err := os.CreateTemp(dir, ".firecracker-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, state.ConfigPath)
}

func stateDrivePathOnHost(state *model.InstanceState) string {
	if state != nil && state.DrivePathOnHost != "" {
		return state.DrivePathOnHost
	}
	if state == nil {
		return ""
	}
	return state.RootFSPath
}

func stateDrives(state *model.InstanceState) ([]firecracker.Drive, error) {
	drives := []firecracker.Drive{{
		DriveID:      "rootfs",
		PathOnHost:   stateDrivePathOnHost(state),
		IsRootDevice: true,
		IsReadOnly:   false,
	}}
	if state == nil {
		return drives, nil
	}
	for _, drive := range state.ExtraDrives {
		if drive.ID == "" || drive.Path == "" {
			continue
		}
		if err := model.ValidateDriveID(drive.ID); err != nil {
			return nil, err
		}
		if drive.ID == "rootfs" {
			return nil, fmt.Errorf("extra drive id %q is reserved", drive.ID)
		}
		pathOnHost := drive.PathOnHost
		if pathOnHost == "" {
			pathOnHost = drive.Path
		}
		drives = append(drives, firecracker.Drive{
			DriveID:      drive.ID,
			PathOnHost:   pathOnHost,
			IsRootDevice: false,
			IsReadOnly:   drive.ReadOnly,
		})
	}
	return drives, nil
}

func extraDrivePaths(state *model.InstanceState) []string {
	if state == nil || len(state.ExtraDrives) == 0 {
		return nil
	}
	paths := make([]string, 0, len(state.ExtraDrives))
	for _, drive := range state.ExtraDrives {
		if drive.Path != "" {
			paths = append(paths, drive.Path)
		}
	}
	return paths
}

func problemRuntimeVCPU(p *model.Problem) int {
	if p.Runtime.VCPU == 0 {
		return 1
	}
	return p.Runtime.VCPU
}
