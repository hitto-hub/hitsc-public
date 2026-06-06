package network

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/model"
)

type PortForwardManager struct {
	Timeout time.Duration
}

func NewPortForwardManager() PortForwardManager {
	return PortForwardManager{Timeout: 10 * time.Second}
}

func (m PortForwardManager) Create(namespace, ticketID string, ports []model.PublishedPortState) error {
	if len(ports) == 0 {
		return nil
	}
	rootDev, nsDev, rootIP, nsIP, _, err := ensureTicketUplink(m.Timeout, namespace, ticketID)
	if err != nil {
		return err
	}
	for _, port := range ports {
		if err := validatePublishedPort(port); err != nil {
			return err
		}
		for _, rule := range legacyPortForwardRootRules(port, rootDev, rootIP, nsIP) {
			if err := deleteIPTablesRuleIfExists(m.Timeout, "", rule); err != nil {
				return fmt.Errorf("delete legacy root port-forward rule for %s: %w", port.Name, err)
			}
		}
		for _, rule := range legacyPortForwardNamespaceRules(port, nsDev, rootIP) {
			if err := deleteIPTablesRuleIfExists(m.Timeout, namespace, rule); err != nil {
				return fmt.Errorf("delete legacy namespace port-forward rule for %s: %w", port.Name, err)
			}
		}

		rootRules := portForwardRootRules(port, rootDev, rootIP, nsIP)
		for _, rule := range rootRules {
			if err := ensureIPTablesRule(m.Timeout, "", rule); err != nil {
				return err
			}
		}

		namespaceRules := portForwardNamespaceRules(port, nsDev, rootIP)
		for _, rule := range namespaceRules {
			if err := ensureIPTablesRule(m.Timeout, namespace, rule); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m PortForwardManager) Delete(namespace, ticketID string, ports []model.PublishedPortState) error {
	if len(ports) == 0 {
		return nil
	}
	rootDev := GenerateNATRootVethName(ticketID)
	nsDev := GenerateNATNamespaceVethName(ticketID)
	rootIP, nsIP, _ := NATUplink(ticketID)
	for _, port := range ports {
		if err := validatePublishedPort(port); err != nil {
			continue
		}
		rootRules := append(portForwardRootRules(port, rootDev, rootIP, nsIP), legacyPortForwardRootRules(port, rootDev, rootIP, nsIP)...)
		for _, rule := range rootRules {
			if err := deleteIPTablesRuleIfExists(m.Timeout, "", rule); err != nil {
				return fmt.Errorf("delete root port-forward rule for %s: %w", port.Name, err)
			}
		}
		namespaceRules := append(portForwardNamespaceRules(port, nsDev, rootIP), legacyPortForwardNamespaceRules(port, nsDev, rootIP)...)
		for _, rule := range namespaceRules {
			_ = deleteIPTablesRule(m.Timeout, namespace, rule)
		}
	}
	return nil
}

func portForwardRootRules(port model.PublishedPortState, rootDev, rootIP, nsIP string) [][]string {
	comment := portForwardComment(port)
	published := strconv.Itoa(port.PublishedPort)
	nsTarget := fmt.Sprintf("%s:%d", nsIP, port.PublishedPort)
	return [][]string{
		{"-t", "nat", "PREROUTING", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
		{"-t", "nat", "OUTPUT", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
		{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", rootIP},
		{"FORWARD", "-o", rootDev, "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "conntrack", "--ctorigdst", port.BindAddr, "--ctorigdstport", published, "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		{"FORWARD", "-i", rootDev, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
	}
}

func portForwardNamespaceRules(port model.PublishedPortState, nsDev, rootIP string) [][]string {
	comment := portForwardComment(port)
	published := strconv.Itoa(port.PublishedPort)
	target := fmt.Sprintf("%s:%d", port.TargetIP, port.TargetPort)
	return [][]string{
		{"-t", "nat", "PREROUTING", "-i", nsDev, "-s", rootIP, "-p", port.Protocol, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", target},
		{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-s", rootIP, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", port.HostIP},
		{"FORWARD", "-i", nsDev, "-s", rootIP, "-p", port.Protocol, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		{"FORWARD", "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
	}
}

func legacyPortForwardRootRules(port model.PublishedPortState, rootDev, rootIP, nsIP string) [][]string {
	comment := portForwardComment(port)
	published := strconv.Itoa(port.PublishedPort)
	nsTarget := fmt.Sprintf("%s:%d", nsIP, port.PublishedPort)
	return [][]string{
		{"FORWARD", "-o", rootDev, "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		{"-t", "nat", "PREROUTING", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
		{"-t", "nat", "OUTPUT", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
		{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", rootIP},
		{"FORWARD", "-i", rootDev, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
	}
}

func legacyPortForwardNamespaceRules(port model.PublishedPortState, nsDev, rootIP string) [][]string {
	comment := portForwardComment(port)
	published := strconv.Itoa(port.PublishedPort)
	target := fmt.Sprintf("%s:%d", port.TargetIP, port.TargetPort)
	return [][]string{
		{"-t", "nat", "PREROUTING", "-i", nsDev, "-p", port.Protocol, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", target},
		{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-s", rootIP, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", port.HostIP},
		{"FORWARD", "-i", nsDev, "-p", port.Protocol, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		{"FORWARD", "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
	}
}

func validatePublishedPort(port model.PublishedPortState) error {
	if port.Protocol != "tcp" {
		return fmt.Errorf("published port %s only tcp is supported", port.ID)
	}
	if port.BindAddr == "" || port.TargetIP == "" || port.HostIP == "" {
		return fmt.Errorf("published port %s requires bind_addr, target_ip and host_ip", port.ID)
	}
	if port.PublishedPort < 1 || port.PublishedPort > 65535 || port.TargetPort < 1 || port.TargetPort > 65535 {
		return fmt.Errorf("published port %s has invalid port number", port.ID)
	}
	return nil
}

func portForwardComment(port model.PublishedPortState) string {
	name := strings.ReplaceAll(port.Name, ":", "_")
	return fmt.Sprintf("hitsc:%s:%s", port.TicketID, name)
}

func deleteIPTablesRuleIfExists(timeout time.Duration, namespace string, rule []string) error {
	err := deleteIPTablesRule(timeout, namespace, rule)
	if err == nil || iptablesRuleNotFound(err) {
		return nil
	}
	return err
}

func iptablesRuleNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Bad rule") ||
		strings.Contains(msg, "does a matching rule exist")
}
