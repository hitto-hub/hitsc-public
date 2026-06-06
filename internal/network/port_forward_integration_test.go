package network

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hitto/hitsc/internal/execx"
	"github.com/hitto/hitsc/internal/model"
)

func TestPublishedPortRejectsCrossTicketNamespaceTraffic(t *testing.T) {
	if os.Getenv("HITSC_RUN_NETNS_INTEGRATION") != "1" {
		t.Skip("set HITSC_RUN_NETNS_INTEGRATION=1 to run destructive netns/iptables integration test")
	}
	if os.Geteuid() != 0 {
		t.Skip("netns/iptables integration test requires root")
	}
	requireIntegrationCommands(t, "ip", "iptables", "sysctl", "python3")

	const (
		targetIP   = "10.250.1.2"
		hostIP     = "10.250.1.1"
		targetPort = 18080
	)

	publishedPort := reserveLocalTCPPort(t)
	suffix := integrationSuffix()
	victimTicket := "tkt-it-pf-victim-" + suffix
	attackerTicket := "tkt-it-pf-attacker-" + suffix
	victimNS := integrationNamespace(victimTicket)
	attackerNS := integrationNamespace(attackerTicket)
	guestNS := integrationNamespace("guest-" + suffix)
	victimGuestDev := "gv" + suffix[:10]
	guestDev := "gg" + suffix[:10]

	originalIPForward := sysctlRead(t, "", "net.ipv4.ip_forward")
	t.Cleanup(func() {
		_ = sysctlWrite("", "net.ipv4.ip_forward", originalIPForward)
	})

	for _, ns := range []string{victimNS, attackerNS, guestNS} {
		createIntegrationNamespace(t, ns)
	}
	t.Cleanup(func() {
		for _, ns := range []string{guestNS, attackerNS, victimNS} {
			_ = runIntegration("", "ip", "netns", "delete", ns)
		}
	})

	_, _, _, _, _, err := ensureTicketUplink(10*time.Second, victimNS, victimTicket)
	if err != nil {
		t.Fatalf("create victim uplink: %v", err)
	}
	rootDev := GenerateNATRootVethName(victimTicket)
	t.Cleanup(func() {
		_ = runIntegration("", "ip", "link", "delete", rootDev)
	})

	setupGuestBehindVictimNamespace(t, victimNS, guestNS, victimGuestDev, guestDev, hostIP, targetIP)
	server := startIntegrationHTTPServer(t, guestNS, targetIP, targetPort)
	t.Cleanup(func() {
		_ = server.Process.Kill()
		_ = server.Wait()
	})
	waitForNamespaceHTTP(t, victimNS, targetIP, targetPort)

	rootIP, nsIP, _ := NATUplink(victimTicket)
	port := model.PublishedPortState{
		ID:            "it-pub-" + suffix,
		TicketID:      victimTicket,
		Name:          "ssh",
		Protocol:      "tcp",
		BindAddr:      "127.0.0.1",
		PublishedPort: publishedPort,
		TargetIP:      targetIP,
		TargetPort:    targetPort,
		HostIP:        hostIP,
		Status:        model.PublishedPortReserved,
	}
	pf := NewPortForwardManager()
	t.Cleanup(func() {
		_ = pf.Delete(victimNS, victimTicket, []model.PublishedPortState{port})
	})

	// Seed the exact broad rules that caused the historical cross-ticket bypass.
	// PortForwardManager.Create must remove them before installing the narrowed
	// localhost-only rules.
	nsDev := GenerateNATNamespaceVethName(victimTicket)
	for _, rule := range legacyPortForwardRootRules(port, rootDev, rootIP, nsIP) {
		if err := ensureIPTablesRule(10*time.Second, "", rule); err != nil {
			t.Fatalf("install legacy root rule %#v: %v", rule, err)
		}
	}
	for _, rule := range legacyPortForwardNamespaceRules(port, nsDev, rootIP) {
		if err := ensureIPTablesRule(10*time.Second, victimNS, rule); err != nil {
			t.Fatalf("install legacy namespace rule %#v: %v", rule, err)
		}
	}

	if err := pf.Create(victimNS, victimTicket, []model.PublishedPortState{port}); err != nil {
		t.Fatalf("create port forward: %v", err)
	}

	body, err := httpGet("127.0.0.1", publishedPort, 3*time.Second)
	if err != nil {
		t.Fatalf("root namespace could not reach localhost published port: %v", err)
	}
	if !strings.Contains(body, "HITSCOK") {
		t.Fatalf("unexpected root response: %q", body)
	}

	nat := NewNATManager()
	t.Cleanup(func() {
		_ = nat.Delete(attackerNS, attackerTicket)
	})
	if err := nat.Create(attackerNS, attackerTicket, []string{"10.250.2.0/30"}); err != nil {
		t.Fatalf("create attacker NAT/uplink: %v", err)
	}

	if err := namespaceCanReadHTTP(attackerNS, nsIP, publishedPort); err == nil {
		t.Fatalf("attacker namespace reached victim published port via %s:%d", nsIP, publishedPort)
	}
}

