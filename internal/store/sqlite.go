package store

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func Open(cfg config.Config) (*Store, error) {
	if err := os.MkdirAll(cfg.MetadataDir(), 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(cfg.MetadataDir(), 0700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(cfg.MetadataDir(), "hitsc.sqlite3")
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.Migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := os.Chmod(dbPath, 0600); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func sqliteDSN(dbPath string) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "foreign_keys(ON)")
	return dbPath + "?" + q.Encode()
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Migrate() error {
	if err := s.renameLegacyInstancesIfNeeded(); err != nil {
		return err
	}
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	if err := s.ensureColumn("instances", "namespace_name", "TEXT"); err != nil {
		return err
	}
	return s.ensureColumn("instances", "bridge_name", "TEXT")
}

func (s *Store) UpsertProblem(p *model.Problem) error {
	now := time.Now().Format(time.RFC3339)
	_, err := s.db.Exec(`
INSERT INTO problems (
  id, title, version, problem_dir, kernel_path, rootfs_template_path,
  default_vcpu, default_memory_mib, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  title=excluded.title,
  version=excluded.version,
  problem_dir=excluded.problem_dir,
  kernel_path=excluded.kernel_path,
  rootfs_template_path=excluded.rootfs_template_path,
  default_vcpu=excluded.default_vcpu,
  default_memory_mib=excluded.default_memory_mib,
  updated_at=excluded.updated_at
`, p.ID, p.Title, p.Version, p.ProblemDir, p.Image.Kernel, p.Image.RootFSTemplate, p.Runtime.VCPU, p.Runtime.MemoryMiB, now, now)
	return err
}

func (s *Store) UpsertUser(user model.User) error {
	_, err := s.db.Exec(`
INSERT INTO users (id, display_name, created_at)
VALUES (?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  display_name=excluded.display_name
`, user.ID, user.DisplayName, user.CreatedAt)
	return err
}

func (s *Store) InsertTicket(ticket *model.Ticket) error {
	_, err := s.db.Exec(`
INSERT INTO tickets (
  id, problem_id, problem_version, assigned_user_id, status, purpose,
  created_at, assigned_at, started_at, solved_at, closed_at, expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, ticket.ID, ticket.ProblemID, nullableText(ticket.ProblemVersion), nullableText(ticket.AssignedUserID), string(ticket.Status), nullableText(ticket.Purpose),
		ticket.CreatedAt, ticket.AssignedAt, ticket.StartedAt, ticket.SolvedAt, ticket.ClosedAt, ticket.ExpiresAt)
	return err
}

func (s *Store) UpsertTicket(ticket *model.Ticket) error {
	_, err := s.db.Exec(`
INSERT INTO tickets (
  id, problem_id, problem_version, assigned_user_id, status, purpose,
  created_at, assigned_at, started_at, solved_at, closed_at, expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  problem_id=excluded.problem_id,
  problem_version=excluded.problem_version,
  assigned_user_id=excluded.assigned_user_id,
  status=excluded.status,
  purpose=excluded.purpose,
  assigned_at=excluded.assigned_at,
  started_at=excluded.started_at,
  solved_at=excluded.solved_at,
  closed_at=excluded.closed_at,
  expires_at=excluded.expires_at
`, ticket.ID, ticket.ProblemID, nullableText(ticket.ProblemVersion), nullableText(ticket.AssignedUserID), string(ticket.Status), nullableText(ticket.Purpose),
		ticket.CreatedAt, ticket.AssignedAt, ticket.StartedAt, ticket.SolvedAt, ticket.ClosedAt, ticket.ExpiresAt)
	return err
}

func (s *Store) GetTicket(id string) (*model.Ticket, error) {
	row := s.db.QueryRow(`
SELECT id, problem_id, COALESCE(problem_version, ''), COALESCE(assigned_user_id, ''),
       status, COALESCE(purpose, ''), created_at, COALESCE(assigned_at, ''),
       COALESCE(started_at, ''), COALESCE(solved_at, ''), COALESCE(closed_at, ''),
       COALESCE(expires_at, '')
FROM tickets WHERE id = ?`, id)
	var ticket model.Ticket
	var status string
	if err := row.Scan(&ticket.ID, &ticket.ProblemID, &ticket.ProblemVersion, &ticket.AssignedUserID,
		&status, &ticket.Purpose, &ticket.CreatedAt, &ticket.AssignedAt, &ticket.StartedAt,
		&ticket.SolvedAt, &ticket.ClosedAt, &ticket.ExpiresAt); err != nil {
		return nil, err
	}
	ticket.Status = model.TicketStatus(status)
	return &ticket, nil
}

// TODO(hitsc): Accept a status filter parameter (all, active-only, closed-only)
// to support `ticket list` vs `ticket list --all` vs `ticket list --closed`.
// Also add a DeleteTicket method for `ticket purge`.
// See docs/design/ticket-lifecycle.md.
func (s *Store) ListTickets(userID string) ([]model.Ticket, error) {
	query := `
SELECT id, problem_id, COALESCE(problem_version, ''), COALESCE(assigned_user_id, ''),
       status, COALESCE(purpose, ''), created_at, COALESCE(assigned_at, ''),
       COALESCE(started_at, ''), COALESCE(solved_at, ''), COALESCE(closed_at, ''),
       COALESCE(expires_at, '')
FROM tickets`
	var args []any
	if userID != "" {
		query += ` WHERE assigned_user_id = ?`
		args = append(args, userID)
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Ticket
	for rows.Next() {
		var ticket model.Ticket
		var status string
		if err := rows.Scan(&ticket.ID, &ticket.ProblemID, &ticket.ProblemVersion, &ticket.AssignedUserID,
			&status, &ticket.Purpose, &ticket.CreatedAt, &ticket.AssignedAt, &ticket.StartedAt,
			&ticket.SolvedAt, &ticket.ClosedAt, &ticket.ExpiresAt); err != nil {
			return nil, err
		}
		ticket.Status = model.TicketStatus(status)
		out = append(out, ticket)
	}
	return out, rows.Err()
}

func (s *Store) UpsertInstance(i *model.InstanceState) error {
	_, err := s.db.Exec(`
	INSERT INTO instances (
	  id, ticket_id, problem_id, status, worker, generation,
	  rootfs_path, kernel_path, socket_path, config_path, stdout_log, stderr_log, metrics_fifo,
	  namespace_name, bridge_name, tap_name, guest_mac, guest_ip, host_ip, prefix, ssh_user, ssh_port, ssh_password, pid,
	  created_at, started_at, stopped_at, destroyed_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
	  ticket_id=excluded.ticket_id,
	  problem_id=excluded.problem_id,
  status=excluded.status,
  worker=excluded.worker,
  generation=excluded.generation,
  rootfs_path=excluded.rootfs_path,
  kernel_path=excluded.kernel_path,
  socket_path=excluded.socket_path,
  config_path=excluded.config_path,
	  stdout_log=excluded.stdout_log,
	  stderr_log=excluded.stderr_log,
	  metrics_fifo=excluded.metrics_fifo,
	  namespace_name=excluded.namespace_name,
	  bridge_name=excluded.bridge_name,
	  tap_name=excluded.tap_name,
	  guest_mac=excluded.guest_mac,
	  guest_ip=excluded.guest_ip,
  host_ip=excluded.host_ip,
  prefix=excluded.prefix,
  ssh_user=excluded.ssh_user,
  ssh_port=excluded.ssh_port,
  ssh_password=excluded.ssh_password,
  pid=excluded.pid,
  started_at=excluded.started_at,
  stopped_at=excluded.stopped_at,
	  destroyed_at=excluded.destroyed_at
	`, i.InstanceID, i.TicketID, i.ProblemID, string(i.Status), i.Worker, i.Generation,
		i.RootFSPath, i.KernelPath, i.SocketPath, i.ConfigPath, i.StdoutLog, i.StderrLog, i.MetricsFIFO,
		i.Namespace, i.BridgeName, i.TapName, i.GuestMAC, i.GuestIP, i.HostIP, i.Prefix, i.SSHUser, i.SSHPort, i.SSHPassword, nullablePID(i.PID),
		i.CreatedAt, i.StartedAt, i.StoppedAt, i.DestroyedAt)
	return err
}

func (s *Store) GetInstance(id string) (*model.InstanceState, error) {
	row := s.db.QueryRow(instanceSelectSQL+` WHERE id = ?`, id)
	return scanInstance(row)
}

func (s *Store) GetInstanceByTicket(ticketID string) (*model.InstanceState, error) {
	row := s.db.QueryRow(instanceSelectSQL+` WHERE ticket_id = ? AND status != 'DESTROYED' ORDER BY generation DESC LIMIT 1`, ticketID)
	return scanInstance(row)
}

func (s *Store) ListInstances() ([]model.InstanceState, error) {
	rows, err := s.db.Query(instanceSelectSQL + `
WHERE status != 'DESTROYED'
ORDER BY ticket_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.InstanceState
	for rows.Next() {
		i, err := scanInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *i)
	}
	return out, rows.Err()
}

func (s *Store) InsertScoreAttempt(score model.ScoreAttempt) error {
	_, err := s.db.Exec(`
INSERT INTO score_attempts (
  id, ticket_id, instance_id, result, score, exit_code,
  stdout, stderr, message, started_at, finished_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, score.ID, score.TicketID, score.InstanceID, string(score.Result), score.Score, score.ExitCode,
		score.Stdout, score.Stderr, score.Message, score.StartedAt, score.FinishedAt)
	return err
}

func (s *Store) LastScoreAttempt(ticketID string) (*model.ScoreAttempt, error) {
	row := s.db.QueryRow(`
SELECT id, ticket_id, COALESCE(instance_id, ''), result, score, COALESCE(exit_code, -1),
       COALESCE(stdout, ''), COALESCE(stderr, ''), COALESCE(message, ''),
       started_at, COALESCE(finished_at, '')
FROM score_attempts
WHERE ticket_id = ?
ORDER BY started_at DESC, id DESC
LIMIT 1`, ticketID)
	var score model.ScoreAttempt
	var result string
	if err := row.Scan(&score.ID, &score.TicketID, &score.InstanceID, &result, &score.Score, &score.ExitCode,
		&score.Stdout, &score.Stderr, &score.Message, &score.StartedAt, &score.FinishedAt); err != nil {
		return nil, err
	}
	score.Result = model.ScoreResult(result)
	return &score, nil
}

func (s *Store) InsertTicketEvent(event model.TicketEvent) error {
	_, err := s.db.Exec(`
INSERT INTO ticket_events (id, ticket_id, event_type, message, created_at)
VALUES (?, ?, ?, ?, ?)`, event.ID, event.TicketID, event.EventType, event.Message, event.CreatedAt)
	return err
}

func (s *Store) ListTicketEvents(ticketID string, limit int) ([]model.TicketEvent, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`
SELECT id, ticket_id, event_type, COALESCE(message, ''), created_at
FROM ticket_events
WHERE ticket_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?`, ticketID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []model.TicketEvent
	for rows.Next() {
		var event model.TicketEvent
		if err := rows.Scan(&event.ID, &event.TicketID, &event.EventType, &event.Message, &event.CreatedAt); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func (s *Store) UpsertPublishedPort(port model.PublishedPortState) error {
	_, err := s.db.Exec(`
INSERT INTO published_ports (
  id, ticket_id, instance_id, node_name, name, protocol, bind_addr, published_port,
  target_ip, target_port, host_ip, namespace_name, status, created_at, released_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  ticket_id=excluded.ticket_id,
  instance_id=excluded.instance_id,
  node_name=excluded.node_name,
  name=excluded.name,
  protocol=excluded.protocol,
  bind_addr=excluded.bind_addr,
  published_port=excluded.published_port,
  target_ip=excluded.target_ip,
  target_port=excluded.target_port,
  host_ip=excluded.host_ip,
  namespace_name=excluded.namespace_name,
  status=excluded.status,
  released_at=excluded.released_at
`, port.ID, port.TicketID, port.InstanceID, nullableText(port.NodeName), port.Name, port.Protocol, port.BindAddr, port.PublishedPort,
		port.TargetIP, port.TargetPort, port.HostIP, port.Namespace, string(port.Status), port.CreatedAt, nullableText(port.ReleasedAt))
	return err
}

func (s *Store) ListPublishedPortsByTicket(ticketID string, includeReleased bool) ([]model.PublishedPortState, error) {
	query := publishedPortSelectSQL + ` WHERE ticket_id = ?`
	if !includeReleased {
		query += ` AND status != 'RELEASED' AND released_at IS NULL`
	}
	query += ` ORDER BY name, published_port`
	rows, err := s.db.Query(query, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPublishedPorts(rows)
}

func (s *Store) ListAllocatedPublishedPorts() ([]model.PublishedPortState, error) {
	rows, err := s.db.Query(publishedPortSelectSQL + ` WHERE status != 'RELEASED' AND released_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPublishedPorts(rows)
}

func (s *Store) SetPublishedPortsStatusByTicket(ticketID string, status model.PublishedPortStatus) error {
	_, err := s.db.Exec(`
UPDATE published_ports
SET status = ?
WHERE ticket_id = ? AND status != 'RELEASED' AND released_at IS NULL
`, string(status), ticketID)
	return err
}

func (s *Store) ReleasePublishedPortsByTicket(ticketID, releasedAt string) error {
	_, err := s.db.Exec(`
UPDATE published_ports
SET status = 'RELEASED', released_at = ?
WHERE ticket_id = ? AND status != 'RELEASED'
`, releasedAt, ticketID)
	return err
}

func (s *Store) DBPath(cfg config.Config) string {
	return filepath.Join(cfg.MetadataDir(), "hitsc.sqlite3")
}

func scanInstance(scanner interface {
	Scan(dest ...any) error
}) (*model.InstanceState, error) {
	var i model.InstanceState
	var status string
	if err := scanner.Scan(&i.InstanceID, &i.TicketID, &i.ProblemID, &status, &i.Worker, &i.Generation,
		&i.RootFSPath, &i.KernelPath, &i.SocketPath, &i.ConfigPath, &i.StdoutLog, &i.StderrLog, &i.MetricsFIFO,
		&i.Namespace, &i.BridgeName, &i.TapName, &i.GuestMAC, &i.GuestIP, &i.HostIP, &i.Prefix, &i.SSHUser, &i.SSHPort, &i.SSHPassword, &i.PID,
		&i.CreatedAt, &i.StartedAt, &i.StoppedAt, &i.DestroyedAt); err != nil {
		return nil, err
	}
	i.Status = model.InstanceStatus(status)
	return &i, nil
}

func scanPublishedPorts(rows *sql.Rows) ([]model.PublishedPortState, error) {
	var out []model.PublishedPortState
	for rows.Next() {
		port, err := scanPublishedPort(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, port)
	}
	return out, rows.Err()
}

func scanPublishedPort(scanner interface {
	Scan(dest ...any) error
}) (model.PublishedPortState, error) {
	var port model.PublishedPortState
	var status string
	if err := scanner.Scan(&port.ID, &port.TicketID, &port.InstanceID, &port.NodeName, &port.Name,
		&port.Protocol, &port.BindAddr, &port.PublishedPort, &port.TargetIP, &port.TargetPort,
		&port.HostIP, &port.Namespace, &status, &port.CreatedAt, &port.ReleasedAt); err != nil {
		return model.PublishedPortState{}, err
	}
	port.Status = model.PublishedPortStatus(status)
	return port, nil
}

func (s *Store) renameLegacyInstancesIfNeeded() error {
	columns, exists, err := s.tableColumns("instances")
	if err != nil || !exists {
		return err
	}
	if columns["ticket_id"] {
		return nil
	}
	if !columns["team_id"] {
		return nil
	}
	legacyName := fmt.Sprintf("instances_legacy_%d", time.Now().Unix())
	_, err = s.db.Exec("ALTER TABLE instances RENAME TO " + legacyName)
	return err
}

func (s *Store) tableColumns(table string) (map[string]bool, bool, error) {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	columns := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull, pk int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return nil, false, err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return columns, len(columns) > 0, nil
}

func (s *Store) ensureColumn(table, column, definition string) error {
	columns, exists, err := s.tableColumns(table)
	if err != nil || !exists {
		return err
	}
	if columns[column] {
		return nil
	}
	_, err = s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, definition))
	return err
}

func nullablePID(pid int) any {
	if pid == 0 {
		return nil
	}
	return pid
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func IsNotFound(err error) bool {
	return err == sql.ErrNoRows
}

func WrapNotFound(kind, id string, err error) error {
	if IsNotFound(err) {
		return fmt.Errorf("%s %q not found", kind, id)
	}
	return err
}

const instanceSelectSQL = `
SELECT id, ticket_id, problem_id, status, worker, COALESCE(generation, 1),
       rootfs_path, COALESCE(kernel_path, ''), socket_path, config_path,
       COALESCE(stdout_log, ''), COALESCE(stderr_log, ''), COALESCE(metrics_fifo, ''),
       COALESCE(namespace_name, ''), COALESCE(bridge_name, ''),
       COALESCE(tap_name, ''), COALESCE(guest_mac, ''), COALESCE(guest_ip, ''),
       COALESCE(host_ip, ''), COALESCE(prefix, 0), COALESCE(ssh_user, ''),
       COALESCE(ssh_port, 0), COALESCE(ssh_password, ''), COALESCE(pid, 0),
       created_at, COALESCE(started_at, ''), COALESCE(stopped_at, ''), COALESCE(destroyed_at, '')
FROM instances`

const publishedPortSelectSQL = `
SELECT id, ticket_id, instance_id, COALESCE(node_name, ''), name, protocol,
       bind_addr, published_port, target_ip, target_port, COALESCE(host_ip, ''),
       namespace_name, status, created_at, COALESCE(released_at, '')
FROM published_ports`

const schema = `
CREATE TABLE IF NOT EXISTS problems (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  version TEXT,
  problem_dir TEXT NOT NULL,
  kernel_path TEXT NOT NULL,
  rootfs_template_path TEXT NOT NULL,
  default_vcpu INTEGER NOT NULL,
  default_memory_mib INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY,
  display_name TEXT,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tickets (
  id TEXT PRIMARY KEY,
  problem_id TEXT NOT NULL,
  problem_version TEXT,
  assigned_user_id TEXT,
  status TEXT NOT NULL,
  purpose TEXT,
  created_at TEXT NOT NULL,
  assigned_at TEXT,
  started_at TEXT,
  solved_at TEXT,
  closed_at TEXT,
  expires_at TEXT,
  FOREIGN KEY(problem_id) REFERENCES problems(id),
  FOREIGN KEY(assigned_user_id) REFERENCES users(id)
);

CREATE TABLE IF NOT EXISTS instances (
  id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  problem_id TEXT NOT NULL,
  status TEXT NOT NULL,
  worker TEXT NOT NULL,
  generation INTEGER NOT NULL DEFAULT 1,
  rootfs_path TEXT NOT NULL,
  kernel_path TEXT NOT NULL,
  socket_path TEXT NOT NULL,
  config_path TEXT NOT NULL,
  stdout_log TEXT NOT NULL,
  stderr_log TEXT NOT NULL,
  metrics_fifo TEXT,
  namespace_name TEXT,
  bridge_name TEXT,
  tap_name TEXT,
  guest_mac TEXT,
  guest_ip TEXT,
  host_ip TEXT,
  prefix INTEGER,
  ssh_user TEXT,
  ssh_port INTEGER,
  ssh_password TEXT,
  pid INTEGER,
  created_at TEXT NOT NULL,
  started_at TEXT,
  stopped_at TEXT,
  destroyed_at TEXT,
  FOREIGN KEY(ticket_id) REFERENCES tickets(id),
  FOREIGN KEY(problem_id) REFERENCES problems(id)
);

CREATE INDEX IF NOT EXISTS idx_instances_ticket_id ON instances(ticket_id);

CREATE TABLE IF NOT EXISTS score_attempts (
  id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  instance_id TEXT,
  result TEXT NOT NULL,
  score INTEGER NOT NULL,
  exit_code INTEGER,
  stdout TEXT,
  stderr TEXT,
  message TEXT,
  started_at TEXT NOT NULL,
  finished_at TEXT,
  FOREIGN KEY(ticket_id) REFERENCES tickets(id),
  FOREIGN KEY(instance_id) REFERENCES instances(id)
);

CREATE TABLE IF NOT EXISTS ticket_events (
  id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  event_type TEXT NOT NULL,
  message TEXT,
  created_at TEXT NOT NULL,
  FOREIGN KEY(ticket_id) REFERENCES tickets(id)
);

CREATE TABLE IF NOT EXISTS published_ports (
  id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  instance_id TEXT NOT NULL,
  node_name TEXT,
  name TEXT NOT NULL,
  protocol TEXT NOT NULL,
  bind_addr TEXT NOT NULL,
  published_port INTEGER NOT NULL,
  target_ip TEXT NOT NULL,
  target_port INTEGER NOT NULL,
  host_ip TEXT,
  namespace_name TEXT NOT NULL,
  status TEXT NOT NULL,
  created_at TEXT NOT NULL,
  released_at TEXT,
  FOREIGN KEY(ticket_id) REFERENCES tickets(id),
  FOREIGN KEY(instance_id) REFERENCES instances(id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_published_ports_bind
ON published_ports(bind_addr, protocol, published_port)
WHERE released_at IS NULL;
`
