package instance

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/store"
)

func (s Service) applyPublishedPorts(p *model.Problem, states []*model.InstanceState) error {
	ports, err := s.resolvePublishedPorts(p, states)
	if err != nil {
		return err
	}
	if len(ports) == 0 {
		return nil
	}
	for i := range ports {
		ports[i].Status = model.PublishedPortReserved
	}
	if err := s.persistPublishedPorts(states, ports); err != nil {
		return err
	}
	namespace := ports[0].Namespace
	if err := s.createPortForwards(namespace, ports[0].TicketID, ports); err != nil {
		cleanupErr := s.deactivatePublishedPorts(ports[0].TicketID, namespace, ports, true)
		return withCleanupError(err, cleanupErr)
	}
	for i := range ports {
		ports[i].Status = model.PublishedPortActive
	}
	return s.persistPublishedPorts(states, ports)
}

func (s Service) resolvePublishedPorts(p *model.Problem, states []*model.InstanceState) ([]model.PublishedPortState, error) {
	if len(p.Publish.Ports) == 0 {
		return nil, nil
	}
	if len(states) == 0 || states[0] == nil {
		return nil, fmt.Errorf("published ports require at least one instance state")
	}
	ticketID := states[0].TicketID
	existingByName := map[string]model.PublishedPortState{}
	allocated := map[string]string{}
	if s.Store != nil {
		existing, err := s.Store.ListPublishedPortsByTicket(ticketID, false)
		if err != nil {
			return nil, err
		}
		for _, port := range existing {
			existingByName[port.Name] = port
		}
		all, err := s.Store.ListAllocatedPublishedPorts()
		if err != nil {
			return nil, err
		}
		for _, port := range all {
			allocated[publishedPortAllocationKey(port.BindAddr, port.Protocol, port.PublishedPort)] = port.ID
		}
	}

	now := now()
	ports := make([]model.PublishedPortState, 0, len(p.Publish.Ports))
	for _, spec := range p.Publish.Ports {
		bindAddr, err := bindAddrForProfile(spec.Bind)
		if err != nil {
			return nil, fmt.Errorf("publish port %s: %w", spec.Name, err)
		}
		existing := existingByName[spec.Name]
		portID := existing.ID
		if portID == "" {
			portID = publishedPortID(ticketID, spec.Name)
		}
		publishedPort, err := s.allocatePublishedPort(spec, bindAddr, portID, existing, allocated)
		if err != nil {
			return nil, fmt.Errorf("publish port %s: %w", spec.Name, err)
		}
		state, targetIP, hostIP, err := resolvePublishTarget(p, states, spec)
		if err != nil {
			return nil, fmt.Errorf("publish port %s: %w", spec.Name, err)
		}
		createdAt := existing.CreatedAt
		if createdAt == "" {
			createdAt = now
		}
		ports = append(ports, model.PublishedPortState{
			ID:            portID,
			TicketID:      ticketID,
			InstanceID:    state.InstanceID,
			NodeName:      state.NodeName,
			Name:          spec.Name,
			Protocol:      spec.Protocol,
			BindAddr:      bindAddr,
			PublishedPort: publishedPort,
			TargetIP:      targetIP,
			TargetPort:    spec.GuestPort,
			HostIP:        hostIP,
			Namespace:     state.Namespace,
			Status:        model.PublishedPortReserved,
			CreatedAt:     createdAt,
		})
		allocated[publishedPortAllocationKey(bindAddr, spec.Protocol, publishedPort)] = portID
	}
	return ports, nil
}

