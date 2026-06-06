package problem

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"github.com/hitto/hitsc/internal/safety"
)

const (
	TemplateSingleVM           = "single-vm"
	TemplateSingleNodeTopology = "single-node-topology"
	TemplateMultiVM            = "multi-vm"

	defaultInitOutput     = "examples/problems"
	defaultInitDifficulty = "beginner"
	defaultKernelArgs     = "console=ttyS0 reboot=k panic=1 root=/dev/vda rw"
)

var initTemplates = map[string]struct{}{
	TemplateSingleVM:           {},
	TemplateSingleNodeTopology: {},
	TemplateMultiVM:            {},
}

type InitOptions struct {
	ID         string
	Template   string
	Title      string
	Difficulty string
	Kernel     string
	BaseRootFS string
	Output     string
}

type InitResult struct {
	ProblemID  string   `json:"problem_id"`
	Template   string   `json:"template"`
	ProblemDir string   `json:"problem_dir"`
	Files      []string `json:"files"`
}

func (s Service) Init(opts InitOptions) (*InitResult, error) {
	if err := safety.ValidateID("problem_id", opts.ID); err != nil {
		return nil, err
	}
	opts = s.applyInitDefaults(opts)
	if _, ok := initTemplates[opts.Template]; !ok {
		return nil, fmt.Errorf("unknown problem template %q; use one of: %s", opts.Template, strings.Join(validInitTemplates(), ", "))
	}

	outputBase, err := filepath.Abs(opts.Output)
	if err != nil {
		return nil, err
	}
	problemDir, err := safety.SafeJoin(outputBase, opts.ID)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(problemDir); err == nil {
		return nil, fmt.Errorf("problem directory already exists: %s", problemDir)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(problemDir, "scripts"), 0755); err != nil {
		return nil, err
	}

	data := s.initTemplateData(opts, problemDir)
	files := []struct {
		name string
		mode os.FileMode
		tmpl string
	}{
		{"problem.yaml", 0644, problemYAMLTemplate(opts.Template)},
		{"README.md", 0644, readmeTemplate},
		{filepath.Join("scripts", "build.sh"), 0755, buildScriptTemplate},
		{filepath.Join("scripts", "check.sh"), 0755, checkScriptTemplate},
		{filepath.Join("scripts", "cleanup.sh"), 0755, cleanupScriptTemplate},
	}

	created := make([]string, 0, len(files))
	for _, file := range files {
		path := filepath.Join(problemDir, file.name)
		if err := writeTemplateFile(path, file.mode, file.tmpl, data); err != nil {
			return nil, err
		}
		created = append(created, file.name)
	}
	sort.Strings(created)

	return &InitResult{
		ProblemID:  opts.ID,
		Template:   opts.Template,
		ProblemDir: problemDir,
		Files:      created,
	}, nil
}

func (s Service) applyInitDefaults(opts InitOptions) InitOptions {
	if opts.Template == "" {
		opts.Template = TemplateSingleNodeTopology
	}
	if opts.Title == "" {
		opts.Title = opts.ID
	}
	if opts.Difficulty == "" {
		opts.Difficulty = defaultInitDifficulty
	}
	if opts.Kernel == "" {
		opts.Kernel = filepath.Join(s.Config.DataDir, "kernels", "vmlinux-6.1-firecracker")
	}
	if opts.Output == "" {
		opts.Output = defaultInitOutput
	}
	return opts
}

type initTemplateData struct {
	ID               string
	Title            string
	Difficulty       string
	Kernel           string
	KernelArgs       string
	BaseRootFS       string
	SingleRootFS     string
	ServerRootFS     string
	ClientRootFS     string
	ProblemDir       string
	WorkerProblemDir string
}

func (s Service) initTemplateData(opts InitOptions, problemDir string) initTemplateData {
	workerProblemDir := filepath.Join(s.Config.ProblemsDir(), opts.ID)
	baseRootFS := opts.BaseRootFS
	if baseRootFS == "" {
		baseRootFS = filepath.Join(s.Config.DataDir, "rootfs", "ubuntu-24.04-base.ext4")
	}
	return initTemplateData{
		ID:               opts.ID,
		Title:            opts.Title,
		Difficulty:       opts.Difficulty,
		Kernel:           opts.Kernel,
		KernelArgs:       defaultKernelArgs,
		BaseRootFS:       baseRootFS,
		SingleRootFS:     filepath.Join(workerProblemDir, "rootfs.base.ext4"),
		ServerRootFS:     filepath.Join(workerProblemDir, "server.rootfs.base.ext4"),
		ClientRootFS:     filepath.Join(workerProblemDir, "client.rootfs.base.ext4"),
		ProblemDir:       problemDir,
		WorkerProblemDir: workerProblemDir,
	}
}

func validInitTemplates() []string {
	items := make([]string, 0, len(initTemplates))
	for name := range initTemplates {
		items = append(items, name)
	}
	sort.Strings(items)
	return items
}

func writeTemplateFile(path string, mode os.FileMode, src string, data initTemplateData) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer f.Close()
	tmpl, err := template.New(filepath.Base(path)).Funcs(template.FuncMap{
		"q": strconv.Quote,
	}).Parse(src)
	if err != nil {
		return err
	}
	return tmpl.Execute(f, data)
}

func problemYAMLTemplate(name string) string {
	switch name {
	case TemplateSingleVM:
		return singleVMProblemYAMLTemplate
	case TemplateMultiVM:
		return multiVMProblemYAMLTemplate
	default:
		return singleNodeTopologyProblemYAMLTemplate
	}
}

