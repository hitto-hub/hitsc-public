package bench

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEmitWritesJSONLWhenEnabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	t.Setenv(envEventsPath, path)
	t.Setenv(envRunID, "run-1")
	t.Setenv(envRootFSBackend, "current")
	t.Setenv(envRuntimeBackend, "direct")
	t.Setenv(envScenario, "start")
	t.Setenv(envCount, "3")
	t.Setenv(envParallel, "2")

	start := time.Unix(100, 0)
	finish := start.Add(1500 * time.Millisecond)
	Emit("rootfs_provision", start, finish, map[string]string{
		"problem_id":    "smoke-001",
		"ticket_id":     "tkt-001",
		"instance_id":   "tkt-001-g1",
		"node":          "default",
		"rootfs_method": "reflink",
		"path":          "/tmp/rootfs.ext4",
	}, nil)

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event Event
	if err := json.Unmarshal(body[:len(body)-1], &event); err != nil {
		t.Fatalf("event is not JSON: %v\n%s", err, body)
	}
	if event.RunID != "run-1" || event.ProblemID != "smoke-001" || event.Phase != "rootfs_provision" {
		t.Fatalf("unexpected event: %+v", event)
	}
	if event.DurationMS != 1500 {
		t.Fatalf("unexpected duration: %+v", event)
	}
	if event.RootFSBackend != "current" || event.RootFSMethod != "reflink" {
		t.Fatalf("unexpected rootfs metadata: %+v", event)
	}
	if event.Fields["path"] != "/tmp/rootfs.ext4" {
		t.Fatalf("custom field was not preserved: %+v", event.Fields)
	}
	if event.Fields["rootfs_method"] != "" {
		t.Fatalf("rootfs_method should be top-level only: %+v", event.Fields)
	}
}

func TestDoRecordsErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	t.Setenv(envEventsPath, path)

	want := errors.New("boom")
	got := Do("phase", nil, func() error { return want })
	if !errors.Is(got, want) {
		t.Fatalf("Do returned %v", got)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event Event
	if err := json.Unmarshal(body[:len(body)-1], &event); err != nil {
		t.Fatal(err)
	}
	if event.Result != "ERROR" || event.Error != "boom" {
		t.Fatalf("expected error event: %+v", event)
	}
}

func TestSpanEndResultRecordsCustomPhaseResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	t.Setenv(envEventsPath, path)

	span := Start("score", map[string]string{"ticket_id": "tkt-001"})
	span.Set("score_result", "FAIL")
	span.Set("exit_code", "1")
	span.EndResult("OK", nil)

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event Event
	if err := json.Unmarshal(body[:len(body)-1], &event); err != nil {
		t.Fatal(err)
	}
	if event.Result != "OK" {
		t.Fatalf("expected OK phase result: %+v", event)
	}
	if event.Fields["score_result"] != "FAIL" || event.Fields["exit_code"] != "1" {
		t.Fatalf("score fields were not preserved: %+v", event.Fields)
	}
}
