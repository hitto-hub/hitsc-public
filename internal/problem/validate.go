package problem

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/safety"
)

const maxValidationTextBytes int64 = 1 << 20

type ValidationOptions struct {
	Strict bool
}

type ValidationReport struct {
	ProblemID  string            `json:"problem_id,omitempty"`
	ProblemDir string            `json:"problem_dir"`
	Checks     []ValidationCheck `json:"checks"`
	Summary    ValidationSummary `json:"summary"`
}

type ValidationCheck struct {
	Status  string `json:"status"`
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

type ValidationSummary struct {
	OK    int `json:"ok"`
	Warn  int `json:"warn"`
	Fail  int `json:"fail"`
	Total int `json:"total"`
}

func (r *ValidationReport) add(status, id, subject, message string, detail ...string) {
	check := ValidationCheck{
		Status:  status,
		ID:      id,
		Subject: subject,
		Message: message,
	}
	if len(detail) > 0 {
		check.Detail = detail[0]
	}
	r.Checks = append(r.Checks, check)
	switch status {
	case "OK":
		r.Summary.OK++
	case "WARN":
		r.Summary.Warn++
	case "FAIL":
		r.Summary.Fail++
	}
	r.Summary.Total++
}

func (r ValidationReport) HasFailure(strict bool) bool {
	return r.Summary.Fail > 0 || (strict && r.Summary.Warn > 0)
}

func (s Service) Validate(target string, opts ValidationOptions) (*ValidationReport, error) {
	problemDir, err := s.resolveProblemTarget(target)
	if err != nil {
		return nil, err
	}
	report := &ValidationReport{ProblemDir: problemDir}

	info, err := os.Stat(problemDir)
	if err != nil {
		report.add("FAIL", "problem.dir", problemDir, "problem directory is not accessible", err.Error())
		return report, nil
	}
	if !info.IsDir() {
		report.add("FAIL", "problem.dir", problemDir, "problem target is not a directory")
		return report, nil
	}
	report.add("OK", "problem.dir", problemDir, "problem directory exists")

	problemYAML := filepath.Join(problemDir, "problem.yaml")
	if err := readableRegularFile(problemYAML); err != nil {
		report.add("FAIL", "problem.problem_yaml", problemYAML, "problem.yaml is not readable", err.Error())
		return report, nil
	}
	report.add("OK", "problem.problem_yaml", problemYAML, "problem.yaml is readable")

	p, err := model.LoadProblem(problemYAML)
	if err != nil {
		report.add("FAIL", "problem.schema", problemYAML, "problem.yaml could not be loaded or validated", err.Error())
		return report, nil
	}
	p.ProblemDir = problemDir
	report.ProblemID = p.ID
	report.add("OK", "problem.schema", p.ID, "problem.yaml schema validation passed")

	if filepath.Base(problemDir) == p.ID {
		report.add("OK", "problem.id_matches_dir", p.ID, "problem id matches directory name")
	} else {
		report.add("FAIL", "problem.id_matches_dir", filepath.Base(problemDir), "problem id does not match directory name", fmt.Sprintf("problem.yaml id=%s", p.ID))
	}

	if strings.HasPrefix(strings.TrimSpace(p.Description), "TODO:") || strings.TrimSpace(p.Description) == "" {
		report.add("WARN", "problem.description", p.ID, "problem description still looks like scaffold text")
	} else {
		report.add("OK", "problem.description", p.ID, "problem description is set")
	}

	readmePath := filepath.Join(problemDir, "README.md")
	if err := readableRegularFile(readmePath); err != nil {
		report.add("WARN", "problem.readme", readmePath, "README.md is missing or not readable", err.Error())
	} else if containsAny(readmePath, "TODO:") {
		report.add("WARN", "problem.readme", readmePath, "README.md still contains TODO markers")
	} else {
		report.add("OK", "problem.readme", readmePath, "README.md is readable")
	}

	for _, ref := range kernelRefs(*p) {
		checkReadablePath(report, "problem.kernel", ref.subject, resolveProblemPath(problemDir, ref.path), "kernel image is readable")
	}
	for _, ref := range rootfsRefs(*p) {
		path := resolveProblemPath(problemDir, ref.path)
		if p.BuildBackend() == model.BuildBackendAnsibleRootFS {
			checkAnsibleRootFSTemplatePath(report, ref.subject, path)
		} else {
			checkReadablePath(report, "problem.rootfs_template", ref.subject, path, "rootfs template is readable")
		}
		if filepath.IsAbs(ref.path) && !isUnderDir(path, problemDir) {
			report.add("WARN", "problem.rootfs_template.location", ref.subject, "rootfs template points outside this problem directory", path)
		}
	}

	validateScoringCommand(report, problemDir, p.Scoring.Command)
	validateBuildConfig(report, problemDir, p)
	validateCleanupScript(report, problemDir)
	validateTopologyAuthoringHints(report, p)

	if len(p.EffectiveTopology().Nodes) > 0 {
		report.add("OK", "problem.effective_topology", p.ID, "effective topology is available", fmt.Sprintf("networks=%d nodes=%d", len(p.EffectiveTopology().Networks), len(p.EffectiveTopology().Nodes)))
	}

	return report, nil
}

func (s Service) resolveProblemTarget(target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("problem target is required")
	}
	if target == "." || filepath.IsAbs(target) || strings.ContainsRune(target, os.PathSeparator) {
		path, err := filepath.Abs(target)
		if err != nil {
			return "", err
		}
		if filepath.Base(path) == "problem.yaml" {
			path = filepath.Dir(path)
		}
		return path, nil
	}
	if err := safety.ValidateID("problem_id", target); err != nil {
		return "", err
	}
	return safety.SafeJoin(s.Config.ProblemsDir(), target)
}

