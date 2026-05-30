package fsutil

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func ConfigureRootSSHPassword(imagePath, password string) error {
	if password == "" {
		return nil
	}
	if strings.ContainsAny(password, "\r\n") {
		return fmt.Errorf("ssh password must not contain newlines")
	}

	workDir, err := os.MkdirTemp("", "hitsc-rootfs-credentials.*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	shadowPath := filepath.Join(workDir, "shadow")
	sshdConfigPath := filepath.Join(workDir, "sshd_config")
	if err := debugfs(imagePath, "dump /etc/shadow "+shadowPath); err != nil {
		return err
	}
	if err := debugfs(imagePath, "dump /etc/ssh/sshd_config "+sshdConfigPath); err != nil {
		return err
	}

	hash, err := opensslPasswordHash(password)
	if err != nil {
		return err
	}
	shadow, err := os.ReadFile(shadowPath)
	if err != nil {
		return err
	}
	shadow, err = setRootPasswordHash(shadow, hash)
	if err != nil {
		return err
	}
	if err := os.WriteFile(shadowPath, shadow, 0600); err != nil {
		return err
	}

	sshdConfig, err := os.ReadFile(sshdConfigPath)
	if err != nil {
		return err
	}
	sshdConfig = setSSHDOption(sshdConfig, "PermitRootLogin", "yes")
	sshdConfig = setSSHDOption(sshdConfig, "PasswordAuthentication", "yes")
	sshdConfig = setSSHDOption(sshdConfig, "PermitEmptyPasswords", "no")
	if err := os.WriteFile(sshdConfigPath, sshdConfig, 0600); err != nil {
		return err
	}

	for _, command := range []string{
		"rm /etc/shadow",
		"write " + shadowPath + " /etc/shadow",
		"sif /etc/shadow mode 0100640",
		"sif /etc/shadow uid 0",
		"sif /etc/shadow gid 42",
		"rm /etc/ssh/sshd_config",
		"write " + sshdConfigPath + " /etc/ssh/sshd_config",
		"sif /etc/ssh/sshd_config mode 0100644",
		"sif /etc/ssh/sshd_config uid 0",
		"sif /etc/ssh/sshd_config gid 0",
	} {
		if err := debugfs(imagePath, command); err != nil {
			return err
		}
	}
	return nil
}

func opensslPasswordHash(password string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "openssl", "passwd", "-6", "-stdin")
	cmd.Stdin = strings.NewReader(password)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("openssl passwd failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func debugfs(imagePath, command string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "debugfs", "-w", "-R", command, imagePath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("debugfs %q failed: %w: %s", command, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func setRootPasswordHash(shadow []byte, hash string) ([]byte, error) {
	lines := strings.Split(string(shadow), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "root:") {
			fields := strings.Split(line, ":")
			if len(fields) < 2 {
				return nil, fmt.Errorf("invalid root shadow entry")
			}
			fields[1] = hash
			lines[i] = strings.Join(fields, ":")
			return []byte(strings.Join(lines, "\n")), nil
		}
	}
	return nil, fmt.Errorf("root shadow entry not found")
}

func setSSHDOption(config []byte, key, value string) []byte {
	lines := strings.Split(string(config), "\n")
	replacement := key + " " + value
	for i, line := range lines {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "#"))
		if len(fields) > 0 && fields[0] == key {
			lines[i] = replacement
			return []byte(strings.Join(lines, "\n"))
		}
	}
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		lines = append(lines, "")
	}
	lines = append(lines, replacement)
	return []byte(strings.Join(lines, "\n"))
}
