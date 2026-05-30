package model

type TicketStatus string

const (
	TicketOpen      TicketStatus = "OPEN"
	TicketActive    TicketStatus = "ACTIVE"
	TicketSolved    TicketStatus = "SOLVED"
	TicketClosed    TicketStatus = "CLOSED"
	TicketDestroyed TicketStatus = "DESTROYED"
	TicketArchived  TicketStatus = "ARCHIVED"
	TicketError     TicketStatus = "ERROR"
)

type User struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	CreatedAt   string `json:"created_at"`
}

type Ticket struct {
	ID             string       `json:"id"`
	ProblemID      string       `json:"problem_id"`
	ProblemVersion string       `json:"problem_version,omitempty"`
	AssignedUserID string       `json:"assigned_user_id,omitempty"`
	Status         TicketStatus `json:"status"`
	Purpose        string       `json:"purpose,omitempty"`
	CreatedAt      string       `json:"created_at"`
	AssignedAt     string       `json:"assigned_at,omitempty"`
	StartedAt      string       `json:"started_at,omitempty"`
	SolvedAt       string       `json:"solved_at,omitempty"`
	ClosedAt       string       `json:"closed_at,omitempty"`
	ExpiresAt      string       `json:"expires_at,omitempty"`
}

type TicketEvent struct {
	ID        string `json:"id"`
	TicketID  string `json:"ticket_id"`
	EventType string `json:"event_type"`
	Message   string `json:"message,omitempty"`
	CreatedAt string `json:"created_at"`
}

type TicketDetail struct {
	Ticket             *Ticket              `json:"ticket"`
	Instances          []InstanceState      `json:"instances,omitempty"`
	PublishedPorts     []PublishedPortState `json:"published_ports,omitempty"`
	LastScore          *ScoreAttempt        `json:"last_score,omitempty"`
	SSHCommands        map[string]string    `json:"ssh_commands,omitempty"`
	SSHPasswords       map[string]string    `json:"ssh_passwords,omitempty"`
	NetworkDiagnostics *NetworkVerifyResult `json:"network_diagnostics,omitempty"`
}
