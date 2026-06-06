package snapshot

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/safety"
)

const (
	LatestID                  = "latest"
	RootFSName                = "rootfs.ext4"
	StateName                 = "snapshot.state"
	MemoryName                = "snapshot.mem"
	MetadataName              = "metadata.json"
	LatestFileName            = "latest"
	ProfileFast               = model.SnapshotProfileFast
	ProfileReunique           = model.SnapshotProfileReunique
	ProfileStrict             = model.SnapshotProfileStrict
	DefaultProfile            = ProfileFast
	ReadyPointSSH             = model.SnapshotReadyPointSSH
	ReadyPointReuniqueWaiting = model.SnapshotReadyPointReuniqueWaiting
	ReuniqueWaitingMarker     = model.ReuniqueWaitingMarker
	DefaultReadyPoint         = ReadyPointSSH
)

type Metadata struct {
	SchemaVersion           int            `json:"schema_version,omitempty"`
	SnapshotID              string         `json:"snapshot_id"`
	ProblemID               string         `json:"problem_id"`
	ProblemVersion          string         `json:"problem_version,omitempty"`
	Profile                 string         `json:"profile,omitempty"`
	ReadyPoint              string         `json:"ready_point"`
	TopologySHA256          string         `json:"topology_sha256,omitempty"`
	KernelPath              string         `json:"kernel_path"`
	KernelSHA256            string         `json:"kernel_sha256"`
	RootFSBasePath          string         `json:"rootfs_base_path"`
	RootFSBaseSHA256        string         `json:"rootfs_base_sha256"`
	RootFSSnapshotPath      string         `json:"rootfs_snapshot_path"`
	RootFSSnapshotSHA256    string         `json:"rootfs_snapshot_sha256"`
	FirecrackerVersion      string         `json:"firecracker_version"`
	VCPU                    int            `json:"vcpu"`
	MemoryMiB               int            `json:"memory_mib"`
	DrivePathOnHost         string         `json:"drive_path_on_host"`
	IdentityDrivePath       string         `json:"identity_drive_path,omitempty"`
	IdentityDrivePathOnHost string         `json:"identity_drive_path_on_host,omitempty"`
	SnapshotPath            string         `json:"snapshot_path"`
	MemoryPath              string         `json:"memory_path"`
	Nodes                   []NodeMetadata `json:"nodes,omitempty"`
	CreatedAt               string         `json:"created_at"`
}

type NodeMetadata struct {
	Name                    string        `json:"name"`
	KernelPath              string        `json:"kernel_path"`
	KernelSHA256            string        `json:"kernel_sha256"`
	RootFSBasePath          string        `json:"rootfs_base_path"`
	RootFSBaseSHA256        string        `json:"rootfs_base_sha256"`
	RootFSSnapshotPath      string        `json:"rootfs_snapshot_path"`
	RootFSSnapshotSHA256    string        `json:"rootfs_snapshot_sha256"`
	VCPU                    int           `json:"vcpu"`
	MemoryMiB               int           `json:"memory_mib"`
	DrivePathOnHost         string        `json:"drive_path_on_host"`
	IdentityDrivePath       string        `json:"identity_drive_path,omitempty"`
	IdentityDrivePathOnHost string        `json:"identity_drive_path_on_host,omitempty"`
	SnapshotPath            string        `json:"snapshot_path"`
	MemoryPath              string        `json:"memory_path"`
	NICs                    []NICMetadata `json:"nics,omitempty"`
}

type NICMetadata struct {
	Name       string `json:"name"`
	Network    string `json:"network,omitempty"`
	GuestMAC   string `json:"guest_mac"`
	GuestIP    string `json:"guest_ip"`
	Management bool   `json:"management,omitempty"`
}

type Resolved struct {
	Metadata      Metadata
	Dir           string
	RootFS        string
	State         string
	Memory        string
	IdentityDrive string
	Nodes         map[string]ResolvedNode
}

type ResolvedNode struct {
	RootFS        string
	State         string
	Memory        string
	IdentityDrive string
}

