package instance

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/bench"
	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/fsutil"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/network"
	problemsvc "github.com/hitto/hitsc/internal/problem"
	"github.com/hitto/hitsc/internal/rootfs"
	"github.com/hitto/hitsc/internal/runtime"
	"github.com/hitto/hitsc/internal/safety"
	"github.com/hitto/hitsc/internal/scoring"
	"github.com/hitto/hitsc/internal/store"
)

type TAPManager interface {
	Create(name, hostIP string, prefix int) error
	CreateInNamespace(namespace, name, hostIP string, prefix int) error
	CreateForBridge(name, bridgeName string) error
	CreateForBridgeInNamespace(namespace, name, bridgeName string) error
	Delete(name string) error
	DeleteInNamespace(namespace, name string) error
}

type BridgeManager interface {
	Create(name, hostIP string, prefix int) error
	CreateInNamespace(namespace, name, hostIP string, prefix int) error
	Delete(name string) error
	DeleteInNamespace(namespace, name string) error
}

type NamespaceManager interface {
	Create(name string) error
	Delete(name string) error
}

type NATManager interface {
	Create(namespace, ticketID string, guestCIDRs []string) error
	Delete(namespace, ticketID string) error
}

type PortForwardManager interface {
	Create(namespace, ticketID string, ports []model.PublishedPortState) error
	Delete(namespace, ticketID string, ports []model.PublishedPortState) error
}

type NetworkVerifier func(context.Context, *model.InstanceState) (*model.NetworkVerifyResult, error)
type ReadinessChecker func(context.Context, *model.InstanceState, time.Duration) (*model.ReadinessResult, error)

const (
	defaultPublishBindAddr  = "127.0.0.1"
	publishedPortRangeStart = model.DefaultPublishedPortRangeStart
	publishedPortRangeEnd   = model.DefaultPublishedPortRangeEnd
)

type Service struct {
	Config        config.Config
	Store         *store.Store
	Problems      problemsvc.Service
	Runtime       runtime.Runtime
	RootFS        rootfs.Provisioner
	TAP           TAPManager
	Bridge        BridgeManager
	Namespace     NamespaceManager
	NAT           NATManager
	PortForward   PortForwardManager
	Scorer        scoring.Runner
	VerifyNetwork NetworkVerifier
	CheckReady    ReadinessChecker
	ReadyTimeout  time.Duration
}

func NewService(cfg config.Config, st *store.Store) Service {
	problems := problemsvc.NewService(cfg, st)
	rt := runtime.NewBackend(cfg.RuntimeBackend, cfg.FirecrackerBin, cfg.SnapshotState, cfg.SnapshotMemory)
	rootFS, err := rootfs.New(cfg.RootFSBackend)
	if err != nil {
		rootFS = rootfs.NewInvalid(cfg.RootFSBackend, err)
	}
	return Service{
		Config:        cfg,
		Store:         st,
		Problems:      problems,
		Runtime:       rt,
		RootFS:        rootFS,
		TAP:           network.NewTAPManager(),
		Bridge:        network.NewBridgeManager(),
		Namespace:     network.NewNamespaceManager(),
		NAT:           network.NewNATManager(),
		PortForward:   network.NewPortForwardManager(),
		Scorer:        scoring.Runner{Store: st},
		VerifyNetwork: network.VerifyNetwork,
		CheckReady:    network.WaitForSSH,
		ReadyTimeout:  30 * time.Second,
	}
}

