package network

import (
	"errors"
	"reflect"
	"testing"

	"github.com/hitto/hitsc/internal/model"
)

func TestPortForwardRulesRequireLocalhostOriginalDestination(t *testing.T) {
	port := model.PublishedPortState{
		ID:            "pub-1",
		TicketID:      "ticket-1",
		Name:          "ssh",
		Protocol:      "tcp",
		BindAddr:      "127.0.0.1",
		PublishedPort: 22022,
		TargetIP:      "172.16.10.2",
		TargetPort:    22,
		HostIP:        "172.16.10.1",
	}

	rules := portForwardRootRules(port, "vrtest", "100.64.0.1", "100.64.0.2")
	wantForward := []string{"FORWARD", "-o", "vrtest", "-p", "tcp", "-d", "100.64.0.2", "--dport", "22022", "-m", "conntrack", "--ctorigdst", "127.0.0.1", "--ctorigdstport", "22022", "-m", "comment", "--comment", "hitsc:ticket-1:ssh", "-j", "ACCEPT"}
	if !containsRule(rules, wantForward) {
		t.Fatalf("root port-forward rules do not require localhost original destination; got %#v", rules)
	}

	legacyRules := legacyPortForwardRootRules(port, "vrtest", "100.64.0.1", "100.64.0.2")
	legacyForward := []string{"FORWARD", "-o", "vrtest", "-p", "tcp", "-d", "100.64.0.2", "--dport", "22022", "-m", "comment", "--comment", "hitsc:ticket-1:ssh", "-j", "ACCEPT"}
	if !containsRule(legacyRules, legacyForward) {
		t.Fatalf("legacy cleanup rules do not remove broad root forward rule; got %#v", legacyRules)
	}
}

func TestPortForwardNamespaceRulesRequireRootUplinkSource(t *testing.T) {
	port := model.PublishedPortState{
		ID:            "pub-1",
		TicketID:      "ticket-1",
		Name:          "ssh",
		Protocol:      "tcp",
		BindAddr:      "127.0.0.1",
		PublishedPort: 22022,
		TargetIP:      "172.16.10.2",
		TargetPort:    22,
		HostIP:        "172.16.10.1",
	}

	rules := portForwardNamespaceRules(port, "vntest", "100.64.0.1")
	wantDNAT := []string{"-t", "nat", "PREROUTING", "-i", "vntest", "-s", "100.64.0.1", "-p", "tcp", "--dport", "22022", "-m", "comment", "--comment", "hitsc:ticket-1:ssh", "-j", "DNAT", "--to-destination", "172.16.10.2:22"}
	if !containsRule(rules, wantDNAT) {
		t.Fatalf("namespace port-forward rules do not require root uplink source for DNAT; got %#v", rules)
	}
	wantForward := []string{"FORWARD", "-i", "vntest", "-s", "100.64.0.1", "-p", "tcp", "-d", "172.16.10.2", "--dport", "22", "-m", "comment", "--comment", "hitsc:ticket-1:ssh", "-j", "ACCEPT"}
	if !containsRule(rules, wantForward) {
		t.Fatalf("namespace port-forward rules do not require root uplink source for forward; got %#v", rules)
	}

	legacyRules := legacyPortForwardNamespaceRules(port, "vntest", "100.64.0.1")
	legacyDNAT := []string{"-t", "nat", "PREROUTING", "-i", "vntest", "-p", "tcp", "--dport", "22022", "-m", "comment", "--comment", "hitsc:ticket-1:ssh", "-j", "DNAT", "--to-destination", "172.16.10.2:22"}
	if !containsRule(legacyRules, legacyDNAT) {
		t.Fatalf("legacy cleanup rules do not remove broad namespace DNAT rule; got %#v", legacyRules)
	}
}

func containsRule(rules [][]string, want []string) bool {
	for _, rule := range rules {
		if reflect.DeepEqual(rule, want) {
			return true
		}
	}
	return false
}

func TestIPTablesRuleNotFoundOnlyMatchesMissingRule(t *testing.T) {
	if !iptablesRuleNotFound(errors.New("iptables: Bad rule (does a matching rule exist in that chain?)")) {
		t.Fatalf("expected missing rule error to be accepted")
	}
	if iptablesRuleNotFound(errors.New("iptables v1.8.10: Resource temporarily unavailable")) {
		t.Fatalf("did not expect transient iptables failure to be accepted")
	}
}