func Resolve(cfg config.Config, problemID string) (*Resolved, error) {
	if err := safety.ValidateID("problem_id", problemID); err != nil {
		return nil, err
	}
	if cfg.SnapshotRootFS != "" || cfg.SnapshotState != "" || cfg.SnapshotMemory != "" {
		if cfg.SnapshotRootFS == "" || cfg.SnapshotState == "" || cfg.SnapshotMemory == "" {
			return nil, fmt.Errorf("HITSC_SNAPSHOT_ROOTFS, HITSC_SNAPSHOT_STATE, and HITSC_SNAPSHOT_MEM must be set together")
		}
		return &Resolved{
			Metadata: Metadata{
				SnapshotID:              "manual",
				ProblemID:               problemID,
				Profile:                 profileFromConfig(cfg),
				ReadyPoint:              readyPointFromConfig(cfg),
				RootFSSnapshotPath:      cfg.SnapshotRootFS,
				SnapshotPath:            cfg.SnapshotState,
				MemoryPath:              cfg.SnapshotMemory,
				DrivePathOnHost:         RootFSName,
				IdentityDrivePath:       cfg.SnapshotIdentityDrive,
				IdentityDrivePathOnHost: identityDrivePathOnHost(cfg.SnapshotIdentityDrive),
			},
			Dir:           filepath.Dir(cfg.SnapshotState),
			RootFS:        cfg.SnapshotRootFS,
			State:         cfg.SnapshotState,
			Memory:        cfg.SnapshotMemory,
			IdentityDrive: cfg.SnapshotIdentityDrive,
		}, nil
	}

	snapshotID := strings.TrimSpace(cfg.SnapshotID)
	if snapshotID == "" {
		snapshotID = LatestID
	}
	if snapshotID == LatestID {
		id, err := readLatestID(cfg, problemID)
		if err != nil {
			return nil, err
		}
		snapshotID = id
	}
	if err := safety.ValidateID("snapshot_id", snapshotID); err != nil {
		return nil, err
	}
	dir, err := SnapshotDir(cfg, problemID, snapshotID)
	if err != nil {
		return nil, err
	}
	meta, err := ReadMetadata(filepath.Join(dir, MetadataName))
	if err != nil {
		return nil, err
	}
	normalizeResolvedMetadata(&meta)
	if cfg.SnapshotProfile != "" && meta.Profile != cfg.SnapshotProfile {
		return nil, fmt.Errorf("snapshot profile %q does not match requested profile %q", meta.Profile, cfg.SnapshotProfile)
	}
	rootfs := filepath.Join(dir, RootFSName)
	state := filepath.Join(dir, StateName)
	memory := filepath.Join(dir, MemoryName)
	identityDrive := resolveArtifactPath(dir, meta.IdentityDrivePath)
	nodes := map[string]ResolvedNode{}
	for _, node := range meta.Nodes {
		rootfsPath := resolveArtifactPath(dir, node.RootFSSnapshotPath)
		statePath := resolveArtifactPath(dir, node.SnapshotPath)
		memoryPath := resolveArtifactPath(dir, node.MemoryPath)
		identityDrivePath := resolveArtifactPath(dir, node.IdentityDrivePath)
		if rootfsPath == "" {
			rootfsPath = filepath.Join(dir, node.Name, RootFSName)
		}
		if statePath == "" {
			statePath = filepath.Join(dir, node.Name, StateName)
		}
		if memoryPath == "" {
			memoryPath = filepath.Join(dir, node.Name, MemoryName)
		}
		nodes[node.Name] = ResolvedNode{RootFS: rootfsPath, State: statePath, Memory: memoryPath, IdentityDrive: identityDrivePath}
	}
	return &Resolved{
		Metadata:      meta,
		Dir:           dir,
		RootFS:        rootfs,
		State:         state,
		Memory:        memory,
		IdentityDrive: identityDrive,
		Nodes:         nodes,
	}, nil
}

func normalizeResolvedMetadata(meta *Metadata) {
	if meta == nil {
		return
	}
	if meta.Profile == "" {
		meta.Profile = profileForReadyPoint(meta.ReadyPoint)
	}
	if meta.ReadyPoint == "" {
		meta.ReadyPoint = readyPointForProfile(meta.Profile)
	}
}

