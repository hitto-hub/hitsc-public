package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTicketDetailJSONUsesInstancesOnly(t *testing.T) {
	detail := TicketDetail{
		Ticket: &Ticket{ID: "tkt-20260530-000000-abcdef", ProblemID: "smoke-001", Status: TicketActive},
		Instances: []InstanceState{{
			InstanceID: "tkt-20260530-000000-abcdef-g1",
			TicketID:   "tkt-20260530-000000-abcdef",
			ProblemID:  "smoke-001",
			Status:     StatusRunning,
			GuestIP:    "172.16.20.2",
		}},
		SSHCommands: map[string]string{"default": "ip netns exec hn0123456789 ssh root@172.16.20.2"},
	}
	b, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, removed := range []string{`"instance"`, `"ssh_command"`, `"ssh_password"`} {
		if strings.Contains(got, removed) {
			t.Fatalf("ticket detail JSON still contains removed top-level field %s: %s", removed, got)
		}
	}
	if !strings.Contains(got, `"instances"`) || !strings.Contains(got, `"ssh_commands"`) {
		t.Fatalf("ticket detail JSON missing instances/ssh_commands: %s", got)
	}
}
