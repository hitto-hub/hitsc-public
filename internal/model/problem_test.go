package model

import (
	"os"
	"path/filepath"
	"strings"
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
