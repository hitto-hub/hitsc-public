package runtime

import (
	"context"
	"fmt"
	"strings"

	"github.com/hitto/hitsc/internal/model"
)

const (
	BackendDirect = "direct"
)

type Runtime interface {
	Start(ctx context.Context, problem *model.Problem, instance *model.InstanceState) (int, error)
	Stop(ctx context.Context, instance *model.InstanceState) error
	Status(ctx context.Context, instance *model.InstanceState) (bool, error)
	Cleanup(ctx context.Context, instance *model.InstanceState) error
}

func NewBackend(backend, firecrackerBin, snapshotState, snapshotMemory string) Runtime {
	switch strings.TrimSpace(backend) {
	case "", BackendDirect:
		return NewDirectFirecrackerRuntime(firecrackerBin)
	case BackendSnapshotRestore:
		return NewSnapshotRestoreRuntime(firecrackerBin, snapshotState, snapshotMemory)
	default:
		return InvalidRuntime{Backend: backend}
	}
}

type InvalidRuntime struct {
	Backend string
}

func (r InvalidRuntime) Start(context.Context, *model.Problem, *model.InstanceState) (int, error) {
	return 0, fmt.Errorf("unknown runtime backend: %s", r.Backend)
}

func (r InvalidRuntime) Stop(context.Context, *model.InstanceState) error {
	return fmt.Errorf("unknown runtime backend: %s", r.Backend)
}

func (r InvalidRuntime) Status(context.Context, *model.InstanceState) (bool, error) {
	return false, fmt.Errorf("unknown runtime backend: %s", r.Backend)
}

func (r InvalidRuntime) Cleanup(context.Context, *model.InstanceState) error {
	return fmt.Errorf("unknown runtime backend: %s", r.Backend)
}
