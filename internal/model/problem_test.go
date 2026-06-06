package model

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLoadProblemDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: nginx-001
title: nginx broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: /tmp/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	p, err := LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.Runtime.VCPU != 1 || p.Runtime.MemoryMiB != 256 {
		t.Fatalf("unexpected runtime defaults: %+v", p.Runtime)
	}
	if p.Network.Prefix != 30 || p.Network.SSHUser != "root" {
		t.Fatalf("unexpected network defaults: %+v", p.Network)
	}
	if p.Network.SSHPort != 22 {
		t.Fatalf("unexpected ssh port default: %d", p.Network.SSHPort)
	}
	if p.Scoring.TimeoutSeconds != 10 {
		t.Fatalf("unexpected scoring timeout: %d", p.Scoring.TimeoutSeconds)
	}
	if p.Build != nil {
		t.Fatalf("build config should be nil when build is omitted: %+v", p.Build)
	}
}

func TestLoadProblemAnsibleRootFSBuildConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: ansible-001
title: ansible rootfs build
image:
  kernel: /tmp/vmlinux
  rootfs_template: rootfs.base.ext4
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
build:
  backend: ansible-rootfs
  base_rootfs: /var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4
  playbook: ansible/rootfs.yml
  rootfs_backend: reflink
scoring:
  command: scripts/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	p, err := LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.BuildBackend() != BuildBackendAnsibleRootFS {
		t.Fatalf("unexpected build backend: %s", p.BuildBackend())
	}
	cfg := p.EffectiveBuildNode(DefaultTopologyNodeName)
	if cfg.BaseRootFS != "/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4" {
		t.Fatalf("unexpected base rootfs: %+v", cfg)
	}
	if cfg.Playbook != "ansible/rootfs.yml" || cfg.TimeoutSeconds != DefaultBuildTimeoutSeconds || cfg.RootFSBackend != "reflink" {
		t.Fatalf("unexpected effective build node config: %+v", cfg)
	}
}

func TestLoadProblemAnsibleRootFSRequiresBaseAndPlaybook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: ansible-001
title: ansible rootfs build
image:
  kernel: /tmp/vmlinux
  rootfs_template: rootfs.base.ext4
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
build:
  backend: ansible-rootfs
  base_rootfs: /var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4
scoring:
  command: scripts/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	_, err = LoadProblem(path)
	if err == nil || !strings.Contains(err.Error(), "build.playbook") {
		t.Fatalf("expected missing playbook to be rejected, got %v", err)
	}
}

func TestEffectiveTopologyForSingleVMProblem(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: nginx-001
title: nginx broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
runtime:
  vcpu: 2
  memory_mib: 512
  kernel_args: console=ttyS0 reboot=k panic=1
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
  prefix: 30
  ssh_user: root
  ssh_port: 2222
  ssh_password: hitsc
  guest_mac: 06:00:AC:10:0A:02
  nat: true
scoring:
  command: /tmp/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	p, err := LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.IsMultiVM() {
		t.Fatalf("single-VM shorthand must not be treated as a topology problem")
	}

	topology := p.EffectiveTopology()
	if len(topology.Networks) != 1 {
		t.Fatalf("unexpected effective network count: %+v", topology.Networks)
	}
	network := topology.Networks[0]
	if network.Name != "mgmt" || network.Mode != "bridge" || network.CIDR != "172.16.10.0/30" || network.HostIP != "172.16.10.1" || !network.NAT {
		t.Fatalf("unexpected effective network: %+v", network)
	}
	if len(topology.Nodes) != 1 {
		t.Fatalf("unexpected effective node count: %+v", topology.Nodes)
	}
	node := topology.Nodes[0]
	if node.Name != "default" || node.Role != "server" {
		t.Fatalf("unexpected effective node identity: %+v", node)
	}
	if node.Image.Kernel != "/tmp/vmlinux" || node.Image.RootFSTemplate != "/tmp/rootfs.ext4" {
		t.Fatalf("unexpected effective node image: %+v", node.Image)
	}
	if node.Runtime.VCPU != 2 || node.Runtime.MemoryMiB != 512 {
		t.Fatalf("unexpected effective node runtime: %+v", node.Runtime)
	}
	if len(node.Interfaces) != 1 {
		t.Fatalf("unexpected effective interface count: %+v", node.Interfaces)
	}
	iface := node.Interfaces[0]
	if iface.Name != "eth0" || iface.Network != "mgmt" || iface.GuestIP != "172.16.10.2" || iface.GuestMAC != "06:00:AC:10:0A:02" || !iface.Management {
		t.Fatalf("unexpected effective interface: %+v", iface)
	}
	if iface.SSHUser != "root" || iface.SSHPort != 2222 || iface.SSHPassword != "hitsc" {
		t.Fatalf("unexpected effective SSH settings: %+v", iface)
	}
}

