package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const MaxProblemYAMLBytes int64 = 1 << 20

type Problem struct {
	ID          string `yaml:"id" json:"id"`
	Title       string `yaml:"title" json:"title"`
	Description string `yaml:"description" json:"description"`
	Difficulty  string `yaml:"difficulty" json:"difficulty"`
	Version     string `yaml:"version" json:"version"`

	Image    ImageConfig    `yaml:"image" json:"image"`
	Runtime  RuntimeConfig  `yaml:"runtime" json:"runtime"`
	Network  NetworkConfig  `yaml:"network" json:"network"`
	Topology TopologyConfig `yaml:"topology" json:"topology,omitempty"`
	Publish  PublishConfig  `yaml:"publish" json:"publish,omitempty"`
	Build    *BuildConfig   `yaml:"build" json:"build,omitempty"`
	Scoring  ScoringConfig  `yaml:"scoring" json:"scoring"`
	Reset    ResetConfig    `yaml:"reset" json:"reset"`
	Security SecurityConfig `yaml:"security" json:"security"`

	ProblemDir string `yaml:"-" json:"problem_dir"`
}

type ImageConfig struct {
	Kernel         string `yaml:"kernel" json:"kernel"`
	RootFSTemplate string `yaml:"rootfs_template" json:"rootfs_template"`
}

type RuntimeConfig struct {
	VCPU       int    `yaml:"vcpu" json:"vcpu"`
	MemoryMiB  int    `yaml:"memory_mib" json:"memory_mib"`
	KernelArgs string `yaml:"kernel_args" json:"kernel_args"`
}

type NetworkConfig struct {
	Mode        string `yaml:"mode" json:"mode"`
	BaseCIDR    string `yaml:"base_cidr" json:"base_cidr"`
	GuestIP     string `yaml:"guest_ip" json:"guest_ip"`
	HostIP      string `yaml:"host_ip" json:"host_ip"`
	Prefix      int    `yaml:"prefix" json:"prefix"`
	SSHUser     string `yaml:"ssh_user" json:"ssh_user"`
	SSHPort     int    `yaml:"ssh_port" json:"ssh_port"`
	SSHPassword string `yaml:"ssh_password" json:"ssh_password,omitempty"`
	GuestMAC    string `yaml:"guest_mac" json:"guest_mac"`
	NAT         bool   `yaml:"nat" json:"nat,omitempty"`
}

type TopologyConfig struct {
	Networks []TopologyNetworkConfig `yaml:"networks" json:"networks,omitempty"`
	Nodes    []TopologyNodeConfig    `yaml:"nodes" json:"nodes,omitempty"`
}

type TopologyNetworkConfig struct {
	Name       string `yaml:"name" json:"name"`
	Mode       string `yaml:"mode" json:"mode"`
	BridgeName string `yaml:"bridge_name" json:"bridge_name,omitempty"`
	CIDR       string `yaml:"cidr" json:"cidr"`
	HostIP     string `yaml:"host_ip" json:"host_ip"`
	Purpose    string `yaml:"purpose" json:"purpose,omitempty"`
	NAT        bool   `yaml:"nat" json:"nat,omitempty"`
}

type TopologyNodeConfig struct {
	Name       string                    `yaml:"name" json:"name"`
	Role       string                    `yaml:"role" json:"role,omitempty"`
	Image      ImageConfig               `yaml:"image" json:"image,omitempty"`
	Runtime    RuntimeConfig             `yaml:"runtime" json:"runtime,omitempty"`
	Interfaces []TopologyInterfaceConfig `yaml:"interfaces" json:"interfaces"`
}

