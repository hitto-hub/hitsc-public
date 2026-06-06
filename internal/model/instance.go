package model

import "fmt"

type InstanceStatus string

const (
	StatusCreated       InstanceStatus = "CREATED"
	StatusStarting      InstanceStatus = "STARTING"
	StatusRunning       InstanceStatus = "RUNNING"
	StatusStopping      InstanceStatus = "STOPPING"
	StatusStopped       InstanceStatus = "STOPPED"
	StatusResetting     InstanceStatus = "RESETTING"
	StatusDestroyed     InstanceStatus = "DESTROYED"
	StatusError         InstanceStatus = "ERROR"
	StatusNetworkFailed InstanceStatus = "NETWORK_FAILED"
)

type InstanceState struct {
	InstanceID            string               `json:"instance_id"`
	TicketID              string               `json:"ticket_id"`
	ProblemID             string               `json:"problem_id"`
	NodeName              string               `json:"node_name,omitempty"`
	Status                InstanceStatus       `json:"status"`
	Worker                string               `json:"worker"`
	Generation            int                  `json:"generation"`
	RootFSPath            string               `json:"rootfs_path"`
	DrivePathOnHost       string               `json:"drive_path_on_host,omitempty"`
	RuntimeDir            string               `json:"runtime_dir,omitempty"`
	SnapshotID            string               `json:"snapshot_id,omitempty"`
	SnapshotProfile       string               `json:"snapshot_profile,omitempty"`
	SnapshotReadyPoint    string               `json:"snapshot_ready_point,omitempty"`
	SnapshotRootFS        string               `json:"snapshot_rootfs,omitempty"`
	SnapshotPath          string               `json:"snapshot_path,omitempty"`
	SnapshotMemory        string               `json:"snapshot_memory,omitempty"`
	SnapshotIdentityDrive string               `json:"snapshot_identity_drive,omitempty"`
	KernelPath            string               `json:"kernel_path"`
	SocketPath            string               `json:"socket_path"`
	ConfigPath            string               `json:"config_path"`
	StdoutLog             string               `json:"stdout_log"`
	StdoutLogOffset       int64                `json:"stdout_log_offset,omitempty"`
	StderrLog             string               `json:"stderr_log"`
	StderrLogOffset       int64                `json:"stderr_log_offset,omitempty"`
	MetricsFIFO           string               `json:"metrics_fifo,omitempty"`
	Namespace             string               `json:"namespace,omitempty"`
	BridgeName            string               `json:"bridge_name,omitempty"`
	TapName               string               `json:"tap_name"`
	GuestMAC              string               `json:"guest_mac"`
	GuestIP               string               `json:"guest_ip"`
	HostIP                string               `json:"host_ip"`
	Prefix                int                  `json:"prefix"`
	SSHUser               string               `json:"ssh_user"`
	SSHPort               int                  `json:"ssh_port"`
	SSHPassword           string               `json:"ssh_password,omitempty"`
	ExtraDrives           []InstanceDriveState `json:"extra_drives,omitempty"`
	NICs                  []InstanceNICState   `json:"nics,omitempty"`
	PublishedPorts        []PublishedPortState `json:"published_ports,omitempty"`
	PID                   int                  `json:"pid,omitempty"`
	CreatedAt             string               `json:"created_at"`
	StartedAt             string               `json:"started_at,omitempty"`
	StoppedAt             string               `json:"stopped_at,omitempty"`
	DestroyedAt           string               `json:"destroyed_at,omitempty"`
}

const (
	IdentityDriveID   = "identity"
	IdentityDriveName = "identity.ext4"
	IdentityEnvName   = "identity.env"
)

const (
	SnapshotProfileFast     = "snapshot-fast"
	SnapshotProfileReunique = "snapshot-reunique"
	SnapshotProfileStrict   = "snapshot-strict"

	SnapshotReadyPointSSH             = "ssh_ready"
	SnapshotReadyPointReuniqueWaiting = "reunique_waiting"
	ReuniqueWaitingMarker             = "HITSC_REUNIQUE_WAITING"
	ReuniqueReadyMarker               = "HITSC_REUNIQUE_READY"
)

