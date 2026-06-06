package problem

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/execx"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/rootfs"
	"github.com/hitto/hitsc/internal/safety"
	"github.com/hitto/hitsc/internal/store"
)

type Service struct {
	Config config.Config
	Store  *store.Store
}

func NewService(cfg config.Config, st *store.Store) Service {
	return Service{Config: cfg, Store: st}
}

func (s Service) Load(id string) (*model.Problem, error) {
	if err := safety.ValidateID("problem_id", id); err != nil {
		return nil, err
	}
	dir, err := safety.SafeJoin(s.Config.ProblemsDir(), id)
	if err != nil {
		return nil, err
	}
	p, err := model.LoadProblem(filepath.Join(dir, "problem.yaml"))
	if err != nil {
		return nil, err
	}
	if p.ID != id {
		return nil, fmt.Errorf("problem.yaml id %q does not match directory %q", p.ID, id)
	}
	p.ProblemDir = dir
	return p, nil
}

func (s Service) List() ([]*model.Problem, error) {
	entries, err := os.ReadDir(s.Config.ProblemsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var problems []*model.Problem
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if err := safety.ValidateID("problem_id", entry.Name()); err != nil {
			continue
		}
		p, err := s.Load(entry.Name())
		if err != nil {
			return nil, err
		}
		problems = append(problems, p)
	}
	sort.Slice(problems, func(i, j int) bool {
		return problems[i].ID < problems[j].ID
	})
	return problems, nil
}