type pathRef struct {
	subject string
	path    string
}

func kernelRefs(p model.Problem) []pathRef {
	if !p.IsMultiVM() {
		return []pathRef{{subject: "image.kernel", path: p.Image.Kernel}}
	}
	refs := make([]pathRef, 0, len(p.Topology.Nodes))
	for _, node := range p.Topology.Nodes {
		refs = append(refs, pathRef{subject: "topology.nodes." + node.Name + ".image.kernel", path: node.Image.Kernel})
	}
	return refs
}

func rootfsRefs(p model.Problem) []pathRef {
	if !p.IsMultiVM() {
		return []pathRef{{subject: "image.rootfs_template", path: p.Image.RootFSTemplate}}
	}
	refs := make([]pathRef, 0, len(p.Topology.Nodes))
	for _, node := range p.Topology.Nodes {
		refs = append(refs, pathRef{subject: "topology.nodes." + node.Name + ".image.rootfs_template", path: node.Image.RootFSTemplate})
	}
	return refs
}

func validateScoringCommand(report *ValidationReport, problemDir, command string) {
	if command == "" {
		report.add("FAIL", "problem.scoring_command", "scoring.command", "scoring.command is required")
		return
	}
	parts := strings.Fields(command)
	if len(parts) == 0 {
		report.add("FAIL", "problem.scoring_command", "scoring.command", "scoring.command is empty")
		return
	}
	if len(parts) > 1 {
		report.add("FAIL", "problem.scoring_command", command, "scoring.command must be a script path without arguments")
		return
	}
	path := resolveProblemPath(problemDir, parts[0])
	if err := executableRegularFile(path); err != nil {
		report.add("FAIL", "problem.scoring_command", path, "scoring command is not executable", err.Error())
		return
	}
	if containsAny(path, "TODO: implement checker", "This script must fail until the scoring logic is written") {
		report.add("FAIL", "problem.scoring_command.placeholder", path, "scoring command still contains scaffold placeholder text")
		return
	}
	if !isUnderDir(path, problemDir) {
		report.add("WARN", "problem.scoring_command.location", path, "scoring command points outside this problem directory")
	}
	validateScriptShebang(report, "problem.scoring_command.shebang", path, true)
	report.add("OK", "problem.scoring_command", path, "scoring command is executable")
}

func validateBuildScript(report *ValidationReport, problemDir string) {
	path := filepath.Join(problemDir, "scripts", "build.sh")
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			report.add("WARN", "problem.build_script", path, "build.sh is missing; problem build will only verify rootfs_template")
			return
		}
		report.add("WARN", "problem.build_script", path, "build.sh is not accessible", err.Error())
		return
	}
	if err := executableRegularFile(path); err != nil {
		report.add("WARN", "problem.build_script", path, "build.sh is not executable", err.Error())
		return
	}
	if containsAny(path, "TODO: implement rootfs build") {
		report.add("WARN", "problem.build_script.placeholder", path, "build.sh still contains scaffold placeholder text")
		return
	}
	validateScriptShebang(report, "problem.build_script.shebang", path, false)
	report.add("OK", "problem.build_script", path, "build.sh is executable")
}

func validateBuildConfig(report *ValidationReport, problemDir string, p *model.Problem) {
	if p.BuildBackend() == model.BuildBackendAnsibleRootFS {
		validateAnsibleRootFSBuild(report, problemDir, p)
		return
	}
	validateBuildScript(report, problemDir)
}

