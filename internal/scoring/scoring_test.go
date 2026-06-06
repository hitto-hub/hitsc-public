package scoring

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hitto/hitsc/internal/bench"
	"github.com/hitto/hitsc/internal/model"
)

func TestScoreRunsCommandWithGuestIP(t *testing.T) {
	dir := t.TempDir()
	outputPath := filepath.Join(dir, "arg.txt")
	scriptPath := filepath.Join(dir, "check.sh")
	script := "#!/usr/bin/env sh\nset -eu\nprintf '%s' \"$1\" > \"$HITSC_OUTPUT_PATH\"\necho OK\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HITSC_OUTPUT_PATH", outputPath)
	problem := &model.Problem{
		ProblemDir: dir,
		Scoring: model.ScoringConfig{
			Type:           "command",
			Command:        "check.sh",
			TimeoutSeconds: 2,
		},
	}
	instance := &model.InstanceState{
		InstanceID: "tkt-20260529-013245-a8f3c9-g1",
		TicketID:   "tkt-20260529-013245-a8f3c9",
		ProblemID:  "nginx-001",
		GuestIP:    "172.16.10.2",
	}

	record, err := Runner{}.Score(problem, instance)
	if err != nil {
		t.Fatal(err)
	}
	if record.Result != "PASS" || !strings.Contains(record.Message, "OK") {
		t.Fatalf("unexpected score record: %+v", record)
	}
	b, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != instance.GuestIP {
		t.Fatalf("command did not receive guest IP: %q", string(b))
	}
}

func TestScoreReportsCheckerExitAsFail(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "check.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/usr/bin/env sh\nexit 42\n"), 0755); err != nil {
		t.Fatal(err)
	}
	problem := &model.Problem{
		ProblemDir: dir,
		Scoring: model.ScoringConfig{
			Command:        "check.sh",
			TimeoutSeconds: 2,
		},
	}
	instance := &model.InstanceState{
		InstanceID: "tkt-20260529-013245-a8f3c9-g1",
		TicketID:   "tkt-20260529-013245-a8f3c9",
		ProblemID:  "nginx-001",
		GuestIP:    "172.16.10.2",
	}

	record, err := Runner{}.Score(problem, instance)
	if err != nil {
		t.Fatal(err)
	}
	if record.Result != model.ScoreFail || record.ExitCode != 42 {
		t.Fatalf("unexpected score record: %+v", record)
	}
}

func TestScoreRunsCheckerWithoutInteractiveTerminal(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "check.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
if [ -t 0 ]; then
  echo "stdin is a terminal" >&2
  exit 11
fi
if exec 9</dev/tty 2>/dev/null; then
  echo "checker can read controlling tty" >&2
  exit 12
fi
echo "OK"
`
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	problem := &model.Problem{
		ProblemDir: dir,
		Scoring: model.ScoringConfig{
			Command:        "check.sh",
			TimeoutSeconds: 2,
		},
	}
	instance := &model.InstanceState{
		InstanceID: "tkt-20260529-013245-a8f3c9-g1",
		TicketID:   "tkt-20260529-013245-a8f3c9",
		ProblemID:  "nginx-001",
		GuestIP:    "172.16.10.2",
	}

	record, err := Runner{}.Score(problem, instance)
	if err != nil {
		t.Fatal(err)
	}
	if record.Result != model.ScorePass {
		t.Fatalf("unexpected score record: %+v", record)
	}
}

func TestScoreBenchEventSeparatesScoreFailFromPhaseError(t *testing.T) {
	dir := t.TempDir()
	eventsPath := filepath.Join(dir, "events.jsonl")
	t.Setenv("HITSC_BENCH_EVENTS", eventsPath)

	scriptPath := filepath.Join(dir, "check.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/usr/bin/env sh\nexit 42\n"), 0755); err != nil {
		t.Fatal(err)
	}
	problem := &model.Problem{
		ID:         "nginx-001",
		ProblemDir: dir,
		Scoring: model.ScoringConfig{
			Command:        "check.sh",
			TimeoutSeconds: 2,
		},
	}
	instance := &model.InstanceState{
		InstanceID: "tkt-20260529-013245-a8f3c9-g1",
		TicketID:   "tkt-20260529-013245-a8f3c9",
		ProblemID:  "nginx-001",
		GuestIP:    "172.16.10.2",
	}

	record, err := Runner{}.Score(problem, instance)
	if err != nil {
		t.Fatal(err)
	}
	if record.Result != model.ScoreFail {
		t.Fatalf("unexpected score record: %+v", record)
	}

	body, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	var event bench.Event
	if err := json.Unmarshal(body[:len(body)-1], &event); err != nil {
		t.Fatal(err)
	}
	if event.Result != "OK" {
		t.Fatalf("score FAIL should be a successful benchmark phase: %+v", event)
	}
	if event.Fields["score_result"] != "FAIL" || event.Fields["exit_code"] != "42" || event.Fields["error_class"] != "NONE" {
		t.Fatalf("unexpected score event fields: %+v", event.Fields)
	}
}

func TestScoreReportsMissingCheckerAsError(t *testing.T) {
	dir := t.TempDir()
	problem := &model.Problem{
		ProblemDir: dir,
		Scoring: model.ScoringConfig{
			Command:        "missing-check.sh",
			TimeoutSeconds: 2,
		},
	}
	instance := &model.InstanceState{
		InstanceID: "tkt-20260529-013245-a8f3c9-g1",
		TicketID:   "tkt-20260529-013245-a8f3c9",
		ProblemID:  "nginx-001",
		GuestIP:    "172.16.10.2",
	}

	record, err := Runner{}.Score(problem, instance)
	if err != nil {
		t.Fatal(err)
	}
	if record.Result != model.ScoreError || record.ExitCode != -1 {
		t.Fatalf("unexpected score record: %+v", record)
	}
}
