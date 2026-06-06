package snapshot

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/bench"
	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/firecracker"
	"github.com/hitto/hitsc/internal/fsutil"
	"github.com/hitto/hitsc/internal/instance"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/network"
	problemsvc "github.com/hitto/hitsc/internal/problem"
	"github.com/hitto/hitsc/internal/rootfs"
	"github.com/hitto/hitsc/internal/runtime"
	"github.com/hitto/hitsc/internal/safety"
	"github.com/hitto/hitsc/internal/store"
)

type Service struct {
	Config       config.Config
	Store        *store.Store
	Problems     problemsvc.Service
	RootFS       rootfs.Provisioner
	Runtime      *runtime.DirectFirecrackerRuntime
	TAP          network.TAPManager
	Bridge       network.BridgeManager
	Namespace    network.NamespaceManager
	ReadyTimeout time.Duration
}

type PrepareOptions struct {
	SnapshotID    string
	Profile       string
	ReadyPoint    string
	ReadyPointSet bool
	ReadyTimeout  time.Duration
	Force         bool
}

func NewService(cfg config.Config, st *store.Store) Service {
	rootFS, err := rootfs.New(cfg.RootFSBackend)
	if err != nil {
		rootFS = rootfs.NewInvalid(cfg.RootFSBackend, err)
	}
	return Service{
		Config:       cfg,
		Store:        st,
		Problems:     problemsvc.NewService(cfg, st),
		RootFS:       rootFS,
		Runtime:      runtime.NewDirectFirecrackerRuntime(cfg.FirecrackerBin),
		TAP:          network.NewTAPManager(),
		Bridge:       network.NewBridgeManager(),
		Namespace:    network.NewNamespaceManager(),
		ReadyTimeout: 60 * time.Second,
	}
}

func (s Service) Prepare(ctx context.Context, problemID string, opts PrepareOptions) (*Metadata, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.SnapshotID == "" {
		opts.SnapshotID = NewID()
	}
	if err := normalizePrepareProfile(&opts); err != nil {
		return nil, err
	}
	if opts.ReadyTimeout == 0 {
		opts.ReadyTimeout = s.ReadyTimeout
	}
	if err := safety.ValidateID("problem_id", problemID); err != nil {
		return nil, err
	}
	if err := safety.ValidateID("snapshot_id", opts.SnapshotID); err != nil {
		return nil, err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	if p.IsMultiVM() {
		return s.prepareMultiVM(ctx, p, opts)
	}
	dir, err := SnapshotDir(s.Config, problemID, opts.SnapshotID)
	if err != nil {
		return nil, err
	}
	if opts.Force {
		if err := safety.RemoveAllUnder(dir, s.Config.SnapshotsDir()); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	} else if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("snapshot %s already exists; use --force to replace it", opts.SnapshotID)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	state := s.prepareState(p, opts.SnapshotID, dir)
	fields := snapshotBenchFields(p.ID, opts)
	if err := bench.Do("snapshot_rootfs_provision", fields, func() error {
		_, err := s.rootFSProvisioner().Provision(ctx, p.Image.RootFSTemplate, state.RootFSPath)
		return err
	}); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := configureSnapshotRootFS(state); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := createEmptyIdentityDrive(state); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := instance.WriteFirecrackerConfig(p, state); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}

	var cleanupErr error
	cleaned := false
	cleanup := func() {
		if cleaned {
			return
		}
		cleaned = true
		rememberError(&cleanupErr, s.Runtime.Stop(context.Background(), state))
		rememberError(&cleanupErr, s.TAP.DeleteInNamespace(state.Namespace, state.TapName))
		rememberError(&cleanupErr, s.Namespace.Delete(state.Namespace))
		_ = os.Remove(state.SocketPath)
	}
	defer cleanup()

	if err := s.Namespace.Create(state.Namespace); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := s.TAP.CreateInNamespace(state.Namespace, state.TapName, state.HostIP, state.Prefix); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	var pid int
	if err := bench.Do("snapshot_prepare_runtime_start", fields, func() error {
		var startErr error
		pid, startErr = s.Runtime.Start(ctx, p, state)
		return startErr
	}); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	state.PID = pid
	if err := bench.Do(snapshotReadyBenchName(opts.ReadyPoint), fields, func() error {
		return s.waitForSnapshotReadyPoint(ctx, state, opts)
	}); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}

	api := firecracker.NewAPIClient(state.SocketPath, 30*time.Second)
	if err := bench.Do("snapshot_prepare_pause", fields, func() error {
		return api.Patch("/vm", firecracker.VMState{State: "Paused"})
	}); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	statePath := filepath.Join(dir, StateName)
	memPath := filepath.Join(dir, MemoryName)
	if err := bench.Do("snapshot_create_api", fields, func() error {
		return api.Put("/snapshot/create", firecracker.SnapshotCreate{
			MemFilePath:  memPath,
			SnapshotPath: statePath,
			SnapshotType: "Full",
		})
	}); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}

	meta, err := s.metadata(p, opts, state, statePath, memPath)
	if err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := WriteMetadata(filepath.Join(dir, MetadataName), meta); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := WriteLatest(s.Config, problemID, opts.SnapshotID); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	cleanup()
	if cleanupErr != nil {
		return &meta, cleanupErr
	}
	return &meta, nil
}

