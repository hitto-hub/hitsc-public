package execx

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type Result struct {
	Stdout string
	Stderr string
}

func Run(timeout time.Duration, name string, args ...string) (Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if ctx.Err() == context.DeadlineExceeded {
		return res, fmt.Errorf("%s timed out after %s", commandLine(name, args), timeout)
	}
	if err != nil {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if msg != "" {
			return res, fmt.Errorf("%s failed: %w: %s", commandLine(name, args), err, msg)
		}
		return res, fmt.Errorf("%s failed: %w", commandLine(name, args), err)
	}
	return res, nil
}

func commandLine(name string, args []string) string {
	all := append([]string{name}, args...)
	return strings.Join(all, " ")
}
