package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hitto/hitsc/internal/model"
)

func TestWriteStateUsesOwnerOnlyPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := WriteState(path, &model.InstanceState{
		InstanceID: "tkt-20260529-013245-a8f3c9-g1",
		TicketID:   "tkt-20260529-013245-a8f3c9",
		ProblemID:  "nginx-001",
	}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("state.json permissions = %o, want 0600", got)
	}
}
