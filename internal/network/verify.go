package network

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/model"
)

// VerifyNetwork performs host-side networking checks for a running instance.
func VerifyNetwork(ctx context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
	if state.BridgeName != "" {
		return VerifyBridgeNetwork(ctx, state)
	}
	res := &model.NetworkVerifyResult{
		ExpectedTapName: state.TapName,
		HostIP:          state.HostIP,
		GuestIP:         state.GuestIP,
		Prefix:          state.Prefix,
	}

	if state.TapName == "" {
		return res, fmt.Errorf("tap_name is empty")
	}

	timeout := 10 * time.Second

	// 1. Check if TAP exists and is UP
	linkOut, err := runIP(timeout, state.Namespace, "link", "show", "dev", state.TapName)
	if err == nil {
		res.TapExists = true
		if strings.Contains(linkOut.Stdout, "UP") && strings.Contains(linkOut.Stdout, "LOWER_UP") {
			res.TapUp = true
		} else if strings.Contains(linkOut.Stdout, "state UP") || strings.Contains(linkOut.Stdout, "state UNKNOWN") {
			if strings.Contains(linkOut.Stdout, ",UP") || strings.Contains(linkOut.Stdout, "<UP") {
				res.TapUp = true
			}
		}
	} else {
		return res, fmt.Errorf("ip link show failed: %w", err)
	}

	if !res.TapUp {
		return res, fmt.Errorf("tap %s is not UP", state.TapName)
	}

	// 2. Check if HostIP is assigned
	addrOut, err := runIP(timeout, state.Namespace, "addr", "show", "dev", state.TapName)
	if err == nil {
		expectedAddrStr := fmt.Sprintf("%s/%d", state.HostIP, state.Prefix)
		if strings.Contains(addrOut.Stdout, expectedAddrStr) {
			res.HostIPAssigned = true
		} else {
			return res, fmt.Errorf("host IP %s not assigned to tap %s", expectedAddrStr, state.TapName)
		}
	} else {
		return res, fmt.Errorf("ip addr show failed: %w", err)
	}

	// 3. Check if route to guest IP goes through tap
	routeOut, err := runIP(timeout, state.Namespace, "route", "get", state.GuestIP)
	if err == nil {
		fields := strings.Fields(routeOut.Stdout)
		for i, field := range fields {
			if field == "dev" && i+1 < len(fields) {
				res.ActualRouteDev = fields[i+1]
				if res.ActualRouteDev == state.TapName {
					res.RouteDevMatches = true
				}
				break
			}
		}
		if !res.RouteDevMatches {
			return res, fmt.Errorf("route to %s uses %s, expected %s", state.GuestIP, res.ActualRouteDev, state.TapName)
		}
	} else {
		return res, fmt.Errorf("ip route get failed: %w", err)
	}

	// 4. Check firecracker.json
	b, err := os.ReadFile(state.ConfigPath)
	if err == nil {
		var fcConfig struct {
			NetworkInterfaces []struct {
				HostDevName string `json:"host_dev_name"`
			} `json:"network-interfaces"`
		}
		if err := json.Unmarshal(b, &fcConfig); err == nil && len(fcConfig.NetworkInterfaces) > 0 {
			if fcConfig.NetworkInterfaces[0].HostDevName == state.TapName {
				res.ConfigTapMatches = true
			} else {
				return res, fmt.Errorf("firecracker.json host_dev_name is %s, expected %s", fcConfig.NetworkInterfaces[0].HostDevName, state.TapName)
			}
		} else {
			return res, fmt.Errorf("failed to parse firecracker.json network-interfaces: %v", err)
		}
	} else {
		return res, fmt.Errorf("failed to read %s: %w", state.ConfigPath, err)
	}

	return res, nil
}