func (s Service) Create(problemID, ticketID string) (*model.InstanceState, error) {
	if err := validateIDs(problemID, ticketID); err != nil {
		return nil, err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	if p.IsMultiVM() {
		return nil, fmt.Errorf("multi-VM problem %s is parsed but ticket lifecycle support is not implemented yet", p.ID)
	}
	if s.Store != nil {
		if err := s.Store.UpsertProblem(p); err != nil {
			return nil, err
		}
	}

	dir, err := s.instanceDir(ticketID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}

	statePath := filepath.Join(dir, "state.json")
	if existing, err := store.ReadState(statePath); err == nil && existing.Status != model.StatusDestroyed {
		if _, err := os.Stat(existing.RootFSPath); err == nil {
			return existing, nil
		}
	}

	state := s.newState(p, ticketID, dir)
	s.applyRuntimeDerivedFields(p, state)
	if err := s.provisionRootFS(context.Background(), p, state); err != nil {
		return nil, err
	}
	if err := s.configureRootFSForCurrentRuntime(state); err != nil {
		_ = safety.RemoveAllUnder(state.RootFSPath, s.Config.InstancesDir())
		return nil, err
	}
	if err := s.ensureIdentityDriveForCurrentRuntime(state); err != nil {
		_ = safety.RemoveAllUnder(state.RootFSPath, s.Config.InstancesDir())
		return nil, err
	}
	if err := bench.Do("firecracker_config_generate", s.instanceBenchFields(p, state), func() error {
		return WriteFirecrackerConfig(p, state)
	}); err != nil {
		for _, path := range append([]string{state.RootFSPath}, extraDrivePaths(state)...) {
			if path != "" {
				_ = safety.RemoveAllUnder(path, s.Config.InstancesDir())
			}
		}
		return nil, err
	}
	if err := s.persist(state); err != nil {
		return nil, err
	}
	return state, nil
}

func (s Service) StartAll(problemID, ticketID string) ([]model.InstanceState, error) {
	if err := validateIDs(problemID, ticketID); err != nil {
		return nil, err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	if !p.IsMultiVM() {
		state, err := s.Start(problemID, ticketID)
		if err != nil {
			return nil, err
		}
		return []model.InstanceState{*state}, nil
	}
	if s.Store != nil {
		if err := s.Store.UpsertProblem(p); err != nil {
			return nil, err
		}
	}
	namespace := GenerateNamespaceName(ticketID)
	if err := bench.Do("network_namespace_create", map[string]string{"problem_id": p.ID, "ticket_id": ticketID, "namespace": namespace}, func() error {
		return s.createNamespace(namespace)
	}); err != nil {
		return nil, err
	}
	bridgeNames := map[string]string{}
	var createdBridges []string
	for _, n := range p.Topology.Networks {
		bridgeName := n.BridgeName
		if bridgeName == "" {
			bridgeName = GenerateBridgeNameForNetwork(ticketID, n.Name)
		}
		prefix, err := prefixBits(n.CIDR)
		if err != nil {
			return nil, withCleanupError(err, s.deleteNamespace(namespace))
		}
		fields := map[string]string{"problem_id": p.ID, "ticket_id": ticketID, "namespace": namespace, "bridge": bridgeName, "network": n.Name}
		if err := bench.Do("bridge_create", fields, func() error {
			return s.createBridgeInNamespace(namespace, bridgeName, n.HostIP, prefix)
		}); err != nil {
			return nil, withCleanupError(err, s.deleteNamespace(namespace))
		}
		bridgeNames[n.Name] = bridgeName
		createdBridges = append(createdBridges, bridgeName)
	}
	if err := bench.Do("nat_setup", map[string]string{"problem_id": p.ID, "ticket_id": ticketID, "namespace": namespace}, func() error {
		return s.createNAT(namespace, ticketID, topologyNATCIDRs(p))
	}); err != nil {
		var cleanupErr error
		for _, bridgeName := range createdBridges {
			rememberError(&cleanupErr, s.deleteBridgeInNamespace(namespace, bridgeName))
		}
		rememberError(&cleanupErr, s.deleteNamespace(namespace))
		return nil, withCleanupError(err, cleanupErr)
	}

	var cleanupTargets []multiCleanupTarget
	states := make([]*model.InstanceState, 0, len(p.Topology.Nodes))
	for _, node := range p.Topology.Nodes {
		nodeProblem := problemForNode(p, node)
		state, createdInStart, err := s.loadOrCreateNodeForStart(p, node, ticketID, namespace, bridgeNames)
		if err != nil {
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		states = append(states, state)
		cleanupTargets = append(cleanupTargets, multiCleanupTarget{state: state})

		if alive, _ := s.Runtime.Status(context.Background(), state); alive {
			if verifyRes, verifyErr := s.verifyNetwork(context.Background(), state); verifyErr != nil {
				cleanupTargets = append(cleanupTargets, multiCleanupTarget{state: state})
				state.Status = model.StatusNetworkFailed
				_ = s.persist(state)
				err := fmt.Errorf("network verify failed for node %s: %w (diagnostics: %+v)", state.NodeName, verifyErr, verifyRes)
				return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
			}
			state.Status = model.StatusStarting
			if state.StartedAt == "" {
				state.StartedAt = now()
			}
			if err := s.persist(state); err != nil {
				return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
			}
			continue
		}

		s.applyRuntimeDerivedFields(nodeProblem, state)
		rootfsMissing, err := rootFSMissing(state)
		if err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		removeRootFSOnFailure := createdInStart || rootfsMissing
		cleanupTargets = append(cleanupTargets, multiCleanupTarget{state: state, removeRootFS: removeRootFSOnFailure})
		if err := s.ensureRootFS(nodeProblem, state); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		if err := os.Remove(state.SocketPath); err != nil && !os.IsNotExist(err) {
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		for _, nic := range state.NICs {
			fields := s.instanceBenchFields(nodeProblem, state)
			fields["nic"] = nic.Name
			fields["tap"] = nic.TapName
			fields["bridge"] = nic.BridgeName
			if err := bench.Do("tap_create", fields, func() error {
				return s.createTAPForBridgeInNamespace(namespace, nic.TapName, nic.BridgeName)
			}); err != nil {
				state.Status = model.StatusError
				_ = s.persist(state)
				return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
			}
		}
		if err := bench.Do("firecracker_config_generate", s.instanceBenchFields(nodeProblem, state), func() error {
			return WriteFirecrackerConfig(nodeProblem, state)
		}); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}

		state.PID = 0
		state.Status = model.StatusStarting
		state.StdoutLogOffset = fileSizeOrZero(state.StdoutLog)
		state.StderrLogOffset = fileSizeOrZero(state.StderrLog)
		if err := s.persist(state); err != nil {
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		var pid int
		if err := bench.Do("runtime_start", s.instanceBenchFields(nodeProblem, state), func() error {
			var startErr error
			pid, startErr = s.Runtime.Start(context.Background(), nodeProblem, state)
			return startErr
		}); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		state.PID = pid
		var verifyRes *model.NetworkVerifyResult
		if verifyErr := bench.Do("network_verify", s.instanceBenchFields(nodeProblem, state), func() error {
			var err error
			verifyRes, err = s.verifyNetwork(context.Background(), state)
			return err
		}); verifyErr != nil {
			state.Status = model.StatusNetworkFailed
			_ = s.persist(state)
			err := fmt.Errorf("network verify failed for node %s: %w (diagnostics: %+v)", state.NodeName, verifyErr, verifyRes)
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		state.Status = model.StatusStarting
		state.StartedAt = now()
		state.StoppedAt = ""
		if err := s.persist(state); err != nil {
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
	}

	if err := bench.Do("published_ports_setup", map[string]string{"problem_id": p.ID, "ticket_id": ticketID}, func() error {
		return s.applyPublishedPorts(p, states)
	}); err != nil {
		return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
	}

	out := make([]model.InstanceState, 0, len(states))
	for _, state := range states {
		out = append(out, *state)
	}
	return out, nil
}

func (s Service) Start(problemID, ticketID string) (*model.InstanceState, error) {
	state, createdInStart, err := s.loadOrCreateForStart(problemID, ticketID)
	if err != nil {
		return nil, err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	if p.IsMultiVM() {
		return nil, fmt.Errorf("multi-VM problem %s is parsed but ticket lifecycle support is not implemented yet", p.ID)
	}
	if alive, _ := s.Runtime.Status(context.Background(), state); alive {
		if verifyRes, verifyErr := s.verifyNetwork(context.Background(), state); verifyErr != nil {
			_ = s.Runtime.Stop(context.Background(), state)
			cleanupErr := s.deleteSingleVMNetwork(state, true)
			state.PID = 0
			state.Status = model.StatusNetworkFailed
			_ = s.persist(state)
			err := fmt.Errorf("network verify failed: %w (diagnostics: %+v)", verifyErr, verifyRes)
			return nil, withCleanupError(err, cleanupErr)
		}
		if err := s.applyPublishedPorts(p, []*model.InstanceState{state}); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, err
		}
		state.Status = model.StatusStarting
		if state.StartedAt == "" {
			state.StartedAt = now()
		}
		if err := s.persist(state); err != nil {
			return nil, err
		}
		return state, nil
	}
	if state.Namespace == "" {
		state.Namespace = GenerateNamespaceName(ticketID)
	}
	s.applyRuntimeDerivedFields(p, state)
	rootfsMissing, err := rootFSMissing(state)
	if err != nil {
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	if err := s.ensureRootFS(p, state); err != nil {
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	if err := s.checkNetworkConflict(p, state); err != nil {
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	state.PID = 0
	state.Status = model.StatusStarting
	state.StdoutLogOffset = fileSizeOrZero(state.StdoutLog)
	state.StderrLogOffset = fileSizeOrZero(state.StderrLog)
	if err := s.persist(state); err != nil {
		return nil, err
	}

	if err := os.Remove(state.SocketPath); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := bench.Do("network_namespace_create", s.instanceBenchFields(p, state), func() error {
		return s.createNamespace(state.Namespace)
	}); err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}
	if err := bench.Do("tap_create", s.instanceBenchFields(p, state), func() error {
		return s.createTAPInNamespace(state.Namespace, state.TapName, state.HostIP, state.Prefix)
	}); err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}
	if p.Network.NAT {
		if err := bench.Do("nat_setup", s.instanceBenchFields(p, state), func() error {
			return s.createNAT(state.Namespace, ticketID, []string{stateCIDR(state.HostIP, state.Prefix)})
		}); err != nil {
			cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, cleanupErr)
		}
	}
	if err := bench.Do("firecracker_config_generate", s.instanceBenchFields(p, state), func() error {
		return WriteFirecrackerConfig(p, state)
	}); err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}
	var pid int
	if err := bench.Do("runtime_start", s.instanceBenchFields(p, state), func() error {
		var startErr error
		pid, startErr = s.Runtime.Start(context.Background(), p, state)
		return startErr
	}); err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}

	state.PID = pid

	// Verify host-side network health
	var verifyRes *model.NetworkVerifyResult
	if verifyErr := bench.Do("network_verify", s.instanceBenchFields(p, state), func() error {
		var err error
		verifyRes, err = s.verifyNetwork(context.Background(), state)
		return err
	}); verifyErr != nil {
		// Stop the VM and clean up the TAP
		_ = s.Runtime.Stop(context.Background(), state)
		cleanupErr := s.deleteSingleVMNetwork(state, true)
		state.PID = 0
		state.Status = model.StatusNetworkFailed
		_ = s.persist(state)
		// Embed verification details in the error message for easy debugging
		err := fmt.Errorf("network verify failed: %w (diagnostics: %+v)", verifyErr, verifyRes)
		return nil, withCleanupError(err, cleanupErr)
	}
	if err := bench.Do("published_ports_setup", s.instanceBenchFields(p, state), func() error {
		return s.applyPublishedPorts(p, []*model.InstanceState{state})
	}); err != nil {
		_ = s.Runtime.Stop(context.Background(), state)
		cleanupErr := s.deleteSingleVMNetwork(state, true)
		state.PID = 0
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}

	state.Status = model.StatusStarting
	state.StartedAt = now()
	state.StoppedAt = ""
	if err := s.persist(state); err != nil {
		return nil, err
	}
	return state, nil
}

func (s Service) Stop(problemID, ticketID string) (*model.InstanceState, error) {
	state, err := s.Load(problemID, ticketID)
	if err != nil {
		return nil, err
	}
	if state.Status == model.StatusDestroyed {
		return state, nil
	}
	state.Status = model.StatusStopping
	_ = s.persist(state)

	if err := bench.Do("runtime_stop", s.instanceBenchFields(nil, state), func() error {
		return s.Runtime.Stop(context.Background(), state)
	}); err != nil {
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	_ = os.Remove(state.SocketPath)
	if err := bench.Do("cleanup_network", s.instanceBenchFields(nil, state), func() error {
		return s.deleteSingleVMNetwork(state, false)
	}); err != nil {
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	state.PID = 0
	state.Status = model.StatusStopped
	state.StoppedAt = now()
	if err := s.persist(state); err != nil {
		return nil, err
	}
	return state, nil
}

func (s Service) StopAll(problemID, ticketID string) ([]model.InstanceState, error) {
	if err := validateIDs(problemID, ticketID); err != nil {
		return nil, err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	if !p.IsMultiVM() {
		state, err := s.Stop(problemID, ticketID)
		if err != nil {
			return nil, err
		}
		return []model.InstanceState{*state}, nil
	}
	states, err := s.loadTopologyStates(p, ticketID)
	if err != nil {
		return nil, err
	}
	namespace := GenerateNamespaceName(ticketID)
	var firstErr error
	out := make([]model.InstanceState, 0, len(states))
	for _, state := range states {
		if state.Status == model.StatusDestroyed {
			out = append(out, *state)
			continue
		}
		state.Status = model.StatusStopping
		_ = s.persist(state)
		if err := s.Runtime.Stop(context.Background(), state); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			if firstErr == nil {
				firstErr = err
			}
			out = append(out, *state)
			continue
		}
		_ = os.Remove(state.SocketPath)
		tapDeleteFailed := false
		for _, tapName := range stateTapNames(state) {
			if err := s.deleteTAPInNamespace(namespace, tapName); err != nil {
				state.Status = model.StatusError
				_ = s.persist(state)
				if firstErr == nil {
					firstErr = err
				}
				out = append(out, *state)
				tapDeleteFailed = true
				break
			}
		}
		if tapDeleteFailed {
			continue
		}
		state.PID = 0
		state.Status = model.StatusStopped
		state.StoppedAt = now()
		if err := s.persist(state); err != nil && firstErr == nil {
			firstErr = err
		}
		out = append(out, *state)
	}
	if err := s.deactivatePublishedPorts(ticketID, namespace, nil, false); err != nil && firstErr == nil {
		firstErr = err
	}
	for i := range out {
		out[i].PublishedPorts = markPublishedPorts(out[i].PublishedPorts, model.PublishedPortReserved, "")
		stateCopy := out[i]
		if err := s.persist(&stateCopy); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, bridgeName := range topologyBridgeNames(p, ticketID) {
		if err := s.deleteBridgeInNamespace(namespace, bridgeName); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := s.deleteNAT(namespace, ticketID); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := s.deleteNamespace(namespace); err != nil && firstErr == nil {
		firstErr = err
	}
	if firstErr != nil {
		return out, firstErr
	}
	return out, nil
}

func (s Service) Reset(problemID, ticketID string, hard bool) (*model.InstanceState, error) {
	state, err := s.loadOrCreate(problemID, ticketID)
	if err != nil {
		return nil, err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	s.applyRuntimeDerivedFields(p, state)

	state.Status = model.StatusResetting
	_ = s.persist(state)
	_ = s.Runtime.Stop(context.Background(), state)
	if err := s.deleteSingleVMNetwork(state, false); err != nil {
		state.PID = 0
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	_ = os.Remove(state.SocketPath)
	state.PID = 0

	if hard {
		for _, path := range append([]string{state.RootFSPath}, extraDrivePaths(state)...) {
			if path == "" {
				continue
			}
			if err := safety.RemoveAllUnder(path, s.Config.InstancesDir()); err != nil {
				state.Status = model.StatusError
				_ = s.persist(state)
				return nil, err
			}
		}
		if err := s.provisionRootFS(context.Background(), p, state); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, err
		}
		if err := s.configureRootFSForCurrentRuntime(state); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, err
		}
		if err := s.ensureIdentityDriveForCurrentRuntime(state); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, err
		}
	}
	if err := WriteFirecrackerConfig(p, state); err != nil {
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	state.Status = model.StatusStopped
	state.StoppedAt = now()
	if err := s.persist(state); err != nil {
		return nil, err
	}
	return s.Start(problemID, ticketID)
}

func (s Service) ResetAll(problemID, ticketID string, hard bool) ([]model.InstanceState, error) {
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	if !p.IsMultiVM() {
		state, err := s.Reset(problemID, ticketID, hard)
		if err != nil {
			return nil, err
		}
		return []model.InstanceState{*state}, nil
	}
	if _, err := s.StopAll(problemID, ticketID); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if hard {
		dir, err := s.instanceDir(ticketID)
		if err != nil {
			return nil, err
		}
		if err := safety.RemoveAllUnder(dir, s.Config.InstancesDir()); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return s.StartAll(problemID, ticketID)
}

func (s Service) Destroy(problemID, ticketID string, keepLogs bool) error {
	if err := validateIDs(problemID, ticketID); err != nil {
		return err
	}
	state, err := s.Load(problemID, ticketID)
	if err == nil {
		if err := bench.Do("runtime_stop", s.instanceBenchFields(nil, state), func() error {
			return s.Runtime.Stop(context.Background(), state)
		}); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return err
		}
		if err := bench.Do("cleanup_network", s.instanceBenchFields(nil, state), func() error {
			return s.deleteSingleVMNetwork(state, true)
		}); err != nil {
			state.PID = 0
			state.Status = model.StatusError
			_ = s.persist(state)
			return err
		}
		state.PID = 0
		if err := bench.Do("cleanup_files", s.instanceBenchFields(nil, state), func() error {
			return s.removeInstanceFiles(state, keepLogs)
		}); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return err
		}
		state.Status = model.StatusDestroyed
		state.DestroyedAt = now()
		return s.persistInstanceRecord(state)
	}
	if !os.IsNotExist(err) {
		return err
	}
	dir, err := s.instanceDir(ticketID)
	if err != nil {
		return err
	}
	namespace := GenerateNamespaceName(ticketID)
	if keepLogs {
		if err := s.deactivatePublishedPorts(ticketID, namespace, nil, true); err != nil {
			return err
		}
		_ = s.deleteNAT(namespace, ticketID)
		_ = s.deleteNamespace(namespace)
		return s.removeUnknownInstanceFiles(dir, true)
	}
	if err := s.deactivatePublishedPorts(ticketID, namespace, nil, true); err != nil {
		return err
	}
	_ = s.deleteNAT(namespace, ticketID)
	_ = s.deleteNamespace(namespace)
	return bench.Do("cleanup_files", map[string]string{"problem_id": problemID, "ticket_id": ticketID, "dir": dir}, func() error {
		return safety.RemoveAllUnder(dir, s.Config.InstancesDir())
	})
}

func (s Service) DestroyAll(problemID, ticketID string, keepLogs bool) error {
	if err := validateIDs(problemID, ticketID); err != nil {
		return err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return err
	}
	if !p.IsMultiVM() {
		return s.Destroy(problemID, ticketID, keepLogs)
	}
	namespace := GenerateNamespaceName(ticketID)
	states, loadErr := s.loadTopologyStates(p, ticketID)
	var cleanupErr error
	if loadErr == nil {
		for _, state := range states {
			rememberError(&cleanupErr, s.Runtime.Stop(context.Background(), state))
			for _, tapName := range stateTapNames(state) {
				rememberError(&cleanupErr, s.deleteTAPInNamespace(namespace, tapName))
			}
			state.PID = 0
		}
	} else if !os.IsNotExist(loadErr) {
		return loadErr
	}
	rememberError(&cleanupErr, s.deactivatePublishedPorts(ticketID, namespace, nil, true))
	for _, bridgeName := range topologyBridgeNames(p, ticketID) {
		rememberError(&cleanupErr, s.deleteBridgeInNamespace(namespace, bridgeName))
	}
	rememberError(&cleanupErr, s.deleteNAT(namespace, ticketID))
	rememberError(&cleanupErr, s.deleteNamespace(namespace))
	if cleanupErr != nil {
		for _, state := range states {
			state.Status = model.StatusError
			_ = s.persist(state)
		}
		return cleanupErr
	}

	dir, err := s.instanceDir(ticketID)
	if err != nil {
		return err
	}
	if keepLogs {
		for _, state := range states {
			if err := s.removeInstanceFiles(state, true); err != nil && !os.IsNotExist(err) {
				for _, failedState := range states {
					failedState.Status = model.StatusError
					_ = s.persist(failedState)
				}
				return err
			}
		}
		if err := s.removeUnknownInstanceFiles(dir, true, "nodes"); err != nil {
			for _, failedState := range states {
				failedState.Status = model.StatusError
				_ = s.persist(failedState)
			}
			return err
		}
	} else {
		if err := safety.RemoveAllUnder(dir, s.Config.InstancesDir()); err != nil && !os.IsNotExist(err) {
			for _, failedState := range states {
				failedState.Status = model.StatusError
				_ = s.persist(failedState)
			}
			return err
		}
	}

	destroyedAt := now()
	for _, state := range states {
		state.PID = 0
		state.Status = model.StatusDestroyed
		state.DestroyedAt = destroyedAt
		if err := s.persistInstanceRecord(state); err != nil {
			return err
		}
	}
	return nil
}

func (s Service) ReleasePublishedPorts(ticketID string) error {
	if err := safety.ValidateID("ticket_id", ticketID); err != nil {
		return err
	}
	return s.deactivatePublishedPorts(ticketID, GenerateNamespaceName(ticketID), nil, true)
}

func (s Service) Status(problemID, ticketID string) (*model.InstanceState, error) {
	state, err := s.Load(problemID, ticketID)
	if err != nil {
		return nil, err
	}
	return s.statusLoaded(state)
}

func (s Service) StatusAll(problemID, ticketID string) ([]model.InstanceState, error) {
	if err := validateIDs(problemID, ticketID); err != nil {
		return nil, err
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return nil, err
	}
	if !p.IsMultiVM() {
		state, err := s.Status(problemID, ticketID)
		if err != nil {
			return nil, err
		}
		return []model.InstanceState{*state}, nil
	}
	states := make([]model.InstanceState, 0, len(p.Topology.Nodes))
	for _, node := range p.Topology.Nodes {
		state, err := s.LoadNode(problemID, ticketID, node.Name)
		if err != nil {
			return nil, err
		}
		updated, err := s.statusLoaded(state)
		if err != nil {
			return nil, err
		}
		states = append(states, *updated)
	}
	return states, nil
}

func (s Service) statusLoaded(state *model.InstanceState) (*model.InstanceState, error) {
	alive, err := s.Runtime.Status(context.Background(), state)
	if err != nil {
		return nil, err
	}
	if alive {
		if _, verifyErr := s.verifyNetwork(context.Background(), state); verifyErr != nil {
			state.Status = model.StatusNetworkFailed
			_ = s.persist(state)
			return state, nil
		}
		if _, readyErr := s.checkReady(context.Background(), state, 2*time.Second); readyErr != nil {
			// SSH readiness is a guest-level signal and can lag badly during
			// burst starts. Keep the instance non-terminal here; only host-side
			// network verification failures are persisted as NETWORK_FAILED.
			state.Status = model.StatusStarting
			_ = s.persist(state)
			return state, nil
		}
		if readyErr := s.checkSnapshotReady(context.Background(), state, 2*time.Second); readyErr != nil {
			state.Status = model.StatusStarting
			_ = s.persist(state)
			return state, nil
		}
		if state.Status != model.StatusRunning {
			state.Status = model.StatusRunning
		}
		if state.StartedAt == "" {
			state.StartedAt = now()
		}
		_ = s.persist(state)
		return state, nil
	}
	if !alive && (state.Status == model.StatusStarting || state.Status == model.StatusRunning || state.Status == model.StatusStopping) {
		state.PID = 0
		state.Status = model.StatusStopped
		state.StoppedAt = now()
		if err := s.persist(state); err != nil {
			return nil, err
		}
	}
	return state, nil
}

func (s Service) Score(problemID, ticketID string) (model.ScoreAttempt, error) {
	p, err := s.Problems.Load(problemID)
	if err != nil {
		return model.ScoreAttempt{}, err
	}
	if p.IsMultiVM() {
		states, err := s.StatusAll(problemID, ticketID)
		if err != nil {
			return model.ScoreAttempt{}, err
		}
		for _, state := range states {
			if state.Status != model.StatusRunning {
				return model.ScoreAttempt{}, fmt.Errorf("instance %s is not running", state.InstanceID)
			}
		}
		state := primaryInstance(states)
		return s.Scorer.Score(p, &state)
	}
	state, err := s.Status(problemID, ticketID)
	if err != nil {
		return model.ScoreAttempt{}, err
	}
	if state.Status != model.StatusRunning {
		return model.ScoreAttempt{}, fmt.Errorf("instance %s is not running", state.InstanceID)
	}
	return s.Scorer.Score(p, state)
}

func (s Service) loadOrCreate(problemID, ticketID string) (*model.InstanceState, error) {
	state, err := s.Load(problemID, ticketID)
	if err == nil && state.Status != model.StatusDestroyed {
		return state, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return s.Create(problemID, ticketID)
}

func (s Service) loadOrCreateForStart(problemID, ticketID string) (*model.InstanceState, bool, error) {
	state, err := s.Load(problemID, ticketID)
	if err == nil && state.Status != model.StatusDestroyed {
		return state, false, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	state, err = s.Create(problemID, ticketID)
	if err != nil {
		return nil, false, err
	}
	return state, true, nil
}

func (s Service) loadOrCreateNodeForStart(p *model.Problem, node model.TopologyNodeConfig, ticketID, namespace string, bridgeNames map[string]string) (*model.InstanceState, bool, error) {
	state, err := s.LoadNode(p.ID, ticketID, node.Name)
	if err == nil && state.Status != model.StatusDestroyed {
		if state.Namespace == "" {
			state.Namespace = namespace
			_ = s.persist(state)
		}
		return state, false, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	dir, err := s.nodeDir(ticketID, node.Name)
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, false, err
	}
	return s.newNodeState(p, node, ticketID, namespace, dir, bridgeNames), true, nil
}

func (s Service) checkNetworkConflict(p *model.Problem, state *model.InstanceState) error {
	if state.Namespace != "" {
		return nil
	}
	// Legacy root-namespace TAP states still need conflict checks.
	if p.Network.Mode != "" && p.Network.Mode != "tap" {
		return nil
	}
	instances, err := s.List()
	if err != nil {
		return err
	}
	for _, other := range instances {
		if other.InstanceID == state.InstanceID {
			continue
		}
		if other.HostIP == state.HostIP && other.GuestIP == state.GuestIP && other.Prefix == state.Prefix {
			if other.Status == model.StatusCreated || other.Status == model.StatusStarting ||
				other.Status == model.StatusRunning || other.Status == "PROVISIONED" {
				return fmt.Errorf("legacy root-namespace tap conflict: %s/%d -> %s is already used by ticket %s; close/destroy it first",
					state.HostIP, state.Prefix, state.GuestIP, other.TicketID)
			}
		}
	}
	return nil
}

func (s Service) checkTopologyNetworkConflict(p *model.Problem, ticketID string) error {
	instances, err := s.List()
	if err != nil {
		return err
	}
	active := func(status model.InstanceStatus) bool {
		return status == model.StatusCreated || status == model.StatusStarting ||
			status == model.StatusRunning || status == "PROVISIONED"
	}
	nodeIPs := map[string]bool{}
	for _, node := range p.Topology.Nodes {
		for _, iface := range node.Interfaces {
			nodeIPs[iface.GuestIP] = true
		}
	}
	hostIPs := map[string]bool{}
	for _, network := range p.Topology.Networks {
		if network.HostIP != "" {
			hostIPs[network.HostIP] = true
		}
	}
	for _, other := range instances {
		if other.TicketID == ticketID || !active(other.Status) {
			continue
		}
		if hostIPs[other.HostIP] || nodeIPs[other.GuestIP] {
			return fmt.Errorf("fixed bridge network conflict: topology network is already used by ticket %s; stop/destroy it first, or use network namespace mode",
				other.TicketID)
		}
	}
	return nil
}

func (s Service) applyRuntimeDerivedFields(p *model.Problem, state *model.InstanceState) {
	if s.Config.RuntimeBackend == runtime.BackendSnapshotRestore {
		state.DrivePathOnHost = filepath.Base(state.RootFSPath)
		state.RuntimeDir = filepath.Dir(state.RootFSPath)
		state.SnapshotID = s.Config.SnapshotID
		state.SnapshotProfile = s.Config.SnapshotProfile
		state.SnapshotReadyPoint = s.Config.SnapshotReadyPoint
		if state.NodeName != "" && s.Config.SnapshotNodes != nil {
			paths := s.Config.SnapshotNodes[state.NodeName]
			state.SnapshotRootFS = paths.RootFS
			state.SnapshotPath = paths.State
			state.SnapshotMemory = paths.Memory
			state.SnapshotIdentityDrive = paths.IdentityDrive
		} else {
			state.SnapshotRootFS = s.Config.SnapshotRootFS
			state.SnapshotPath = s.Config.SnapshotState
			state.SnapshotMemory = s.Config.SnapshotMemory
			state.SnapshotIdentityDrive = s.Config.SnapshotIdentityDrive
		}
		applyIdentityDrive(state)
	}
	if p.Network.GuestMAC != "" {
		state.GuestMAC = p.Network.GuestMAC
		return
	}
	state.GuestMAC = GenerateGuestMACForIP(state.GuestIP, state.InstanceID)
}

func applyIdentityDrive(state *model.InstanceState) {
	if state == nil {
		return
	}
	drives := state.ExtraDrives[:0]
	for _, drive := range state.ExtraDrives {
		if drive.ID != model.IdentityDriveID {
			drives = append(drives, drive)
		}
	}
	state.ExtraDrives = drives
	if state.SnapshotIdentityDrive == "" {
		return
	}
	state.ExtraDrives = append(state.ExtraDrives, model.InstanceDriveState{
		ID:         model.IdentityDriveID,
		Path:       filepath.Join(filepath.Dir(state.RootFSPath), model.IdentityDriveName),
		PathOnHost: model.IdentityDriveName,
		ReadOnly:   true,
	})
}

func (s Service) ensureIdentityDriveForCurrentRuntime(state *model.InstanceState) error {
	if s.Config.RuntimeBackend != runtime.BackendSnapshotRestore || state == nil {
		return nil
	}
	drive, ok := identityDrive(state)
	if !ok {
		return nil
	}
	if err := safety.EnsureUnder(drive.Path, s.Config.InstancesDir()); err != nil {
		return err
	}
	return fsutil.CreateIdentityDrive(drive.Path, identityDriveValues(state))
}

func identityDrive(state *model.InstanceState) (model.InstanceDriveState, bool) {
	if state == nil {
		return model.InstanceDriveState{}, false
	}
	for _, drive := range state.ExtraDrives {
		if drive.ID == model.IdentityDriveID {
			return drive, drive.Path != ""
		}
	}
	return model.InstanceDriveState{}, false
}

func identityDriveValues(state *model.InstanceState) map[string]string {
	nodeName := state.NodeName
	if nodeName == "" {
		nodeName = "default"
	}
	return map[string]string{
		"HITSC_TICKET_ID":   state.TicketID,
		"HITSC_PROBLEM_ID":  state.ProblemID,
		"HITSC_NODE_NAME":   nodeName,
		"HITSC_INSTANCE_ID": state.InstanceID,
		"HITSC_GENERATION":  fmt.Sprintf("%d", state.Generation),
		"HITSC_HOSTNAME":    identityHostname(state),
		"HITSC_CREATED_AT":  now(),
	}
}

func identityHostname(state *model.InstanceState) string {
	prefix := state.NodeName
	if prefix == "" {
		prefix = state.ProblemID
	}
	prefix = hostnamePart(prefix)
	if prefix == "" {
		prefix = "hitsc"
	}
	suffix := hostnamePart(shortID(state.TicketID, 12))
	if suffix == "" {
		suffix = "ticket"
	}
	name := prefix + "-" + suffix
	if len(name) > 63 {
		name = name[:63]
		name = strings.Trim(name, "-")
	}
	return name
}

func hostnamePart(value string) string {
	value = strings.ToLower(value)
	var b strings.Builder
	lastDash := false
	for _, r := range value {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if ok {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func shortID(value string, n int) string {
	if n <= 0 || len(value) <= n {
		return value
	}
	return value[len(value)-n:]
}

func (s Service) newState(p *model.Problem, ticketID, dir string) *model.InstanceState {
	instanceID := InstanceID(ticketID, 1)
	guestMAC := p.Network.GuestMAC
	if guestMAC == "" {
		guestMAC = GenerateGuestMACForIP(p.Network.GuestIP, instanceID)
	}
	return &model.InstanceState{
		InstanceID:  instanceID,
		TicketID:    ticketID,
		ProblemID:   p.ID,
		Status:      model.StatusCreated,
		Worker:      s.Config.WorkerName,
		Generation:  1,
		RootFSPath:  filepath.Join(dir, "rootfs.ext4"),
		KernelPath:  p.Image.Kernel,
		SocketPath:  filepath.Join(dir, "firecracker.socket"),
		ConfigPath:  filepath.Join(dir, "firecracker.json"),
		StdoutLog:   filepath.Join(dir, "stdout.log"),
		StderrLog:   filepath.Join(dir, "stderr.log"),
		MetricsFIFO: filepath.Join(dir, "metrics.fifo"),
		Namespace:   GenerateNamespaceName(ticketID),
		TapName:     GenerateTapName(instanceID),
		GuestMAC:    guestMAC,
		GuestIP:     p.Network.GuestIP,
		HostIP:      p.Network.HostIP,
		Prefix:      p.Network.Prefix,
		SSHUser:     p.Network.SSHUser,
		SSHPort:     p.Network.SSHPort,
		SSHPassword: p.Network.SSHPassword,
		CreatedAt:   now(),
	}
}

func (s Service) newNodeState(p *model.Problem, node model.TopologyNodeConfig, ticketID, namespace, dir string, bridgeNames map[string]string) *model.InstanceState {
	instanceID := InstanceIDForNode(ticketID, node.Name, 1)
	nics := make([]model.InstanceNICState, 0, len(node.Interfaces))
	for _, iface := range node.Interfaces {
		networkCfg := topologyNetworkByName(p, iface.Network)
		prefix, _ := prefixBits(networkCfg.CIDR)
		tapName := GenerateTapName(instanceID + "-" + iface.Name)
		guestMAC := iface.GuestMAC
		if guestMAC == "" {
			guestMAC = GenerateGuestMACForIP(iface.GuestIP, instanceID+"-"+iface.Name)
		}
		nics = append(nics, model.InstanceNICState{
			Name:       iface.Name,
			Network:    iface.Network,
			BridgeName: bridgeNames[iface.Network],
			TapName:    tapName,
			GuestMAC:   guestMAC,
			GuestIP:    iface.GuestIP,
			HostIP:     networkCfg.HostIP,
			CIDR:       networkCfg.CIDR,
			Prefix:     prefix,
			Gateway:    iface.Gateway,
			Management: iface.Management,
		})
	}
	primary := primaryNIC(nics)
	ssh := sshInterface(node)
	return &model.InstanceState{
		InstanceID:  instanceID,
		TicketID:    ticketID,
		ProblemID:   p.ID,
		NodeName:    node.Name,
		Status:      model.StatusCreated,
		Worker:      s.Config.WorkerName,
		Generation:  1,
		RootFSPath:  filepath.Join(dir, "rootfs.ext4"),
		KernelPath:  node.Image.Kernel,
		SocketPath:  filepath.Join(dir, "firecracker.socket"),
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
		CreatedAt:   now(),
	}
}

func (s Service) deleteSingleVMNetwork(state *model.InstanceState, releasePublishedPorts bool) error {
	if state == nil {
		return nil
	}
	var firstErr error
	if state.Namespace != "" {
		if err := s.deactivatePublishedPorts(state.TicketID, state.Namespace, state.PublishedPorts, releasePublishedPorts); err != nil && firstErr == nil {
			firstErr = err
		}
		if releasePublishedPorts {
			state.PublishedPorts = markPublishedPorts(state.PublishedPorts, model.PublishedPortReleased, now())
		} else {
			state.PublishedPorts = markPublishedPorts(state.PublishedPorts, model.PublishedPortReserved, "")
		}
		if err := s.deleteNAT(state.Namespace, state.TicketID); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := s.deleteTAPInNamespace(state.Namespace, state.TapName); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := s.deleteNamespace(state.Namespace); err != nil && firstErr == nil {
			firstErr = err
		}
		return firstErr
	}
	return s.deleteTAP(state.TapName)
}

func fileSizeOrZero(path string) int64 {
	if path == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
