package network

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/hitto/hitsc/internal/execx"
	"github.com/hitto/hitsc/internal/model"
)

func WaitForSSH(ctx context.Context, state *model.InstanceState, timeout time.Duration) (*model.ReadinessResult, error) {
	res := &model.ReadinessResult{
		Address:        net.JoinHostPort(state.GuestIP, strconv.Itoa(state.SSHPort)),
		TimeoutSeconds: int(timeout.Seconds()),
	}
	if state.GuestIP == "" {
		res.Message = "guest_ip is empty"
		return res, fmt.Errorf(res.Message)
	}
	if state.SSHPort <= 0 || state.SSHPort > 65535 {
		res.Message = fmt.Sprintf("invalid ssh_port: %d", state.SSHPort)
		return res, fmt.Errorf(res.Message)
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	var lastErr error
	for {
		var err error
		if state.Namespace != "" {
			script := fmt.Sprintf("exec 3<>/dev/tcp/%s/%d", state.GuestIP, state.SSHPort)
			_, err = execx.Run(750*time.Millisecond, "ip", "netns", "exec", state.Namespace, "bash", "-c", script)
		} else {
			dialer := net.Dialer{Timeout: 750 * time.Millisecond}
			var conn net.Conn
			conn, err = dialer.DialContext(ctx, "tcp", res.Address)
			if err == nil {
				_ = conn.Close()
			}
		}
		if err == nil {
			res.SSHReachable = true
			return res, nil
		}
		lastErr = err

		select {
		case <-ctx.Done():
			res.Message = fmt.Sprintf("ssh readiness timed out: %v", lastErr)
			return res, fmt.Errorf(res.Message)
		case <-ticker.C:
		}
	}
}
