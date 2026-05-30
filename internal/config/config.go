package config

import (
	"os"
	"path/filepath"
)

const DefaultDataDir = "/var/lib/hitsc-firecracker"

type Config struct {
	DataDir        string
	FirecrackerBin string
	WorkerName     string
}

func FromEnv() Config {
	hostname, _ := os.Hostname()
	return Config{
		DataDir:        envOr("HITSC_DATA_DIR", DefaultDataDir),
		FirecrackerBin: envOr("HITSC_FIRECRACKER_BIN", defaultFirecrackerBin()),
		WorkerName:     envOr("HITSC_WORKER_NAME", hostname),
	}
}

func (c Config) ProblemsDir() string {
	return filepath.Join(c.DataDir, "problems")
}

func (c Config) InstancesDir() string {
	return filepath.Join(c.DataDir, "instances")
}

func (c Config) TicketsDir() string {
	return filepath.Join(c.DataDir, "tickets")
}

func (c Config) MetadataDir() string {
	return filepath.Join(c.DataDir, "metadata")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func defaultFirecrackerBin() string {
	for _, path := range []string{
		"/usr/local/bin/firecracker",
		"/usr/bin/firecracker",
	} {
		if isExecutable(path) {
			return path
		}
	}
	return "firecracker"
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0111 != 0
}