func (s Service) prepareMultiVM(ctx context.Context, p *model.Problem, opts PrepareOptions) (*Metadata, error) {
	dir, err := SnapshotDir(s.Config, p.ID, opts.SnapshotID)
	if err != nil {
		return nil, err
	}
	if opts.Force {
		if err := safety.RemoveAllUnder(dir, s.Config.SnapshotsDir()); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	} else if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("snapshot %s already exists; use --force to replace it", opts.SnapshotID)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	token := "snap-" + p.ID + "-" + opts.SnapshotID
	namespace := instance.GenerateNamespaceName(token)
	fields := snapshotBenchFields(p.ID, opts)

	var cleanupErr error
	cleaned := false
	var states []*model.InstanceState
	var bridgeNames []string
	cleanup := func() {
		if cleaned {
			return
		}
		cleaned = true
		for i := len(states) - 1; i >= 0; i-- {
			state := states[i]
			rememberError(&cleanupErr, s.Runtime.Stop(context.Background(), state))
			for _, nic := range state.NICs {
				rememberError(&cleanupErr, s.TAP.DeleteInNamespace(namespace, nic.TapName))
			}
			_ = os.Remove(state.SocketPath)
		}
		for _, bridgeName := range bridgeNames {
			rememberError(&cleanupErr, s.Bridge.DeleteInNamespace(namespace, bridgeName))
		}
		rememberError(&cleanupErr, s.Namespace.Delete(namespace))
	}
	defer cleanup()

	if err := s.Namespace.Create(namespace); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	bridgeByNetwork := map[string]string{}
	for _, networkCfg := range p.Topology.Networks {
		bridgeName := instance.GenerateBridgeNameForNetwork(token, networkCfg.Name)
		prefix, err := snapshotPrefixBits(networkCfg.CIDR)
		if err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		bridgeFields := cloneFields(fields)
		bridgeFields["network"] = networkCfg.Name
		bridgeFields["bridge"] = bridgeName
		if err := bench.Do("snapshot_bridge_create", bridgeFields, func() error {
			return s.Bridge.CreateInNamespace(namespace, bridgeName, networkCfg.HostIP, prefix)
		}); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		bridgeByNetwork[networkCfg.Name] = bridgeName
		bridgeNames = append(bridgeNames, bridgeName)
	}

	for _, node := range p.Topology.Nodes {
		nodeDir, err := safety.SafeJoin(dir, node.Name)
		if err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		if err := os.MkdirAll(nodeDir, 0700); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		nodeProblem := snapshotProblemForNode(p, node)
		state, err := s.prepareNodeState(p, node, token, namespace, nodeDir, bridgeByNetwork)
		if err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		states = append(states, state)
		nodeFields := cloneFields(fields)
		nodeFields["node"] = node.Name
		if err := bench.Do("snapshot_rootfs_provision", nodeFields, func() error {
			_, err := s.rootFSProvisioner().Provision(ctx, node.Image.RootFSTemplate, state.RootFSPath)
			return err
		}); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		if err := configureNodeSnapshotRootFS(state); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		if err := createEmptyIdentityDrive(state); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		for _, nic := range state.NICs {
			tapFields := cloneFields(nodeFields)
			tapFields["nic"] = nic.Name
			tapFields["tap"] = nic.TapName
			tapFields["bridge"] = nic.BridgeName
			if err := bench.Do("snapshot_tap_create", tapFields, func() error {
				return s.TAP.CreateForBridgeInNamespace(namespace, nic.TapName, nic.BridgeName)
			}); err != nil {
				_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
				return nil, err
			}
		}
		if err := instance.WriteFirecrackerConfig(nodeProblem, state); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
	}

	for _, state := range states {
		nodeProblem := snapshotProblemByNodeName(p, state.NodeName)
		nodeFields := cloneFields(fields)
		nodeFields["node"] = state.NodeName
		var pid int
		if err := bench.Do("snapshot_prepare_runtime_start", nodeFields, func() error {
			var startErr error
			pid, startErr = s.Runtime.Start(ctx, nodeProblem, state)
			return startErr
		}); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
		state.PID = pid
	}

	for _, state := range states {
		nodeFields := cloneFields(fields)
		nodeFields["node"] = state.NodeName
		if err := bench.Do(snapshotReadyBenchName(opts.ReadyPoint), nodeFields, func() error {
			return s.waitForSnapshotReadyPoint(ctx, state, opts)
		}); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
	}

	for _, state := range states {
		api := firecracker.NewAPIClient(state.SocketPath, 30*time.Second)
		nodeFields := cloneFields(fields)
		nodeFields["node"] = state.NodeName
		if err := bench.Do("snapshot_prepare_pause", nodeFields, func() error {
			return api.Patch("/vm", firecracker.VMState{State: "Paused"})
		}); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
	}

	for _, state := range states {
		api := firecracker.NewAPIClient(state.SocketPath, 30*time.Second)
		nodeFields := cloneFields(fields)
		nodeFields["node"] = state.NodeName
		statePath := filepath.Join(filepath.Dir(state.RootFSPath), StateName)
		memPath := filepath.Join(filepath.Dir(state.RootFSPath), MemoryName)
		if err := bench.Do("snapshot_create_api", nodeFields, func() error {
			return api.Put("/snapshot/create", firecracker.SnapshotCreate{
				MemFilePath:  memPath,
				SnapshotPath: statePath,
				SnapshotType: "Full",
			})
		}); err != nil {
			_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
			return nil, err
		}
	}

	meta, err := s.multiMetadata(p, opts, states)
	if err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := WriteMetadata(filepath.Join(dir, MetadataName), meta); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	if err := WriteLatest(s.Config, p.ID, opts.SnapshotID); err != nil {
		_ = safety.RemoveAllUnder(dir, s.Config.SnapshotsDir())
		return nil, err
	}
	cleanup()
	if cleanupErr != nil {
		return &meta, cleanupErr
	}
	return &meta, nil
}