func (s Service) Build(id string) (*model.Problem, error) {
	p, err := s.Load(id)
	if err != nil {
		return nil, err
	}

	if err := s.runBuildBackend(p); err != nil {
		return nil, err
	}
	if err := verifyRootFSTemplates(p); err != nil {
		return nil, err
	}
	if s.Store != nil {
		if err := s.Store.UpsertProblem(p); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (s Service) runBuildBackend(p *model.Problem) error {
	switch p.BuildBackend() {
	case model.BuildBackendShell:
		return s.buildWithShell(p)
	case model.BuildBackendAnsibleRootFS:
		return s.buildWithAnsibleRootFS(p)
	default:
		return fmt.Errorf("unsupported build backend: %s", p.BuildBackend())
	}
}

func (s Service) buildWithShell(p *model.Problem) error {
	// Build prepares the problem rootfs template used later by ticket start and
	// hard reset. It does not boot Firecracker or create ticket instances.
	buildScript := filepath.Join(p.ProblemDir, "scripts", "build.sh")
	if st, err := os.Stat(buildScript); err == nil && !st.IsDir() {
		timeout := 30 * time.Minute
		if p.Build != nil && p.Build.TimeoutSeconds > 0 {
			timeout = time.Duration(p.Build.TimeoutSeconds) * time.Second
		}
		if _, err := execx.Run(timeout, buildScript, p.ProblemDir); err != nil {
			return err
		}
	}
	return nil
}

type ansibleRootFSTarget struct {
	nodeName       string
	baseRootFS     string
	rootFSTemplate string
	playbook       string
	rootFSBackend  string
	timeout        time.Duration
}

func (s Service) buildWithAnsibleRootFS(p *model.Problem) error {
	if _, err := exec.LookPath("ansible-playbook"); err != nil {
		return fmt.Errorf("build.backend=ansible-rootfs requires ansible-playbook in PATH: %w", err)
	}
	for _, target := range ansibleRootFSTargets(p) {
		if err := s.buildAnsibleRootFSTarget(p, target); err != nil {
			return err
		}
	}
	return nil
}

func ansibleRootFSTargets(p *model.Problem) []ansibleRootFSTarget {
	topology := p.EffectiveTopology()
	targets := make([]ansibleRootFSTarget, 0, len(topology.Nodes))
	for _, node := range topology.Nodes {
		build := p.EffectiveBuildNode(node.Name)
		targets = append(targets, ansibleRootFSTarget{
			nodeName:       node.Name,
			baseRootFS:     resolveBuildPath(p.ProblemDir, build.BaseRootFS),
			rootFSTemplate: resolveBuildPath(p.ProblemDir, node.Image.RootFSTemplate),
			playbook:       resolveBuildPath(p.ProblemDir, build.Playbook),
			rootFSBackend:  build.RootFSBackend,
			timeout:        time.Duration(build.TimeoutSeconds) * time.Second,
		})
	}
	return targets
}

func (s Service) buildAnsibleRootFSTarget(p *model.Problem, target ansibleRootFSTarget) error {
	if target.nodeName == "" {
		target.nodeName = model.DefaultTopologyNodeName
	}
	if err := ensureBuildOutputUnderProblemDir(p.ProblemDir, target.rootFSTemplate); err != nil {
		return err
	}
	if err := readableRegularFile(target.baseRootFS); err != nil {
		return fmt.Errorf("ansible-rootfs base_rootfs for node %s is not readable: %w", target.nodeName, err)
	}
	if err := readableRegularFile(target.playbook); err != nil {
		return fmt.Errorf("ansible-rootfs playbook for node %s is not readable: %w", target.nodeName, err)
	}
	if err := os.MkdirAll(filepath.Dir(target.rootFSTemplate), 0755); err != nil {
		return err
	}
	if os.Getenv("FORCE_REBUILD") == "1" {
		if err := os.Remove(target.rootFSTemplate); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove existing rootfs template for FORCE_REBUILD: %w", err)
		}
	}
	if _, err := os.Stat(target.rootFSTemplate); os.IsNotExist(err) {
		provisioner, err := rootfs.New(target.rootFSBackend)
		if err != nil {
			return err
		}
		if _, err := provisioner.Provision(context.Background(), target.baseRootFS, target.rootFSTemplate); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	mountDir, err := os.MkdirTemp("", "hitsc-ansible-rootfs-*")
	if err != nil {
		return err
	}
	mounted := false
	defer func() {
		if mounted {
			_, _ = runProblemCommand(2*time.Minute, "", nil, "umount", "-R", mountDir)
		}
		_ = os.RemoveAll(mountDir)
	}()

	if _, err := runProblemCommand(2*time.Minute, "", nil, "mount", "-o", "loop", target.rootFSTemplate, mountDir); err != nil {
		return err
	}
	mounted = true

	env := []string{
		"HITSC_ROOTFS_MOUNT=" + mountDir,
		"HITSC_PROBLEM_DIR=" + p.ProblemDir,
		"HITSC_PROBLEM_ID=" + p.ID,
		"HITSC_NODE_NAME=" + target.nodeName,
	}
	args := []string{
		"-i", "localhost,",
		target.playbook,
		"-e", "hitsc_rootfs_mount=" + mountDir,
		"-e", "hitsc_problem_dir=" + p.ProblemDir,
		"-e", "hitsc_problem_id=" + p.ID,
		"-e", "hitsc_node_name=" + target.nodeName,
	}
	if _, err := runProblemCommand(target.timeout, p.ProblemDir, env, "ansible-playbook", args...); err != nil {
		return err
	}
	return nil
}

func ensureBuildOutputUnderProblemDir(problemDir, path string) error {
	absProblemDir, err := filepath.Abs(problemDir)
	if err != nil {
		return err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absProblemDir, absPath)
	if err != nil {
		return err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("ansible-rootfs rootfs_template must be under problem directory: %s", path)
	}
	return nil
}

func verifyRootFSTemplates(p *model.Problem) error {
	for _, ref := range rootfsRefs(*p) {
		path := resolveBuildPath(p.ProblemDir, ref.path)
		if err := readableRegularFile(path); err != nil {
			return fmt.Errorf("%s is not available after build: %w", path, err)
		}
	}
	return nil
}

func resolveBuildPath(problemDir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(problemDir, path)
}

type commandResult struct {
	Stdout string
	Stderr string
}

func runProblemCommand(timeout time.Duration, dir string, env []string, name string, args ...string) (commandResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := commandResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if ctx.Err() == context.DeadlineExceeded {
		return res, fmt.Errorf("%s timed out after %s", commandLine(name, args), timeout)
	}
	if err != nil {
		msg := commandFailureOutput(res)
		if msg != "" {
			return res, fmt.Errorf("%s failed: %w: %s", commandLine(name, args), err, msg)
		}
		return res, fmt.Errorf("%s failed: %w", commandLine(name, args), err)
	}
	return res, nil
}

func commandFailureOutput(res commandResult) string {
	stdout := strings.TrimSpace(res.Stdout)
	stderr := strings.TrimSpace(res.Stderr)
	switch {
	case stdout != "" && stderr != "":
		return "stdout:\n" + stdout + "\nstderr:\n" + stderr
	case stdout != "":
		return stdout
	default:
		return stderr
	}
}

func commandLine(name string, args []string) string {
	all := append([]string{name}, args...)
	return strings.Join(all, " ")
}
