package instance

import (
	"time"

	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/rootfs"
)

func instanceBenchFields(p *model.Problem, state *model.InstanceState) map[string]string {
	fields := map[string]string{}
	if p != nil {
		fields["problem_id"] = p.ID
	}
	if state != nil {
		if fields["problem_id"] == "" {
			fields["problem_id"] = state.ProblemID
		}
		fields["ticket_id"] = state.TicketID
		fields["instance_id"] = state.InstanceID
		fields["node"] = state.NodeName
		fields["rootfs_path"] = state.RootFSPath
		fields["namespace"] = state.Namespace
		fields["tap"] = state.TapName
	}
	return fields
}

func (s Service) instanceBenchFields(p *model.Problem, state *model.InstanceState) map[string]string {
	fields := instanceBenchFields(p, state)
	fields["rootfs_backend"] = s.rootFSProvisioner().Name()
	return fields
}

func (s Service) rootFSProvisioner() rootfs.Provisioner {
	if s.RootFS != nil {
		return s.RootFS
	}
	p, _ := rootfs.New(rootfs.BackendCurrent)
	return p
}

func now() string {
	return time.Now().Format(time.RFC3339)
}
