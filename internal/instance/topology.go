package instance

import (
	"context"
	"net/netip"
	"strings"

	"github.com/hitto/hitsc/internal/model"
)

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
