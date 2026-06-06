package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/execx"
	"github.com/hitto/hitsc/internal/model"
)

const identityDriveSizeBytes int64 = 2 * 1024 * 1024

func CreateIdentityDrive(path string, values map[string]string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("identity drive path is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".identity-*.ext4")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	defer os.Remove(tmpPath)

	if err := os.Truncate(tmpPath, identityDriveSizeBytes); err != nil {
		return err
	}
	if _, err := execx.Run(30*time.Second, "mkfs.ext4", "-F", "-q", "-L", "HITSC-ID", tmpPath); err != nil {
		return err
	}
	if len(values) > 0 {
		env, err := RenderIdentityEnv(values)
		if err != nil {
			return err
		}
		workDir, err := os.MkdirTemp("", "hitsc-identity-drive.*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(workDir)
		envPath := filepath.Join(workDir, model.IdentityEnvName)
		if err := os.WriteFile(envPath, []byte(env), 0600); err != nil {
			return err
		}
		if err := writeDebugFSFile(tmpPath, envPath, "/"+model.IdentityEnvName, "0100644"); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmpPath, 0644); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func RenderIdentityEnv(values map[string]string) (string, error) {
	keys := make([]string, 0, len(values))
	for key, value := range values {
		if err := validateIdentityEnvPart(key, value); err != nil {
			return "", err
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "%s=%s\n", key, values[key])
	}
	return b.String(), nil
}

func validateIdentityEnvPart(key, value string) error {
	if key == "" {
		return fmt.Errorf("identity env key is empty")
	}
	for _, r := range key {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return fmt.Errorf("identity env key %q contains unsafe characters", key)
		}
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("identity env value for %s contains unsafe characters", key)
	}
	return nil
}
