package doctor

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	problemsvc "github.com/hitto/hitsc/internal/problem"
	_ "modernc.org/sqlite"
)

type Status string

const (
	StatusOK   Status = "OK"
	StatusWarn Status = "WARN"
	StatusFail Status = "FAIL"
	StatusSkip Status = "SKIP"
)

type Check struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Status  Status `json:"status"`
	Subject string `json:"subject"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

type Summary struct {
	OK    int `json:"ok"`
	Warn  int `json:"warn"`
	Fail  int `json:"fail"`
	Skip  int `json:"skip"`
	Total int `json:"total"`
}

type Result struct {
	Checks  []Check `json:"checks"`
	Summary Summary `json:"summary"`
}

type Options struct {
	ProblemID string
	Strict    bool
}

func (r Result) HasFail() bool {
	return r.Summary.Fail > 0
}

func (r Result) HasWarn() bool {
	return r.Summary.Warn > 0
}

func (r Result) ExitCode(strict bool) int {
	if r.HasFail() || (strict && r.HasWarn()) {
		return 1
	}
	return 0
}

func Run(ctx context.Context, cfg config.Config, opts Options) Result {
	r := &runner{ctx: ctx, cfg: cfg}
	r.addSystemChecks()
	r.addPrivilegeChecks()
	r.addCommandChecks()
	r.addKVMChecks()
	r.addNetworkChecks()
	r.addDataDirChecks()
	if opts.ProblemID != "" {
		r.addProblemChecks(opts.ProblemID)
	}
	return r.result()
}

type runner struct {
	ctx    context.Context
	cfg    config.Config
	checks []Check
}

func (r *runner) add(status Status, group, id, subject, message string, detail ...string) {
	check := Check{
		ID:      id,
		Group:   group,
		Status:  status,
		Subject: subject,
		Message: message,
	}
	if len(detail) > 0 {
		check.Detail = strings.Join(nonEmpty(detail), "\n")
	}
	r.checks = append(r.checks, check)
}

func (r *runner) result() Result {
	out := Result{Checks: r.checks}
	for _, check := range out.Checks {
		switch check.Status {
		case StatusOK:
			out.Summary.OK++
		case StatusWarn:
			out.Summary.Warn++
		case StatusFail:
			out.Summary.Fail++
		case StatusSkip:
			out.Summary.Skip++
		}
		out.Summary.Total++
	}
	return out
}

func (r *runner) addSystemChecks() {
	if runtime.GOOS == "linux" {
		r.add(StatusOK, "system", "system.os", runtime.GOOS, "Linux host OS is supported")
	} else {
		r.add(StatusFail, "system", "system.os", runtime.GOOS, "Firecracker workers require Linux")
	}
	switch runtime.GOARCH {
	case "amd64", "arm64":
		r.add(StatusOK, "system", "system.arch", runtime.GOARCH, "supported architecture for HITSC worker")
	default:
		r.add(StatusWarn, "system", "system.arch", runtime.GOARCH, "architecture is not a usual Firecracker worker target")
	}
	if hostname, err := os.Hostname(); err == nil && hostname != "" {
		r.add(StatusOK, "system", "system.hostname", hostname, "hostname is available")
	} else {
		r.add(StatusWarn, "system", "system.hostname", "hostname", "hostname could not be read", errString(err))
	}
	if out, err := commandOutput(r.ctx, 2*time.Second, "uname", "-r"); err != nil {
		r.add(StatusWarn, "system", "system.kernel", "uname -r", "kernel release could not be read", err.Error(), strings.TrimSpace(out))
	} else {
		r.add(StatusOK, "system", "system.kernel", strings.TrimSpace(out), "kernel release is available")
	}
	if out, err := commandOutput(r.ctx, 2*time.Second, "uname", "-m"); err != nil {
		r.add(StatusWarn, "system", "system.uname_m", "uname -m", "machine architecture could not be read", err.Error(), strings.TrimSpace(out))
	} else {
		r.add(StatusOK, "system", "system.uname_m", strings.TrimSpace(out), "machine architecture is available")
	}
}

func (r *runner) addPrivilegeChecks() {
	if os.Geteuid() == 0 {
		r.add(StatusOK, "privilege", "privilege.root", "root", "running as root")
		return
	}
	r.add(StatusWarn, "privilege", "privilege.root", "non-root", "not running as root; start/network operations usually need sudo")
}

func (r *runner) addCommandChecks() {
	firecrackerPath, err := executablePath(r.cfg.FirecrackerBin)
	if err != nil {
		r.add(StatusFail, "command", "command.firecracker", r.cfg.FirecrackerBin, "Firecracker binary is not executable", err.Error())
	} else {
		out, runErr := commandOutput(r.ctx, 2*time.Second, firecrackerPath, "--version")
		if runErr != nil {
			r.add(StatusWarn, "command", "command.firecracker", firecrackerPath, "Firecracker exists but --version failed", runErr.Error(), strings.TrimSpace(out))
		} else if strings.TrimSpace(out) == "" {
			r.add(StatusWarn, "command", "command.firecracker", firecrackerPath, "Firecracker exists but --version returned empty output")
		} else {
			r.add(StatusOK, "command", "command.firecracker", firecrackerPath, firstLine(out, "Firecracker version is available"))
		}
	}

	jailerCandidate := "jailer"
	if strings.Contains(r.cfg.FirecrackerBin, string(os.PathSeparator)) {
		jailerCandidate = filepath.Join(filepath.Dir(r.cfg.FirecrackerBin), "jailer")
	}
	if jailerPath, err := executablePath(jailerCandidate); err != nil {
		r.add(StatusWarn, "command", "command.jailer", jailerCandidate, "jailer is not installed; direct runtime still works")
	} else {
		r.add(StatusOK, "command", "command.jailer", jailerPath, "jailer is available for future runtime support")
	}

	required := []string{
		"ip",
		"iptables",
		"ssh",
		"curl",
		"debugfs",
		"mkfs.ext4",
		"openssl",
		"bash",
		"cp",
		"ss",
		"sysctl",
	}
	for _, name := range required {
		if path, err := executablePath(name); err != nil {
			r.add(StatusFail, "command", "command."+name, name, "required command is missing", err.Error())
		} else {
			r.add(StatusOK, "command", "command."+name, path, "required command is available")
		}
	}
	for _, name := range []string{"lsmod", "modprobe"} {
		if path, err := executablePath(name); err != nil {
			r.add(StatusWarn, "command", "command."+name, name, "optional kmod command is missing")
		} else {
			r.add(StatusOK, "command", "command."+name, path, "optional kmod command is available")
		}
	}
}

func (r *runner) addKVMChecks() {
	info, err := os.Stat("/dev/kvm")
	if err != nil {
		r.add(StatusFail, "kvm", "kvm.device", "/dev/kvm", "KVM device is missing", err.Error())
	} else if info.IsDir() {
		r.add(StatusFail, "kvm", "kvm.device", "/dev/kvm", "KVM path is a directory, not a device")
	} else {
		r.add(StatusOK, "kvm", "kvm.device", "/dev/kvm", "KVM device exists")
	}

	if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err != nil {
		detail := []string{err.Error()}
		if os.Geteuid() != 0 {
			detail = append(detail, "user may need membership in the kvm group, or sudo")
		}
		r.add(StatusFail, "kvm", "kvm.access", "/dev/kvm", "current process cannot open /dev/kvm read-write", detail...)
	} else {
		_ = f.Close()
		r.add(StatusOK, "kvm", "kvm.access", "/dev/kvm", "current process can open /dev/kvm read-write")
	}

	if runtime.GOARCH != "amd64" {
		r.add(StatusSkip, "kvm", "kvm.cpu_flags", runtime.GOARCH, "x86 vmx/svm flag check is skipped on this architecture")
	} else if data, err := os.ReadFile("/proc/cpuinfo"); err != nil {
		r.add(StatusWarn, "kvm", "kvm.cpu_flags", "/proc/cpuinfo", "CPU flags could not be read", err.Error())
	} else {
		text := string(data)
		if strings.Contains(text, " vmx ") || strings.Contains(text, " svm ") {
			r.add(StatusOK, "kvm", "kvm.cpu_flags", "/proc/cpuinfo", "CPU virtualization flag is visible")
		} else {
			r.add(StatusFail, "kvm", "kvm.cpu_flags", "/proc/cpuinfo", "CPU virtualization flag vmx/svm is not visible")
		}
	}

	if data, err := os.ReadFile("/proc/modules"); err != nil {
		r.add(StatusWarn, "kvm", "kvm.modules", "/proc/modules", "kernel module list could not be read", err.Error())
	} else {
		text := string(data)
		if strings.Contains(text, "kvm ") || strings.Contains(text, "kvm_intel ") || strings.Contains(text, "kvm_amd ") {
			r.add(StatusOK, "kvm", "kvm.modules", "/proc/modules", "KVM module is visible")
		} else {
			r.add(StatusWarn, "kvm", "kvm.modules", "/proc/modules", "KVM module is not visible; it may be built in or not loaded")
		}
	}
}

func (r *runner) addNetworkChecks() {
	if out, err := commandOutput(r.ctx, 2*time.Second, "ip", "netns", "list"); err != nil {
		r.add(StatusFail, "network", "network.netns_list", "ip netns list", "network namespace listing failed", err.Error(), strings.TrimSpace(out))
	} else {
		r.add(StatusOK, "network", "network.netns_list", "ip netns list", "network namespace command works")
	}
	if out, err := commandOutput(r.ctx, 2*time.Second, "ip", "tuntap", "help"); err != nil && !strings.Contains(out, "Usage: ip tuntap") {
		r.add(StatusFail, "network", "network.tuntap_help", "ip tuntap help", "TAP management command failed", err.Error(), strings.TrimSpace(out))
	} else {
		r.add(StatusOK, "network", "network.tuntap_help", "ip tuntap help", "TAP management command is available")
	}
	if out, err := commandOutput(r.ctx, 2*time.Second, "iptables", "--version"); err != nil {
		r.add(StatusFail, "network", "network.iptables", "iptables --version", "iptables command failed", err.Error(), strings.TrimSpace(out))
	} else {
		r.add(StatusOK, "network", "network.iptables", "iptables", firstLine(out, "iptables is available"))
	}
	if data, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward"); err != nil {
		r.add(StatusWarn, "network", "network.ip_forward", "/proc/sys/net/ipv4/ip_forward", "IPv4 forwarding state could not be read", err.Error())
	} else {
		value := strings.TrimSpace(string(data))
		if value == "1" {
			r.add(StatusOK, "network", "network.ip_forward", "net.ipv4.ip_forward", "IPv4 forwarding is enabled")
		} else {
			r.add(StatusWarn, "network", "network.ip_forward", "net.ipv4.ip_forward", "IPv4 forwarding is disabled; NAT/NAPT problems need it", "value="+value)
		}
	}
	r.add(StatusSkip, "network", "network.tap_create", "TAP creation", "destructive TAP creation check is intentionally not run")
	r.add(StatusSkip, "network", "network.netns_create", "network namespace creation", "destructive namespace creation check is intentionally not run")
}

func (r *runner) addDataDirChecks() {
	info, err := os.Stat(r.cfg.DataDir)
	if err != nil {
		r.add(StatusFail, "storage", "storage.data_dir", r.cfg.DataDir, "data directory is missing", err.Error())
		return
	}
	if !info.IsDir() {
		r.add(StatusFail, "storage", "storage.data_dir", r.cfg.DataDir, "data directory path is not a directory")
		return
	}
	if r.cfg.DataDir == config.DefaultDataDir {
		r.add(StatusOK, "storage", "storage.data_dir", r.cfg.DataDir, "default data directory exists")
	} else {
		r.add(StatusWarn, "storage", "storage.data_dir", r.cfg.DataDir, "non-default data directory is selected")
	}
	r.addPathWritableCheck("storage.data_dir_write", r.cfg.DataDir, info)

	requiredDirs := []struct {
		id   string
		path string
	}{
		{"storage.problems_dir", r.cfg.ProblemsDir()},
		{"storage.kernels_dir", filepath.Join(r.cfg.DataDir, "kernels")},
		{"storage.rootfs_dir", filepath.Join(r.cfg.DataDir, "rootfs")},
	}
	for _, item := range requiredDirs {
		r.addDirectoryExistsCheck(item.id, item.path, StatusWarn)
	}
	generatedDirs := []struct {
		id   string
		path string
	}{
		{"storage.instances_dir", r.cfg.InstancesDir()},
		{"storage.tickets_dir", r.cfg.TicketsDir()},
		{"storage.metadata_dir", r.cfg.MetadataDir()},
	}
	for _, item := range generatedDirs {
		r.addDirectoryExistsCheck(item.id, item.path, StatusSkip)
	}
	if info, err := os.Stat(r.cfg.MetadataDir()); err == nil && info.IsDir() {
		r.addPrivateModeCheck("storage.metadata_private", r.cfg.MetadataDir(), info)
	}
	dbPath := filepath.Join(r.cfg.MetadataDir(), "hitsc.sqlite3")
	if info, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			r.add(StatusSkip, "storage", "storage.sqlite_file", dbPath, "SQLite database does not exist yet")
		} else {
			r.add(StatusWarn, "storage", "storage.sqlite_file", dbPath, "SQLite database could not be inspected", err.Error())
		}
	} else if info.IsDir() {
		r.add(StatusFail, "storage", "storage.sqlite_file", dbPath, "SQLite database path is a directory")
	} else {
		if f, err := os.OpenFile(dbPath, os.O_RDONLY, 0); err != nil {
			status := StatusFail
			if os.Geteuid() != 0 {
				status = StatusWarn
			}
			r.add(status, "storage", "storage.sqlite_file", dbPath, "SQLite database file cannot be opened read-only in the current user context", err.Error())
		} else {
			_ = f.Close()
			r.add(StatusOK, "storage", "storage.sqlite_file", dbPath, "SQLite database file is readable")
			r.addSQLiteReadOnlyCheck(dbPath)
		}
		r.addPrivateModeCheck("storage.sqlite_private", dbPath, info)
	}
}

func (r *runner) addProblemChecks(problemID string) {
	svc := problemsvc.NewService(r.cfg, nil)
	p, err := svc.Load(problemID)
	if err != nil {
		r.add(StatusFail, "problem", "problem.load", problemID, "problem.yaml could not be loaded or validated", err.Error())
		return
	}
	r.add(StatusOK, "problem", "problem.load", problemID, "problem.yaml loaded and schema validation passed")

	r.addRegularReadableCheck("problem.problem_yaml", filepath.Join(p.ProblemDir, "problem.yaml"), "problem.yaml")

	kernels := map[string]string{}
	rootfsTemplates := map[string]string{}
	if p.Image.Kernel != "" {
		kernels[p.Image.Kernel] = "image.kernel"
	}
	if p.Image.RootFSTemplate != "" {
		rootfsTemplates[p.Image.RootFSTemplate] = "image.rootfs_template"
	}
	for _, node := range p.Topology.Nodes {
		if node.Image.Kernel != "" {
			kernels[node.Image.Kernel] = "topology node kernel"
		}
		if node.Image.RootFSTemplate != "" {
			rootfsTemplates[node.Image.RootFSTemplate] = "topology node rootfs_template"
		}
	}
	r.addReadableSet("problem.kernel", kernels)
	r.addReadableSet("problem.rootfs_template", rootfsTemplates)

	scoringCommand := p.Scoring.Command
	if !filepath.IsAbs(scoringCommand) {
		scoringCommand = filepath.Join(p.ProblemDir, scoringCommand)
	}
	r.addExecutableFileCheck("problem.scoring_command", scoringCommand, "scoring.command")
	r.addScoringTimeoutCheck(p.Scoring.TimeoutSeconds)

	if p.BuildBackend() == model.BuildBackendAnsibleRootFS {
		r.add(StatusOK, "problem", "problem.build_backend", p.BuildBackend(), "ansible-rootfs build backend is configured")
		if path, err := executablePath("ansible-playbook"); err != nil {
			r.add(StatusFail, "command", "command.ansible-playbook", "ansible-playbook", "ansible-rootfs problem build requires ansible-playbook", err.Error())
		} else {
			r.add(StatusOK, "command", "command.ansible-playbook", path, "ansible-playbook is available for ansible-rootfs problem build")
		}
		for _, node := range p.EffectiveTopology().Nodes {
			cfg := p.EffectiveBuildNode(node.Name)
			r.addRegularReadableCheck("problem.build_base_rootfs."+node.Name, resolveProblemCheckPath(p.ProblemDir, cfg.BaseRootFS), "build base_rootfs for "+node.Name)
			r.addRegularReadableCheck("problem.build_playbook."+node.Name, resolveProblemCheckPath(p.ProblemDir, cfg.Playbook), "build playbook for "+node.Name)
		}
	} else {
		buildScript := filepath.Join(p.ProblemDir, "scripts", "build.sh")
		if _, err := os.Stat(buildScript); os.IsNotExist(err) {
			r.add(StatusWarn, "problem", "problem.build_script", buildScript, "build.sh is missing; problem build will only verify rootfs_template")
		} else {
			r.addExecutableFileCheck("problem.build_script", buildScript, "scripts/build.sh")
		}
	}
	cleanupScript := filepath.Join(p.ProblemDir, "scripts", "cleanup.sh")
	if _, err := os.Stat(cleanupScript); os.IsNotExist(err) {
		r.add(StatusSkip, "problem", "problem.cleanup_script", cleanupScript, "cleanup.sh is optional and missing")
	} else {
		r.addExecutableFileCheck("problem.cleanup_script", cleanupScript, "scripts/cleanup.sh")
	}
	r.addProblemNetworkChecks(p)
}

func (r *runner) addProblemNetworkChecks(p *model.Problem) {
	if !p.IsMultiVM() {
		r.addSingleVMNetworkChecks(p)
	}
	r.addEffectiveTopologyChecks(p.EffectiveTopology())
}

func (r *runner) addSingleVMNetworkChecks(p *model.Problem) {
	hostIP, hostErr := netip.ParseAddr(p.Network.HostIP)
	guestIP, guestErr := netip.ParseAddr(p.Network.GuestIP)
	if hostErr == nil && guestErr == nil && hostIP == guestIP {
		r.add(StatusFail, "problem", "problem.network.addresses", "network", "host_ip and guest_ip must be different")
	} else {
		r.add(StatusOK, "problem", "problem.network.addresses", "network", "host_ip and guest_ip are distinct")
	}
	if hostErr == nil && guestErr == nil && p.Network.Prefix > 0 {
		subnet := netip.PrefixFrom(hostIP, p.Network.Prefix).Masked()
		if subnet.Contains(guestIP) {
			r.add(StatusOK, "problem", "problem.network.subnet", subnet.String(), "guest_ip is inside host_ip subnet")
		} else {
			r.add(StatusFail, "problem", "problem.network.subnet", subnet.String(), "guest_ip is outside host_ip subnet", "guest_ip="+p.Network.GuestIP)
		}
	}
	if p.Network.BaseCIDR != "" {
		base, err := netip.ParsePrefix(p.Network.BaseCIDR)
		if err != nil {
			r.add(StatusWarn, "problem", "problem.network.base_cidr", p.Network.BaseCIDR, "base_cidr could not be parsed", err.Error())
		} else if hostErr == nil && guestErr == nil && base.Contains(hostIP) && base.Contains(guestIP) {
			r.add(StatusOK, "problem", "problem.network.base_cidr", p.Network.BaseCIDR, "host_ip and guest_ip are inside base_cidr")
		} else {
			r.add(StatusWarn, "problem", "problem.network.base_cidr", p.Network.BaseCIDR, "host_ip or guest_ip is outside base_cidr")
		}
	}
}

func (r *runner) addEffectiveTopologyChecks(topology model.TopologyConfig) {
	r.add(StatusOK, "problem", "problem.effective_topology", "effective topology", fmt.Sprintf("effective topology has %d networks and %d nodes", len(topology.Networks), len(topology.Nodes)))
	for _, network := range topology.Networks {
		subject := "network " + network.Name
		if network.HostIP != "" {
			r.add(StatusOK, "problem", "problem.effective_topology.network."+network.Name, subject, "host_ip is set", "host_ip="+network.HostIP)
		} else {
			r.add(StatusSkip, "problem", "problem.effective_topology.network."+network.Name, subject, "host_ip is not set; worker will not directly address this L2 network")
		}
		if network.NAT {
			r.add(StatusOK, "problem", "problem.effective_topology.nat."+network.Name, subject, "NAT is enabled for this network")
		}
	}
	for _, node := range topology.Nodes {
		management := ""
		gateways := 0
		for _, iface := range node.Interfaces {
			if iface.Management {
				management = iface.Name
			}
			if iface.Gateway != "" {
				gateways++
			}
		}
		r.add(StatusOK, "problem", "problem.effective_topology.node."+node.Name, "node "+node.Name, fmt.Sprintf("node has %d interfaces, management=%s, default_gateways=%d", len(node.Interfaces), management, gateways))
	}
}

func (r *runner) addScoringTimeoutCheck(seconds int) {
	subject := fmt.Sprintf("%ds", seconds)
	switch {
	case seconds < 1:
		r.add(StatusFail, "problem", "problem.scoring_timeout", subject, "scoring timeout must be positive")
	case seconds > 300:
		r.add(StatusWarn, "problem", "problem.scoring_timeout", subject, "scoring timeout is unusually long")
	default:
		r.add(StatusOK, "problem", "problem.scoring_timeout", subject, "scoring timeout is sane")
	}
}

func (r *runner) addReadableSet(idPrefix string, paths map[string]string) {
	keys := make([]string, 0, len(paths))
	for path := range paths {
		keys = append(keys, path)
	}
	sort.Strings(keys)
	for i, path := range keys {
		id := idPrefix
		if len(keys) > 1 {
			id = fmt.Sprintf("%s.%d", idPrefix, i+1)
		}
		r.addRegularReadableCheck(id, path, paths[path])
	}
}

func resolveProblemCheckPath(problemDir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(problemDir, path)
}

func (r *runner) addDirectoryExistsCheck(id, path string, missingStatus Status) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			message := "directory is missing"
			if missingStatus == StatusSkip {
				message = "generated directory does not exist yet"
			}
			r.add(missingStatus, "storage", id, path, message)
			return
		}
		r.add(StatusWarn, "storage", id, path, "directory could not be inspected", err.Error())
		return
	}
	if !info.IsDir() {
		r.add(StatusFail, "storage", id, path, "path exists but is not a directory")
		return
	}
	r.add(StatusOK, "storage", id, path, "directory exists")
	r.addPathWritableCheck(id+".write", path, info)
}

func (r *runner) addPathWritableCheck(id, path string, info os.FileInfo) {
	if writableByCurrentUser(info) {
		r.add(StatusOK, "storage", id, path, "current process appears able to write here")
		return
	}
	r.add(StatusWarn, "storage", id, path, "current process does not appear able to write here; lifecycle commands may need sudo")
}

func (r *runner) addPrivateModeCheck(id, path string, info os.FileInfo) {
	if info.Mode().Perm()&0077 == 0 {
		r.add(StatusOK, "storage", id, path, "permissions are private")
		return
	}
	r.add(StatusWarn, "storage", id, path, "permissions allow group/other access", fmt.Sprintf("mode=%#o", info.Mode().Perm()))
}

func (r *runner) addRegularReadableCheck(id, path, subject string) {
	info, err := os.Stat(path)
	if err != nil {
		r.add(StatusFail, "problem", id, path, subject+" is missing or not readable", err.Error())
		return
	}
	if info.IsDir() {
		r.add(StatusFail, "problem", id, path, subject+" is a directory")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		r.add(StatusFail, "problem", id, path, subject+" cannot be opened read-only", err.Error())
		return
	}
	_ = f.Close()
	r.add(StatusOK, "problem", id, path, subject+" is readable")
}

func (r *runner) addExecutableFileCheck(id, path, subject string) {
	info, err := os.Stat(path)
	if err != nil {
		r.add(StatusFail, "problem", id, path, subject+" is missing", err.Error())
		return
	}
	if info.IsDir() {
		r.add(StatusFail, "problem", id, path, subject+" is a directory")
		return
	}
	if info.Mode()&0111 == 0 {
		r.add(StatusFail, "problem", id, path, subject+" is not executable", fmt.Sprintf("mode=%#o", info.Mode().Perm()))
		return
	}
	r.add(StatusOK, "problem", id, path, subject+" is executable")
}

func (r *runner) addSQLiteReadOnlyCheck(dbPath string) {
	ctx, cancel := context.WithTimeout(r.ctx, 2*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", sqliteReadOnlyDSN(dbPath))
	if err != nil {
		r.add(StatusFail, "storage", "storage.sqlite_open_ro", dbPath, "SQLite read-only open failed", err.Error())
		return
	}
	defer db.Close()

	var quickCheck string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&quickCheck); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			r.add(StatusFail, "storage", "storage.sqlite_quick_check", dbPath, "SQLite quick_check timed out")
			return
		}
		r.add(StatusFail, "storage", "storage.sqlite_quick_check", dbPath, "SQLite quick_check failed", err.Error())
		return
	}
	if strings.EqualFold(strings.TrimSpace(quickCheck), "ok") {
		r.add(StatusOK, "storage", "storage.sqlite_quick_check", dbPath, "SQLite quick_check passed")
		return
	}
	r.add(StatusFail, "storage", "storage.sqlite_quick_check", dbPath, "SQLite quick_check reported a problem", quickCheck)
}

func sqliteReadOnlyDSN(dbPath string) string {
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Set("mode", "ro")
	q.Set("_pragma", "busy_timeout(2000)")
	u.RawQuery = q.Encode()
	return u.String()
}

func executablePath(pathOrName string) (string, error) {
	if strings.Contains(pathOrName, string(os.PathSeparator)) {
		info, err := os.Stat(pathOrName)
		if err != nil {
			return "", err
		}
		if info.IsDir() {
			return "", fmt.Errorf("%s is a directory", pathOrName)
		}
		if info.Mode()&0111 == 0 {
			return "", fmt.Errorf("%s is not executable", pathOrName)
		}
		return pathOrName, nil
	}
	return exec.LookPath(pathOrName)
}

func commandOutput(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("timed out after %s", timeout)
	}
	return string(out), err
}

func writableByCurrentUser(info os.FileInfo) bool {
	if os.Geteuid() == 0 {
		return true
	}
	mode := info.Mode().Perm()
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return mode&0002 != 0
	}
	uid := uint32(os.Geteuid())
	if stat.Uid == uid && mode&0200 != 0 {
		return true
	}
	gids := map[uint32]bool{uint32(os.Getegid()): true}
	if groups, err := os.Getgroups(); err == nil {
		for _, gid := range groups {
			gids[uint32(gid)] = true
		}
	}
	if gids[stat.Gid] && mode&0020 != 0 {
		return true
	}
	return mode&0002 != 0
}

func firstLine(text, fallback string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return fallback
	}
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func nonEmpty(values []string) []string {
	out := values[:0]
	for _, value := range values {
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}
