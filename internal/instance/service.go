package instance

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/firecracker"
	"github.com/hitto/hitsc/internal/fsutil"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/network"
	problemsvc "github.com/hitto/hitsc/internal/problem"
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
	rt := runtime.NewDirectFirecrackerRuntime(cfg.FirecrackerBin)
	return Service{
		Config:        cfg,
		Store:         st,
		Problems:      problems,
		Runtime:       rt,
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

func (s Service) verifyNetwork(ctx context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
	if s.VerifyNetwork != nil {
		return s.VerifyNetwork(ctx, state)
	}
	return network.VerifyNetwork(ctx, state)
}

func (s Service) checkReady(ctx context.Context, state *model.InstanceState, timeout time.Duration) (*model.ReadinessResult, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if s.CheckReady != nil {
		return s.CheckReady(ctx, state, timeout)
	}
	return network.WaitForSSH(ctx, state, timeout)
}

func (s Service) waitReady(ctx context.Context, state *model.InstanceState) (*model.ReadinessResult, error) {
	return s.checkReady(ctx, state, s.ReadyTimeout)
}

func (s Service) readinessDeadlineExceeded(state *model.InstanceState) bool {
	timeout := s.ReadyTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if state.StartedAt == "" {
		return false
	}
	startedAt, err := time.Parse(time.RFC3339, state.StartedAt)
	if err != nil {
		return true
	}
	return time.Since(startedAt) >= timeout
}

func (s Service) createTAP(name, hostIP string, prefix int) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.Create(name, hostIP, prefix)
}

func (s Service) createTAPInNamespace(namespace, name, hostIP string, prefix int) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.CreateInNamespace(namespace, name, hostIP, prefix)
}

func (s Service) createTAPForBridge(name, bridgeName string) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.CreateForBridge(name, bridgeName)
}

func (s Service) createTAPForBridgeInNamespace(namespace, name, bridgeName string) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.CreateForBridgeInNamespace(namespace, name, bridgeName)
}

func (s Service) deleteTAP(name string) error {
	if s.TAP == nil {
		return nil
	}
	return s.TAP.Delete(name)
}

func (s Service) deleteTAPInNamespace(namespace, name string) error {
	if s.TAP == nil {
		return nil
	}
	return s.TAP.DeleteInNamespace(namespace, name)
}

func (s Service) createBridge(name, hostIP string, prefix int) error {
	if s.Bridge == nil {
		return fmt.Errorf("bridge manager is not configured")
	}
	return s.Bridge.Create(name, hostIP, prefix)
}

func (s Service) createBridgeInNamespace(namespace, name, hostIP string, prefix int) error {
	if s.Bridge == nil {
		return fmt.Errorf("bridge manager is not configured")
	}
	return s.Bridge.CreateInNamespace(namespace, name, hostIP, prefix)
}

func (s Service) deleteBridge(name string) error {
	if s.Bridge == nil {
		return nil
	}
	return s.Bridge.Delete(name)
}

func (s Service) deleteBridgeInNamespace(namespace, name string) error {
	if s.Bridge == nil {
		return nil
	}
	return s.Bridge.DeleteInNamespace(namespace, name)
}

func (s Service) createNamespace(name string) error {
	if s.Namespace == nil {
		return fmt.Errorf("namespace manager is not configured")
	}
	return s.Namespace.Create(name)
}

func (s Service) deleteNamespace(name string) error {
	if s.Namespace == nil {
		return nil
	}
	return s.Namespace.Delete(name)
}

func (s Service) createNAT(namespace, ticketID string, guestCIDRs []string) error {
	if len(guestCIDRs) == 0 {
		return nil
	}
	if s.NAT == nil {
		return fmt.Errorf("NAT manager is not configured")
	}
	return s.NAT.Create(namespace, ticketID, guestCIDRs)
}

func (s Service) deleteNAT(namespace, ticketID string) error {
	if s.NAT == nil {
		return nil
	}
	return s.NAT.Delete(namespace, ticketID)
}

func (s Service) createPortForwards(namespace, ticketID string, ports []model.PublishedPortState) error {
	if len(ports) == 0 {
		return nil
	}
	if s.PortForward == nil {
		return fmt.Errorf("port forward manager is not configured")
	}
	return s.PortForward.Create(namespace, ticketID, ports)
}

func rememberError(first *error, err error) {
	if err != nil && *first == nil {
		*first = err
	}
}

func withCleanupError(primary, cleanupErr error) error {
	if cleanupErr == nil {
		return primary
	}
	if primary == nil {
		return fmt.Errorf("cleanup failed: %w", cleanupErr)
	}
	return errors.Join(primary, fmt.Errorf("cleanup failed: %w", cleanupErr))
}