func (s Service) List(problemID string) ([]Metadata, error) {
	dir, err := ProblemSnapshotsDir(s.Config, problemID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Metadata, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		meta, err := ReadMetadata(filepath.Join(dir, entry.Name(), MetadataName))
		if err == nil {
			normalizeResolvedMetadata(&meta)
			out = append(out, meta)
		}
	}
	return out, nil
}

func (s Service) Show(problemID, snapshotID string) (*Metadata, error) {
	cfg := s.Config
	cfg.SnapshotID = snapshotID
	resolved, err := Resolve(cfg, problemID)
	if err != nil {
		return nil, err
	}
	return &resolved.Metadata, nil
}

func (s Service) prepareState(p *model.Problem, snapshotID, dir string) *model.InstanceState {
	token := "snap-" + p.ID + "-" + snapshotID
	instanceID := token + "-g1"
	guestMAC := p.Network.GuestMAC
	if guestMAC == "" {
		guestMAC = instance.GenerateGuestMACForIP(p.Network.GuestIP, instanceID)
	}
	return &model.InstanceState{
		InstanceID:      instanceID,
		TicketID:        token,
		ProblemID:       p.ID,
		Status:          model.StatusCreated,
		Worker:          s.Config.WorkerName,
		Generation:      1,
		RootFSPath:      filepath.Join(dir, RootFSName),
		DrivePathOnHost: RootFSName,
		RuntimeDir:      dir,
		ExtraDrives: []model.InstanceDriveState{{
			ID:         model.IdentityDriveID,
			Path:       filepath.Join(dir, model.IdentityDriveName),
			PathOnHost: model.IdentityDriveName,
			ReadOnly:   true,
		}},
		KernelPath:  p.Image.Kernel,
		SocketPath:  snapshotSocketPath(token, "default"),
		ConfigPath:  filepath.Join(dir, "firecracker.json"),
		StdoutLog:   filepath.Join(dir, "stdout.log"),
		StderrLog:   filepath.Join(dir, "stderr.log"),
		MetricsFIFO: filepath.Join(dir, "metrics.fifo"),
		Namespace:   instance.GenerateNamespaceName(token),
		TapName:     instance.GenerateTapName(instanceID),
		GuestMAC:    guestMAC,
		GuestIP:     p.Network.GuestIP,
		HostIP:      p.Network.HostIP,
		Prefix:      p.Network.Prefix,
		SSHUser:     p.Network.SSHUser,
		SSHPort:     p.Network.SSHPort,
		SSHPassword: p.Network.SSHPassword,
		CreatedAt:   time.Now().Format(time.RFC3339),
	}
}

