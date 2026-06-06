package problem

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hitto/hitsc/internal/model"
)

func TestEnsureBuildOutputUnderProblemDir(t *testing.T) {
	dir := t.TempDir()
	if err := ensureBuildOutputUnderProblemDir(dir, filepath.Join(dir, "rootfs.base.ext4")); err != nil {
		t.Fatalf("expected path under problem dir to be accepted: %v", err)
	}
	if err := ensureBuildOutputUnderProblemDir(dir, filepath.Join(dir, "..", "other.ext4")); err == nil {
		t.Fatalf("expected path outside problem dir to be rejected")
	}
}

func TestAnsibleRootFSTargetsUseNodeOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "problem.yaml")
	err := os.WriteFile(path, []byte(`
id: ansible-multi-001
title: ansible multi build
image:
  kernel: /tmp/vmlinux
  rootfs_template: common.ext4
runtime:
  memory_mib: 256
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.50.0.0/24
      host_ip: 10.50.0.1
  nodes:
    - name: server
      image:
        rootfs_template: server.rootfs.base.ext4
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.50.0.2
          management: true
    - name: client
      image:
        rootfs_template: client.rootfs.base.ext4
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.50.0.3
          management: true
build:
  backend: ansible-rootfs
  base_rootfs: /var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4
  playbook: scripts/common.yml
  nodes:
    server:
      playbook: scripts/server.yml
    client:
      rootfs_backend: copy
scoring:
  command: scripts/check.sh
`), 0644)
	if err != nil {
		t.Fatal(err)
	}
	p, err := model.LoadProblem(path)
	if err != nil {
		t.Fatal(err)
	}
	p.ProblemDir = dir

	targets := ansibleRootFSTargets(p)
	if len(targets) != 2 {
		t.Fatalf("unexpected target count: %d", len(targets))
	}
	if targets[0].nodeName != "server" || targets[0].playbook != filepath.Join(dir, "scripts/server.yml") {
		t.Fatalf("unexpected server target: %+v", targets[0])
	}
	if targets[1].nodeName != "client" || targets[1].playbook != filepath.Join(dir, "scripts/common.yml") || targets[1].rootFSBackend != "copy" {
		t.Fatalf("unexpected client target: %+v", targets[1])
	}
}