func TestEffectiveTopologyForTopologyProblem(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: web-client-001
title: web client broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.30.1.0/24
      host_ip: 10.30.1.1
      purpose: management
    - name: lan
      mode: bridge
      cidr: 172.16.30.0/24
  nodes:
    - name: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.2
          management: true
        - name: eth1
          network: lan
          guest_ip: 172.16.30.2
    - name: client
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.3
          management: true
        - name: eth1
          network: lan
          guest_ip: 172.16.30.3
scoring:
  command: /tmp/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	p, err := LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}

	topology := p.EffectiveTopology()
	if len(topology.Networks) != 2 || len(topology.Nodes) != 2 {
		t.Fatalf("unexpected effective topology shape: %+v", topology)
	}
	if topology.Networks[1].Name != "lan" || topology.Nodes[0].Name != "server" {
		t.Fatalf("topology problem should preserve declared topology order: %+v", topology)
	}
}

func TestLoadProblemTopologyRejectsHostControlledNetworkFields(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "bridge_name",
			yaml: "      bridge_name: enp6s18\n",
			want: "bridge_name is not supported",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "problem.yaml")
			err := os.WriteFile(path, []byte(`
id: web-client-001
title: web client broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.30.1.0/24
      host_ip: 10.30.1.1
`+tt.yaml+`
  nodes:
    - name: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.2
          management: true
scoring:
  command: /tmp/check.sh
`), 0644)
			if err != nil {
				t.Fatal(err)
			}
			_, err = LoadProblem(path)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q error, got %v", tt.want, err)
			}
		})
	}
}

func TestLoadProblemTopologyAcceptsNATWithHostIP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: web-client-001
title: web client broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.30.1.0/24
      host_ip: 10.30.1.1
      nat: true
  nodes:
    - name: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.2
          management: true
scoring:
  command: /tmp/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}
	p, err := LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Topology.Networks[0].NAT {
		t.Fatalf("expected NAT to be enabled: %+v", p.Topology.Networks[0])
	}
}

func TestLoadProblemPublishDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: nginx-001
title: nginx broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: /tmp/check.sh
publish:
  ports:
    - name: ssh
      guest_port: 22
`), 0644)
	if err != nil {
		t.Fatal(err)
	}
	p, err := LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Publish.Ports) != 1 {
		t.Fatalf("expected one publish port: %+v", p.Publish.Ports)
	}
	port := p.Publish.Ports[0]
	if port.Protocol != "tcp" || port.Bind != "localhost" || !port.PublishedPort.IsAuto() {
		t.Fatalf("publish defaults were not applied: %+v", port)
	}
}

func TestLoadProblemTopologyPublishRequiresHostIP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: web-client-001
title: web client broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.30.1.0/24
      host_ip: 10.30.1.1
    - name: lan
      mode: bridge
      cidr: 172.16.30.0/24
  nodes:
    - name: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.2
          management: true
        - name: eth1
          network: lan
          guest_ip: 172.16.30.2
scoring:
  command: /tmp/check.sh
publish:
  ports:
    - name: http
      node: server
      interface: eth1
      guest_port: 80
`), 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = LoadProblem(path)
	if err == nil || !strings.Contains(err.Error(), "requires host_ip") {
		t.Fatalf("expected publish host_ip error, got %v", err)
	}
}