func (s Service) prepareNodeState(p *model.Problem, node model.TopologyNodeConfig, token, namespace, dir string, bridgeByNetwork map[string]string) (*model.InstanceState, error) {
	instanceID := token + "-" + node.Name + "-g1"
	nics, err := snapshotNICStates(p, node, token, instanceID, bridgeByNetwork)
	if err != nil {
		return nil, err
	}
	primary := snapshotPrimaryNIC(nics)
	ssh := snapshotSSHInterface(node)
	return &model.InstanceState{
		InstanceID:      instanceID,
		TicketID:        token,
		ProblemID:       p.ID,
		NodeName:        node.Name,
		Status:          model.StatusCreated,
		Worker:          s.Config.WorkerName,
		Generation:      1,
		RootFSPath:      filepath.Join(dir, RootFSName),
		DrivePathOnHost: RootFSName,
		RuntimeDir:      dir,
		ExtraDrives: []model.InstanceDriveState{{
			ID:         model.IdentityDriveID,
			Path:       filepath.Join(dir, model.IdentityDriveName),
			PathOnHost: model.IdentityDriveName,
			ReadOnly:   true,
		}},
		KernelPath:  node.Image.Kernel,
		SocketPath:  snapshotSocketPath(token, node.Name),
		ConfigPath:  filepath.Join(dir, "firecracker.json"),
		StdoutLog:   filepath.Join(dir, "stdout.log"),
		StderrLog:   filepath.Join(dir, "stderr.log"),
		MetricsFIFO: filepath.Join(dir, "metrics.fifo"),
		Namespace:   namespace,
		BridgeName:  primary.BridgeName,
		TapName:     primary.TapName,
		GuestMAC:    primary.GuestMAC,
		GuestIP:     primary.GuestIP,
		HostIP:      primary.HostIP,
		Prefix:      primary.Prefix,
		SSHUser:     ssh.SSHUser,
		SSHPort:     ssh.SSHPort,
		SSHPassword: ssh.SSHPassword,
		NICs:        nics,
		CreatedAt:   time.Now().Format(time.RFC3339),
	}, nil
}

