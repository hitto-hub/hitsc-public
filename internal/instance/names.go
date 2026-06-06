package instance

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/netip"

	"github.com/hitto/hitsc/internal/safety"
)

func validateIDs(problemID, ticketID string) error {
	if err := safety.ValidateID("problem_id", problemID); err != nil {
		return err
	}
	return safety.ValidateID("ticket_id", ticketID)
}

func InstanceID(ticketID string, generation int) string {
	if generation <= 0 {
		generation = 1
	}
	return fmt.Sprintf("%s-g%d", ticketID, generation)
}

func InstanceIDForNode(ticketID, nodeName string, generation int) string {
	if generation <= 0 {
		generation = 1
	}
	return fmt.Sprintf("%s-%s-g%d", ticketID, nodeName, generation)
}

func GenerateBridgeName(ticketID string) string {
	sum := sha1.Sum([]byte(ticketID))
	return "br" + hex.EncodeToString(sum[:])[:10]
}

func GenerateBridgeNameForNetwork(ticketID, networkName string) string {
	sum := sha1.Sum([]byte(ticketID + "-" + networkName))
	return "br" + hex.EncodeToString(sum[:])[:10]
}

func GenerateNamespaceName(ticketID string) string {
	sum := sha1.Sum([]byte(ticketID))
	return "hn" + hex.EncodeToString(sum[:])[:10]
}

func GenerateTapName(instanceID string) string {
	sum := sha1.Sum([]byte(instanceID))
	return "tap" + hex.EncodeToString(sum[:])[:10]
}

func GenerateGuestMAC(instanceID string) string {
	sum := sha1.Sum([]byte(instanceID))
	return fmt.Sprintf("AA:FC:%02X:%02X:%02X:%02X", sum[0], sum[1], sum[2], sum[3])
}

func GenerateGuestMACForIP(guestIP, instanceID string) string {
	addr, err := netip.ParseAddr(guestIP)
	if err != nil || !addr.Is4() {
		return GenerateGuestMAC(instanceID)
	}
	octets := addr.As4()
	return fmt.Sprintf("06:00:%02X:%02X:%02X:%02X", octets[0], octets[1], octets[2], octets[3])
}

func stateCIDR(hostIP string, prefix int) string {
	addr, err := netip.ParseAddr(hostIP)
	if err != nil {
		return ""
	}
	return netip.PrefixFrom(addr, prefix).Masked().String()
}
