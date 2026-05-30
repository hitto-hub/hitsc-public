package runtime

import (
	"context"

	"github.com/hitto/hitsc/internal/model"
)

type Runtime interface {
	Start(ctx context.Context, problem *model.Problem, instance *model.InstanceState) (int, error)
	Stop(ctx context.Context, instance *model.InstanceState) error
	Status(ctx context.Context, instance *model.InstanceState) (bool, error)
	Cleanup(ctx context.Context, instance *model.InstanceState) error
}
