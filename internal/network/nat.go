package network

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"time"

	"github.com/hitto/hitsc/internal/execx"
)

type NATManager struct {
	Timeout time.Duration
}

func NewNATManager() NATManager {
	return NATManager{Timeout: 10 * time.Second}
}

func (m NATManager) Create(namespace, ticketID string, guestCIDRs []string) error {
	if !ValidNamespaceName(namespace) {
		return fmt.Errorf("invalid namespace name: %q", namespace)
	}
	if len(guestCIDRs) == 0 {
		return nil
	}
	for _, cidr := range guestCIDRs {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil || !prefix.Addr().Is4() {
			return fmt.Errorf("NAT guest CIDR %q must be a valid IPv4 CIDR", cidr)
		}
	}

	rootDev, nsDev, _, _, uplinkCIDR, err := ensureTicketUplink(m.Timeout, namespace, ticketID)
	if err != nil {
		return err
	}
	if err := ensureIPTablesRule(m.Timeout, "", []string{"-t", "nat", "POSTROUTING", "-s", uplinkCIDR, "!", "-o", rootDev, "-j", "MASQUERADE"}); err != nil {
		return err
	}
	_ = deleteIPTablesRuleIfExists(m.Timeout, "", []string{"FORWARD", "-i", rootDev, "-j", "ACCEPT"})
	if err := ensureIPTablesRule(m.Timeout, "", []string{"FORWARD", "-i", rootDev, "!", "-d", TicketUplinkCIDR, "-j", "ACCEPT"}); err != nil {
		return err
	}
	if err := ensureIPTablesRule(m.Timeout, "", []string{"FORWARD", "-o", rootDev, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"}); err != nil {
		return err
	}
	for _, cidr := range guestCIDRs {
		if err := ensureIPTablesRule(m.Timeout, namespace, []string{"-t", "nat", "POSTROUTING", "-s", cidr, "-o", nsDev, "-j", "MASQUERADE"}); err != nil {
			return err
		}
	}
	return nil
}

func (m NATManager) Delete(namespace, ticketID string) error {
	rootDev := GenerateNATRootVethName(ticketID)
	_, _, uplinkCIDR := NATUplink(ticketID)

	_ = deleteIPTablesRule(m.Timeout, "", []string{"-t", "nat", "POSTROUTING", "-s", uplinkCIDR, "!", "-o", rootDev, "-j", "MASQUERADE"})
	_ = deleteIPTablesRule(m.Timeout, "", []string{"FORWARD", "-i", rootDev, "!", "-d", TicketUplinkCIDR, "-j", "ACCEPT"})
	_ = deleteIPTablesRule(m.Timeout, "", []string{"FORWARD", "-i", rootDev, "-j", "ACCEPT"})
	_ = deleteIPTablesRule(m.Timeout, "", []string{"FORWARD", "-o", rootDev, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"})
	if linkExists(m.Timeout, "", rootDev) {
		if err := runIPOnly(m.Timeout, "", "link", "delete", rootDev); err != nil {
			return err
		}
	}
	return nil
}

const TicketUplinkCIDR = "100.64.0.0/10"

func NATUplink(ticketID string) (rootIP, namespaceIP, cidr string) {
	sum := sha1.Sum([]byte(ticketID))
	block := binary.BigEndian.Uint32(sum[:4]) & 0x000fffff
	base := (uint32(100) << 24) | (uint32(64) << 16) | (block << 2)
	network := addrFromUint32(base)
	root := addrFromUint32(base + 1)
	namespace := addrFromUint32(base + 2)
	return root.String(), namespace.String(), netip.PrefixFrom(network, 30).String()
}

func GenerateNATRootVethName(ticketID string) string {
	sum := sha1.Sum([]byte(ticketID + "-nat-root"))
	return "vr" + hex.EncodeToString(sum[:])[:10]
}

func GenerateNATNamespaceVethName(ticketID string) string {
	sum := sha1.Sum([]byte(ticketID + "-nat-ns"))
	return "vn" + hex.EncodeToString(sum[:])[:10]
}

func addrFromUint32(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

func linkExists(timeout time.Duration, namespace, dev string) bool {
	return runIPOnly(timeout, namespace, "link", "show", "dev", dev) == nil
}

func configureLinkIP(timeout time.Duration, namespace, dev, cidr string) error {
	_ = runIPOnly(timeout, namespace, "addr", "flush", "dev", dev)
	if err := runIPOnly(timeout, namespace, "addr", "add", cidr, "dev", dev); err != nil {
		return err
	}
	return runIPOnly(timeout, namespace, "link", "set", dev, "up")
}

func ensureTicketUplink(timeout time.Duration, namespace, ticketID string) (rootDev, nsDev, rootIP, nsIP, uplinkCIDR string, err error) {
	if !ValidNamespaceName(namespace) {
		err = fmt.Errorf("invalid namespace name: %q", namespace)
		return
	}
	rootDev = GenerateNATRootVethName(ticketID)
	nsDev = GenerateNATNamespaceVethName(ticketID)
	rootIP, nsIP, uplinkCIDR = NATUplink(ticketID)

	rootExists := linkExists(timeout, "", rootDev)
	nsExists := linkExists(timeout, namespace, nsDev)
	if !rootExists || !nsExists {
		if rootExists {
			_ = runIPOnly(timeout, "", "link", "delete", rootDev)
		}
		if nsExists {
			_ = runIPOnly(timeout, namespace, "link", "delete", nsDev)
		}
		if err = runIPOnly(timeout, "", "link", "add", rootDev, "type", "veth", "peer", "name", nsDev); err != nil {
			return
		}
		if err = runIPOnly(timeout, "", "link", "set", nsDev, "netns", namespace); err != nil {
			_ = runIPOnly(timeout, "", "link", "delete", rootDev)
			return
		}
	}

	if err = configureLinkIP(timeout, "", rootDev, rootIP+"/30"); err != nil {
		return
	}
	if err = runCommand(timeout, "", "sysctl", "-w", "net.ipv4.conf."+rootDev+".route_localnet=1"); err != nil {
		return
	}
	if err = configureLinkIP(timeout, namespace, nsDev, nsIP+"/30"); err != nil {
		return
	}
	if err = runIPOnly(timeout, namespace, "route", "replace", "default", "via", rootIP, "dev", nsDev); err != nil {
		return
	}
	if err = runCommand(timeout, "", "sysctl", "-w", "net.ipv4.ip_forward=1"); err != nil {
		return
	}
	err = runCommand(timeout, namespace, "sysctl", "-w", "net.ipv4.ip_forward=1")
	return
}

func runIPOnly(timeout time.Duration, namespace string, args ...string) error {
	_, err := runIP(timeout, namespace, args...)
	return err
}

func runCommand(timeout time.Duration, namespace, name string, args ...string) error {
	var err error
	if namespace == "" {
		_, err = execx.Run(timeout, name, args...)
	} else {
		if !ValidNamespaceName(namespace) {
			return fmt.Errorf("invalid namespace name: %q", namespace)
		}
		all := append([]string{"netns", "exec", namespace, name}, args...)
		_, err = execx.Run(timeout, "ip", all...)
	}
	return err
}

func ensureIPTablesRule(timeout time.Duration, namespace string, rule []string) error {
	check := iptablesRuleArgs("-C", rule)
	if err := runCommand(timeout, namespace, "iptables", check...); err == nil {
		return nil
	}
	add := iptablesRuleArgs("-A", rule)
	return runCommand(timeout, namespace, "iptables", add...)
}

func deleteIPTablesRule(timeout time.Duration, namespace string, rule []string) error {
	del := iptablesRuleArgs("-D", rule)
	return runCommand(timeout, namespace, "iptables", del...)
}

func iptablesRuleArgs(op string, rule []string) []string {
	if len(rule) >= 3 && rule[0] == "-t" {
		out := []string{"-t", rule[1], op, rule[2]}
		return append(out, rule[3:]...)
	}
	if len(rule) == 0 {
		return []string{op}
	}
	out := []string{op, rule[0]}
	return append(out, rule[1:]...)
}
