package model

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
	InstanceID     string               `json:"instance_id"`
	TicketID       string               `json:"ticket_id"`
	ProblemID      string               `json:"problem_id"`
	NodeName       string               `json:"node_name,omitempty"`
	Status         InstanceStatus       `json:"status"`
	Worker         string               `json:"worker"`
	Generation     int                  `json:"generation"`
	RootFSPath     string               `json:"rootfs_path"`
	KernelPath     string               `json:"kernel_path"`
	SocketPath     string               `json:"socket_path"`
	ConfigPath     string               `json:"config_path"`
	StdoutLog      string               `json:"stdout_log"`
	StderrLog      string               `json:"stderr_log"`
	MetricsFIFO    string               `json:"metrics_fifo,omitempty"`
	Namespace      string               `json:"namespace,omitempty"`
	BridgeName     string               `json:"bridge_name,omitempty"`
	TapName        string               `json:"tap_name"`
	GuestMAC       string               `json:"guest_mac"`
	GuestIP        string               `json:"guest_ip"`
	HostIP         string               `json:"host_ip"`
	Prefix         int                  `json:"prefix"`
	SSHUser        string               `json:"ssh_user"`
	SSHPort        int                  `json:"ssh_port"`
	SSHPassword    string               `json:"ssh_password,omitempty"`
	NICs           []InstanceNICState   `json:"nics,omitempty"`
	PublishedPorts []PublishedPortState `json:"published_ports,omitempty"`
	PID            int                  `json:"pid,omitempty"`
	CreatedAt      string               `json:"created_at"`
	StartedAt      string               `json:"started_at,omitempty"`
	StoppedAt      string               `json:"stopped_at,omitempty"`
	DestroyedAt    string               `json:"destroyed_at,omitempty"`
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