func profileFromConfig(cfg config.Config) string {
	if cfg.SnapshotProfile != "" {
		return cfg.SnapshotProfile
	}
	if cfg.SnapshotReadyPoint != "" {
		return profileForReadyPoint(cfg.SnapshotReadyPoint)
	}
	return "manual"
}

func readyPointFromConfig(cfg config.Config) string {
	if cfg.SnapshotReadyPoint != "" {
		return cfg.SnapshotReadyPoint
	}
	if cfg.SnapshotProfile != "" {
		return readyPointForProfile(cfg.SnapshotProfile)
	}
	return "manual"
}

type ValidateOptions struct {
	CheckHashes bool
}

func (r *Resolved) ValidateForProblem(p *model.Problem, opts ValidateOptions) error {
	if r == nil {
		return fmt.Errorf("snapshot is not resolved")
	}
	meta := r.Metadata
	if meta.ProblemID != p.ID {
		return fmt.Errorf("snapshot problem_id %q does not match problem %q", meta.ProblemID, p.ID)
	}
	if meta.ProblemVersion != "" && p.Version != "" && meta.ProblemVersion != p.Version {
		return fmt.Errorf("snapshot problem_version %q does not match problem version %q", meta.ProblemVersion, p.Version)
	}
	if meta.TopologySHA256 != "" {
		topologyHash, err := topologySHA256(p)
		if err != nil {
			return err
		}
		if meta.TopologySHA256 != topologyHash {
			return fmt.Errorf("snapshot topology hash does not match current problem.yaml; prepare a new snapshot")
		}
	}
	if p.IsMultiVM() {
		return r.validateMultiVM(p, opts)
	}
	return r.validateSingleVM(p, opts)
}

func (r *Resolved) validateSingleVM(p *model.Problem, opts ValidateOptions) error {
	if len(r.Metadata.Nodes) > 0 {
		return fmt.Errorf("snapshot contains node artifacts but problem %s is single-VM", p.ID)
	}
	if r.Metadata.VCPU != 0 && r.Metadata.VCPU != p.Runtime.VCPU {
		return fmt.Errorf("snapshot vcpu %d does not match problem vcpu %d", r.Metadata.VCPU, p.Runtime.VCPU)
	}
	if r.Metadata.MemoryMiB != 0 && r.Metadata.MemoryMiB != p.Runtime.MemoryMiB {
		return fmt.Errorf("snapshot memory_mib %d does not match problem memory_mib %d", r.Metadata.MemoryMiB, p.Runtime.MemoryMiB)
	}
	for label, path := range map[string]string{
		"snapshot rootfs": r.RootFS,
		"snapshot state":  r.State,
		"snapshot memory": r.Memory,
	} {
		if err := requireRegularFile(label, path); err != nil {
			return err
		}
	}
	if r.Metadata.IdentityDrivePath != "" {
		if err := requireRegularFile("snapshot identity drive", r.IdentityDrive); err != nil {
			return err
		}
	}
	if opts.CheckHashes {
		if err := validateHash("kernel", p.Image.Kernel, r.Metadata.KernelSHA256); err != nil {
			return err
		}
		if err := validateHash("rootfs template", p.Image.RootFSTemplate, r.Metadata.RootFSBaseSHA256); err != nil {
			return err
		}
		if err := validateHash("snapshot rootfs", r.RootFS, r.Metadata.RootFSSnapshotSHA256); err != nil {
			return err
		}
	}
	return nil
}