func snapshotProblemByNodeName(p *model.Problem, nodeName string) *model.Problem {
	for _, node := range p.Topology.Nodes {
		if node.Name == nodeName {
			return snapshotProblemForNode(p, node)
		}
	}
	return p
}

func snapshotProblemForNode(p *model.Problem, node model.TopologyNodeConfig) *model.Problem {
	nodeProblem := *p
	nodeProblem.Image = node.Image
	nodeProblem.Runtime = node.Runtime
	iface := snapshotSSHInterface(node)
	networkCfg := snapshotTopologyNetworkByName(p, iface.Network)
	prefix, _ := snapshotPrefixBits(networkCfg.CIDR)
	nodeProblem.Network = model.NetworkConfig{
		Mode:        "bridge",
		GuestIP:     iface.GuestIP,
		HostIP:      networkCfg.HostIP,
		Prefix:      prefix,
		SSHUser:     iface.SSHUser,
		SSHPort:     iface.SSHPort,
		SSHPassword: iface.SSHPassword,
		GuestMAC:    iface.GuestMAC,
	}
	nodeProblem.Topology = model.TopologyConfig{}
	return &nodeProblem
}

func snapshotNICStates(p *model.Problem, node model.TopologyNodeConfig, token, instanceID string, bridgeByNetwork map[string]string) ([]model.InstanceNICState, error) {
	nics := make([]model.InstanceNICState, 0, len(node.Interfaces))
	for _, iface := range node.Interfaces {
		networkCfg := snapshotTopologyNetworkByName(p, iface.Network)
		prefix, err := snapshotPrefixBits(networkCfg.CIDR)
		if err != nil {
			return nil, err
		}
		bridgeName := bridgeByNetwork[networkCfg.Name]
		if bridgeName == "" {
			bridgeName = instance.GenerateBridgeNameForNetwork(token, networkCfg.Name)
		}
		guestMAC := iface.GuestMAC
		if guestMAC == "" {
			guestMAC = instance.GenerateGuestMACForIP(iface.GuestIP, instanceID+"-"+iface.Name)
		}
		nics = append(nics, model.InstanceNICState{
			Name:       iface.Name,
			Network:    iface.Network,
			BridgeName: bridgeName,
			TapName:    instance.GenerateTapName(instanceID + "-" + iface.Name),
			GuestMAC:   guestMAC,
			GuestIP:    iface.GuestIP,
			HostIP:     networkCfg.HostIP,
			CIDR:       networkCfg.CIDR,
			Prefix:     prefix,
			Gateway:    iface.Gateway,
			Management: iface.Management,
		})
	}
	return nics, nil
}

func snapshotPrimaryNIC(nics []model.InstanceNICState) model.InstanceNICState {
	for _, nic := range nics {
		if nic.Management {
			return nic
		}
	}
	if len(nics) == 0 {
		return model.InstanceNICState{}
	}
	return nics[0]
}

func snapshotSSHInterface(node model.TopologyNodeConfig) model.TopologyInterfaceConfig {
	for _, iface := range node.Interfaces {
		if iface.Management {
			return iface
		}
	}
	if len(node.Interfaces) == 0 {
		return model.TopologyInterfaceConfig{}
	}
	return node.Interfaces[0]
}

func snapshotTopologyNetworkByName(p *model.Problem, name string) model.TopologyNetworkConfig {
	for _, networkCfg := range p.Topology.Networks {
		if networkCfg.Name == name {
			return networkCfg
		}
	}
	return model.TopologyNetworkConfig{}
}

