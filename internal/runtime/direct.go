package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hitto/hitsc/internal/bench"
	"github.com/hitto/hitsc/internal/firecracker"
	"github.com/hitto/hitsc/internal/model"
)

const killSignal = syscall.SIGKILL

type DirectFirecrackerRuntime struct {
	BinaryPath   string
	APITimeout   time.Duration
	BenchBackend string
}

func NewDirectFirecrackerRuntime(binaryPath string) *DirectFirecrackerRuntime {
	return &DirectFirecrackerRuntime{
		BinaryPath:   binaryPath,
		APITimeout:   5 * time.Second,
		BenchBackend: BackendDirect,
	}
}

func (r *DirectFirecrackerRuntime) Start(ctx context.Context, problem *model.Problem, instance *model.InstanceState) (int, error) {
	_ = os.Remove(instance.SocketPath)
	fields := runtimeBenchFields(r.benchBackend(), problem, instance)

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
	if err := bench.Do("firecracker_machine_config", fields, func() error {
		return api.Put("/machine-config", firecracker.MachineConfig{
			VCPUCount:  problem.Runtime.VCPU,
			MemSizeMiB: problem.Runtime.MemoryMiB,
			SMT:        false,
		})
	}); err != nil {
		_ = signalPID(pid, killSignal)
		return 0, err
	}
	if err := bench.Do("firecracker_boot_source", fields, func() error {
		return api.Put("/boot-source", firecracker.BootSource{
			KernelImagePath: instance.KernelPath,
			BootArgs:        problem.Runtime.KernelArgs,
		})
	}); err != nil {
		_ = signalPID(pid, killSignal)
		return 0, err
	}
	if err := bench.Do("firecracker_drive_config", fields, func() error {
		return api.Put("/drives/rootfs", firecracker.Drive{
			DriveID:      "rootfs",
			PathOnHost:   drivePathOnHost(instance),
			IsRootDevice: true,
			IsReadOnly:   false,
		})
	}); err != nil {
		_ = signalPID(pid, killSignal)
		return 0, err
	}
	extra, err := extraDrives(instance)
	if err != nil {
		_ = signalPID(pid, killSignal)
		return 0, err
	}
	for _, drive := range extra {
		driveFields := cloneFields(fields)
		driveFields["drive_id"] = drive.DriveID
		if err := bench.Do("firecracker_drive_config", driveFields, func() error {
			return api.Put("/drives/"+drive.DriveID, drive)
		}); err != nil {
			_ = signalPID(pid, killSignal)
			return 0, err
		}
	}
	nics := instance.NICs
	if len(nics) == 0 {
		nics = []model.InstanceNICState{{
			Name:     "eth0",
			GuestMAC: instance.GuestMAC,
			TapName:  instance.TapName,
		}}
	}
	for _, nic := range nics {
		nicFields := cloneFields(fields)
		nicFields["nic"] = nic.Name
		if err := bench.Do("firecracker_network_config", nicFields, func() error {
			return api.Put("/network-interfaces/"+nic.Name, firecracker.NetworkInterface{
				IfaceID:     nic.Name,
				GuestMAC:    nic.GuestMAC,
				HostDevName: nic.TapName,
			})
		}); err != nil {
			_ = signalPID(pid, killSignal)
			return 0, err
		}
	}
	if err := bench.Do("firecracker_instance_start", fields, func() error {
		return api.Put("/actions", firecracker.Action{ActionType: "InstanceStart"})
	}); err != nil {
		_ = signalPID(pid, killSignal)
		return 0, err
	}
	return pid, nil
}

func (r *DirectFirecrackerRuntime) Stop(ctx context.Context, instance *model.InstanceState) error {
	fields := runtimeBenchFields(r.benchBackend(), nil, instance)
	if instance.PID == 0 || !r.managedProcessAlive(instance) {
		pid, ok := r.findManagedPID(instance)
		if !ok {
			_ = os.Remove(instance.SocketPath)
			return nil
		}
		instance.PID = pid
	}

	api := firecracker.NewAPIClient(instance.SocketPath, r.APITimeout)
	// TODO(hitsc): Do not silently ignore SendCtrlAltDel errors forever.
	// For MVP, falling back to SIGTERM/SIGKILL is acceptable, but later this
	// should be recorded in ticket/instance events for debugging.
	_ = api.Put("/actions", firecracker.Action{ActionType: "SendCtrlAltDel"})
	if waitForExit(ctx, instance.PID, 5*time.Second) {
		_ = os.Remove(instance.SocketPath)
		return nil
	}
	return bench.Do("runtime_stop", fields, func() error {
		_ = signalPID(instance.PID, syscall.SIGTERM)
		if waitForExit(ctx, instance.PID, 3*time.Second) {
			_ = os.Remove(instance.SocketPath)
			return nil
		}
		_ = signalPID(instance.PID, killSignal)
		_ = os.Remove(instance.SocketPath)
		return nil
	})
}