func requireIntegrationCommands(t *testing.T, commands ...string) {
	t.Helper()
	for _, command := range commands {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("missing command %s: %v", command, err)
		}
	}
}

func reserveLocalTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve local port: %v", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func integrationSuffix() string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())))
	return hex.EncodeToString(sum[:])[:12]
}

func integrationNamespace(seed string) string {
	sum := sha1.Sum([]byte(seed))
	return "hn" + hex.EncodeToString(sum[:])[:10]
}

func createIntegrationNamespace(t *testing.T, namespace string) {
	t.Helper()
	if err := runIntegration("", "ip", "netns", "add", namespace); err != nil {
		t.Fatalf("create namespace %s: %v", namespace, err)
	}
	if err := runIntegration("", "ip", "netns", "exec", namespace, "ip", "link", "set", "lo", "up"); err != nil {
		t.Fatalf("bring namespace loopback up in %s: %v", namespace, err)
	}
}

func setupGuestBehindVictimNamespace(t *testing.T, victimNS, guestNS, victimDev, guestDev, hostIP, targetIP string) {
	t.Helper()
	if err := runIntegration("", "ip", "link", "add", victimDev, "type", "veth", "peer", "name", guestDev); err != nil {
		t.Fatalf("create guest veth pair: %v", err)
	}
	if err := runIntegration("", "ip", "link", "set", victimDev, "netns", victimNS); err != nil {
		t.Fatalf("move %s to %s: %v", victimDev, victimNS, err)
	}
	if err := runIntegration("", "ip", "link", "set", guestDev, "netns", guestNS); err != nil {
		t.Fatalf("move %s to %s: %v", guestDev, guestNS, err)
	}
	if err := runIntegration(victimNS, "ip", "addr", "add", hostIP+"/30", "dev", victimDev); err != nil {
		t.Fatalf("assign victim-side guest link IP: %v", err)
	}
	if err := runIntegration(victimNS, "ip", "link", "set", victimDev, "up"); err != nil {
		t.Fatalf("bring victim-side guest link up: %v", err)
	}
	if err := runIntegration(guestNS, "ip", "addr", "add", targetIP+"/30", "dev", guestDev); err != nil {
		t.Fatalf("assign guest-side IP: %v", err)
	}
	if err := runIntegration(guestNS, "ip", "link", "set", guestDev, "up"); err != nil {
		t.Fatalf("bring guest-side link up: %v", err)
	}
}

func startIntegrationHTTPServer(t *testing.T, namespace, address string, port int) *exec.Cmd {
	t.Helper()
	script := `
import socket
import sys

addr = sys.argv[1]
port = int(sys.argv[2])
sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
sock.bind((addr, port))
sock.listen(16)
print("READY", flush=True)
while True:
    conn, _ = sock.accept()
    try:
        conn.recv(4096)
        conn.sendall(b"HTTP/1.1 200 OK\r\nContent-Length: 7\r\n\r\nHITSCOK")
    finally:
        conn.close()
`
	cmd := exec.Command("ip", "netns", "exec", namespace, "python3", "-u", "-c", script, address, strconv.Itoa(port))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start guest HTTP server: %v", err)
	}
	return cmd
}

func waitForNamespaceHTTP(t *testing.T, namespace, address string, port int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		lastErr = namespaceCanReadHTTP(namespace, address, port)
		if lastErr == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("guest HTTP server did not become reachable from %s: %v", namespace, lastErr)
}

func namespaceCanReadHTTP(namespace, address string, port int) error {
	script := `
import socket
import sys

addr = sys.argv[1]
port = int(sys.argv[2])
sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
sock.settimeout(1.5)
sock.connect((addr, port))
sock.sendall(b"GET / HTTP/1.0\r\n\r\n")
data = sock.recv(1024)
sock.close()
if b"HITSCOK" not in data:
    sys.exit(3)
`
	return runIntegration(namespace, "python3", "-c", script, address, strconv.Itoa(port))
}

func httpGet(address string, port int, timeout time.Duration) (string, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(address, strconv.Itoa(port)), timeout)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write([]byte("GET / HTTP/1.0\r\n\r\n")); err != nil {
		return "", err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return "", err
	}
	return string(buf[:n]), nil
}

func sysctlRead(t *testing.T, namespace, key string) string {
	t.Helper()
	res, err := runIntegrationResult(namespace, "sysctl", "-n", key)
	if err != nil {
		t.Fatalf("read sysctl %s: %v", key, err)
	}
	return strings.TrimSpace(res.Stdout)
}

func sysctlWrite(namespace, key, value string) error {
	return runIntegration(namespace, "sysctl", "-w", key+"="+value)
}

func runIntegration(namespace, name string, args ...string) error {
	_, err := runIntegrationResult(namespace, name, args...)
	return err
}

func runIntegrationResult(namespace, name string, args ...string) (execx.Result, error) {
	if namespace == "" {
		return execx.Run(10*time.Second, name, args...)
	}
	all := append([]string{"netns", "exec", namespace, name}, args...)
	return execx.Run(10*time.Second, "ip", all...)
}
