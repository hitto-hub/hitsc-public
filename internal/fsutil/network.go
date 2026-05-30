package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type StaticNetworkConfig struct {
	Name     string
	GuestIP  string
	HostIP   string
	Prefix   int
	GuestMAC string
	Gateway  string
	DNS      string
}

func ConfigureStaticNetwork(imagePath string, cfg StaticNetworkConfig) error {
	return ConfigureStaticNetworks(imagePath, []StaticNetworkConfig{cfg})
}

func ConfigureStaticNetworks(imagePath string, configs []StaticNetworkConfig) error {
	if len(configs) == 0 {
		return nil
	}
	workDir, err := os.MkdirTemp("", "hitsc-rootfs-network.*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	for _, dir := range []string{
		"/etc",
		"/etc/systemd",
		"/etc/systemd/network",
	} {
		_ = debugfs(imagePath, "mkdir "+dir)
	}

	for _, cfg := range configs {
		if cfg.GuestIP == "" || cfg.Prefix == 0 {
			continue
		}
		if cfg.Name == "" {
			cfg.Name = "eth0"
		}
		if strings.ContainsAny(cfg.Name+cfg.GuestIP+cfg.HostIP+cfg.GuestMAC+cfg.Gateway+cfg.DNS, "\r\n\"`$\\") {
			return fmt.Errorf("static network values contain unsafe characters")
		}
		if cfg.DNS == "" {
			cfg.DNS = "1.1.1.1"
		}
		networkdPath := filepath.Join(workDir, "20-"+cfg.Name+".network")
		if err := os.WriteFile(networkdPath, []byte(systemdNetworkdConfig(cfg)), 0644); err != nil {
			return err
		}
		if err := writeDebugFSFile(imagePath, networkdPath, "/etc/systemd/network/20-"+cfg.Name+".network", "0100644"); err != nil {
			return err
		}
	}
	return nil
}

func writeDebugFSFile(imagePath, localPath, remotePath, mode string) error {
	_ = debugfs(imagePath, "rm "+remotePath)
	for _, command := range []string{
		"write " + localPath + " " + remotePath,
		"sif " + remotePath + " mode " + mode,
		"sif " + remotePath + " uid 0",
		"sif " + remotePath + " gid 0",
	} {
		if err := debugfs(imagePath, command); err != nil {
			return err
		}
	}
	return nil
}

func systemdNetworkdConfig(cfg StaticNetworkConfig) string {
	match := "Name=" + cfg.Name
	if cfg.GuestMAC != "" {
		match = "MACAddress=" + strings.ToLower(cfg.GuestMAC)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `[Match]
%s

[Network]
Address=%s/%d
DNS=%s
`, match, cfg.GuestIP, cfg.Prefix, cfg.DNS)
	if cfg.Gateway != "" {
		fmt.Fprintf(&b, "Gateway=%s\n", cfg.Gateway)
	}
	return b.String()
}