func TestLoadProblemPublishRejectsOutOfRangeFixedPort(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: nginx-001
title: nginx broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: /tmp/check.sh
publish:
  ports:
    - name: ssh
      guest_port: 22
      published_port: 30080
`), 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = LoadProblem(path)
	if err == nil || !strings.Contains(err.Error(), "22000-22999") {
		t.Fatalf("expected published port range error, got %v", err)
	}
}

func TestLoadProblemTopologyRejectsNATWithoutHostIP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: web-client-001
title: web client broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
topology:
  networks:
    - name: lan
      mode: bridge
      cidr: 172.16.30.0/24
      nat: true
  nodes:
    - name: server
      interfaces:
        - name: eth0
          network: lan
          guest_ip: 172.16.30.2
          management: true
scoring:
  command: /tmp/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = LoadProblem(path)
	if err == nil || !strings.Contains(err.Error(), "nat=true requires host_ip") {
		t.Fatalf("expected nat host_ip error, got %v", err)
	}
}

func TestLoadProblemRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: nginx-001
title: nginx broken
typo_field: should fail
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: /tmp/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := LoadProblem(path); err == nil {
		t.Fatalf("expected unknown YAML field to be rejected")
	}
}

func TestLoadProblemRejectsNonRegularProblemYAML(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "problem.yaml")
	if err := syscall.Mkfifo(fifoPath, 0644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	_, err := LoadProblem(fifoPath)
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular problem.yaml to be rejected, got %v", err)
	}
}

func TestLoadProblemRejectsOversizedProblemYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxProblemYAMLBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = LoadProblem(path)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected oversized problem.yaml to be rejected, got %v", err)
	}
}

func TestLoadProblemTopologyDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: web-client-001
title: web client broken
image:
  kernel: /tmp/vmlinux
  rootfs_template: /tmp/rootfs.ext4
runtime:
  vcpu: 1
  memory_mib: 256
network:
  guest_ip: 172.16.30.2
  host_ip: 172.16.30.1
  prefix: 24
  ssh_password: hitsc
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.30.1.0/24
      host_ip: 10.30.1.1
      purpose: management
    - name: lan
      mode: bridge
      cidr: 172.16.30.0/24
  nodes:
    - name: server
      role: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.2
          management: true
        - name: eth1
          network: lan
          guest_ip: 172.16.30.2
    - name: client
      role: client
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.30.1.3
          management: true
        - name: eth1
          network: lan
          guest_ip: 172.16.30.3
scoring:
  command: /tmp/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	p, err := LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}
	if !p.IsMultiVM() {
		t.Fatalf("expected multi-VM problem")
	}
	if len(p.Topology.Networks) != 2 || p.Topology.Networks[0].Mode != "bridge" || p.Topology.Networks[0].HostIP != "10.30.1.1" {
		t.Fatalf("unexpected topology networks: %+v", p.Topology.Networks)
	}
	if len(p.Topology.Nodes) != 2 {
		t.Fatalf("unexpected node count: %d", len(p.Topology.Nodes))
	}
	for _, node := range p.Topology.Nodes {
		if node.Image.Kernel != "/tmp/vmlinux" || node.Image.RootFSTemplate != "/tmp/rootfs.ext4" {
			t.Fatalf("node did not inherit image defaults: %+v", node.Image)
		}
		if len(node.Interfaces) != 2 {
			t.Fatalf("unexpected node interfaces: %+v", node.Interfaces)
		}
		if node.Interfaces[0].SSHUser != "root" || node.Interfaces[0].SSHPort != 22 || node.Interfaces[0].SSHPassword != "hitsc" {
			t.Fatalf("node did not inherit ssh defaults: %+v", node.Interfaces[0])
		}
	}
}