// VerifyBridgeNetwork performs host-side networking checks for a Firecracker
// TAP enslaved to a Linux bridge.
func VerifyBridgeNetwork(ctx context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
	if len(state.NICs) > 0 {
		return verifyBridgeNICs(ctx, state)
	}
	res := &model.NetworkVerifyResult{
		ExpectedTapName: state.TapName,
		BridgeName:      state.BridgeName,
		HostIP:          state.HostIP,
		GuestIP:         state.GuestIP,
		Prefix:          state.Prefix,
	}
	if state.BridgeName == "" {
		return res, fmt.Errorf("bridge_name is empty")
	}
	if state.TapName == "" {
		return res, fmt.Errorf("tap_name is empty")
	}

	timeout := 10 * time.Second
	bridgeOut, err := runIP(timeout, state.Namespace, "link", "show", "dev", state.BridgeName)
	if err != nil {
		return res, fmt.Errorf("ip link show bridge failed: %w", err)
	}
	res.BridgeExists = true
	if linkLooksUp(bridgeOut.Stdout) {
		res.BridgeUp = true
	}
	if !res.BridgeUp {
		return res, fmt.Errorf("bridge %s is not UP", state.BridgeName)
	}

	tapOut, err := runIP(timeout, state.Namespace, "link", "show", "dev", state.TapName)
	if err != nil {
		return res, fmt.Errorf("ip link show tap failed: %w", err)
	}
	res.TapExists = true
	if linkLooksUp(tapOut.Stdout) {
		res.TapUp = true
	}
	if !res.TapUp {
		return res, fmt.Errorf("tap %s is not UP", state.TapName)
	}
	if !strings.Contains(tapOut.Stdout, "master "+state.BridgeName) {
		return res, fmt.Errorf("tap %s is not enslaved to bridge %s", state.TapName, state.BridgeName)
	}

	addrOut, err := runIP(timeout, state.Namespace, "addr", "show", "dev", state.BridgeName)
	if err != nil {
		return res, fmt.Errorf("ip addr show bridge failed: %w", err)
	}
	expectedAddrStr := fmt.Sprintf("%s/%d", state.HostIP, state.Prefix)
	if strings.Contains(addrOut.Stdout, expectedAddrStr) {
		res.HostIPAssigned = true
	} else {
		return res, fmt.Errorf("host IP %s not assigned to bridge %s", expectedAddrStr, state.BridgeName)
	}

	routeOut, err := runIP(timeout, state.Namespace, "route", "get", state.GuestIP)
	if err != nil {
		return res, fmt.Errorf("ip route get failed: %w", err)
	}
	fields := strings.Fields(routeOut.Stdout)
	for i, field := range fields {
		if field == "dev" && i+1 < len(fields) {
			res.ActualRouteDev = fields[i+1]
			if res.ActualRouteDev == state.BridgeName {
				res.RouteDevMatches = true
			}
			break
		}
	}
	if !res.RouteDevMatches {
		return res, fmt.Errorf("route to %s uses %s, expected %s", state.GuestIP, res.ActualRouteDev, state.BridgeName)
	}

	if err := verifyConfigTap(state, res); err != nil {
		return res, err
	}
	return res, nil
}