type TopologyInterfaceConfig struct {
	Name        string `yaml:"name" json:"name"`
	Network     string `yaml:"network" json:"network"`
	GuestIP     string `yaml:"guest_ip" json:"guest_ip"`
	GuestMAC    string `yaml:"guest_mac" json:"guest_mac,omitempty"`
	Gateway     string `yaml:"gateway" json:"gateway,omitempty"`
	Management  bool   `yaml:"management" json:"management,omitempty"`
	SSHUser     string `yaml:"ssh_user" json:"ssh_user,omitempty"`
	SSHPort     int    `yaml:"ssh_port" json:"ssh_port,omitempty"`
	SSHPassword string `yaml:"ssh_password" json:"ssh_password,omitempty"`
}

type PublishConfig struct {
	Ports []PublishPortConfig `yaml:"ports" json:"ports,omitempty"`
}

type PublishPortConfig struct {
	Name          string             `yaml:"name" json:"name"`
	Node          string             `yaml:"node" json:"node,omitempty"`
	Interface     string             `yaml:"interface" json:"interface,omitempty"`
	Protocol      string             `yaml:"protocol" json:"protocol"`
	GuestPort     int                `yaml:"guest_port" json:"guest_port"`
	PublishedPort PublishedPortValue `yaml:"published_port" json:"published_port,omitempty"`
	Bind          string             `yaml:"bind" json:"bind"`
}

const (
	BuildBackendShell          = "shell"
	BuildBackendAnsibleRootFS  = "ansible-rootfs"
	DefaultBuildTimeoutSeconds = 1800
)

type BuildConfig struct {
	Backend        string                     `yaml:"backend" json:"backend,omitempty"`
	BaseRootFS     string                     `yaml:"base_rootfs" json:"base_rootfs,omitempty"`
	Playbook       string                     `yaml:"playbook" json:"playbook,omitempty"`
	TimeoutSeconds int                        `yaml:"timeout_seconds" json:"timeout_seconds,omitempty"`
	RootFSBackend  string                     `yaml:"rootfs_backend" json:"rootfs_backend,omitempty"`
	Nodes          map[string]BuildNodeConfig `yaml:"nodes" json:"nodes,omitempty"`
}

type BuildNodeConfig struct {
	BaseRootFS     string `yaml:"base_rootfs" json:"base_rootfs,omitempty"`
	Playbook       string `yaml:"playbook" json:"playbook,omitempty"`
	TimeoutSeconds int    `yaml:"timeout_seconds" json:"timeout_seconds,omitempty"`
	RootFSBackend  string `yaml:"rootfs_backend" json:"rootfs_backend,omitempty"`
}

type PublishedPortValue struct {
	Raw string
}

const (
	DefaultPublishedPortRangeStart = 22000
	DefaultPublishedPortRangeEnd   = 22999
)

const (
	DefaultTopologyNetworkName    = "mgmt"
	DefaultTopologyNetworkPurpose = "management"
	DefaultTopologyNodeName       = "default"
	DefaultTopologyNodeRole       = "server"
	DefaultTopologyInterfaceName  = "eth0"
	DefaultTopologyNetworkMode    = "bridge"
)

type ScoringConfig struct {
	Type           string `yaml:"type" json:"type"`
	Command        string `yaml:"command" json:"command"`
	TimeoutSeconds int    `yaml:"timeout_seconds" json:"timeout_seconds"`
}

type ResetConfig struct {
	Strategy string `yaml:"strategy" json:"strategy"`
}

type SecurityConfig struct {
	UseJailer bool `yaml:"use_jailer" json:"use_jailer"`
	UseNetNS  bool `yaml:"use_netns" json:"use_netns"`
}

func (p *PublishedPortValue) UnmarshalYAML(value *yaml.Node) error {
	p.Raw = strings.TrimSpace(value.Value)
	return nil
}

func (p PublishedPortValue) MarshalJSON() ([]byte, error) {
	if p.Raw == "" {
		return []byte(`"auto"`), nil
	}
	if port, ok, err := p.Port(); err == nil && ok {
		return json.Marshal(port)
	}
	return json.Marshal(p.Raw)
}

func (p PublishedPortValue) IsZero() bool {
	return p.Raw == ""
}