func (s Service) allocatePublishedPort(spec model.PublishPortConfig, bindAddr, portID string, existing model.PublishedPortState, allocated map[string]string) (int, error) {
	if existing.ID != "" {
		key := publishedPortAllocationKey(existing.BindAddr, existing.Protocol, existing.PublishedPort)
		if owner := allocated[key]; owner == existing.ID {
			delete(allocated, key)
		}
	}
	if fixed, ok, err := spec.PublishedPort.Port(); err != nil {
		return 0, err
	} else if ok {
		if fixed < publishedPortRangeStart || fixed > publishedPortRangeEnd {
			return 0, fmt.Errorf("published_port must be in %d-%d for MVP", publishedPortRangeStart, publishedPortRangeEnd)
		}
		key := publishedPortAllocationKey(bindAddr, spec.Protocol, fixed)
		if owner := allocated[key]; owner != "" && owner != portID {
			return 0, fmt.Errorf("%s/%d is already allocated", spec.Protocol, fixed)
		}
		return fixed, nil
	}
	if existing.ID != "" && existing.PublishedPort >= publishedPortRangeStart && existing.PublishedPort <= publishedPortRangeEnd {
		key := publishedPortAllocationKey(existing.BindAddr, existing.Protocol, existing.PublishedPort)
		if owner := allocated[key]; owner == "" || owner == existing.ID {
			return existing.PublishedPort, nil
		}
	}
	for port := publishedPortRangeStart; port <= publishedPortRangeEnd; port++ {
		key := publishedPortAllocationKey(bindAddr, spec.Protocol, port)
		if allocated[key] == "" {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free published port in %d-%d", publishedPortRangeStart, publishedPortRangeEnd)
}

func (s Service) persistPublishedPorts(states []*model.InstanceState, ports []model.PublishedPortState) error {
	assignPublishedPorts(states, ports)
	for _, state := range states {
		if state == nil {
			continue
		}
		if err := s.persist(state); err != nil {
			return err
		}
	}
	if s.Store == nil {
		return nil
	}
	for _, port := range ports {
		if err := s.Store.UpsertPublishedPort(port); err != nil {
			return err
		}
	}
	return nil
}

func (s Service) deactivatePublishedPorts(ticketID, namespace string, statePorts []model.PublishedPortState, release bool) error {
	ports := uniquePublishedPorts(statePorts)
	if s.Store != nil {
		stored, err := s.Store.ListPublishedPortsByTicket(ticketID, false)
		if err != nil {
			return err
		}
		ports = uniquePublishedPorts(append(ports, stored...))
	}
	if len(ports) == 0 {
		if release {
			return s.updatePublishedPortStateFiles(ticketID, model.PublishedPortReleased, now())
		}
		return nil
	}
	if namespace == "" {
		namespace = ports[0].Namespace
	}
	if err := s.deletePortForwards(namespace, ticketID, ports); err != nil {
		return err
	}
	status := model.PublishedPortReserved
	releasedAt := ""
	if release {
		status = model.PublishedPortReleased
		releasedAt = now()
	}
	if s.Store != nil {
		var err error
		if release {
			err = s.Store.ReleasePublishedPortsByTicket(ticketID, releasedAt)
		} else {
			err = s.Store.SetPublishedPortsStatusByTicket(ticketID, status)
		}
		if err != nil {
			return err
		}
	}
	return s.updatePublishedPortStateFiles(ticketID, status, releasedAt)
}

func assignPublishedPorts(states []*model.InstanceState, ports []model.PublishedPortState) {
	for _, state := range states {
		if state == nil {
			continue
		}
		state.PublishedPorts = state.PublishedPorts[:0]
		for _, port := range ports {
			if port.InstanceID == state.InstanceID {
				state.PublishedPorts = append(state.PublishedPorts, port)
			}
		}
	}
}

func (s Service) updatePublishedPortStateFiles(ticketID string, status model.PublishedPortStatus, releasedAt string) error {
	dir, err := s.instanceDir(ticketID)
	if err != nil {
		return err
	}
	paths := []string{filepath.Join(dir, "state.json")}
	nodesDir := filepath.Join(dir, "nodes")
	entries, err := os.ReadDir(nodesDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		paths = append(paths, filepath.Join(nodesDir, entry.Name(), "state.json"))
	}
	for _, path := range paths {
		state, err := store.ReadState(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if state.TicketID != ticketID {
			return fmt.Errorf("state ticket_id %q does not match requested ticket %q", state.TicketID, ticketID)
		}
		if len(state.PublishedPorts) == 0 {
			continue
		}
		state.PublishedPorts = markPublishedPorts(state.PublishedPorts, status, releasedAt)
		if err := store.WriteState(path, state); err != nil {
			return err
		}
	}
	return nil
}

func resolvePublishTarget(p *model.Problem, states []*model.InstanceState, spec model.PublishPortConfig) (*model.InstanceState, string, string, error) {
	if !p.IsMultiVM() {
		if len(states) != 1 || states[0] == nil {
			return nil, "", "", fmt.Errorf("single VM publish requires exactly one instance")
		}
		return states[0], states[0].GuestIP, states[0].HostIP, nil
	}
	state := findStateForNode(states, spec.Node)
	if state == nil {
		return nil, "", "", fmt.Errorf("target node %q is not started", spec.Node)
	}
	nic, ok := findNIC(state.NICs, spec.Interface)
	if !ok {
		return nil, "", "", fmt.Errorf("target interface %q is not present on node %s", spec.Interface, spec.Node)
	}
	return state, nic.GuestIP, nic.HostIP, nil
}

func findStateForNode(states []*model.InstanceState, nodeName string) *model.InstanceState {
	for _, state := range states {
		if state != nil && state.NodeName == nodeName {
			return state
		}
	}
	return nil
}

func findNIC(nics []model.InstanceNICState, name string) (model.InstanceNICState, bool) {
	for _, nic := range nics {
		if nic.Name == name {
			return nic, true
		}
	}
	return model.InstanceNICState{}, false
}

func bindAddrForProfile(bind string) (string, error) {
	switch bind {
	case "", "localhost", "127.0.0.1":
		return defaultPublishBindAddr, nil
	default:
		return "", fmt.Errorf("bind=%s is not supported in MVP; use bind=localhost", bind)
	}
}

func publishedPortID(ticketID, name string) string {
	sum := sha1.Sum([]byte(ticketID + "-publish-" + name))
	return "pub" + hex.EncodeToString(sum[:])[:12]
}

func publishedPortAllocationKey(bindAddr, protocol string, port int) string {
	return fmt.Sprintf("%s/%s/%d", bindAddr, protocol, port)
}

func uniquePublishedPorts(ports []model.PublishedPortState) []model.PublishedPortState {
	out := make([]model.PublishedPortState, 0, len(ports))
	seen := map[string]bool{}
	for _, port := range ports {
		if port.ID == "" {
			continue
		}
		if seen[port.ID] {
			continue
		}
		seen[port.ID] = true
		out = append(out, port)
	}
	return out
}

func markPublishedPorts(ports []model.PublishedPortState, status model.PublishedPortStatus, releasedAt string) []model.PublishedPortState {
	if len(ports) == 0 {
		return nil
	}
	out := append([]model.PublishedPortState(nil), ports...)
	for i := range out {
		out[i].Status = status
		out[i].ReleasedAt = releasedAt
	}
	return out
}
