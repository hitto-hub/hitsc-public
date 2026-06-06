package instance

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"

	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/safety"
	"github.com/hitto/hitsc/internal/store"
)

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

func (s Service) persistInstanceRecord(state *model.InstanceState) error {
	if err := s.validateStatePaths(state); err != nil {
		return err
	}
	// Destroy removes state.json as part of instance cleanup. Final cleanup
	// status must therefore be written to SQLite only, otherwise persist()
	// would recreate the instance directory and state.json.
	if s.Store != nil {
		return s.Store.UpsertInstance(state)
	}
	return nil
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