func (p PublishedPortValue) IsAuto() bool {
	return p.Raw == "" || strings.EqualFold(p.Raw, "auto")
}

func (p PublishedPortValue) Port() (int, bool, error) {
	if p.IsAuto() {
		return 0, false, nil
	}
	port, err := strconv.Atoi(p.Raw)
	if err != nil {
		return 0, false, fmt.Errorf("published_port must be auto or a TCP port number")
	}
	if port < 1 || port > 65535 {
		return 0, false, fmt.Errorf("published_port must be between 1 and 65535")
	}
	return port, true, nil
}

func LoadProblem(path string) (*Problem, error) {
	b, err := readRegularFileLimited(path, MaxProblemYAMLBytes)
	if err != nil {
		return nil, err
	}
	var p Problem
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return nil, err
	}
	p.ApplyDefaults()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

func readRegularFileLimited(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%s is too large: %d bytes > %d bytes", path, info.Size(), maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%s is too large: exceeds %d bytes", path, maxBytes)
	}
	return b, nil
}

func (p *Problem) ApplyDefaults() {
	if p.Runtime.VCPU == 0 {
		p.Runtime.VCPU = 1
	}
	if p.Runtime.MemoryMiB == 0 {
		p.Runtime.MemoryMiB = 256
	}
	if p.Runtime.KernelArgs == "" {
		// TODO(hitsc): Revisit default kernel args for the current Firecracker CI
		// kernel. `pci=off` from old quickstart examples is intentionally not used.
		// Consider adding `root=/dev/vda rw` once Ubuntu 24.04 rootfs becomes standard.
		p.Runtime.KernelArgs = "console=ttyS0 reboot=k panic=1"
	}
	if p.Network.Mode == "" {
		p.Network.Mode = "tap"
	}
	if p.Network.Prefix == 0 {
		p.Network.Prefix = 30
	}
	if p.Network.SSHUser == "" {
		p.Network.SSHUser = "root"
	}
	if p.Network.SSHPort == 0 {
		p.Network.SSHPort = 22
	}
	if p.Scoring.Type == "" {
		p.Scoring.Type = "command"
	}
	if p.Scoring.TimeoutSeconds == 0 {
		p.Scoring.TimeoutSeconds = 10
	}
	if p.Reset.Strategy == "" {
		p.Reset.Strategy = "rootfs_copy"
	}
	if len(p.Topology.Nodes) > 0 {
		for i := range p.Topology.Networks {
			n := &p.Topology.Networks[i]
			if n.Mode == "" {
				n.Mode = "bridge"
			}
		}
		for i := range p.Topology.Nodes {
			n := &p.Topology.Nodes[i]
			if n.Image.Kernel == "" {
				n.Image.Kernel = p.Image.Kernel
			}
			if n.Image.RootFSTemplate == "" {
				n.Image.RootFSTemplate = p.Image.RootFSTemplate
			}
			if n.Runtime.VCPU == 0 {
				n.Runtime.VCPU = p.Runtime.VCPU
			}
			if n.Runtime.MemoryMiB == 0 {
				n.Runtime.MemoryMiB = p.Runtime.MemoryMiB
			}
			if n.Runtime.KernelArgs == "" {
				n.Runtime.KernelArgs = p.Runtime.KernelArgs
			}
			for j := range n.Interfaces {
				iface := &n.Interfaces[j]
				if iface.SSHUser == "" {
					iface.SSHUser = p.Network.SSHUser
					if iface.SSHUser == "" {
						iface.SSHUser = "root"
					}
				}
				if iface.SSHPort == 0 {
					iface.SSHPort = p.Network.SSHPort
					if iface.SSHPort == 0 {
						iface.SSHPort = 22
					}
				}
				if iface.SSHPassword == "" {
					iface.SSHPassword = p.Network.SSHPassword
				}
			}
		}
	}
	for i := range p.Publish.Ports {
		port := &p.Publish.Ports[i]
		if port.Protocol == "" {
			port.Protocol = "tcp"
		}
		if port.Bind == "" {
			port.Bind = "localhost"
		}
		if port.PublishedPort.Raw == "" {
			port.PublishedPort.Raw = "auto"
		}
	}
	p.applyBuildDefaults()
}

