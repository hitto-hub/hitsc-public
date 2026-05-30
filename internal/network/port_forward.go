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
		comment := portForwardComment(port)
		published := strconv.Itoa(port.PublishedPort)
		target := fmt.Sprintf("%s:%d", port.TargetIP, port.TargetPort)
		nsTarget := fmt.Sprintf("%s:%d", nsIP, port.PublishedPort)

		rootRules := [][]string{
			{"-t", "nat", "PREROUTING", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
			{"-t", "nat", "OUTPUT", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
			{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", rootIP},
			{"FORWARD", "-o", rootDev, "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
			{"FORWARD", "-i", rootDev, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		}
		for _, rule := range rootRules {
			if err := ensureIPTablesRule(m.Timeout, "", rule); err != nil {
				return err
			}
		}

		namespaceRules := [][]string{
			{"-t", "nat", "PREROUTING", "-i", nsDev, "-p", port.Protocol, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", target},
			{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-s", rootIP, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", port.HostIP},
			{"FORWARD", "-i", nsDev, "-p", port.Protocol, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
			{"FORWARD", "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		}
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
		comment := portForwardComment(port)
		published := strconv.Itoa(port.PublishedPort)
		target := fmt.Sprintf("%s:%d", port.TargetIP, port.TargetPort)
		nsTarget := fmt.Sprintf("%s:%d", nsIP, port.PublishedPort)
		rootRules := [][]string{
			{"-t", "nat", "PREROUTING", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
			{"-t", "nat", "OUTPUT", "-p", port.Protocol, "-d", port.BindAddr, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", nsTarget},
			{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", rootIP},
			{"FORWARD", "-o", rootDev, "-p", port.Protocol, "-d", nsIP, "--dport", published, "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
			{"FORWARD", "-i", rootDev, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		}
		for _, rule := range rootRules {
			if err := deleteIPTablesRuleIfExists(m.Timeout, "", rule); err != nil {
				return fmt.Errorf("delete root port-forward rule for %s: %w", port.Name, err)
			}
		}
		namespaceRules := [][]string{
			{"-t", "nat", "PREROUTING", "-i", nsDev, "-p", port.Protocol, "--dport", published, "-m", "comment", "--comment", comment, "-j", "DNAT", "--to-destination", target},
			{"-t", "nat", "POSTROUTING", "-p", port.Protocol, "-s", rootIP, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "SNAT", "--to-source", port.HostIP},
			{"FORWARD", "-i", nsDev, "-p", port.Protocol, "-d", port.TargetIP, "--dport", strconv.Itoa(port.TargetPort), "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
			{"FORWARD", "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-m", "comment", "--comment", comment, "-j", "ACCEPT"},
		}
		for _, rule := range namespaceRules {
			_ = deleteIPTablesRule(m.Timeout, namespace, rule)
		}
	}
	return nil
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