type InstanceDriveState struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	PathOnHost string `json:"path_on_host,omitempty"`
	ReadOnly   bool   `json:"read_only,omitempty"`
}

func ValidateDriveID(id string) error {
	if id == "" {
		return fmt.Errorf("drive id is empty")
	}
	for _, r := range id {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			continue
		}
		return fmt.Errorf("drive id %q contains unsafe characters", id)
	}
	return nil
}

type PublishedPortStatus string

const (
	PublishedPortReserved PublishedPortStatus = "RESERVED"
	PublishedPortActive   PublishedPortStatus = "ACTIVE"
	PublishedPortReleased PublishedPortStatus = "RELEASED"
)

type PublishedPortState struct {
	ID            string              `json:"id"`
	TicketID      string              `json:"ticket_id"`
	InstanceID    string              `json:"instance_id"`
	NodeName      string              `json:"node_name,omitempty"`
	Name          string              `json:"name"`
	Protocol      string              `json:"protocol"`
	BindAddr      string              `json:"bind_addr"`
	PublishedPort int                 `json:"published_port"`
	TargetIP      string              `json:"target_ip"`
	TargetPort    int                 `json:"target_port"`
	HostIP        string              `json:"host_ip"`
	Namespace     string              `json:"namespace"`
	Status        PublishedPortStatus `json:"status"`
	CreatedAt     string              `json:"created_at"`
	ReleasedAt    string              `json:"released_at,omitempty"`
}

type InstanceNICState struct {
	Name       string `json:"name"`
	Network    string `json:"network"`
	BridgeName string `json:"bridge_name"`
	TapName    string `json:"tap_name"`
	GuestMAC   string `json:"guest_mac"`
	GuestIP    string `json:"guest_ip"`
	HostIP     string `json:"host_ip,omitempty"`
	CIDR       string `json:"cidr"`
	Prefix     int    `json:"prefix"`
	Gateway    string `json:"gateway,omitempty"`
	Management bool   `json:"management,omitempty"`
}

type ScoreResult string

const (
	ScorePass    ScoreResult = "PASS"
	ScoreFail    ScoreResult = "FAIL"
	ScoreError   ScoreResult = "ERROR"
	ScoreTimeout ScoreResult = "TIMEOUT"
)

type ScoreAttempt struct {
	ID         string      `json:"id"`
	TicketID   string      `json:"ticket_id"`
	InstanceID string      `json:"instance_id"`
	Result     ScoreResult `json:"result"`
	Score      int         `json:"score"`
	ExitCode   int         `json:"exit_code"`
	Stdout     string      `json:"stdout,omitempty"`
	Stderr     string      `json:"stderr,omitempty"`
	Message    string      `json:"message,omitempty"`
	StartedAt  string      `json:"started_at"`
	FinishedAt string      `json:"finished_at"`
}

type NetworkVerifyResult struct {
	TapExists        bool   `json:"tap_exists"`
	TapUp            bool   `json:"tap_up"`
	BridgeName       string `json:"bridge_name,omitempty"`
	BridgeExists     bool   `json:"bridge_exists,omitempty"`
	BridgeUp         bool   `json:"bridge_up,omitempty"`
	HostIPAssigned   bool   `json:"host_ip_assigned"`
	RouteDevMatches  bool   `json:"route_dev_matches"`
	ConfigTapMatches bool   `json:"config_tap_matches"`
	ExpectedTapName  string `json:"expected_tap_name"`
	ActualRouteDev   string `json:"actual_route_dev,omitempty"`
	HostIP           string `json:"host_ip"`
	GuestIP          string `json:"guest_ip"`
	Prefix           int    `json:"prefix"`
}

type ReadinessResult struct {
	SSHReachable   bool   `json:"ssh_reachable"`
	Address        string `json:"address"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Message        string `json:"message,omitempty"`
}