func (p Problem) Validate() error {
	if p.ID == "" {
		return fmt.Errorf("problem id is required")
	}
	if p.Title == "" {
		return fmt.Errorf("problem title is required")
	}
	if len(p.Topology.Nodes) == 0 && p.Image.Kernel == "" {
		return fmt.Errorf("image.kernel is required")
	}
	if len(p.Topology.Nodes) == 0 && p.Image.RootFSTemplate == "" {
		return fmt.Errorf("image.rootfs_template is required")
	}
	if p.Runtime.VCPU < 1 {
		return fmt.Errorf("runtime.vcpu must be >= 1")
	}
	if p.Runtime.MemoryMiB < 128 {
		return fmt.Errorf("runtime.memory_mib must be >= 128")
	}
	if len(p.Topology.Nodes) == 0 {
		if p.Network.Mode != "tap" {
			return fmt.Errorf("only network.mode=tap is supported in MVP")
		}
		if p.Network.GuestIP == "" || p.Network.HostIP == "" {
			return fmt.Errorf("network.guest_ip and network.host_ip are required")
		}
		guestIP, err := netip.ParseAddr(p.Network.GuestIP)
		if err != nil || !guestIP.Is4() {
			return fmt.Errorf("network.guest_ip must be a valid IPv4 address")
		}
		hostIP, err := netip.ParseAddr(p.Network.HostIP)
		if err != nil || !hostIP.Is4() {
			return fmt.Errorf("network.host_ip must be a valid IPv4 address")
		}
		if p.Network.Prefix < 1 || p.Network.Prefix > 32 {
			return fmt.Errorf("network.prefix must be between 1 and 32")
		}
		if p.Network.SSHPort < 1 || p.Network.SSHPort > 65535 {
			return fmt.Errorf("network.ssh_port must be between 1 and 65535")
		}
		if strings.ContainsAny(p.Network.SSHPassword, "\r\n") {
			return fmt.Errorf("network.ssh_password must not contain newlines")
		}
	}
	if p.Scoring.Type != "command" {
		return fmt.Errorf("only scoring.type=command is supported in MVP")
	}
	if p.Scoring.Command == "" {
		return fmt.Errorf("scoring.command is required")
	}
	if len(p.Topology.Nodes) > 0 {
		if err := p.validateTopology(); err != nil {
			return err
		}
	}
	if err := p.validateBuild(); err != nil {
		return err
	}
	if err := p.validatePublish(); err != nil {
		return err
	}
	return nil
}

func (p *Problem) applyBuildDefaults() {
	if p.Build == nil {
		return
	}
	if p.Build.Backend == "" {
		if p.Build.BaseRootFS != "" || p.Build.Playbook != "" || len(p.Build.Nodes) > 0 {
			p.Build.Backend = BuildBackendAnsibleRootFS
		} else {
			p.Build.Backend = BuildBackendShell
		}
	}
	if p.Build.TimeoutSeconds == 0 {
		p.Build.TimeoutSeconds = DefaultBuildTimeoutSeconds
	}
	for nodeName, node := range p.Build.Nodes {
		if node.BaseRootFS == "" {
			node.BaseRootFS = p.Build.BaseRootFS
		}
		if node.Playbook == "" {
			node.Playbook = p.Build.Playbook
		}
		if node.TimeoutSeconds == 0 {
			node.TimeoutSeconds = p.Build.TimeoutSeconds
		}
		if node.RootFSBackend == "" {
			node.RootFSBackend = p.Build.RootFSBackend
		}
		p.Build.Nodes[nodeName] = node
	}
}

