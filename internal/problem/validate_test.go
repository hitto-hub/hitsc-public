package problem

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hitto/hitsc/internal/config"
)

func TestValidateWarnsForExternalScoringCommand(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := writeValidateProblem(t, dataDir, "demo-001", "")
	externalCheck := filepath.Join(dataDir, "external", "check.sh")
	writeFile(t, externalCheck, "#!/usr/bin/env bash\nset -euo pipefail\necho PASS\n", 0755)
	writeFile(t, filepath.Join(problemDir, "problem.yaml"), baseProblemYAML("demo-001", filepath.Join(problemDir, "rootfs.base.ext4"), externalCheck), 0644)

	report := validateProblemForTest(t, dataDir, "demo-001")
	assertCheckStatus(t, report, "problem.scoring_command.location", "WARN")
	if report.Summary.Fail != 0 {
		t.Fatalf("external scoring command should warn, not fail: %+v", report.Summary)
	}
}

func TestValidateFailsScoringShellWithoutShebang(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := writeValidateProblem(t, dataDir, "demo-001", "")
	checkPath := filepath.Join(problemDir, "scripts", "check.sh")
	writeFile(t, checkPath, "echo PASS\n", 0755)
	writeFile(t, filepath.Join(problemDir, "problem.yaml"), baseProblemYAML("demo-001", filepath.Join(problemDir, "rootfs.base.ext4"), "scripts/check.sh"), 0644)

	report := validateProblemForTest(t, dataDir, "demo-001")
	assertCheckStatus(t, report, "problem.scoring_command.shebang", "FAIL")
	if report.Summary.Fail == 0 {
		t.Fatalf("missing scoring shebang should fail validation")
	}
}

func TestValidateWarnsForUnusedTopologyNetwork(t *testing.T) {
	dataDir := t.TempDir()
	problemDir := writeValidateProblem(t, dataDir, "multi-001", "")
	writeFile(t, filepath.Join(problemDir, "problem.yaml"), `
id: multi-001
title: Multi
description: Multi topology
topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: 10.90.0.0/24
      host_ip: 10.90.0.1
    - name: unused
      mode: bridge
      cidr: 172.20.90.0/24
  nodes:
    - name: server
      image:
        kernel: `+filepath.Join(dataDir, "kernels", "vmlinux")+`
        rootfs_template: rootfs.base.ext4
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: 10.90.0.2
          management: true
scoring:
  command: scripts/check.sh
`, 0644)

	report := validateProblemForTest(t, dataDir, "multi-001")
	assertCheckStatus(t, report, "problem.topology.network_unused", "WARN")
	if report.Summary.Fail != 0 {
		t.Fatalf("unused topology network should warn, not fail: %+v", report.Summary)
	}
}

func writeValidateProblem(t *testing.T, dataDir, id, problemYAML string) string {
	t.Helper()
	problemDir := filepath.Join(dataDir, "problems", id)
	writeFile(t, filepath.Join(dataDir, "kernels", "vmlinux"), "kernel", 0644)
	writeFile(t, filepath.Join(problemDir, "rootfs.base.ext4"), "rootfs", 0644)
	writeFile(t, filepath.Join(problemDir, "README.md"), "# "+id+"\n", 0644)
	writeFile(t, filepath.Join(problemDir, "scripts", "check.sh"), "#!/usr/bin/env bash\nset -euo pipefail\necho PASS\n", 0755)
	if problemYAML != "" {
		writeFile(t, filepath.Join(problemDir, "problem.yaml"), problemYAML, 0644)
	}
	return problemDir
}

func baseProblemYAML(id, rootfs, scoring string) string {
	return `
id: ` + id + `
title: Demo
description: Demo problem
image:
  kernel: ../../kernels/vmlinux
  rootfs_template: ` + rootfs + `
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
scoring:
  command: ` + scoring + `
`
}

func validateProblemForTest(t *testing.T, dataDir, id string) *ValidationReport {
	t.Helper()
	svc := Service{Config: config.Config{DataDir: dataDir}}
	report, err := svc.Validate(id, ValidationOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func assertCheckStatus(t *testing.T, report *ValidationReport, id, status string) {
	t.Helper()
	for _, check := range report.Checks {
		if check.ID == id && check.Status == status {
			return
		}
	}
	t.Fatalf("missing validation check %s=%s in %#v", id, status, report.Checks)
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}
