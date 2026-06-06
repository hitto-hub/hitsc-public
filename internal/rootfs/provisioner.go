package rootfs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	BackendCurrent = "current"
	BackendCopy    = "copy"
	BackendReflink = "reflink"

	MethodExisting = "existing"
	MethodReflink  = "reflink"
	MethodCopy     = "copy"
	MethodGoCopy   = "go-copy"
)

const copyTimeout = 30 * time.Minute

type Result struct {
	Backend string
	Method  string
}

type Provisioner interface {
	Name() string
	Provision(ctx context.Context, src, dst string) (*Result, error)
}

type commandRunner func(ctx context.Context, timeout time.Duration, name string, args ...string) error

func New(backend string) (Provisioner, error) {
	switch normalizeBackend(backend) {
	case BackendCurrent:
		return &currentProvisioner{runner: runCommand}, nil
	case BackendCopy:
		return &copyProvisioner{runner: runCommand}, nil
	case BackendReflink:
		return &reflinkProvisioner{runner: runCommand}, nil
	default:
		return nil, fmt.Errorf("unknown rootfs backend: %s", backend)
	}
}

func NewInvalid(name string, err error) Provisioner {
	return invalidProvisioner{name: normalizeBackend(name), err: err}
}

func normalizeBackend(backend string) string {
	backend = strings.ToLower(strings.TrimSpace(backend))
	if backend == "" {
		return BackendCurrent
	}
	return backend
}

type currentProvisioner struct {
	runner commandRunner
}

func (p *currentProvisioner) Name() string {
	return BackendCurrent
}

func (p *currentProvisioner) Provision(ctx context.Context, src, dst string) (*Result, error) {
	if result, ok, err := prepareDestination(p.Name(), src, dst); ok || err != nil {
		return result, err
	}
	if runtime.GOOS == "linux" {
		if err := p.runner(ctx, copyTimeout, "cp", "--reflink=always", src, dst); err == nil {
			return &Result{Backend: p.Name(), Method: MethodReflink}, nil
		}
		removePartialDestination(dst)
		if err := p.runner(ctx, copyTimeout, "cp", "--reflink=never", src, dst); err == nil {
			return &Result{Backend: p.Name(), Method: MethodCopy}, nil
		}
		removePartialDestination(dst)
	}
	if err := copyFile(src, dst); err != nil {
		return nil, err
	}
	return &Result{Backend: p.Name(), Method: MethodGoCopy}, nil
}

type copyProvisioner struct {
	runner commandRunner
}

func (p *copyProvisioner) Name() string {
	return BackendCopy
}

func (p *copyProvisioner) Provision(ctx context.Context, src, dst string) (*Result, error) {
	if result, ok, err := prepareDestination(p.Name(), src, dst); ok || err != nil {
		return result, err
	}
	if runtime.GOOS == "linux" {
		if err := p.runner(ctx, copyTimeout, "cp", "--reflink=never", src, dst); err == nil {
			return &Result{Backend: p.Name(), Method: MethodCopy}, nil
		}
		removePartialDestination(dst)
	}
	if err := copyFile(src, dst); err != nil {
		return nil, err
	}
	return &Result{Backend: p.Name(), Method: MethodGoCopy}, nil
}

type reflinkProvisioner struct {
	runner commandRunner
}

func (p *reflinkProvisioner) Name() string {
	return BackendReflink
}

func (p *reflinkProvisioner) Provision(ctx context.Context, src, dst string) (*Result, error) {
	if result, ok, err := prepareDestination(p.Name(), src, dst); ok || err != nil {
		return result, err
	}
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("rootfs reflink backend requires linux")
	}
	if err := p.runner(ctx, copyTimeout, "cp", "--reflink=always", src, dst); err != nil {
		removePartialDestination(dst)
		return nil, fmt.Errorf("rootfs reflink backend failed: %w", err)
	}
	return &Result{Backend: p.Name(), Method: MethodReflink}, nil
}

func removePartialDestination(dst string) {
	if dst == "" {
		return
	}
	_ = os.Remove(dst)
}

type invalidProvisioner struct {
	name string
	err  error
}

func (p invalidProvisioner) Name() string {
	if p.name == "" {
		return "invalid"
	}
	return p.name
}

func (p invalidProvisioner) Provision(context.Context, string, string) (*Result, error) {
	return nil, p.err
}

func prepareDestination(backend, src, dst string) (*Result, bool, error) {
	if src == "" || dst == "" {
		return nil, false, fmt.Errorf("source and destination are required")
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return nil, false, fmt.Errorf("rootfs template is not readable: %w", err)
	}
	if !srcInfo.Mode().IsRegular() {
		return nil, false, fmt.Errorf("rootfs template is not a regular file: %s", src)
	}
	if dstInfo, err := os.Stat(dst); err == nil {
		if !dstInfo.Mode().IsRegular() {
			return nil, false, fmt.Errorf("rootfs destination exists but is not a regular file: %s", dst)
		}
		return &Result{Backend: backend, Method: MethodExisting}, true, nil
	} else if !os.IsNotExist(err) {
		return nil, false, err
	}
	return nil, false, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode())
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		removePartialDestination(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		removePartialDestination(dst)
		return err
	}
	return nil
}

func runCommand(ctx context.Context, timeout time.Duration, name string, args ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cmdCtx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s timed out after %s", commandLine(name, args), timeout)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return fmt.Errorf("%s failed: %w: %s", commandLine(name, args), err, msg)
		}
		return fmt.Errorf("%s failed: %w", commandLine(name, args), err)
	}
	return nil
}

func commandLine(name string, args []string) string {
	all := append([]string{name}, args...)
	return strings.Join(all, " ")
}
