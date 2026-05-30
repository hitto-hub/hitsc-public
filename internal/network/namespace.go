package network

import (
	"fmt"
	"regexp"
	"time"

	"github.com/hitto/hitsc/internal/execx"
)

var namespaceNameRE = regexp.MustCompile(`^hn[0-9a-f]{10}$`)

type NamespaceManager struct {
	Timeout time.Duration
}

func NewNamespaceManager() NamespaceManager {
	return NamespaceManager{Timeout: 10 * time.Second}
}

func (m NamespaceManager) Create(name string) error {
	if !ValidNamespaceName(name) {
		return fmt.Errorf("invalid namespace name: %q", name)
	}
	if _, err := execx.Run(m.Timeout, "ip", "netns", "exec", name, "true"); err != nil {
		if _, err := execx.Run(m.Timeout, "ip", "netns", "add", name); err != nil {
			return err
		}
	}
	_, err := execx.Run(m.Timeout, "ip", "netns", "exec", name, "ip", "link", "set", "lo", "up")
	return err
}

func (m NamespaceManager) Delete(name string) error {
	if name == "" {
		return nil
	}
	if !ValidNamespaceName(name) {
		return fmt.Errorf("invalid namespace name: %q", name)
	}
	if _, err := execx.Run(m.Timeout, "ip", "netns", "exec", name, "true"); err != nil {
		return nil
	}
	if _, err := execx.Run(m.Timeout, "ip", "netns", "delete", name); err != nil {
		return err
	}
	return nil
}

func ValidNamespaceName(name string) bool {
	return namespaceNameRE.MatchString(name)
}

func runIP(timeout time.Duration, namespace string, args ...string) (execx.Result, error) {
	if namespace == "" {
		return execx.Run(timeout, "ip", args...)
	}
	if !ValidNamespaceName(namespace) {
		return execx.Result{}, fmt.Errorf("invalid namespace name: %q", namespace)
	}
	all := append([]string{"netns", "exec", namespace, "ip"}, args...)
	return execx.Run(timeout, "ip", all...)
}