func verifyBridgeNICs(_ context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
	primary := state.NICs[0]
	for _, nic := range state.NICs {
		if nic.Management {
			primary = nic
			break
		}
	}
	res := &model.NetworkVerifyResult{
		ExpectedTapName: primary.TapName,
		BridgeName:      primary.BridgeName,
		HostIP:          primary.HostIP,
		GuestIP:         primary.GuestIP,
		Prefix:          primary.Prefix,
	}
	timeout := 10 * time.Second
	seenBridge := map[string]bool{}
	for _, nic := range state.NICs {
		if nic.BridgeName == "" {
			return res, fmt.Errorf("nic %s bridge_name is empty", nic.Name)
		}
		if !seenBridge[nic.BridgeName] {
			bridgeOut, err := runIP(timeout, state.Namespace, "link", "show", "dev", nic.BridgeName)
			if err != nil {
				return res, fmt.Errorf("ip link show bridge failed for %s: %w", nic.BridgeName, err)
			}
			if !linkLooksUp(bridgeOut.Stdout) {
				return res, fmt.Errorf("bridge %s is not UP", nic.BridgeName)
			}
			seenBridge[nic.BridgeName] = true
		}
		tapOut, err := runIP(timeout, state.Namespace, "link", "show", "dev", nic.TapName)
		if err != nil {
			return res, fmt.Errorf("ip link show tap failed for %s: %w", nic.TapName, err)
		}
		if !linkLooksUp(tapOut.Stdout) {
			return res, fmt.Errorf("tap %s is not UP", nic.TapName)
		}
		if !strings.Contains(tapOut.Stdout, "master "+nic.BridgeName) {
			return res, fmt.Errorf("tap %s is not enslaved to bridge %s", nic.TapName, nic.BridgeName)
		}
		if nic.HostIP != "" {
			addrOut, err := runIP(timeout, state.Namespace, "addr", "show", "dev", nic.BridgeName)
			if err != nil {
				return res, fmt.Errorf("ip addr show bridge failed for %s: %w", nic.BridgeName, err)
			}
			expectedAddrStr := fmt.Sprintf("%s/%d", nic.HostIP, nic.Prefix)
			if !strings.Contains(addrOut.Stdout, expectedAddrStr) {
				return res, fmt.Errorf("host IP %s not assigned to bridge %s", expectedAddrStr, nic.BridgeName)
			}
		}
	}
	res.TapExists = true
	res.TapUp = true
	res.BridgeExists = true
	res.BridgeUp = true
	res.HostIPAssigned = primary.HostIP == ""
	if primary.HostIP != "" {
		res.HostIPAssigned = true
		routeOut, err := runIP(timeout, state.Namespace, "route", "get", primary.GuestIP)
		if err != nil {
			return res, fmt.Errorf("ip route get failed: %w", err)
		}
		fields := strings.Fields(routeOut.Stdout)
		for i, field := range fields {
			if field == "dev" && i+1 < len(fields) {
				res.ActualRouteDev = fields[i+1]
				if res.ActualRouteDev == primary.BridgeName {
					res.RouteDevMatches = true
				}
				break
			}
		}
		if !res.RouteDevMatches {
			return res, fmt.Errorf("route to %s uses %s, expected %s", primary.GuestIP, res.ActualRouteDev, primary.BridgeName)
		}
	} else {
		res.RouteDevMatches = true
	}
	if err := verifyConfigTaps(state, res); err != nil {
		return res, err
	}
	return res, nil
}

func linkLooksUp(output string) bool {
	if strings.Contains(output, "UP") && strings.Contains(output, "LOWER_UP") {
		return true
	}
	if strings.Contains(output, "state UP") || strings.Contains(output, "state UNKNOWN") {
		return strings.Contains(output, ",UP") || strings.Contains(output, "<UP")
	}
	return false
}

func verifyConfigTap(state *model.InstanceState, res *model.NetworkVerifyResult) error {
	b, err := os.ReadFile(state.ConfigPath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", state.ConfigPath, err)
	}
	var fcConfig struct {
		NetworkInterfaces []struct {
			HostDevName string `json:"host_dev_name"`
		} `json:"network-interfaces"`
	}
	if err := json.Unmarshal(b, &fcConfig); err != nil || len(fcConfig.NetworkInterfaces) == 0 {
		return fmt.Errorf("failed to parse firecracker.json network-interfaces: %v", err)
	}
	if fcConfig.NetworkInterfaces[0].HostDevName != state.TapName {
		return fmt.Errorf("firecracker.json host_dev_name is %s, expected %s", fcConfig.NetworkInterfaces[0].HostDevName, state.TapName)
	}
	res.ConfigTapMatches = true
	return nil
}

func verifyConfigTaps(state *model.InstanceState, res *model.NetworkVerifyResult) error {
	b, err := os.ReadFile(state.ConfigPath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", state.ConfigPath, err)
	}
	var fcConfig struct {
		NetworkInterfaces []struct {
			IfaceID     string `json:"iface_id"`
			HostDevName string `json:"host_dev_name"`
		} `json:"network-interfaces"`
	}
	if err := json.Unmarshal(b, &fcConfig); err != nil {
		return fmt.Errorf("failed to parse firecracker.json network-interfaces: %w", err)
	}
	want := map[string]string{}
	for _, nic := range state.NICs {
		want[nic.Name] = nic.TapName
	}
	for _, iface := range fcConfig.NetworkInterfaces {
		if want[iface.IfaceID] == iface.HostDevName {
			delete(want, iface.IfaceID)
		}
	}
	if len(want) != 0 {
		return fmt.Errorf("firecracker.json missing or mismatched network interfaces: %v", want)
	}
	res.ConfigTapMatches = true
	return nil
}