func (s Service) metadata(p *model.Problem, opts PrepareOptions, state *model.InstanceState, snapshotPath, memPath string) (Metadata, error) {
	kernelHash, err := fileSHA256(p.Image.Kernel)
	if err != nil {
		return Metadata{}, err
	}
	rootfsBaseHash, err := fileSHA256(p.Image.RootFSTemplate)
	if err != nil {
		return Metadata{}, err
	}
	rootfsSnapshotHash, err := fileSHA256(state.RootFSPath)
	if err != nil {
		return Metadata{}, err
	}
	return Metadata{
		SchemaVersion:           1,
		SnapshotID:              opts.SnapshotID,
		ProblemID:               p.ID,
		ProblemVersion:          p.Version,
		Profile:                 opts.Profile,
		ReadyPoint:              opts.ReadyPoint,
		TopologySHA256:          topologyHashOrEmpty(p),
		KernelPath:              p.Image.Kernel,
		KernelSHA256:            kernelHash,
		RootFSBasePath:          p.Image.RootFSTemplate,
		RootFSBaseSHA256:        rootfsBaseHash,
		RootFSSnapshotPath:      state.RootFSPath,
		RootFSSnapshotSHA256:    rootfsSnapshotHash,
		FirecrackerVersion:      firecrackerVersion(s.Config.FirecrackerBin),
		VCPU:                    p.Runtime.VCPU,
		MemoryMiB:               p.Runtime.MemoryMiB,
		DrivePathOnHost:         RootFSName,
		IdentityDrivePath:       identityDrivePath(state),
		IdentityDrivePathOnHost: model.IdentityDriveName,
		SnapshotPath:            snapshotPath,
		MemoryPath:              memPath,
		CreatedAt:               time.Now().Format(time.RFC3339),
	}, nil
}

func (s Service) multiMetadata(p *model.Problem, opts PrepareOptions, states []*model.InstanceState) (Metadata, error) {
	nodes := make([]NodeMetadata, 0, len(states))
	stateByNode := map[string]*model.InstanceState{}
	for _, state := range states {
		stateByNode[state.NodeName] = state
	}
	for _, node := range p.Topology.Nodes {
		state := stateByNode[node.Name]
		if state == nil {
			return Metadata{}, fmt.Errorf("snapshot state for node %s is missing", node.Name)
		}
		nodeMeta, err := s.nodeMetadata(node, state)
		if err != nil {
			return Metadata{}, err
		}
		nodes = append(nodes, nodeMeta)
	}
	return Metadata{
		SchemaVersion:      1,
		SnapshotID:         opts.SnapshotID,
		ProblemID:          p.ID,
		ProblemVersion:     p.Version,
		Profile:            opts.Profile,
		ReadyPoint:         opts.ReadyPoint,
		TopologySHA256:     topologyHashOrEmpty(p),
		FirecrackerVersion: firecrackerVersion(s.Config.FirecrackerBin),
		Nodes:              nodes,
		CreatedAt:          time.Now().Format(time.RFC3339),
	}, nil
}

func (s Service) nodeMetadata(node model.TopologyNodeConfig, state *model.InstanceState) (NodeMetadata, error) {
	kernelHash, err := fileSHA256(node.Image.Kernel)
	if err != nil {
		return NodeMetadata{}, err
	}
	rootfsBaseHash, err := fileSHA256(node.Image.RootFSTemplate)
	if err != nil {
		return NodeMetadata{}, err
	}
	rootfsSnapshotHash, err := fileSHA256(state.RootFSPath)
	if err != nil {
		return NodeMetadata{}, err
	}
	nics := make([]NICMetadata, 0, len(state.NICs))
	for _, nic := range state.NICs {
		nics = append(nics, NICMetadata{
			Name:       nic.Name,
			Network:    nic.Network,
			GuestMAC:   nic.GuestMAC,
			GuestIP:    nic.GuestIP,
			Management: nic.Management,
		})
	}
	dir := filepath.Dir(state.RootFSPath)
	return NodeMetadata{
		Name:                    node.Name,
		KernelPath:              node.Image.Kernel,
		KernelSHA256:            kernelHash,
		RootFSBasePath:          node.Image.RootFSTemplate,
		RootFSBaseSHA256:        rootfsBaseHash,
		RootFSSnapshotPath:      state.RootFSPath,
		RootFSSnapshotSHA256:    rootfsSnapshotHash,
		VCPU:                    node.Runtime.VCPU,
		MemoryMiB:               node.Runtime.MemoryMiB,
		DrivePathOnHost:         RootFSName,
		IdentityDrivePath:       identityDrivePath(state),
		IdentityDrivePathOnHost: model.IdentityDriveName,
		SnapshotPath:            filepath.Join(dir, StateName),
		MemoryPath:              filepath.Join(dir, MemoryName),
		NICs:                    nics,
	}, nil
}

