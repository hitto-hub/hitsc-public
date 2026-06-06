package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/network"
)

func (s Service) verifyNetwork(ctx context.Context, state *model.InstanceState) (*model.NetworkVerifyResult, error) {
	if s.VerifyNetwork != nil {
		return s.VerifyNetwork(ctx, state)
	}
	return network.VerifyNetwork(ctx, state)
}

func (s Service) checkReady(ctx context.Context, state *model.InstanceState, timeout time.Duration) (*model.ReadinessResult, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if s.CheckReady != nil {
		return s.CheckReady(ctx, state, timeout)
	}
	return network.WaitForSSH(ctx, state, timeout)
}

func (s Service) waitReady(ctx context.Context, state *model.InstanceState) (*model.ReadinessResult, error) {
	return s.checkReady(ctx, state, s.ReadyTimeout)
}

func (s Service) checkSnapshotReady(ctx context.Context, state *model.InstanceState, timeout time.Duration) error {
	if state == nil || state.SnapshotReadyPoint != model.SnapshotReadyPointReuniqueWaiting {
		return nil
	}
	return waitForLogMarkerAny(ctx, []logMarkerFile{
		{Path: state.StdoutLog, Offset: state.StdoutLogOffset},
		{Path: state.StderrLog, Offset: state.StderrLogOffset},
	}, model.ReuniqueReadyMarker, timeout)
}

type logMarkerFile struct {
	Path   string
	Offset int64
}

func waitForLogMarkerAny(ctx context.Context, files []logMarkerFile, marker string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	lastSizes := make(map[string]int, len(files))
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		for _, file := range files {
			if file.Path == "" {
				continue
			}
			found, size, err := logFileContainsMarker(file.Path, file.Offset, marker)
			if err != nil {
				return err
			}
			lastSizes[file.Path] = size
			if found {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for marker %q in logs (%s)", marker, formatLastSizes(lastSizes))
}

func waitForLogMarker(ctx context.Context, path string, offset int64, marker string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var lastSize int
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		found, size, err := logFileContainsMarker(path, offset, marker)
		if err != nil {
			return err
		}
		lastSize = size
		if found {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for marker %q in %s (last_size=%d)", marker, path, lastSize)
}

func logFileContainsMarker(path string, offset int64, marker string) (bool, int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, 0, nil
		}
		return false, 0, err
	}
	size := len(b)
	if offset > 0 && offset < int64(len(b)) {
		b = b[offset:]
	} else if offset >= int64(len(b)) {
		b = nil
	}
	return strings.Contains(string(b), marker), size, nil
}

func formatLastSizes(sizes map[string]int) string {
	if len(sizes) == 0 {
		return "no log files read"
	}
	parts := make([]string, 0, len(sizes))
	for path, size := range sizes {
		parts = append(parts, fmt.Sprintf("%s last_size=%d", path, size))
	}
	return strings.Join(parts, ", ")
}

func (s Service) readinessDeadlineExceeded(state *model.InstanceState) bool {
	timeout := s.ReadyTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if state.StartedAt == "" {
		return false
	}
	startedAt, err := time.Parse(time.RFC3339, state.StartedAt)
	if err != nil {
		return true
	}
	return time.Since(startedAt) >= timeout
}

func (s Service) createTAP(name, hostIP string, prefix int) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.Create(name, hostIP, prefix)
}

func (s Service) createTAPInNamespace(namespace, name, hostIP string, prefix int) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.CreateInNamespace(namespace, name, hostIP, prefix)
}

func (s Service) createTAPForBridge(name, bridgeName string) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.CreateForBridge(name, bridgeName)
}

func (s Service) createTAPForBridgeInNamespace(namespace, name, bridgeName string) error {
	if s.TAP == nil {
		return fmt.Errorf("tap manager is not configured")
	}
	return s.TAP.CreateForBridgeInNamespace(namespace, name, bridgeName)
}

func (s Service) deleteTAP(name string) error {
	if s.TAP == nil {
		return nil
	}
	return s.TAP.Delete(name)
}

func (s Service) deleteTAPInNamespace(namespace, name string) error {
	if s.TAP == nil {
		return nil
	}
	return s.TAP.DeleteInNamespace(namespace, name)
}

func (s Service) createBridge(name, hostIP string, prefix int) error {
	if s.Bridge == nil {
		return fmt.Errorf("bridge manager is not configured")
	}
	return s.Bridge.Create(name, hostIP, prefix)
}

func (s Service) createBridgeInNamespace(namespace, name, hostIP string, prefix int) error {
	if s.Bridge == nil {
		return fmt.Errorf("bridge manager is not configured")
	}
	return s.Bridge.CreateInNamespace(namespace, name, hostIP, prefix)
}

func (s Service) deleteBridge(name string) error {
	if s.Bridge == nil {
		return nil
	}
	return s.Bridge.Delete(name)
}

func (s Service) deleteBridgeInNamespace(namespace, name string) error {
	if s.Bridge == nil {
		return nil
	}
	return s.Bridge.DeleteInNamespace(namespace, name)
}

func (s Service) createNamespace(name string) error {
	if s.Namespace == nil {
		return fmt.Errorf("namespace manager is not configured")
	}
	return s.Namespace.Create(name)
}

func (s Service) deleteNamespace(name string) error {
	if s.Namespace == nil {
		return nil
	}
	return s.Namespace.Delete(name)
}

func (s Service) createNAT(namespace, ticketID string, guestCIDRs []string) error {
	if len(guestCIDRs) == 0 {
		return nil
	}
	if s.NAT == nil {
		return fmt.Errorf("NAT manager is not configured")
	}
	return s.NAT.Create(namespace, ticketID, guestCIDRs)
}

func (s Service) deleteNAT(namespace, ticketID string) error {
	if s.NAT == nil {
		return nil
	}
	return s.NAT.Delete(namespace, ticketID)
}

func (s Service) createPortForwards(namespace, ticketID string, ports []model.PublishedPortState) error {
	if len(ports) == 0 {
		return nil
	}
	if s.PortForward == nil {
		return fmt.Errorf("port forward manager is not configured")
	}
	return s.PortForward.Create(namespace, ticketID, ports)
}

func (s Service) deletePortForwards(namespace, ticketID string, ports []model.PublishedPortState) error {
	if len(ports) == 0 || s.PortForward == nil {
		return nil
	}
	return s.PortForward.Delete(namespace, ticketID, ports)
}

func rememberError(first *error, err error) {
	if err != nil && *first == nil {
		*first = err
	}
}

func withCleanupError(primary, cleanupErr error) error {
	if cleanupErr == nil {
		return primary
	}
	if primary == nil {
		return fmt.Errorf("cleanup failed: %w", cleanupErr)
	}
	return errors.Join(primary, fmt.Errorf("cleanup failed: %w", cleanupErr))
}