func (p Problem) BuildBackend() string {
	if p.Build == nil || p.Build.Backend == "" {
		return BuildBackendShell
	}
	return p.Build.Backend
}

func (p Problem) EffectiveBuildNode(nodeName string) BuildNodeConfig {
	if p.Build == nil {
		return BuildNodeConfig{}
	}
	cfg := BuildNodeConfig{
		BaseRootFS:     p.Build.BaseRootFS,
		Playbook:       p.Build.Playbook,
		TimeoutSeconds: p.Build.TimeoutSeconds,
		RootFSBackend:  p.Build.RootFSBackend,
	}
	if node, ok := p.Build.Nodes[nodeName]; ok {
		if node.BaseRootFS != "" {
			cfg.BaseRootFS = node.BaseRootFS
		}
		if node.Playbook != "" {
			cfg.Playbook = node.Playbook
		}
		if node.TimeoutSeconds != 0 {
			cfg.TimeoutSeconds = node.TimeoutSeconds
		}
		if node.RootFSBackend != "" {
			cfg.RootFSBackend = node.RootFSBackend
		}
	}
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = DefaultBuildTimeoutSeconds
	}
	return cfg
}

func (p Problem) IsMultiVM() bool {
	return len(p.Topology.Nodes) > 0
}

// EffectiveTopology returns a canonical topology view of the problem.
//
// Topology problems already use the canonical representation. Single-VM
// problems keep their compact top-level image/runtime/network YAML, but are
// represented here as one management network, one node, and one eth0
// interface. Runtime lifecycle code may still keep separate single-VM and
// topology paths while callers that only need a logical network/node view can
// use this method.
func (p Problem) EffectiveTopology() TopologyConfig {
	if p.IsMultiVM() {
		return p.Topology
	}

	cidr := ""
	if hostIP, err := netip.ParseAddr(p.Network.HostIP); err == nil && hostIP.Is4() && p.Network.Prefix >= 1 && p.Network.Prefix <= 32 {
		cidr = netip.PrefixFrom(hostIP, p.Network.Prefix).Masked().String()
	}

	return TopologyConfig{
		Networks: []TopologyNetworkConfig{
			{
				Name:    DefaultTopologyNetworkName,
				Mode:    DefaultTopologyNetworkMode,
				CIDR:    cidr,
				HostIP:  p.Network.HostIP,
				Purpose: DefaultTopologyNetworkPurpose,
				NAT:     p.Network.NAT,
			},
		},
		Nodes: []TopologyNodeConfig{
			{
				Name:    DefaultTopologyNodeName,
				Role:    DefaultTopologyNodeRole,
				Image:   p.Image,
				Runtime: p.Runtime,
				Interfaces: []TopologyInterfaceConfig{
					{
						Name:        DefaultTopologyInterfaceName,
						Network:     DefaultTopologyNetworkName,
						GuestIP:     p.Network.GuestIP,
						GuestMAC:    p.Network.GuestMAC,
						Management:  true,
						SSHUser:     p.Network.SSHUser,
						SSHPort:     p.Network.SSHPort,
						SSHPassword: p.Network.SSHPassword,
					},
				},
			},
		},
	}
}

