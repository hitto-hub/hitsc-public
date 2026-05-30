package safety

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func ValidateID(kind, value string) error {
	if !idPattern.MatchString(value) {
		return fmt.Errorf("%s %q is invalid; allowed: A-Z a-z 0-9 . _ - and max 64 chars", kind, value)
	}
	if strings.Contains(value, "..") {
		return fmt.Errorf("%s %q must not contain '..'", kind, value)
	}
	return nil
}

func SafeJoin(base string, elems ...string) (string, error) {
	cleanBase, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	target := filepath.Join(append([]string{cleanBase}, elems...)...)
	if err := EnsureUnder(target, cleanBase); err != nil {
		return "", err
	}
	return target, nil
}

func EnsureUnder(target, base string) error {
	cleanBase, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	cleanTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil {
		return err
	}
	if rel == "." || rel == "" {
		return fmt.Errorf("target %s must be below %s, not the base itself", cleanTarget, cleanBase)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("target %s is outside %s", cleanTarget, cleanBase)
	}
	return nil
}

func RemoveAllUnder(target, base string) error {
	if err := EnsureUnder(target, base); err != nil {
		return err
	}
	return os.RemoveAll(target)
}