func (s Service) deletePortForwards(namespace, ticketID string, ports []model.PublishedPortState) error {
	if len(ports) == 0 || s.PortForward == nil {
		return nil
	}
	return s.PortForward.Delete(namespace, ticketID, ports)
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
	if err := fsutil.CopyRootFS(p.Image.RootFSTemplate, state.RootFSPath); err != nil {
		return nil, err
	}
	if err := s.configureRootFS(state); err != nil {
		_ = safety.RemoveAllUnder(state.RootFSPath, s.Config.InstancesDir())
		return nil, err
	}
	if err := writeFirecrackerConfig(p, state); err != nil {
		_ = safety.RemoveAllUnder(state.RootFSPath, s.Config.InstancesDir())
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
	if err := s.createNamespace(namespace); err != nil {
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
		if err := s.createBridgeInNamespace(namespace, bridgeName, n.HostIP, prefix); err != nil {
			return nil, withCleanupError(err, s.deleteNamespace(namespace))
		}
		bridgeNames[n.Name] = bridgeName
		createdBridges = append(createdBridges, bridgeName)
	}
	if err := s.createNAT(namespace, ticketID, topologyNATCIDRs(p)); err != nil {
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
			if err := s.createTAPForBridgeInNamespace(namespace, nic.TapName, nic.BridgeName); err != nil {
				state.Status = model.StatusError
				_ = s.persist(state)
				return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
			}
		}
		if err := writeFirecrackerConfig(nodeProblem, state); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}

		state.PID = 0
		state.Status = model.StatusStarting
		if err := s.persist(state); err != nil {
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		pid, err := s.Runtime.Start(context.Background(), nodeProblem, state)
		if err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, s.cleanupMultiStartFailure(cleanupTargets, ticketID, namespace, createdBridges))
		}
		state.PID = pid
		if verifyRes, verifyErr := s.verifyNetwork(context.Background(), state); verifyErr != nil {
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

	if err := s.applyPublishedPorts(p, states); err != nil {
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
	if err := s.persist(state); err != nil {
		return nil, err
	}

	if err := os.Remove(state.SocketPath); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := s.createNamespace(state.Namespace); err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}
	if err := s.createTAPInNamespace(state.Namespace, state.TapName, state.HostIP, state.Prefix); err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}
	if p.Network.NAT {
		if err := s.createNAT(state.Namespace, ticketID, []string{stateCIDR(state.HostIP, state.Prefix)}); err != nil {
			cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, withCleanupError(err, cleanupErr)
		}
	}
	if err := writeFirecrackerConfig(p, state); err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}
	pid, err := s.Runtime.Start(context.Background(), p, state)
	if err != nil {
		cleanupErr := s.cleanupSingleStartFailure(state, createdInStart || rootfsMissing)
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, withCleanupError(err, cleanupErr)
	}

	state.PID = pid

	// Verify host-side network health
	if verifyRes, verifyErr := s.verifyNetwork(context.Background(), state); verifyErr != nil {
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
	if err := s.applyPublishedPorts(p, []*model.InstanceState{state}); err != nil {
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

	if err := s.Runtime.Stop(context.Background(), state); err != nil {
		state.Status = model.StatusError
		_ = s.persist(state)
		return nil, err
	}
	_ = os.Remove(state.SocketPath)
	if err := s.deleteSingleVMNetwork(state, false); err != nil {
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
		if err := safety.RemoveAllUnder(state.RootFSPath, s.Config.InstancesDir()); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, err
		}
		if err := fsutil.CopyRootFS(p.Image.RootFSTemplate, state.RootFSPath); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, err
		}
		if err := s.configureRootFS(state); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return nil, err
		}
	}
	if err := writeFirecrackerConfig(p, state); err != nil {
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
		_ = s.Runtime.Stop(context.Background(), state)
		if err := s.deleteSingleVMNetwork(state, true); err != nil {
			state.Status = model.StatusError
			_ = s.persist(state)
			return err
		}
		state.PID = 0
		state.Status = model.StatusDestroyed
		state.DestroyedAt = now()
		_ = s.persist(state)
		return s.removeInstanceFiles(state, keepLogs)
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
	return safety.RemoveAllUnder(dir, s.Config.InstancesDir())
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

	destroyedAt := now()
	for _, state := range states {
		state.PID = 0
		state.Status = model.StatusDestroyed
		state.DestroyedAt = destroyedAt
		if err := s.persist(state); err != nil {
			return err
		}
		if keepLogs {
			if err := s.removeInstanceFiles(state, true); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}

	dir, err := s.instanceDir(ticketID)
	if err != nil {
		return err
	}
	if keepLogs {
		return s.removeUnknownInstanceFiles(dir, true, "nodes")
	}
	return safety.RemoveAllUnder(dir, s.Config.InstancesDir())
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

func (s Service) Load(problemID, ticketID string) (*model.InstanceState, error) {
	if err := validateIDs(problemID, ticketID); err != nil {
		return nil, err
	}
	dir, err := s.instanceDir(ticketID)
	if err != nil {
		return nil, err
	}
	statePath := filepath.Join(dir, "state.json")
	state, err := store.ReadState(statePath)
	if err == nil {
		changed := s.fillMissingStateFields(state)
		if state.ProblemID != problemID {
			return nil, fmt.Errorf("state problem_id %q does not match requested problem %q", state.ProblemID, problemID)
		}
		if state.TicketID != ticketID {
			return nil, fmt.Errorf("state ticket_id %q does not match requested ticket %q", state.TicketID, ticketID)
		}
		if err := s.validateStatePaths(state); err != nil {
			return nil, err
		}
		if changed {
			_ = s.persist(state)
		}
		return state, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	if s.Store == nil {
		return nil, err
	}
	state, dbErr := s.Store.GetInstanceByTicket(ticketID)
	if dbErr != nil {
		if store.IsNotFound(dbErr) {
			return nil, os.ErrNotExist
		}
		return nil, dbErr
	}
	if s.fillMissingStateFields(state) {
		if state.ProblemID != problemID {
			return nil, fmt.Errorf("state problem_id %q does not match requested problem %q", state.ProblemID, problemID)
		}
		if state.TicketID != ticketID {
			return nil, fmt.Errorf("state ticket_id %q does not match requested ticket %q", state.TicketID, ticketID)
		}
		if err := s.validateStatePaths(state); err != nil {
			return nil, err
		}
		_ = s.persist(state)
	} else {
		if state.ProblemID != problemID {
			return nil, fmt.Errorf("state problem_id %q does not match requested problem %q", state.ProblemID, problemID)
		}
		if state.TicketID != ticketID {
			return nil, fmt.Errorf("state ticket_id %q does not match requested ticket %q", state.TicketID, ticketID)
		}
		if err := s.validateStatePaths(state); err != nil {
			return nil, err
		}
	}
	return state, nil
}

func (s Service) LoadNode(problemID, ticketID, nodeName string) (*model.InstanceState, error) {
	if err := validateIDs(problemID, ticketID); err != nil {
		return nil, err
	}
	if err := safety.ValidateID("node_name", nodeName); err != nil {
		return nil, err
	}
	dir, err := s.nodeDir(ticketID, nodeName)
	if err != nil {
		return nil, err
	}
	state, err := store.ReadState(filepath.Join(dir, "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	changed := s.fillMissingNodeStateFields(state)
	if state.ProblemID != problemID {
		return nil, fmt.Errorf("state problem_id %q does not match requested problem %q", state.ProblemID, problemID)
	}
	if state.TicketID != ticketID {
		return nil, fmt.Errorf("state ticket_id %q does not match requested ticket %q", state.TicketID, ticketID)
	}
	if state.NodeName != nodeName {
		return nil, fmt.Errorf("state node_name %q does not match requested node %q", state.NodeName, nodeName)
	}
	if err := s.validateStatePaths(state); err != nil {
		return nil, err
	}
	if changed {
		_ = s.persist(state)
	}
	return state, nil
}

func (s Service) loadTopologyStates(p *model.Problem, ticketID string) ([]*model.InstanceState, error) {
	states := make([]*model.InstanceState, 0, len(p.Topology.Nodes))
	for _, node := range p.Topology.Nodes {
		state, err := s.LoadNode(p.ID, ticketID, node.Name)
		if err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, nil
}

func (s Service) List() ([]model.InstanceState, error) {
	if s.Store != nil {
		return s.Store.ListInstances()
	}
	return nil, nil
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

func (s Service) fillMissingStateFields(state *model.InstanceState) bool {
	changed := false
	if state.Generation == 0 {
		state.Generation = 1
		changed = true
	}
	if state.TicketID == "" {
		state.TicketID = state.InstanceID
		changed = true
	}
	if state.InstanceID == "" && state.TicketID != "" {
		state.InstanceID = InstanceID(state.TicketID, state.Generation)
		changed = true
	}
	if state.TapName == "" && state.InstanceID != "" {
		state.TapName = GenerateTapName(state.InstanceID)
		changed = true
	}
	dir, err := s.instanceDir(state.TicketID)
	if err == nil {
		if state.RootFSPath == "" {
			state.RootFSPath = filepath.Join(dir, "rootfs.ext4")
			changed = true
		}
		if state.SocketPath == "" {
			state.SocketPath = filepath.Join(dir, "firecracker.socket")
			changed = true
		}
		if state.ConfigPath == "" {
			state.ConfigPath = filepath.Join(dir, "firecracker.json")
			changed = true
		}
		if state.StdoutLog == "" {
			state.StdoutLog = filepath.Join(dir, "stdout.log")
			changed = true
		}
		if state.StderrLog == "" {
			state.StderrLog = filepath.Join(dir, "stderr.log")
			changed = true
		}
		if state.MetricsFIFO == "" {
			state.MetricsFIFO = filepath.Join(dir, "metrics.fifo")
			changed = true
		}
	}
	p, err := s.Problems.Load(state.ProblemID)
	if err != nil {
		return changed
	}
	if state.KernelPath == "" {
		state.KernelPath = p.Image.Kernel
		changed = true
	}
	if state.GuestIP == "" {
		state.GuestIP = p.Network.GuestIP
		changed = true
	}
	if state.HostIP == "" {
		state.HostIP = p.Network.HostIP
		changed = true
	}
	if state.Prefix == 0 {
		state.Prefix = p.Network.Prefix
		changed = true
	}
	if state.GuestMAC == "" {
		state.GuestMAC = GenerateGuestMACForIP(state.GuestIP, state.InstanceID)
		changed = true
	}
	if state.SSHUser == "" {
		state.SSHUser = p.Network.SSHUser
		changed = true
	}
	if state.SSHPort == 0 {
		state.SSHPort = p.Network.SSHPort
		changed = true
	}
	if state.SSHPassword == "" {
		state.SSHPassword = p.Network.SSHPassword
		changed = true
	}
	return changed
}

func (s Service) fillMissingNodeStateFields(state *model.InstanceState) bool {
	changed := false
	if state.Generation == 0 {
		state.Generation = 1
		changed = true
	}
	if state.NodeName != "" && state.InstanceID == "" {
		state.InstanceID = InstanceIDForNode(state.TicketID, state.NodeName, state.Generation)
		changed = true
	}
	if state.NodeName != "" {
		if dir, err := s.nodeDir(state.TicketID, state.NodeName); err == nil {
			if state.RootFSPath == "" {
				state.RootFSPath = filepath.Join(dir, "rootfs.ext4")
				changed = true
			}
			if state.SocketPath == "" {
				state.SocketPath = filepath.Join(dir, "firecracker.socket")
				changed = true
			}
			if state.ConfigPath == "" {
				state.ConfigPath = filepath.Join(dir, "firecracker.json")
				changed = true
			}
			if state.StdoutLog == "" {
				state.StdoutLog = filepath.Join(dir, "stdout.log")
				changed = true
			}
			if state.StderrLog == "" {
				state.StderrLog = filepath.Join(dir, "stderr.log")
				changed = true
			}
			if state.MetricsFIFO == "" {
				state.MetricsFIFO = filepath.Join(dir, "metrics.fifo")
				changed = true
			}
		}
	}
	p, err := s.Problems.Load(state.ProblemID)
	if err != nil || !p.IsMultiVM() {
		return changed
	}
	for _, node := range p.Topology.Nodes {
		if node.Name != state.NodeName {
			continue
		}
		if state.KernelPath == "" {
			state.KernelPath = node.Image.Kernel
			changed = true
		}
		if state.Namespace == "" {
			state.Namespace = GenerateNamespaceName(state.TicketID)
			changed = true
		}
		if len(state.NICs) == 0 {
			state.NICs = buildNICStates(p, node, state.TicketID, state.InstanceID)
			changed = true
		}
		primary := primaryNIC(state.NICs)
		ssh := sshInterface(node)
		if state.TapName == "" {
			state.TapName = primary.TapName
			changed = true
		}
		if state.BridgeName == "" {
			state.BridgeName = primary.BridgeName
			changed = true
		}
		if state.GuestIP == "" {
			state.GuestIP = primary.GuestIP
			changed = true
		}
		if state.HostIP == "" {
			state.HostIP = primary.HostIP
			changed = true
		}
		if state.Prefix == 0 {
			state.Prefix = primary.Prefix
			changed = true
		}
		if state.GuestMAC == "" {
			state.GuestMAC = primary.GuestMAC
			changed = true
		}
		if state.SSHUser == "" {
			state.SSHUser = ssh.SSHUser
			changed = true
		}
		if state.SSHPort == 0 {
			state.SSHPort = ssh.SSHPort
			changed = true
		}
		if state.SSHPassword == "" {
			state.SSHPassword = ssh.SSHPassword
			changed = true
		}
		break
	}
	return changed
}

func (s Service) applyRuntimeDerivedFields(p *model.Problem, state *model.InstanceState) {
	if p.Network.GuestMAC != "" {
		state.GuestMAC = p.Network.GuestMAC
		return
	}
	state.GuestMAC = GenerateGuestMACForIP(state.GuestIP, state.InstanceID)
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

func (s Service) applyPublishedPorts(p *model.Problem, states []*model.InstanceState) error {
	ports, err := s.resolvePublishedPorts(p, states)
	if err != nil {
		return err
	}
	if len(ports) == 0 {
		return nil
	}
	for i := range ports {
		ports[i].Status = model.PublishedPortReserved
	}
	if err := s.persistPublishedPorts(states, ports); err != nil {
		return err
	}
	namespace := ports[0].Namespace
	if err := s.createPortForwards(namespace, ports[0].TicketID, ports); err != nil {
		cleanupErr := s.deactivatePublishedPorts(ports[0].TicketID, namespace, ports, true)
		return withCleanupError(err, cleanupErr)
	}
	for i := range ports {
		ports[i].Status = model.PublishedPortActive
	}
	return s.persistPublishedPorts(states, ports)
}

func (s Service) resolvePublishedPorts(p *model.Problem, states []*model.InstanceState) ([]model.PublishedPortState, error) {
	if len(p.Publish.Ports) == 0 {
		return nil, nil
	}
	if len(states) == 0 || states[0] == nil {
		return nil, fmt.Errorf("published ports require at least one instance state")
	}
	ticketID := states[0].TicketID
	existingByName := map[string]model.PublishedPortState{}
	allocated := map[string]string{}
	if s.Store != nil {
		existing, err := s.Store.ListPublishedPortsByTicket(ticketID, false)
		if err != nil {
			return nil, err
		}
		for _, port := range existing {
			existingByName[port.Name] = port
		}
		all, err := s.Store.ListAllocatedPublishedPorts()
		if err != nil {
			return nil, err
		}
		for _, port := range all {
			allocated[publishedPortAllocationKey(port.BindAddr, port.Protocol, port.PublishedPort)] = port.ID
		}
	}

	now := now()
	ports := make([]model.PublishedPortState, 0, len(p.Publish.Ports))
	for _, spec := range p.Publish.Ports {
		bindAddr, err := bindAddrForProfile(spec.Bind)
		if err != nil {
			return nil, fmt.Errorf("publish port %s: %w", spec.Name, err)
		}
		existing := existingByName[spec.Name]
		portID := existing.ID
		if portID == "" {
			portID = publishedPortID(ticketID, spec.Name)
		}
		publishedPort, err := s.allocatePublishedPort(spec, bindAddr, portID, existing, allocated)
		if err != nil {
			return nil, fmt.Errorf("publish port %s: %w", spec.Name, err)
		}
		state, targetIP, hostIP, err := resolvePublishTarget(p, states, spec)
		if err != nil {
			return nil, fmt.Errorf("publish port %s: %w", spec.Name, err)
		}
		createdAt := existing.CreatedAt
		if createdAt == "" {
			createdAt = now
		}
		ports = append(ports, model.PublishedPortState{
			ID:            portID,
			TicketID:      ticketID,
			InstanceID:    state.InstanceID,
			NodeName:      state.NodeName,
			Name:          spec.Name,
			Protocol:      spec.Protocol,
			BindAddr:      bindAddr,
			PublishedPort: publishedPort,
			TargetIP:      targetIP,
			TargetPort:    spec.GuestPort,
			HostIP:        hostIP,
			Namespace:     state.Namespace,
			Status:        model.PublishedPortReserved,
			CreatedAt:     createdAt,
		})
		allocated[publishedPortAllocationKey(bindAddr, spec.Protocol, publishedPort)] = portID
	}
	return ports, nil
}

func (s Service) allocatePublishedPort(spec model.PublishPortConfig, bindAddr, portID string, existing model.PublishedPortState, allocated map[string]string) (int, error) {
	if existing.ID != "" {
		key := publishedPortAllocationKey(existing.BindAddr, existing.Protocol, existing.PublishedPort)
		if owner := allocated[key]; owner == existing.ID {
			delete(allocated, key)
		}
	}
	if fixed, ok, err := spec.PublishedPort.Port(); err != nil {
		return 0, err
	} else if ok {
		if fixed < publishedPortRangeStart || fixed > publishedPortRangeEnd {
			return 0, fmt.Errorf("published_port must be in %d-%d for MVP", publishedPortRangeStart, publishedPortRangeEnd)
		}
		key := publishedPortAllocationKey(bindAddr, spec.Protocol, fixed)
		if owner := allocated[key]; owner != "" && owner != portID {
			return 0, fmt.Errorf("%s/%d is already allocated", spec.Protocol, fixed)
		}
		return fixed, nil
	}
	if existing.ID != "" && existing.PublishedPort >= publishedPortRangeStart && existing.PublishedPort <= publishedPortRangeEnd {
		key := publishedPortAllocationKey(bindAddr, spec.Protocol, existing.PublishedPort)
		if owner := allocated[key]; owner == "" || owner == existing.ID {
			return existing.PublishedPort, nil
		}
	}
	for port := publishedPortRangeStart; port <= publishedPortRangeEnd; port++ {
		key := publishedPortAllocationKey(bindAddr, spec.Protocol, port)
		if allocated[key] == "" {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free published port in %d-%d", publishedPortRangeStart, publishedPortRangeEnd)
}

func (s Service) persistPublishedPorts(states []*model.InstanceState, ports []model.PublishedPortState) error {
	assignPublishedPorts(states, ports)
	for _, state := range states {
		if state == nil {
			continue
		}
		if err := s.persist(state); err != nil {
			return err
		}
	}
	if s.Store == nil {
		return nil
	}
	for _, port := range ports {
		if err := s.Store.UpsertPublishedPort(port); err != nil {
			return err
		}
	}
	return nil
}

func (s Service) deactivatePublishedPorts(ticketID, namespace string, statePorts []model.PublishedPortState, release bool) error {
	ports := uniquePublishedPorts(statePorts)
	if s.Store != nil {
		stored, err := s.Store.ListPublishedPortsByTicket(ticketID, false)
		if err != nil {
			return err
		}
		ports = uniquePublishedPorts(append(ports, stored...))
	}
	if len(ports) == 0 {
		if release {
			return s.updatePublishedPortStateFiles(ticketID, model.PublishedPortReleased, now())
		}
		return nil
	}
	if namespace == "" {
		namespace = ports[0].Namespace
	}
	if err := s.deletePortForwards(namespace, ticketID, ports); err != nil {
		return err
	}
	status := model.PublishedPortReserved
	releasedAt := ""
	if release {
		status = model.PublishedPortReleased
		releasedAt = now()
	}
	if s.Store != nil {
		var err error
		if release {
			err = s.Store.ReleasePublishedPortsByTicket(ticketID, releasedAt)
		} else {
			err = s.Store.SetPublishedPortsStatusByTicket(ticketID, status)
		}
		if err != nil {
			return err
		}
	}
	return s.updatePublishedPortStateFiles(ticketID, status, releasedAt)
}

func assignPublishedPorts(states []*model.InstanceState, ports []model.PublishedPortState) {
	for _, state := range states {
		if state == nil {
			continue
		}
		state.PublishedPorts = state.PublishedPorts[:0]
		for _, port := range ports {
			if port.InstanceID == state.InstanceID {
				state.PublishedPorts = append(state.PublishedPorts, port)
			}
		}
	}
}

func (s Service) updatePublishedPortStateFiles(ticketID string, status model.PublishedPortStatus, releasedAt string) error {
	dir, err := s.instanceDir(ticketID)
	if err != nil {
		return err
	}
	paths := []string{filepath.Join(dir, "state.json")}
	nodesDir := filepath.Join(dir, "nodes")
	entries, err := os.ReadDir(nodesDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		paths = append(paths, filepath.Join(nodesDir, entry.Name(), "state.json"))
	}
	for _, path := range paths {
		state, err := store.ReadState(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if state.TicketID != ticketID {
			return fmt.Errorf("state ticket_id %q does not match requested ticket %q", state.TicketID, ticketID)
		}
		if len(state.PublishedPorts) == 0 {
			continue
		}
		state.PublishedPorts = markPublishedPorts(state.PublishedPorts, status, releasedAt)
		if err := store.WriteState(path, state); err != nil {
			return err
		}
	}
	return nil
}

func resolvePublishTarget(p *model.Problem, states []*model.InstanceState, spec model.PublishPortConfig) (*model.InstanceState, string, string, error) {
	if !p.IsMultiVM() {
		if len(states) != 1 || states[0] == nil {
			return nil, "", "", fmt.Errorf("single VM publish requires exactly one instance")
		}
		return states[0], states[0].GuestIP, states[0].HostIP, nil
	}
	state := findStateForNode(states, spec.Node)
	if state == nil {
		return nil, "", "", fmt.Errorf("target node %q is not started", spec.Node)
	}
	nic, ok := findNIC(state.NICs, spec.Interface)
	if !ok {
		return nil, "", "", fmt.Errorf("target interface %q is not present on node %s", spec.Interface, spec.Node)
	}
	return state, nic.GuestIP, nic.HostIP, nil
}

func findStateForNode(states []*model.InstanceState, nodeName string) *model.InstanceState {
	for _, state := range states {
		if state != nil && state.NodeName == nodeName {
			return state
		}
	}
	return nil
}

func findNIC(nics []model.InstanceNICState, name string) (model.InstanceNICState, bool) {
	for _, nic := range nics {
		if nic.Name == name {
			return nic, true
		}
	}
	return model.InstanceNICState{}, false
}

func bindAddrForProfile(bind string) (string, error) {
	switch bind {
	case "", "localhost", "127.0.0.1":
		return defaultPublishBindAddr, nil
	default:
		return "", fmt.Errorf("bind=%s is not supported in MVP; use bind=localhost", bind)
	}
}

func publishedPortID(ticketID, name string) string {
	sum := sha1.Sum([]byte(ticketID + "-publish-" + name))
	return "pub" + hex.EncodeToString(sum[:])[:12]
}

func publishedPortAllocationKey(bindAddr, protocol string, port int) string {
	return fmt.Sprintf("%s/%s/%d", bindAddr, protocol, port)
}

func uniquePublishedPorts(ports []model.PublishedPortState) []model.PublishedPortState {
	out := make([]model.PublishedPortState, 0, len(ports))
	seen := map[string]bool{}
	for _, port := range ports {
		if port.ID == "" {
			continue
		}
		if seen[port.ID] {
			continue
		}
		seen[port.ID] = true
		out = append(out, port)
	}
	return out
}

func markPublishedPorts(ports []model.PublishedPortState, status model.PublishedPortStatus, releasedAt string) []model.PublishedPortState {
	if len(ports) == 0 {
		return nil
	}
	out := append([]model.PublishedPortState(nil), ports...)
	for i := range out {
		out[i].Status = status
		out[i].ReleasedAt = releasedAt
	}
	return out
}

func (s Service) persist(state *model.InstanceState) error {
	if err := s.validateStatePaths(state); err != nil {
		return err
	}
	dir, err := s.stateDir(state)
	if err != nil {
		return err
	}
	if err := store.WriteState(filepath.Join(dir, "state.json"), state); err != nil {
		return err
	}
	if s.Store != nil {
		return s.Store.UpsertInstance(state)
	}
	return nil
}

func (s Service) ensureRootFS(p *model.Problem, state *model.InstanceState) error {
	if state.RootFSPath == "" {
		return fmt.Errorf("rootfs path is empty")
	}
	if st, err := os.Stat(state.RootFSPath); err == nil {
		if !st.Mode().IsRegular() {
			return fmt.Errorf("rootfs path is not a regular file: %s", state.RootFSPath)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(state.RootFSPath), 0755); err != nil {
		return err
	}
	if err := fsutil.CopyRootFS(p.Image.RootFSTemplate, state.RootFSPath); err != nil {
		return err
	}
	if err := s.configureRootFS(state); err != nil {
		_ = safety.RemoveAllUnder(state.RootFSPath, s.Config.InstancesDir())
		return err
	}
	return nil
}

func (s Service) configureRootFS(state *model.InstanceState) error {
	if err := fsutil.ConfigureRootSSHPassword(state.RootFSPath, state.SSHPassword); err != nil {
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
		return fsutil.ConfigureStaticNetworks(state.RootFSPath, configs)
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

func (s Service) removeInstanceFiles(state *model.InstanceState, keepLogs bool) error {
	dir := filepath.Dir(state.RootFSPath)
	if keepLogs {
		for _, path := range []string{
			state.RootFSPath,
			state.SocketPath,
			state.ConfigPath,
			state.MetricsFIFO,
			filepath.Join(dir, "state.json"),
		} {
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
	for _, path := range []string{
		state.RootFSPath,
		state.ConfigPath,
		state.MetricsFIFO,
	} {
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

func (s Service) instanceDir(ticketID string) (string, error) {
	return safety.SafeJoin(s.Config.InstancesDir(), ticketID)
}

func (s Service) nodeDir(ticketID, nodeName string) (string, error) {
	if err := safety.ValidateID("node_name", nodeName); err != nil {
		return "", err
	}
	return safety.SafeJoin(s.Config.InstancesDir(), ticketID, "nodes", nodeName)
}

func (s Service) stateDir(state *model.InstanceState) (string, error) {
	if state.NodeName != "" {
		return s.nodeDir(state.TicketID, state.NodeName)
	}
	return s.instanceDir(state.TicketID)
}

func (s Service) validateStatePaths(state *model.InstanceState) error {
	if state == nil {
		return fmt.Errorf("instance state is nil")
	}
	if err := validateIDs(state.ProblemID, state.TicketID); err != nil {
		return err
	}
	if err := safety.ValidateID("instance_id", state.InstanceID); err != nil {
		return err
	}
	expectedInstanceID := InstanceID(state.TicketID, state.Generation)
	if state.Namespace != "" && state.Namespace != GenerateNamespaceName(state.TicketID) {
		return fmt.Errorf("namespace %q must match generated namespace %q", state.Namespace, GenerateNamespaceName(state.TicketID))
	}
	if state.NodeName != "" {
		if err := safety.ValidateID("node_name", state.NodeName); err != nil {
			return err
		}
		expectedInstanceID = InstanceIDForNode(state.TicketID, state.NodeName, state.Generation)
		if state.BridgeName == "" {
			return fmt.Errorf("bridge_name is required for topology node instances")
		}
	}
	if state.InstanceID != expectedInstanceID {
		return fmt.Errorf("instance_id %q must match ticket generation id %q", state.InstanceID, expectedInstanceID)
	}
	if state.NodeName != "" && len(state.NICs) > 0 {
		primary := primaryNIC(state.NICs)
		if state.TapName != primary.TapName {
			return fmt.Errorf("tap_name %q must match primary nic tap name %q", state.TapName, primary.TapName)
		}
		if state.BridgeName != primary.BridgeName {
			return fmt.Errorf("bridge_name %q must match primary nic bridge name %q", state.BridgeName, primary.BridgeName)
		}
		for _, nic := range state.NICs {
			if !validStateInterfaceName(nic.Name) {
				return fmt.Errorf("nic name %q is invalid", nic.Name)
			}
			if expected := GenerateTapName(state.InstanceID + "-" + nic.Name); nic.TapName != expected {
				return fmt.Errorf("nic %s tap_name %q must match generated tap name %q", nic.Name, nic.TapName, expected)
			}
			if err := safety.EnsureUnder(state.ConfigPath, s.Config.InstancesDir()); err != nil {
				return err
			}
		}
	} else if expected := GenerateTapName(state.InstanceID); state.TapName != expected {
		return fmt.Errorf("tap_name %q must match generated tap name %q", state.TapName, expected)
	}
	if guestIP, err := netip.ParseAddr(state.GuestIP); err != nil || !guestIP.Is4() {
		return fmt.Errorf("guest_ip %q must be a valid IPv4 address", state.GuestIP)
	}
	if hostIP, err := netip.ParseAddr(state.HostIP); err != nil || !hostIP.Is4() {
		return fmt.Errorf("host_ip %q must be a valid IPv4 address", state.HostIP)
	}
	if state.Prefix < 1 || state.Prefix > 32 {
		return fmt.Errorf("prefix must be between 1 and 32")
	}
	dir, err := s.stateDir(state)
	if err != nil {
		return err
	}
	expected := map[string]string{
		"rootfs_path":  filepath.Join(dir, "rootfs.ext4"),
		"socket_path":  filepath.Join(dir, "firecracker.socket"),
		"config_path":  filepath.Join(dir, "firecracker.json"),
		"stdout_log":   filepath.Join(dir, "stdout.log"),
		"stderr_log":   filepath.Join(dir, "stderr.log"),
		"metrics_fifo": filepath.Join(dir, "metrics.fifo"),
	}
	actual := map[string]string{
		"rootfs_path":  state.RootFSPath,
		"socket_path":  state.SocketPath,
		"config_path":  state.ConfigPath,
		"stdout_log":   state.StdoutLog,
		"stderr_log":   state.StderrLog,
		"metrics_fifo": state.MetricsFIFO,
	}
	for name, want := range expected {
		got := actual[name]
		if got == "" {
			return fmt.Errorf("%s is empty", name)
		}
		if filepath.Clean(got) != filepath.Clean(want) {
			return fmt.Errorf("%s %q must match instance layout path %q", name, got, want)
		}
		if err := safety.EnsureUnder(got, s.Config.InstancesDir()); err != nil {
			return err
		}
	}
	return nil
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

func validateIDs(problemID, ticketID string) error {
	if err := safety.ValidateID("problem_id", problemID); err != nil {
		return err
	}
	return safety.ValidateID("ticket_id", ticketID)
}

func InstanceID(ticketID string, generation int) string {
	if generation <= 0 {
		generation = 1
	}
	return fmt.Sprintf("%s-g%d", ticketID, generation)
}

func InstanceIDForNode(ticketID, nodeName string, generation int) string {
	if generation <= 0 {
		generation = 1
	}
	return fmt.Sprintf("%s-%s-g%d", ticketID, nodeName, generation)
}

func GenerateBridgeName(ticketID string) string {
	sum := sha1.Sum([]byte(ticketID))
	return "br" + hex.EncodeToString(sum[:])[:10]
}

func GenerateBridgeNameForNetwork(ticketID, networkName string) string {
	sum := sha1.Sum([]byte(ticketID + "-" + networkName))
	return "br" + hex.EncodeToString(sum[:])[:10]
}

func GenerateNamespaceName(ticketID string) string {
	sum := sha1.Sum([]byte(ticketID))
	return "hn" + hex.EncodeToString(sum[:])[:10]
}

func GenerateTapName(instanceID string) string {
	sum := sha1.Sum([]byte(instanceID))
	return "tap" + hex.EncodeToString(sum[:])[:10]
}

func GenerateGuestMAC(instanceID string) string {
	sum := sha1.Sum([]byte(instanceID))
	return fmt.Sprintf("AA:FC:%02X:%02X:%02X:%02X", sum[0], sum[1], sum[2], sum[3])
}

func GenerateGuestMACForIP(guestIP, instanceID string) string {
	addr, err := netip.ParseAddr(guestIP)
	if err != nil || !addr.Is4() {
		return GenerateGuestMAC(instanceID)
	}
	octets := addr.As4()
	return fmt.Sprintf("06:00:%02X:%02X:%02X:%02X", octets[0], octets[1], octets[2], octets[3])
}

func writeFirecrackerConfig(p *model.Problem, state *model.InstanceState) error {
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
	cfg := firecracker.ConfigFile{
		BootSource: firecracker.BootSource{
			KernelImagePath: state.KernelPath,
			BootArgs:        p.Runtime.KernelArgs,
		},
		Drives: []firecracker.Drive{{
			DriveID:      "rootfs",
			PathOnHost:   state.RootFSPath,
			IsRootDevice: true,
			IsReadOnly:   false,
		}},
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

func problemRuntimeVCPU(p *model.Problem) int {
	if p.Runtime.VCPU == 0 {
		return 1
	}
	return p.Runtime.VCPU
}

type multiCleanupTarget struct {
	state        *model.InstanceState
	removeRootFS bool
}

func (s Service) cleanupMultiStartFailure(targets []multiCleanupTarget, ticketID, namespace string, bridgeNames []string) error {
	var firstErr error
	rememberError(&firstErr, s.deactivatePublishedPorts(ticketID, namespace, nil, true))
	seen := map[string]bool{}
	for i := len(targets) - 1; i >= 0; i-- {
		target := targets[i]
		if target.state == nil || seen[target.state.InstanceID] {
			continue
		}
		seen[target.state.InstanceID] = true
		rememberError(&firstErr, s.Runtime.Stop(context.Background(), target.state))
		target.state.PID = 0
		if target.state.Status != model.StatusNetworkFailed {
			target.state.Status = model.StatusError
		}
		rememberError(&firstErr, s.persist(target.state))
		rememberError(&firstErr, s.cleanupStartFailure(target.state, target.removeRootFS))
	}
	rememberError(&firstErr, s.deleteNAT(namespace, ticketID))
	for _, bridgeName := range bridgeNames {
		rememberError(&firstErr, s.deleteBridgeInNamespace(namespace, bridgeName))
	}
	rememberError(&firstErr, s.deleteNamespace(namespace))
	return firstErr
}

func problemForNode(p *model.Problem, node model.TopologyNodeConfig) *model.Problem {
	nodeProblem := *p
	nodeProblem.Image = node.Image
	nodeProblem.Runtime = node.Runtime
	iface := sshInterface(node)
	network := topologyNetworkByName(p, iface.Network)
	prefix, _ := prefixBits(network.CIDR)
	nodeProblem.Network = model.NetworkConfig{
		Mode:        "bridge",
		GuestIP:     iface.GuestIP,
		HostIP:      network.HostIP,
		Prefix:      prefix,
		SSHUser:     iface.SSHUser,
		SSHPort:     iface.SSHPort,
		SSHPassword: iface.SSHPassword,
		GuestMAC:    iface.GuestMAC,
	}
	nodeProblem.Topology = model.TopologyConfig{}
	return &nodeProblem
}

func primaryInstance(states []model.InstanceState) model.InstanceState {
	for _, state := range states {
		if state.NodeName == "server" {
			return state
		}
	}
	if len(states) == 0 {
		return model.InstanceState{}
	}
	return states[0]
}

func buildNICStates(p *model.Problem, node model.TopologyNodeConfig, ticketID, instanceID string) []model.InstanceNICState {
	nics := make([]model.InstanceNICState, 0, len(node.Interfaces))
	for _, iface := range node.Interfaces {
		networkCfg := topologyNetworkByName(p, iface.Network)
		prefix, _ := prefixBits(networkCfg.CIDR)
		bridgeName := networkCfg.BridgeName
		if bridgeName == "" {
			bridgeName = GenerateBridgeNameForNetwork(ticketID, networkCfg.Name)
		}
		guestMAC := iface.GuestMAC
		if guestMAC == "" {
			guestMAC = GenerateGuestMACForIP(iface.GuestIP, instanceID+"-"+iface.Name)
		}
		nics = append(nics, model.InstanceNICState{
			Name:       iface.Name,
			Network:    iface.Network,
			BridgeName: bridgeName,
			TapName:    GenerateTapName(instanceID + "-" + iface.Name),
			GuestMAC:   guestMAC,
			GuestIP:    iface.GuestIP,
			HostIP:     networkCfg.HostIP,
			CIDR:       networkCfg.CIDR,
			Prefix:     prefix,
			Gateway:    iface.Gateway,
			Management: iface.Management,
		})
	}
	return nics
}

func primaryNIC(nics []model.InstanceNICState) model.InstanceNICState {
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

func sshInterface(node model.TopologyNodeConfig) model.TopologyInterfaceConfig {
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

func topologyNetworkByName(p *model.Problem, name string) model.TopologyNetworkConfig {
	for _, network := range p.Topology.Networks {
		if network.Name == name {
			return network
		}
	}
	return model.TopologyNetworkConfig{}
}

func topologyBridgeNames(p *model.Problem, ticketID string) []string {
	var out []string
	for _, network := range p.Topology.Networks {
		if network.BridgeName != "" {
			out = append(out, network.BridgeName)
		} else {
			out = append(out, GenerateBridgeNameForNetwork(ticketID, network.Name))
		}
	}
	return out
}

func topologyNATCIDRs(p *model.Problem) []string {
	var out []string
	for _, network := range p.Topology.Networks {
		if network.NAT {
			out = append(out, network.CIDR)
		}
	}
	return out
}

func stateCIDR(hostIP string, prefix int) string {
	addr, err := netip.ParseAddr(hostIP)
	if err != nil {
		return ""
	}
	return netip.PrefixFrom(addr, prefix).Masked().String()
}

func stateTapNames(state *model.InstanceState) []string {
	if len(state.NICs) == 0 {
		return []string{state.TapName}
	}
	out := make([]string, 0, len(state.NICs))
	for _, nic := range state.NICs {
		out = append(out, nic.TapName)
	}
	return out
}

func prefixBits(cidr string) (int, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return 0, err
	}
	return prefix.Bits(), nil
}

func validStateInterfaceName(name string) bool {
	if len(name) == 0 || len(name) > 15 || !strings.HasPrefix(name, "eth") {
		return false
	}
	suffix := strings.TrimPrefix(name, "eth")
	if suffix == "" {
		return false
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func now() string {
	return time.Now().Format(time.RFC3339)
}
