-- HITSC opens metadata/ as 0700 and hitsc.sqlite3 as 0600.
-- MVP may store ssh_password in plaintext for local Firecracker practice.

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