func (r *Resolved) validateMultiVM(p *model.Problem, opts ValidateOptions) error {
	if len(r.Metadata.Nodes) == 0 {
		return fmt.Errorf("snapshot does not contain node artifacts for multi-VM problem %s", p.ID)
	}
	if len(r.Metadata.Nodes) != len(p.Topology.Nodes) {
		return fmt.Errorf("snapshot node count %d does not match problem node count %d", len(r.Metadata.Nodes), len(p.Topology.Nodes))
	}
	metaByName := map[string]NodeMetadata{}
	for _, node := range r.Metadata.Nodes {
		metaByName[node.Name] = node
	}
	for _, node := range p.Topology.Nodes {
		meta, ok := metaByName[node.Name]
		if !ok {
			return fmt.Errorf("snapshot is missing node %q", node.Name)
		}
		if meta.VCPU != 0 && meta.VCPU != node.Runtime.VCPU {
			return fmt.Errorf("snapshot node %s vcpu %d does not match problem vcpu %d", node.Name, meta.VCPU, node.Runtime.VCPU)
		}
		if meta.MemoryMiB != 0 && meta.MemoryMiB != node.Runtime.MemoryMiB {
			return fmt.Errorf("snapshot node %s memory_mib %d does not match problem memory_mib %d", node.Name, meta.MemoryMiB, node.Runtime.MemoryMiB)
		}
		paths, ok := r.Nodes[node.Name]
		if !ok {
			return fmt.Errorf("snapshot node %s paths are not resolved", node.Name)
		}
		for label, path := range map[string]string{
			"snapshot node rootfs": paths.RootFS,
			"snapshot node state":  paths.State,
			"snapshot node memory": paths.Memory,
		} {
			if err := requireRegularFile(label+" "+node.Name, path); err != nil {
				return err
			}
		}
		if meta.IdentityDrivePath != "" {
			if err := requireRegularFile("snapshot node identity drive "+node.Name, paths.IdentityDrive); err != nil {
				return err
			}
		}
		if opts.CheckHashes {
			if err := validateHash("kernel "+node.Name, node.Image.Kernel, meta.KernelSHA256); err != nil {
				return err
			}
			if err := validateHash("rootfs template "+node.Name, node.Image.RootFSTemplate, meta.RootFSBaseSHA256); err != nil {
				return err
			}
			if err := validateHash("snapshot rootfs "+node.Name, paths.RootFS, meta.RootFSSnapshotSHA256); err != nil {
				return err
			}
		}
	}
	return nil
}

func topologySHA256(p *model.Problem) (string, error) {
	b, err := json.Marshal(p.EffectiveTopology())
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum[:]), nil
}

func validateHash(label, path, want string) error {
	if want == "" {
		return nil
	}
	got, err := fileSHA256(path)
	if err != nil {
		return fmt.Errorf("%s hash check failed: %w", label, err)
	}
	if got != want {
		return fmt.Errorf("%s hash %s does not match snapshot metadata %s", label, got, want)
	}
	return nil
}

func requireRegularFile(label, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s is not readable: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file: %s", label, path)
	}
	return nil
}

func resolveArtifactPath(baseDir, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(baseDir, path)
}

func identityDrivePathOnHost(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	return model.IdentityDriveName
}

func ProblemSnapshotsDir(cfg config.Config, problemID string) (string, error) {
	if err := safety.ValidateID("problem_id", problemID); err != nil {
		return "", err
	}
	return safety.SafeJoin(cfg.SnapshotsDir(), problemID)
}

func SnapshotDir(cfg config.Config, problemID, snapshotID string) (string, error) {
	if err := safety.ValidateID("problem_id", problemID); err != nil {
		return "", err
	}
	if err := safety.ValidateID("snapshot_id", snapshotID); err != nil {
		return "", err
	}
	return safety.SafeJoin(cfg.SnapshotsDir(), problemID, snapshotID)
}

func ReadMetadata(path string) (Metadata, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Metadata{}, err
	}
	var meta Metadata
	if err := json.Unmarshal(b, &meta); err != nil {
		return Metadata{}, err
	}
	return meta, nil
}

func WriteMetadata(path string, meta Metadata) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0600)
}

func WriteLatest(cfg config.Config, problemID, snapshotID string) error {
	dir, err := ProblemSnapshotsDir(cfg, problemID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, LatestFileName), []byte(snapshotID+"\n"), 0600)
}

func readLatestID(cfg config.Config, problemID string) (string, error) {
	dir, err := ProblemSnapshotsDir(cfg, problemID)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(dir, LatestFileName))
	if err != nil {
		return "", fmt.Errorf("snapshot latest is not available for problem %s: %w", problemID, err)
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return "", fmt.Errorf("snapshot latest is empty for problem %s", problemID)
	}
	return id, nil
}
