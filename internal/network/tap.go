package network

import (
	"fmt"
	"strings"
	"time"
)

type TAPManager struct {
	Timeout time.Duration
}

func NewTAPManager() TAPManager {
	return TAPManager{Timeout: 10 * time.Second}
}

func (m TAPManager) Create(name, hostIP string, prefix int) error {
	return m.CreateInNamespace("", name, hostIP, prefix)
}

func (m TAPManager) CreateInNamespace(namespace, name, hostIP string, prefix int) error {
	if len(name) == 0 || len(name) > 15 {
		return fmt.Errorf("tap name %q must be 1-15 chars", name)
	}
	if hostIP == "" {
		return fmt.Errorf("host IP is required")
	}
	if prefix < 1 || prefix > 32 {
		return fmt.Errorf("prefix must be between 1 and 32")
	}

	run := func(args ...string) error {
		_, err := runIP(m.Timeout, namespace, args...)
		return err
	}

	if err := run("link", "show", "dev", name); err != nil {
		if err := run("tuntap", "add", "dev", name, "mode", "tap"); err != nil {
			return err
		}
	}
	_ = run("addr", "flush", "dev", name)
	if err := run("addr", "add", fmt.Sprintf("%s/%d", hostIP, prefix), "dev", name); err != nil {
		return err
	}
	if err := run("link", "set", name, "up"); err != nil {
		return err
	}
	return nil
}

func (m TAPManager) CreateForBridge(name, bridgeName string) error {
	return m.CreateForBridgeInNamespace("", name, bridgeName)
}

func (m TAPManager) CreateForBridgeInNamespace(namespace, name, bridgeName string) error {
	if len(name) == 0 || len(name) > 15 {
		return fmt.Errorf("tap name %q must be 1-15 chars", name)
	}
	if bridgeName == "" {
		return fmt.Errorf("bridge name is required")
	}
	run := func(args ...string) error {
		_, err := runIP(m.Timeout, namespace, args...)
		return err
	}
	if err := run("link", "show", "dev", name); err != nil {
		if err := run("tuntap", "add", "dev", name, "mode", "tap"); err != nil {
			return err
		}
	}
	_ = run("addr", "flush", "dev", name)
	if err := run("link", "set", name, "master", bridgeName); err != nil {
		return err
	}
	if err := run("link", "set", name, "up"); err != nil {
		return err
	}
	return nil
}

func (m TAPManager) Delete(name string) error {
	return m.DeleteInNamespace("", name)
}

func (m TAPManager) DeleteInNamespace(namespace, name string) error {
	if name == "" {
		return nil
	}
	run := func(args ...string) error {
		_, err := runIP(m.Timeout, namespace, args...)
		return err
	}
	if err := run("link", "show", "dev", name); err != nil {
		return nil
	}
	_ = run("link", "set", name, "down")
	if err := run("tuntap", "del", "dev", name, "mode", "tap"); err != nil {
		if strings.Contains(err.Error(), "Cannot find device") {
			return nil
		}
		if fallbackErr := run("link", "delete", name); fallbackErr != nil {
			return fmt.Errorf("delete tap failed: %w; fallback failed: %v", err, fallbackErr)
		}
	}
	return nil
}