func configureSnapshotRootFS(state *model.InstanceState) error {
	if err := fsutil.ConfigureRootSSHPassword(state.RootFSPath, state.SSHPassword); err != nil {
		return err
	}
	return fsutil.ConfigureStaticNetwork(state.RootFSPath, fsutil.StaticNetworkConfig{
		Name:     "eth0",
		GuestIP:  state.GuestIP,
		HostIP:   state.HostIP,
		Prefix:   state.Prefix,
		GuestMAC: state.GuestMAC,
		Gateway:  state.HostIP,
	})
}

func configureNodeSnapshotRootFS(state *model.InstanceState) error {
	if err := fsutil.ConfigureRootSSHPassword(state.RootFSPath, state.SSHPassword); err != nil {
		return err
	}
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
	return fsutil.ConfigureStaticNetworks(state.RootFSPath, configs)
}

func validateReadyPoint(readyPoint string) error {
	switch readyPoint {
	case ReadyPointSSH, ReadyPointReuniqueWaiting:
		return nil
	default:
		return fmt.Errorf("unsupported snapshot ready point %q; supported: %s, %s", readyPoint, ReadyPointSSH, ReadyPointReuniqueWaiting)
	}
}

func validateSnapshotProfile(profile string) error {
	switch profile {
	case ProfileFast, ProfileReunique:
		return nil
	case ProfileStrict:
		return fmt.Errorf("%s is reserved for future audited clone policy and is not implemented yet", ProfileStrict)
	default:
		return fmt.Errorf("unsupported snapshot profile %q; supported: %s, %s", profile, ProfileFast, ProfileReunique)
	}
}

func normalizePrepareProfile(opts *PrepareOptions) error {
	if opts == nil {
		return fmt.Errorf("prepare options are nil")
	}
	if opts.Profile == "" {
		if opts.ReadyPoint != "" {
			opts.Profile = profileForReadyPoint(opts.ReadyPoint)
		} else {
			opts.Profile = DefaultProfile
		}
	}
	if err := validateSnapshotProfile(opts.Profile); err != nil {
		return err
	}
	if opts.ReadyPoint == "" || !opts.ReadyPointSet {
		opts.ReadyPoint = readyPointForProfile(opts.Profile)
	}
	if err := validateReadyPoint(opts.ReadyPoint); err != nil {
		return err
	}
	if want := readyPointForProfile(opts.Profile); opts.ReadyPoint != want {
		return fmt.Errorf("snapshot profile %s requires ready point %s, got %s", opts.Profile, want, opts.ReadyPoint)
	}
	return nil
}

func readyPointForProfile(profile string) string {
	switch profile {
	case ProfileReunique:
		return ReadyPointReuniqueWaiting
	default:
		return ReadyPointSSH
	}
}

func profileForReadyPoint(readyPoint string) string {
	switch readyPoint {
	case ReadyPointReuniqueWaiting:
		return ProfileReunique
	default:
		return ProfileFast
	}
}