func validateAnsibleRootFSBuild(report *ValidationReport, problemDir string, p *model.Problem) {
	report.add("OK", "problem.build_backend", p.BuildBackend(), "ansible-rootfs build backend is configured")
	for _, node := range p.EffectiveTopology().Nodes {
		cfg := p.EffectiveBuildNode(node.Name)
		baseRootFS := resolveProblemPath(problemDir, cfg.BaseRootFS)
		playbook := resolveProblemPath(problemDir, cfg.Playbook)
		rootFSTemplate := resolveProblemPath(problemDir, node.Image.RootFSTemplate)
		if !isUnderDir(rootFSTemplate, problemDir) {
			report.add("FAIL", "problem.build_rootfs_template.location", "rootfs template for "+node.Name, "ansible-rootfs rootfs_template must be under the problem directory", rootFSTemplate)
		} else {
			report.add("OK", "problem.build_rootfs_template.location", "rootfs template for "+node.Name, "ansible-rootfs rootfs_template is under the problem directory", rootFSTemplate)
		}
		checkReadablePath(report, "problem.build_base_rootfs", "build rootfs for "+node.Name, baseRootFS, "build base rootfs is readable")
		if err := readableRegularFile(playbook); err != nil {
			report.add("FAIL", "problem.build_playbook", "build playbook for "+node.Name, "ansible-rootfs playbook is not readable", fmt.Sprintf("%s: %v", playbook, err))
		} else if containsAny(playbook, "TODO:") {
			report.add("WARN", "problem.build_playbook.placeholder", playbook, "ansible-rootfs playbook still contains TODO markers")
		} else {
			if !isUnderDir(playbook, problemDir) {
				report.add("WARN", "problem.build_playbook.location", playbook, "ansible-rootfs playbook points outside this problem directory")
			}
			report.add("OK", "problem.build_playbook", playbook, "ansible-rootfs playbook is readable")
		}
	}
}

func checkAnsibleRootFSTemplatePath(report *ValidationReport, subject, path string) {
	info, err := os.Stat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			report.add("FAIL", "problem.rootfs_template", subject, "rootfs template exists but is not a regular file", path)
			return
		}
		report.add("OK", "problem.rootfs_template", subject, "rootfs template is readable", path)
		return
	}
	if os.IsNotExist(err) {
		report.add("WARN", "problem.rootfs_template", subject, "rootfs template does not exist yet; ansible-rootfs build will create it", path)
		return
	}
	report.add("FAIL", "problem.rootfs_template", subject, "rootfs template could not be inspected", fmt.Sprintf("%s: %v", path, err))
}

func validateCleanupScript(report *ValidationReport, problemDir string) {
	path := filepath.Join(problemDir, "scripts", "cleanup.sh")
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			report.add("WARN", "problem.cleanup_script", path, "cleanup.sh is missing; optional cleanup hook will be skipped")
			return
		}
		report.add("WARN", "problem.cleanup_script", path, "cleanup.sh is not accessible", err.Error())
		return
	}
	if err := executableRegularFile(path); err != nil {
		report.add("WARN", "problem.cleanup_script", path, "cleanup.sh is not executable", err.Error())
		return
	}
	if containsAny(path, "TODO:") {
		report.add("WARN", "problem.cleanup_script.placeholder", path, "cleanup.sh still contains TODO markers")
	}
	validateScriptShebang(report, "problem.cleanup_script.shebang", path, false)
	report.add("OK", "problem.cleanup_script", path, "cleanup.sh is executable")
}

func validateTopologyAuthoringHints(report *ValidationReport, p *model.Problem) {
	topology := p.EffectiveTopology()
	if len(topology.Networks) == 0 || len(topology.Nodes) == 0 {
		return
	}
	usedNetworks := map[string]int{}
	for _, node := range topology.Nodes {
		for _, iface := range node.Interfaces {
			usedNetworks[iface.Network]++
		}
	}
	for _, network := range topology.Networks {
		if usedNetworks[network.Name] == 0 {
			report.add("WARN", "problem.topology.network_unused", network.Name, "topology network is not attached to any node interface")
		}
	}
}

func validateScriptShebang(report *ValidationReport, id, path string, required bool) {
	if filepath.Ext(path) != ".sh" {
		return
	}
	has, err := fileHasShebang(path)
	if err != nil {
		report.add("WARN", id, path, "script shebang could not be inspected", err.Error())
		return
	}
	if has {
		return
	}
	status := "WARN"
	message := "script does not start with a shebang; direct execution may fail"
	if required {
		status = "FAIL"
		message = "script does not start with a shebang; scoring executes it directly"
	}
	report.add(status, id, path, message)
}

func checkReadablePath(report *ValidationReport, id, subject, path, okMessage string) {
	if err := readableRegularFile(path); err != nil {
		report.add("FAIL", id, subject, "required file is not readable", fmt.Sprintf("%s: %v", path, err))
		return
	}
	report.add("OK", id, subject, okMessage, path)
}

func resolveProblemPath(problemDir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(problemDir, path)
}

func readableRegularFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return f.Close()
}

func executableRegularFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("is not a regular file")
	}
	if info.Mode()&0111 == 0 {
		return fmt.Errorf("file is not executable")
	}
	return nil
}

func containsAny(path string, needles ...string) bool {
	b, err := readRegularFileLimited(path, maxValidationTextBytes)
	if err != nil {
		return false
	}
	s := string(b)
	for _, needle := range needles {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func readRegularFileLimited(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("is not a regular file")
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file is too large: %d bytes > %d bytes", info.Size(), maxBytes)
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
		return nil, fmt.Errorf("file is too large: exceeds %d bytes", maxBytes)
	}
	return b, nil
}

func fileHasShebang(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var b [2]byte
	n, err := io.ReadFull(f, b[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false, err
	}
	return n == 2 && b[0] == '#' && b[1] == '!', nil
}

func isUnderDir(path, dir string) bool {
	path, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && rel != ".."
}