func (p Problem) validateTopology() error {
	if len(p.Topology.Networks) == 0 {
		return fmt.Errorf("topology.networks must contain at least one network")
	}
	networks := map[string]TopologyNetworkConfig{}
	seenHostIPs := map[string]bool{}
	for _, n := range p.Topology.Networks {
		if n.Name == "" {
			return fmt.Errorf("topology.networks[].name is required")
		}
		if !validTopologyNodeName(n.Name) {
			return fmt.Errorf("topology network name %q is invalid; allowed: A-Z a-z 0-9 . _ -, must start with alnum, max 32 chars", n.Name)
		}
		if networks[n.Name].Name != "" {
			return fmt.Errorf("duplicate topology network name: %s", n.Name)
		}
		if n.BridgeName != "" {
			return fmt.Errorf("topology network %s bridge_name is not supported in MVP; HITSC generates bridge names", n.Name)
		}
		if n.Mode != "bridge" {
			return fmt.Errorf("only topology.networks[].mode=bridge is supported")
		}
		if n.CIDR == "" {
			return fmt.Errorf("topology network %s cidr is required", n.Name)
		}
		prefix, err := netip.ParsePrefix(n.CIDR)
		if err != nil || !prefix.Addr().Is4() {
			return fmt.Errorf("topology network %s cidr must be a valid IPv4 CIDR", n.Name)
		}
		if n.HostIP != "" {
			hostIP, err := netip.ParseAddr(n.HostIP)
			if err != nil || !hostIP.Is4() {
				return fmt.Errorf("topology network %s host_ip must be a valid IPv4 address", n.Name)
			}
			if !prefix.Contains(hostIP) {
				return fmt.Errorf("topology network %s host_ip %s must be inside %s", n.Name, n.HostIP, n.CIDR)
			}
			if seenHostIPs[n.HostIP] {
				return fmt.Errorf("duplicate topology host_ip: %s", n.HostIP)
			}
			seenHostIPs[n.HostIP] = true
		}
		if n.NAT && n.HostIP == "" {
			return fmt.Errorf("topology network %s nat=true requires host_ip", n.Name)
		}
		networks[n.Name] = n
	}
	if len(p.Topology.Nodes) < 1 {
		return fmt.Errorf("topology.nodes must contain at least one node")
	}
	seenNames := map[string]bool{}
	seenIPs := map[string]bool{}
	for _, n := range p.Topology.Networks {
		if n.HostIP != "" {
			seenIPs[n.HostIP] = true
		}
	}
	for _, n := range p.Topology.Nodes {
		if n.Name == "" {
			return fmt.Errorf("topology.nodes[].name is required")
		}
		if !validTopologyNodeName(n.Name) {
			return fmt.Errorf("topology node name %q is invalid; allowed: A-Z a-z 0-9 . _ -, must start with alnum, max 32 chars", n.Name)
		}
		if seenNames[n.Name] {
			return fmt.Errorf("duplicate topology node name: %s", n.Name)
		}
		seenNames[n.Name] = true
		if n.Image.Kernel == "" {
			return fmt.Errorf("topology node %s image.kernel is required", n.Name)
		}
		if n.Image.RootFSTemplate == "" {
			return fmt.Errorf("topology node %s image.rootfs_template is required", n.Name)
		}
		if len(n.Interfaces) == 0 {
			return fmt.Errorf("topology node %s interfaces must contain at least one interface", n.Name)
		}
		seenIfaces := map[string]bool{}
		gatewayCount := 0
		managementCount := 0
		for _, iface := range n.Interfaces {
			if !validInterfaceName(iface.Name) {
				return fmt.Errorf("topology node %s interface name %q is invalid", n.Name, iface.Name)
			}
			if seenIfaces[iface.Name] {
				return fmt.Errorf("duplicate interface %s on topology node %s", iface.Name, n.Name)
			}
			seenIfaces[iface.Name] = true
			network, ok := networks[iface.Network]
			if !ok {
				return fmt.Errorf("topology node %s interface %s references unknown network %q", n.Name, iface.Name, iface.Network)
			}
			if iface.GuestIP == "" {
				return fmt.Errorf("topology node %s interface %s guest_ip is required", n.Name, iface.Name)
			}
			guestIP, err := netip.ParseAddr(iface.GuestIP)
			if err != nil || !guestIP.Is4() {
				return fmt.Errorf("topology node %s interface %s guest_ip must be a valid IPv4 address", n.Name, iface.Name)
			}
			prefix, _ := netip.ParsePrefix(network.CIDR)
			if !prefix.Contains(guestIP) {
				return fmt.Errorf("topology node %s interface %s guest_ip %s must be inside %s", n.Name, iface.Name, iface.GuestIP, network.CIDR)
			}
			if seenIPs[iface.GuestIP] {
				return fmt.Errorf("duplicate topology IP: %s", iface.GuestIP)
			}
			seenIPs[iface.GuestIP] = true
			if iface.Gateway != "" {
				gateway, err := netip.ParseAddr(iface.Gateway)
				if err != nil || !gateway.Is4() {
					return fmt.Errorf("topology node %s interface %s gateway must be a valid IPv4 address", n.Name, iface.Name)
				}
				if !prefix.Contains(gateway) {
					return fmt.Errorf("topology node %s interface %s gateway %s must be inside %s", n.Name, iface.Name, iface.Gateway, network.CIDR)
				}
				gatewayCount++
			}
			if iface.Management {
				managementCount++
				if iface.Name != "eth0" {
					return fmt.Errorf("topology node %s management interface must be eth0", n.Name)
				}
				if network.HostIP == "" {
					return fmt.Errorf("topology node %s management network %s must have host_ip", n.Name, network.Name)
				}
				if iface.Gateway != "" {
					return fmt.Errorf("topology node %s management interface must not set gateway", n.Name)
				}
			}
			if iface.SSHPort < 1 || iface.SSHPort > 65535 {
				return fmt.Errorf("topology node %s interface %s ssh_port must be between 1 and 65535", n.Name, iface.Name)
			}
			if strings.ContainsAny(iface.SSHPassword, "\r\n") {
				return fmt.Errorf("topology node %s interface %s ssh_password must not contain newlines", n.Name, iface.Name)
			}
		}
		if managementCount != 1 {
			return fmt.Errorf("topology node %s must have exactly one management interface", n.Name)
		}
		if gatewayCount > 1 {
			return fmt.Errorf("topology node %s must not have more than one default gateway", n.Name)
		}
	}
	return nil
}

