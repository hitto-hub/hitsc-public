package network

import (
	"net/netip"
	"testing"
)

func TestNATGeneratedNamesFitLinuxLimit(t *testing.T) {
	ticketID := "tkt-20260529-013245-a8f3c9"
	for _, name := range []string{
		GenerateNATRootVethName(ticketID),
		GenerateNATNamespaceVethName(ticketID),
	} {
		if len(name) == 0 || len(name) > 15 {
			t.Fatalf("generated veth name does not fit IFNAMSIZ: %q", name)
		}
	}
}

func TestNATUplinkUsesCGNAT30(t *testing.T) {
	rootIP, nsIP, cidr := NATUplink("tkt-20260529-013245-a8f3c9")
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		t.Fatal(err)
	}
	if prefix.Bits() != 30 {
		t.Fatalf("expected /30, got %s", cidr)
	}
	rootAddr, err := netip.ParseAddr(rootIP)
	if err != nil {
		t.Fatal(err)
	}
	nsAddr, err := netip.ParseAddr(nsIP)
	if err != nil {
		t.Fatal(err)
	}
	if !prefix.Contains(rootAddr) || !prefix.Contains(nsAddr) {
		t.Fatalf("uplink addresses are outside %s: root=%s ns=%s", cidr, rootIP, nsIP)
	}
	if !netip.MustParsePrefix("100.64.0.0/10").Contains(rootAddr) {
		t.Fatalf("uplink root address is outside CGNAT range: %s", rootIP)
	}
}
