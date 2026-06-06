package bench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const (
	envEventsPath     = "HITSC_BENCH_EVENTS"
	envRunID          = "HITSC_BENCH_RUN_ID"
	envBatchID        = "HITSC_BENCH_BATCH_ID"
	envTrialID        = "HITSC_BENCH_TRIAL_ID"
	envRootFSBackend  = "HITSC_BENCH_ROOTFS_BACKEND"
	envRuntimeBackend = "HITSC_BENCH_RUNTIME_BACKEND"
	envScenario       = "HITSC_BENCH_SCENARIO"
	envArrivalPattern = "HITSC_BENCH_ARRIVAL_PATTERN"
	envCacheState     = "HITSC_BENCH_CACHE_STATE"
	envCount          = "HITSC_BENCH_COUNT"
	envParallel       = "HITSC_BENCH_PARALLEL"
)

var writeMu sync.Mutex

type Event struct {
	TSWall         string            `json:"ts_wall"`
	TSUnixNano     int64             `json:"ts_unix_nano"`
	RunID          string            `json:"run_id,omitempty"`
	BatchID        string            `json:"batch_id,omitempty"`
	TrialID        string            `json:"trial_id,omitempty"`
	TicketID       string            `json:"ticket_id,omitempty"`
	ProblemID      string            `json:"problem_id,omitempty"`
	InstanceID     string            `json:"instance_id,omitempty"`
	Node           string            `json:"node,omitempty"`
	RootFSBackend  string            `json:"rootfs_backend,omitempty"`
	RootFSMethod   string            `json:"rootfs_method,omitempty"`
	RuntimeBackend string            `json:"runtime_backend,omitempty"`
	Scenario       string            `json:"scenario,omitempty"`
	ArrivalPattern string            `json:"arrival_pattern,omitempty"`
	CacheState     string            `json:"cache_state,omitempty"`
	Count          int               `json:"count,omitempty"`
	Parallel       int               `json:"parallel,omitempty"`
	Phase          string            `json:"phase"`
	StartedAt      string            `json:"started_at"`
	FinishedAt     string            `json:"finished_at"`
	DurationMS     float64           `json:"duration_ms"`
	Result         string            `json:"result"`
	Error          string            `json:"error,omitempty"`
	Fields         map[string]string `json:"fields,omitempty"`
}

type Span struct {
	phase  string
	start  time.Time
	fields map[string]string
}

func Enabled() bool {
	return os.Getenv(envEventsPath) != ""
}

func Start(phase string, fields map[string]string) *Span {
	if !Enabled() {
		return nil
	}
	return &Span{
		phase:  phase,
		start:  time.Now(),
		fields: cloneFields(fields),
	}
}

func (s *Span) Set(key, value string) {
	if s == nil {
		return
	}
	if s.fields == nil {
		s.fields = map[string]string{}
	}
	s.fields[key] = value
}

func (s *Span) End(err error) {
	if s == nil {
		return
	}
	result := "OK"
	if err != nil {
		result = "ERROR"
	}
	EmitResult(s.phase, s.start, time.Now(), s.fields, result, err)
}

func (s *Span) EndResult(result string, err error) {
	if s == nil {
		return
	}
	EmitResult(s.phase, s.start, time.Now(), s.fields, result, err)
}

func Do(phase string, fields map[string]string, fn func() error) error {
	span := Start(phase, fields)
	err := fn()
	span.End(err)
	return err
}

func Emit(phase string, startedAt, finishedAt time.Time, fields map[string]string, err error) {
	result := "OK"
	if err != nil {
		result = "ERROR"
	}
	EmitResult(phase, startedAt, finishedAt, fields, result, err)
}

func EmitResult(phase string, startedAt, finishedAt time.Time, fields map[string]string, result string, err error) {
	path := os.Getenv(envEventsPath)
	if path == "" {
		return
	}
	if result == "" {
		result = "OK"
	}
	event := Event{
		TSWall:         finishedAt.Format(time.RFC3339Nano),
		TSUnixNano:     finishedAt.UnixNano(),
		RunID:          os.Getenv(envRunID),
		BatchID:        os.Getenv(envBatchID),
		TrialID:        firstNonEmpty(field(fields, "trial_id"), os.Getenv(envTrialID)),
		TicketID:       field(fields, "ticket_id"),
		ProblemID:      field(fields, "problem_id"),
		InstanceID:     field(fields, "instance_id"),
		Node:           field(fields, "node"),
		RootFSBackend:  firstNonEmpty(field(fields, "rootfs_backend"), os.Getenv(envRootFSBackend)),
		RootFSMethod:   field(fields, "rootfs_method"),
		RuntimeBackend: firstNonEmpty(field(fields, "runtime_backend"), os.Getenv(envRuntimeBackend)),
		Scenario:       os.Getenv(envScenario),
		ArrivalPattern: os.Getenv(envArrivalPattern),
		CacheState:     os.Getenv(envCacheState),
		Count:          atoi(os.Getenv(envCount)),
		Parallel:       atoi(os.Getenv(envParallel)),
		Phase:          phase,
		StartedAt:      startedAt.Format(time.RFC3339Nano),
		FinishedAt:     finishedAt.Format(time.RFC3339Nano),
		DurationMS:     float64(finishedAt.Sub(startedAt).Microseconds()) / 1000.0,
		Result:         result,
		Fields:         stripKnownFields(fields),
	}
	if err != nil {
		event.Error = err.Error()
	}
	writeEvent(path, event)
}

func writeEvent(path string, event Event) {
	b, err := json.Marshal(event)
	if err != nil {
		return
	}
	writeMu.Lock()
	defer writeMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func cloneFields(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func stripKnownFields(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		switch k {
		case "ticket_id", "problem_id", "instance_id", "node", "rootfs_backend", "rootfs_method", "runtime_backend", "trial_id":
			continue
		default:
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func field(fields map[string]string, key string) string {
	if fields == nil {
		return ""
	}
	return fields[key]
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func atoi(value string) int {
	n, _ := strconv.Atoi(value)
	return n
}