func (p Problem) validateBuild() error {
	if p.Build == nil {
		return nil
	}
	switch p.Build.Backend {
	case BuildBackendShell:
		return nil
	case BuildBackendAnsibleRootFS:
	default:
		return fmt.Errorf("build.backend %q is not supported; supported: shell, ansible-rootfs", p.Build.Backend)
	}
	if p.Build.TimeoutSeconds < 1 {
		return fmt.Errorf("build.timeout_seconds must be >= 1")
	}
	if p.Build.RootFSBackend != "" && !validRootFSBuildBackend(p.Build.RootFSBackend) {
		return fmt.Errorf("build.rootfs_backend %q is not supported; supported: current, copy, reflink", p.Build.RootFSBackend)
	}

	nodeNames := map[string]bool{}
	for _, node := range p.EffectiveTopology().Nodes {
		nodeNames[node.Name] = true
	}
	for nodeName, node := range p.Build.Nodes {
		if !nodeNames[nodeName] {
			return fmt.Errorf("build.nodes.%s does not match any topology node", nodeName)
		}
		if node.TimeoutSeconds < 0 {
			return fmt.Errorf("build.nodes.%s.timeout_seconds must be >= 1 when set", nodeName)
		}
		if node.RootFSBackend != "" && !validRootFSBuildBackend(node.RootFSBackend) {
			return fmt.Errorf("build.nodes.%s.rootfs_backend %q is not supported; supported: current, copy, reflink", nodeName, node.RootFSBackend)
		}
	}
	for _, node := range p.EffectiveTopology().Nodes {
		cfg := p.EffectiveBuildNode(node.Name)
		if cfg.BaseRootFS == "" {
			return fmt.Errorf("build.base_rootfs or build.nodes.%s.base_rootfs is required for ansible-rootfs", node.Name)
		}
		if cfg.Playbook == "" {
			return fmt.Errorf("build.playbook or build.nodes.%s.playbook is required for ansible-rootfs", node.Name)
		}
		if cfg.TimeoutSeconds < 1 {
			return fmt.Errorf("build timeout for node %s must be >= 1", node.Name)
		}
	}
	return nil
}