const singleVMProblemYAMLTemplate = `id: {{q .ID}}
title: {{q .Title}}
description: "TODO: describe what the participant should fix."
difficulty: {{q .Difficulty}}
version: "0.1.0"

image:
  kernel: {{q .Kernel}}
  rootfs_template: {{q .SingleRootFS}}

runtime:
  vcpu: 1
  memory_mib: 256
  kernel_args: {{q .KernelArgs}}

network:
  mode: tap
  guest_ip: "172.16.10.2"
  host_ip: "172.16.10.1"
  prefix: 30
  ssh_user: root
  ssh_port: 22
  ssh_password: hitsc
  nat: false

scoring:
  type: command
  command: "scripts/check.sh"
  timeout_seconds: 10

reset:
  strategy: rootfs_copy

security:
  use_jailer: false
  use_netns: true
`

const singleNodeTopologyProblemYAMLTemplate = `id: {{q .ID}}
title: {{q .Title}}
description: "TODO: describe what the participant should fix."
difficulty: {{q .Difficulty}}
version: "0.1.0"

image:
  kernel: {{q .Kernel}}
  rootfs_template: {{q .SingleRootFS}}

runtime:
  vcpu: 1
  memory_mib: 256
  kernel_args: {{q .KernelArgs}}

topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: "10.40.0.0/24"
      host_ip: "10.40.0.1"
      purpose: management

    - name: lan
      mode: bridge
      cidr: "172.16.40.0/24"
      host_ip: "172.16.40.1"
      nat: false

  nodes:
    - name: server
      role: server
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: "10.40.0.2"
          management: true
          ssh_user: root
          ssh_port: 22
          ssh_password: hitsc
        - name: eth1
          network: lan
          guest_ip: "172.16.40.2"

scoring:
  type: command
  command: "scripts/check.sh"
  timeout_seconds: 10

reset:
  strategy: rootfs_copy

security:
  use_jailer: false
  use_netns: true
`

const multiVMProblemYAMLTemplate = `id: {{q .ID}}
title: {{q .Title}}
description: "TODO: describe what the participant should fix."
difficulty: {{q .Difficulty}}
version: "0.1.0"

image:
  kernel: {{q .Kernel}}
  rootfs_template: {{q .SingleRootFS}}

runtime:
  vcpu: 1
  memory_mib: 256
  kernel_args: {{q .KernelArgs}}

topology:
  networks:
    - name: mgmt
      mode: bridge
      cidr: "10.30.1.0/24"
      host_ip: "10.30.1.1"
      purpose: management

    - name: lan
      mode: bridge
      cidr: "172.16.30.0/24"

  nodes:
    - name: server
      role: server
      image:
        rootfs_template: {{q .ServerRootFS}}
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: "10.30.1.2"
          management: true
          ssh_user: root
          ssh_port: 22
          ssh_password: hitsc
        - name: eth1
          network: lan
          guest_ip: "172.16.30.2"

    - name: client
      role: client
      image:
        rootfs_template: {{q .ClientRootFS}}
      interfaces:
        - name: eth0
          network: mgmt
          guest_ip: "10.30.1.3"
          management: true
          ssh_user: root
          ssh_port: 22
          ssh_password: hitsc
        - name: eth1
          network: lan
          guest_ip: "172.16.30.3"
          gateway: "172.16.30.2"

scoring:
  type: command
  command: "scripts/check.sh"
  timeout_seconds: 10

reset:
  strategy: rootfs_copy

security:
  use_jailer: false
  use_netns: true
`

const readmeTemplate = `# {{.Title}}

TODO: Write the participant-facing statement.

## Goal

- TODO: Describe the expected final state.

## Hints for Authors

- This scaffold was generated for problem ` + "`{{.ID}}`" + `.
- Worker problem path: ` + "`{{.WorkerProblemDir}}`" + `
- Build the rootfs template with ` + "`hitsc problem build {{.ID}}`" + ` after editing ` + "`scripts/build.sh`" + `.
- The generated ` + "`scripts/build.sh`" + ` and ` + "`scripts/check.sh`" + ` fail safely until you implement them.

## Files

- ` + "`problem.yaml`" + `: runtime, network, and scoring definition.
- ` + "`scripts/build.sh`" + `: creates the problem rootfs template.
- ` + "`scripts/check.sh`" + `: externally observes the ticket environment and returns PASS/FAIL.
- ` + "`scripts/cleanup.sh`" + `: optional author-side cleanup hook.
`

const buildScriptTemplate = `#!/usr/bin/env bash
set -euo pipefail

PROBLEM_DIR="${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
BASE_ROOTFS="${BASE_ROOTFS:-{{.BaseRootFS}}}"

cat >&2 <<MSG
TODO: implement rootfs build for {{.ID}}.

Expected output:
  ${PROBLEM_DIR}/rootfs.base.ext4

Suggested flow:
  1. Copy ${BASE_ROOTFS} to the problem rootfs template path.
  2. Mount the copied rootfs.
  3. Inject the intended bug and problem files.
  4. Always unmount in a cleanup trap.

See examples/problem-scripts/README.md and docs/problem-authoring/build-script-guide.md.
MSG
exit 1
`

const checkScriptTemplate = `#!/usr/bin/env bash
set -euo pipefail

cat >&2 <<MSG
TODO: implement checker for {{.ID}}.

This script must fail until the scoring logic is written.
Use external observation from the worker or ticket namespace. Do not trust files
inside the participant-controlled guest as the only source of truth.
MSG
exit 1
`

const cleanupScriptTemplate = `#!/usr/bin/env bash
set -euo pipefail

# Optional author-side cleanup hook.
# Runtime cleanup for tickets is handled by HITSC itself.
exit 0
`
