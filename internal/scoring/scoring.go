package scoring

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/store"
)

type Runner struct {
	Store *store.Store
}

func (r Runner) Score(problem *model.Problem, instance *model.InstanceState) (model.ScoreAttempt, error) {
	timeout := time.Duration(problem.Scoring.TimeoutSeconds) * time.Second
	startedAt := time.Now().Format(time.RFC3339)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	commandPath := problem.Scoring.Command
	if !filepath.IsAbs(commandPath) && problem.ProblemDir != "" {
		commandPath = filepath.Join(problem.ProblemDir, commandPath)
	}
	cmd := exec.CommandContext(ctx, commandPath, instance.GuestIP)
	if instance.Namespace != "" {
		cmd = exec.CommandContext(ctx, "ip", "netns", "exec", instance.Namespace, commandPath, instance.GuestIP)
	}
	cmd.Env = append(os.Environ(),
		"HITSC_GUEST_IP="+instance.GuestIP,
		"HITSC_INSTANCE_ID="+instance.InstanceID,
		"HITSC_TICKET_ID="+instance.TicketID,
		"HITSC_PROBLEM_ID="+instance.ProblemID,
		"HITSC_NETNS="+instance.Namespace,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	finishedAt := time.Now().Format(time.RFC3339)
	message := strings.TrimSpace(stdout.String())
	if serr := strings.TrimSpace(stderr.String()); serr != "" {
		if message != "" {
			message += "\n"
		}
		message += serr
	}
	if ctx.Err() == context.DeadlineExceeded {
		message = fmt.Sprintf("scoring timed out after %s", timeout)
	}
	if message == "" && err != nil {
		message = err.Error()
	}
	result := model.ScorePass
	score := 100
	exitCode := 0
	if err != nil {
		score = 0
		exitCode = commandExitCode(err)
		if isCommandExit(err) {
			result = model.ScoreFail
		} else {
			result = model.ScoreError
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		result = model.ScoreTimeout
	}
	record := model.ScoreAttempt{
		ID:         scoreAttemptID(),
		TicketID:   instance.TicketID,
		InstanceID: instance.InstanceID,
		Result:     result,
		Score:      score,
		ExitCode:   exitCode,
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		Message:    message,
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
	}
	if r.Store != nil {
		if dbErr := r.Store.InsertScoreAttempt(record); dbErr != nil {
			return record, dbErr
		}
	}
	return record, nil
}

func isCommandExit(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}

func commandExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok {
			return status.ExitStatus()
		}
	}
	return -1
}

func scoreAttemptID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "score-" + time.Now().UTC().Format("20060102-150405")
	}
	return "score-" + time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}