func validRootFSBuildBackend(backend string) bool {
	switch backend {
	case "", "current", "copy", "reflink":
		return true
	default:
		return false
	}
}

func (p Problem) validatePublish() error {
	if len(p.Publish.Ports) == 0 {
		return nil
	}
	nodeIfaces := map[string]map[string]TopologyInterfaceConfig{}
	networkByName := map[string]TopologyNetworkConfig{}
	if p.IsMultiVM() {
		for _, network := range p.Topology.Networks {
			networkByName[network.Name] = network
		}
		for _, node := range p.Topology.Nodes {
			ifaces := map[string]TopologyInterfaceConfig{}
			for _, iface := range node.Interfaces {
				ifaces[iface.Name] = iface
			}
			nodeIfaces[node.Name] = ifaces
		}
	}
	seenNames := map[string]bool{}
	for _, port := range p.Publish.Ports {
		if port.Name == "" {
			return fmt.Errorf("publish.ports[].name is required")
		}
		if !validTopologyNodeName(port.Name) {
			return fmt.Errorf("publish port name %q is invalid; allowed: A-Z a-z 0-9 . _ -, must start with alnum, max 32 chars", port.Name)
		}
		if seenNames[port.Name] {
			return fmt.Errorf("duplicate publish port name: %s", port.Name)
		}
		seenNames[port.Name] = true
		if port.Protocol != "tcp" {
			return fmt.Errorf("publish port %s only protocol=tcp is supported", port.Name)
		}
		if port.GuestPort < 1 || port.GuestPort > 65535 {
			return fmt.Errorf("publish port %s guest_port must be between 1 and 65535", port.Name)
		}
		if fixed, ok, err := port.PublishedPort.Port(); err != nil {
			return fmt.Errorf("publish port %s %w", port.Name, err)
		} else if ok && (fixed < DefaultPublishedPortRangeStart || fixed > DefaultPublishedPortRangeEnd) {
			return fmt.Errorf("publish port %s published_port must be in %d-%d for MVP", port.Name, DefaultPublishedPortRangeStart, DefaultPublishedPortRangeEnd)
		}
		if port.Bind != "localhost" && port.Bind != "127.0.0.1" {
			return fmt.Errorf("publish port %s only bind=localhost is supported in MVP", port.Name)
		}
		if !p.IsMultiVM() {
			if port.Node != "" || port.Interface != "" {
				return fmt.Errorf("publish port %s node/interface are only valid for topology problems", port.Name)
			}
			continue
		}
		if port.Node == "" {
			return fmt.Errorf("publish port %s node is required for topology problems", port.Name)
		}
		if port.Interface == "" {
			return fmt.Errorf("publish port %s interface is required for topology problems", port.Name)
		}
		ifaces := nodeIfaces[port.Node]
		if ifaces == nil {
			return fmt.Errorf("publish port %s references unknown node %q", port.Name, port.Node)
		}
		iface, ok := ifaces[port.Interface]
		if !ok {
			return fmt.Errorf("publish port %s references unknown interface %q on node %s", port.Name, port.Interface, port.Node)
		}
		network := networkByName[iface.Network]
		if network.HostIP == "" {
			return fmt.Errorf("publish port %s target network %s requires host_ip", port.Name, iface.Network)
		}
	}
	return nil
}

func validTopologyNodeName(name string) bool {
	if len(name) == 0 || len(name) > 32 {
		return false
	}
	for i, r := range name {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		if i > 0 && (r == '.' || r == '_' || r == '-') {
			continue
		}
		return false
	}
	return !strings.Contains(name, "..")
}

func validInterfaceName(name string) bool {
	if len(name) == 0 || len(name) > 15 {
		return false
	}
	if !strings.HasPrefix(name, "eth") {
		return false
	}
	for _, r := range strings.TrimPrefix(name, "eth") {
		if r < '0' || r > '9' {
			return false
		}
	}
	return name != "eth"
}
