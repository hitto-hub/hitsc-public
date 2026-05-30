package network

import (
	"fmt"
	"strings"
	"time"
)

type BridgeManager struct {
	Timeout time.Duration
}

func NewBridgeManager() BridgeManager {
	return BridgeManager{Timeout: 10 * time.Second}
}

func (m BridgeManager) Create(name, hostIP string, prefix int) error {
	return m.CreateInNamespace("", name, hostIP, prefix)
}

func (m BridgeManager) CreateInNamespace(namespace, name, hostIP string, prefix int) error {
	if len(name) == 0 || len(name) > 15 {
		return fmt.Errorf("bridge name %q must be 1-15 chars", name)
	}
	if hostIP != "" && (prefix < 1 || prefix > 32) {
		return fmt.Errorf("prefix must be between 1 and 32")
	}

	run := func(args ...string) (string, error) {
		out, err := runIP(m.Timeout, namespace, args...)
		return out.Stdout, err
	}

	if _, err := run("link", "show", "dev", name); err != nil {
		if _, err := run("link", "add", "name", name, "type", "bridge"); err != nil {
			return err
		}
	}
	_, _ = run("addr", "flush", "dev", name)
	if hostIP != "" {
		if _, err := run("addr", "add", fmt.Sprintf("%s/%d", hostIP, prefix), "dev", name); err != nil {
			return err
		}
	}
	if _, err := run("link", "set", name, "up"); err != nil {
		return err
	}
	return nil
}

func (m BridgeManager) Delete(name string) error {
	return m.DeleteInNamespace("", name)
}

func (m BridgeManager) DeleteInNamespace(namespace, name string) error {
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
	if err := run("link", "delete", name, "type", "bridge"); err != nil {
		if strings.Contains(err.Error(), "Cannot find device") {
			return nil
		}
		return err
	}
	return nil
}