func snapshotBenchFields(problemID string, opts PrepareOptions) map[string]string {
	return map[string]string{
		"problem_id":       problemID,
		"snapshot_id":      opts.SnapshotID,
		"snapshot_profile": opts.Profile,
		"ready_point":      opts.ReadyPoint,
		"runtime_backend":  runtime.BackendDirect,
	}
}

func snapshotReadyBenchName(readyPoint string) string {
	if readyPoint == ReadyPointReuniqueWaiting {
		return "snapshot_prepare_reunique_waiting"
	}
	return "snapshot_prepare_ssh_ready"
}

func (s Service) waitForSnapshotReadyPoint(ctx context.Context, state *model.InstanceState, opts PrepareOptions) error {
	switch opts.ReadyPoint {
	case ReadyPointReuniqueWaiting:
		return waitForLogMarkerAny(ctx, []string{state.StdoutLog, state.StderrLog}, ReuniqueWaitingMarker, opts.ReadyTimeout)
	default:
		_, err := network.WaitForSSH(ctx, state, opts.ReadyTimeout)
		return err
	}
}

func waitForLogMarkerAny(ctx context.Context, paths []string, marker string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	lastSizes := make(map[string]int, len(paths))
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		for _, path := range paths {
			if path == "" {
				continue
			}
			found, size, err := logFileContainsMarker(path, marker)
			if err != nil {
				return err
			}
			lastSizes[path] = size
			if found {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for marker %q in logs (%s)", marker, formatLastSizes(lastSizes))
}

func waitForLogMarker(ctx context.Context, path, marker string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastSize int
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		found, size, err := logFileContainsMarker(path, marker)
		if err != nil {
			return err
		}
		lastSize = size
		if found {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for marker %q in %s (last_size=%d)", marker, path, lastSize)
}

func logFileContainsMarker(path, marker string) (bool, int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, 0, nil
		}
		return false, 0, err
	}
	return strings.Contains(string(b), marker), len(b), nil
}

func formatLastSizes(sizes map[string]int) string {
	if len(sizes) == 0 {
		return "no log files read"
	}
	parts := make([]string, 0, len(sizes))
	for path, size := range sizes {
		parts = append(parts, fmt.Sprintf("%s last_size=%d", path, size))
	}
	return strings.Join(parts, ", ")
}

func createEmptyIdentityDrive(state *model.InstanceState) error {
	path := identityDrivePath(state)
	if path == "" {
		return nil
	}
	return fsutil.CreateIdentityDrive(path, nil)
}

func identityDrivePath(state *model.InstanceState) string {
	if state == nil {
		return ""
	}
	for _, drive := range state.ExtraDrives {
		if drive.ID == model.IdentityDriveID {
			return drive.Path
		}
	}
	return ""
}

func snapshotPrefixBits(cidr string) (int, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return 0, err
	}
	return prefix.Bits(), nil
}

func cloneFields(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func topologyHashOrEmpty(p *model.Problem) string {
	hash, err := topologySHA256(p)
	if err != nil {
		return ""
	}
	return hash
}

func snapshotSocketPath(token, nodeName string) string {
	sum := sha1.Sum([]byte(token + "-" + nodeName))
	return filepath.Join(os.TempDir(), "hs-"+hex.EncodeToString(sum[:])[:16]+".sock")
}

func (s Service) rootFSProvisioner() rootfs.Provisioner {
	if s.RootFS != nil {
		return s.RootFS
	}
	p, _ := rootfs.New(rootfs.BackendCurrent)
	return p
}

func NewID() string {
	return "snap-" + time.Now().UTC().Format("20060102-150405") + "-" + randHex(3)
}

func randHex(bytesLen int) string {
	b := make([]byte, bytesLen)
	if _, err := rand.Read(b); err != nil {
		return "000000"
	}
	return hex.EncodeToString(b)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func firecrackerVersion(binary string) string {
	if binary == "" {
		binary = "firecracker"
	}
	out, err := exec.Command(binary, "--version").CombinedOutput()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

func rememberError(first *error, err error) {
	if err != nil && *first == nil {
		*first = err
	}
}