func (r *DirectFirecrackerRuntime) Status(ctx context.Context, instance *model.InstanceState) (bool, error) {
	if instance.PID != 0 && r.managedProcessAlive(instance) {
		return true, nil
	}
	pid, ok := r.findManagedPID(instance)
	if !ok {
		return false, nil
	}
	instance.PID = pid
	return true, nil
}

func (r *DirectFirecrackerRuntime) Cleanup(ctx context.Context, instance *model.InstanceState) error {
	if err := r.Stop(ctx, instance); err != nil {
		return err
	}
	// TODO(hitsc): Make socket removal idempotent. Stop may already remove this
	// socket, so Cleanup should ignore os.ErrNotExist via errors.Is.
	return os.Remove(instance.SocketPath)
}

func waitForSocket(ctx context.Context, path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if st, err := os.Stat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("firecracker API socket did not appear: %s", path)
}

func waitForExit(ctx context.Context, pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false
		default:
		}
		if !processAlive(pid) {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// TODO(hitsc): signal 0 only checks whether the PID exists. If a process is
// left as a zombie or was discovered via /proc and is not our child, this may
// still report it as alive. Consider checking /proc/<pid>/stat on Linux.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := signalPID(pid, syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

func signalPID(pid int, sig syscall.Signal) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(sig)
}

func spawnFirecracker(ctx context.Context, binaryPath string, instance *model.InstanceState, fields map[string]string) (int, error) {
	stdout, err := os.OpenFile(instance.StdoutLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return 0, err
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(instance.StderrLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return 0, err
	}
	defer stderr.Close()

	cmdName := binaryPath
	cmdArgs := []string{"--api-sock", instance.SocketPath}
	if instance.Namespace != "" {
		cmdName = "ip"
		cmdArgs = []string{"netns", "exec", instance.Namespace, binaryPath, "--api-sock", instance.SocketPath}
	}
	cmd := exec.CommandContext(ctx, cmdName, cmdArgs...)
	if instance.RuntimeDir != "" {
		cmd.Dir = instance.RuntimeDir
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// TODO(hitsc): Since Firecracker is started in a separate process group,
	// consider sending signals to the whole process group instead of only the
	// parent PID. This will matter once we wrap Firecracker with jailer or helper
	// processes.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var pid int
	if err := bench.Do("firecracker_process_spawn", fields, func() error {
		if err := cmd.Start(); err != nil {
			return err
		}
		pid = cmd.Process.Pid
		return nil
	}); err != nil {
		return 0, err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return pid, nil
}

func drivePathOnHost(instance *model.InstanceState) string {
	if instance != nil && instance.DrivePathOnHost != "" {
		return instance.DrivePathOnHost
	}
	if instance == nil {
		return ""
	}
	return instance.RootFSPath
}

func extraDrives(instance *model.InstanceState) ([]firecracker.Drive, error) {
	if instance == nil || len(instance.ExtraDrives) == 0 {
		return nil, nil
	}
	drives := make([]firecracker.Drive, 0, len(instance.ExtraDrives))
	for _, drive := range instance.ExtraDrives {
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

func (r *DirectFirecrackerRuntime) managedProcessAlive(instance *model.InstanceState) bool {
	if !processAlive(instance.PID) {
		return false
	}
	if goruntime.GOOS != "linux" {
		return true
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", instance.PID))
	if err != nil {
		return false
	}
	cmdline := strings.ReplaceAll(string(b), "\x00", " ")
	return strings.Contains(cmdline, instance.SocketPath)
}

func (r *DirectFirecrackerRuntime) findManagedPID(instance *model.InstanceState) (int, bool) {
	if goruntime.GOOS != "linux" || instance.SocketPath == "" {
		return 0, false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, false
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			continue
		}
		cmdline := strings.ReplaceAll(string(b), "\x00", " ")
		if strings.Contains(cmdline, instance.SocketPath) {
			return pid, true
		}
	}
	return 0, false
}

func (r *DirectFirecrackerRuntime) benchBackend() string {
	if r.BenchBackend == "" {
		return BackendDirect
	}
	return r.BenchBackend
}

func runtimeBenchFields(backend string, problem *model.Problem, instance *model.InstanceState) map[string]string {
	if backend == "" {
		backend = BackendDirect
	}
	fields := map[string]string{
		"runtime_backend": backend,
	}
	if problem != nil {
		fields["problem_id"] = problem.ID
	}
	if instance != nil {
		if fields["problem_id"] == "" {
			fields["problem_id"] = instance.ProblemID
		}
		fields["ticket_id"] = instance.TicketID
		fields["instance_id"] = instance.InstanceID
		fields["node"] = instance.NodeName
		fields["socket_path"] = instance.SocketPath
		fields["rootfs_path"] = instance.RootFSPath
	}
	return fields
}

func cloneFields(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
