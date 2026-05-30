package network

import (
	"errors"
	"testing"
)

func TestIPTablesRuleNotFoundOnlyMatchesMissingRule(t *testing.T) {
	if !iptablesRuleNotFound(errors.New("iptables: Bad rule (does a matching rule exist in that chain?)")) {
		t.Fatalf("expected missing rule error to be accepted")
	}
	if iptablesRuleNotFound(errors.New("iptables v1.8.10: Resource temporarily unavailable")) {
		t.Fatalf("did not expect transient iptables failure to be accepted")
	}
}
