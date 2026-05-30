package fsutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureStaticNetworkWritesGuestConfig(t *testing.T) {
	imagePath := createTestExt4Image(t)

	err := ConfigureStaticNetwork(imagePath, StaticNetworkConfig{
		GuestIP:  "172.16.10.2",
		HostIP:   "172.16.10.1",
		Prefix:   30,
		GuestMAC: "06:00:AC:10:0A:02",
	})
	if err != nil {
		t.Fatal(err)
	}

	network := debugfsCat(t, imagePath, "/etc/systemd/network/20-eth0.network")
	if !strings.Contains(network, "MACAddress=06:00:ac:10:0a:02") {
		t.Fatalf("networkd config did not match guest MAC:\n%s", network)
	}
	if !strings.Contains(network, "Address=172.16.10.2/30") {
		t.Fatalf("networkd config did not include guest IP:\n%s", network)
	}
	if debugfsExists(imagePath, "/etc/systemd/system/hitsc-network.service") {
		t.Fatal("ConfigureStaticNetwork must not install hitsc-network.service")
	}
}

func createTestExt4Image(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		t.Skip("mkfs.ext4 is required for ext4 image test")
	}
	if _, err := exec.LookPath("debugfs"); err != nil {
		t.Skip("debugfs is required for ext4 image test")
	}
	path := filepath.Join(t.TempDir(), "rootfs.ext4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(16 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("mkfs.ext4", "-F", "-q", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mkfs.ext4 failed: %v: %s", err, output)
	}
	return path
}

func debugfsCat(t *testing.T, imagePath, remotePath string) string {
	t.Helper()
	cmd := exec.Command("debugfs", "-R", "cat "+remotePath, imagePath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("debugfs cat %s failed: %v: %s", remotePath, err, output)
	}
	return string(output)
}

func debugfsExists(imagePath, remotePath string) bool {
	cmd := exec.Command("debugfs", "-R", "stat "+remotePath, imagePath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return false
	}
	return !strings.Contains(string(output), "File not found")
}
