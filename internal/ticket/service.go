package ticket

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"time"

	"github.com/hitto/hitsc/internal/bench"
	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/instance"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/network"
	problemsvc "github.com/hitto/hitsc/internal/problem"
	"github.com/hitto/hitsc/internal/runtime"
	"github.com/hitto/hitsc/internal/safety"
	snapshotsvc "github.com/hitto/hitsc/internal/snapshot"
	"github.com/hitto/hitsc/internal/sshcmd"
	"github.com/hitto/hitsc/internal/store"
)

type Service struct {
	Config    config.Config
	Store     *store.Store
	Problems  problemsvc.Service
	Instances instance.Service
}

type ListFilter string

const (
	ListActiveOnly ListFilter = "active"
	ListAll        ListFilter = "all"
	ListClosedOnly ListFilter = "closed"
)

func NewService(cfg config.Config, st *store.Store) Service {
	return Service{
		Config:    cfg,
		Store:     st,
		Problems:  problemsvc.NewService(cfg, st),
		Instances: instance.NewService(cfg, st),
	}
}

func (s Service) Issue(problemID, assignedUserID, purpose string) (*model.Ticket, error) {
	span := bench.Start("issue", map[string]string{"problem_id": problemID})
	var issueErr error
	defer func() { span.End(issueErr) }()

	if err := safety.ValidateID("problem_id", problemID); err != nil {
		issueErr = err
		return nil, err
	}
	if assignedUserID != "" {
		if err := safety.ValidateID("user_id", assignedUserID); err != nil {
			issueErr = err
			return nil, err
		}
	}
	p, err := s.Problems.Load(problemID)
	if err != nil {
		issueErr = err
		return nil, err
	}
	now := now()
	if s.Store != nil {
		if err := s.Store.UpsertProblem(p); err != nil {
			issueErr = err
			return nil, err
		}
		if assignedUserID != "" {
			if err := s.Store.UpsertUser(model.User{ID: assignedUserID, DisplayName: assignedUserID, CreatedAt: now}); err != nil {
				issueErr = err
				return nil, err
			}
		}
	}

	status := model.TicketOpen
	assignedAt := ""
	if assignedUserID != "" {
		status = model.TicketActive
		assignedAt = now
	}
	ticket := &model.Ticket{
		ID:             NewID(),
		ProblemID:      p.ID,
		ProblemVersion: p.Version,
		AssignedUserID: assignedUserID,
		Status:         status,
		Purpose:        purpose,
		CreatedAt:      now,
		AssignedAt:     assignedAt,
	}
	if s.Store != nil {
		if err := s.Store.InsertTicket(ticket); err != nil {
			issueErr = err
			return nil, err
		}
	}
	if err := s.writeTicket(ticket); err != nil {
		issueErr = err
		return nil, err
	}
	span.Set("ticket_id", ticket.ID)
	_ = s.event(ticket.ID, "ISSUED", fmt.Sprintf("issued for problem %s", p.ID))
	return ticket, nil
}

func (s Service) List(userID string, filter ListFilter) ([]model.Ticket, error) {
	if userID != "" {
		if err := safety.ValidateID("user_id", userID); err != nil {
			return nil, err
		}
	}
	if s.Store == nil {
		return nil, nil
	}
	items, err := s.Store.ListTickets(userID)
	if err != nil {
		return nil, err
	}
	if filter == "" {
		filter = ListActiveOnly
	}
	out := items[:0]
	for _, item := range items {
		if ticketMatchesFilter(item.Status, filter) {
			out = append(out, item)
		}
	}
	return out, nil
}

func (s Service) Show(ticketID string) (*model.TicketDetail, error) {
	ticket, err := s.Load(ticketID)
	if err != nil {
		return nil, err
	}
	detail := &model.TicketDetail{Ticket: ticket}
	if problem, err := s.Problems.Load(ticket.ProblemID); err == nil && problem.IsMultiVM() {
		if states, err := s.Instances.StatusAll(ticket.ProblemID, ticket.ID); err == nil {
			detail.Instances = states
			detail.SSHCommands = map[string]string{}
			detail.SSHPasswords = map[string]string{}
			for i := range detail.Instances {
				state := &detail.Instances[i]
				if state.Status == model.StatusRunning {
					detail.SSHCommands[state.NodeName] = sshCommandForState(state)
					if state.SSHPassword != "" {
						detail.SSHPasswords[state.NodeName] = state.SSHPassword
					}
				}
			}
		}
	} else {
		if state, err := s.Instances.Status(ticket.ProblemID, ticket.ID); err == nil {
			detail.Instances = []model.InstanceState{*state}
			if state.Status == model.StatusRunning {
				detail.SSHCommands = map[string]string{"default": sshCommandForState(state)}
				if state.SSHPassword != "" {
					detail.SSHPasswords = map[string]string{"default": state.SSHPassword}
				}
			}
			// Populate network diagnostics if the instance is active
			if state.Status == model.StatusRunning || state.Status == model.StatusNetworkFailed || state.Status == model.StatusStarting {
				if diag, _ := network.VerifyNetwork(context.Background(), state); diag != nil {
					detail.NetworkDiagnostics = diag
				}
			}
		}
	}
	if s.Store != nil {
		if ports, err := s.Store.ListPublishedPortsByTicket(ticket.ID, false); err == nil {
			detail.PublishedPorts = ports
		}
		if score, err := s.Store.LastScoreAttempt(ticket.ID); err == nil {
			detail.LastScore = score
		}
	}
	return detail, nil
}

func sshCommandForState(state *model.InstanceState) string {
	return sshcmd.CommandText(state.Namespace, state.SSHUser, state.GuestIP, state.SSHPort)
}

func (s Service) Load(ticketID string) (*model.Ticket, error) {
	if err := safety.ValidateID("ticket_id", ticketID); err != nil {
		return nil, err
	}
	if s.Store == nil {
		return nil, os.ErrNotExist
	}
	ticket, err := s.Store.GetTicket(ticketID)
	if err != nil {
		return nil, store.WrapNotFound("ticket", ticketID, err)
	}
	return ticket, nil
}

func (s Service) Start(ticketID string) (*model.InstanceState, error) {
	states, err := s.StartInstances(ticketID)
	if err != nil {
		return nil, err
	}
	if len(states) == 0 {
		return nil, fmt.Errorf("ticket %s did not start any instances", ticketID)
	}
	return &states[0], nil
}

func (s Service) StartInstances(ticketID string) ([]model.InstanceState, error) {
	span := bench.Start("ticket_start", map[string]string{"ticket_id": ticketID})
	var startErr error
	defer func() { span.End(startErr) }()

	ticket, err := s.Load(ticketID)
	if err != nil {
		startErr = err
		return nil, err
	}
	span.Set("problem_id", ticket.ProblemID)
	if ticket.Status == model.TicketClosed || ticket.Status == model.TicketDestroyed || ticket.Status == model.TicketArchived {
		startErr = fmt.Errorf("ticket %s is %s; issue a new ticket to start a new instance", ticket.ID, ticket.Status)
		return nil, startErr
	}
	problem, err := s.Problems.Load(ticket.ProblemID)
	if err != nil {
		startErr = err
		return nil, err
	}
	instances := s.Instances
	if s.Config.RuntimeBackend == runtime.BackendSnapshotRestore {
		resolved, err := snapshotsvc.Resolve(s.Config, problem.ID)
		if err != nil {
			startErr = err
			return nil, err
		}
		if err := resolved.ValidateForProblem(problem, snapshotsvc.ValidateOptions{CheckHashes: s.Config.SnapshotStrictHash}); err != nil {
			startErr = err
			return nil, err
		}
		cfg := s.Config
		cfg.SnapshotID = resolved.Metadata.SnapshotID
		cfg.SnapshotProfile = resolved.Metadata.Profile
		cfg.SnapshotReadyPoint = resolved.Metadata.ReadyPoint
		cfg.SnapshotRootFS = resolved.RootFS
		cfg.SnapshotState = resolved.State
		cfg.SnapshotMemory = resolved.Memory
		cfg.SnapshotIdentityDrive = resolved.IdentityDrive
		if len(resolved.Nodes) > 0 {
			cfg.SnapshotNodes = make(map[string]config.SnapshotNodePaths, len(resolved.Nodes))
			for nodeName, paths := range resolved.Nodes {
				cfg.SnapshotNodes[nodeName] = config.SnapshotNodePaths{
					RootFS:        paths.RootFS,
					State:         paths.State,
					Memory:        paths.Memory,
					IdentityDrive: paths.IdentityDrive,
				}
			}
		}
		instances = instance.NewService(cfg, s.Store)
		span.Set("snapshot_id", resolved.Metadata.SnapshotID)
	}
	var states []model.InstanceState
	if problem.IsMultiVM() {
		states, err = instances.StartAll(ticket.ProblemID, ticket.ID)
	} else {
		state, startErr := instances.Start(ticket.ProblemID, ticket.ID)
		if startErr == nil {
			states = []model.InstanceState{*state}
		}
		err = startErr
	}
	if err != nil {
		_ = s.mark(ticket, model.TicketError)
		_ = s.event(ticket.ID, "ERROR", err.Error())
		startErr = err
		return nil, err
	}
	if ticket.Status == model.TicketOpen || ticket.Status == model.TicketError {
		ticket.Status = model.TicketActive
	}
	if ticket.StartedAt == "" {
		ticket.StartedAt = now()
	}
	_ = s.save(ticket)
	_ = s.event(ticket.ID, "STARTED", "instance started")
	return states, nil
}

func (s Service) Status(ticketID string) (*model.TicketDetail, error) {
	return s.Show(ticketID)
}

func (s Service) Stop(ticketID string) (*model.InstanceState, error) {
	states, err := s.StopInstances(ticketID)
	if err != nil {
		return nil, err
	}
	if len(states) == 0 {
		return nil, os.ErrNotExist
	}
	return &states[0], nil
}

func (s Service) StopInstances(ticketID string) ([]model.InstanceState, error) {
	ticket, err := s.Load(ticketID)
	if err != nil {
		return nil, err
	}
	problem, err := s.Problems.Load(ticket.ProblemID)
	if err != nil {
		state, stopErr := s.Instances.Stop(ticket.ProblemID, ticket.ID)
		if stopErr == nil {
			_ = s.event(ticket.ID, "STOPPED", "instance stopped")
			return []model.InstanceState{*state}, nil
		}
		return nil, err
	}
	var states []model.InstanceState
	if problem.IsMultiVM() {
		states, err = s.Instances.StopAll(ticket.ProblemID, ticket.ID)
	} else {
		state, stopErr := s.Instances.Stop(ticket.ProblemID, ticket.ID)
		if stopErr == nil {
			states = []model.InstanceState{*state}
		}
		err = stopErr
	}
	if err != nil {
		_ = s.event(ticket.ID, "ERROR", err.Error())
		return nil, err
	}
	_ = s.event(ticket.ID, "STOPPED", "instance stopped")
	return states, nil
}

func (s Service) Reset(ticketID string, hard bool) (*model.InstanceState, error) {
	ticket, err := s.Load(ticketID)
	if err != nil {
		return nil, err
	}
	problem, err := s.Problems.Load(ticket.ProblemID)
	if err != nil {
		return nil, err
	}
	var states []model.InstanceState
	if problem.IsMultiVM() {
		states, err = s.Instances.ResetAll(ticket.ProblemID, ticket.ID, hard)
	} else {
		state, resetErr := s.Instances.Reset(ticket.ProblemID, ticket.ID, hard)
		if resetErr == nil {
			states = []model.InstanceState{*state}
		}
		err = resetErr
	}
	if err != nil {
		_ = s.event(ticket.ID, "ERROR", err.Error())
		return nil, err
	}
	eventType := "SOFT_RESET"
	if hard {
		eventType = "HARD_RESET"
	}
	_ = s.event(ticket.ID, eventType, "instance reset")
	if len(states) == 0 {
		return nil, fmt.Errorf("ticket %s did not reset any instances", ticketID)
	}
	return &states[0], nil
}

func (s Service) Destroy(ticketID string, keepLogs bool) error {
	ticket, err := s.Load(ticketID)
	if err != nil {
		return err
	}
	problem, loadErr := s.Problems.Load(ticket.ProblemID)
	if loadErr == nil && problem.IsMultiVM() {
		err = s.Instances.DestroyAll(ticket.ProblemID, ticket.ID, keepLogs)
	} else {
		err = s.Instances.Destroy(ticket.ProblemID, ticket.ID, keepLogs)
	}
	if err != nil {
		_ = s.event(ticket.ID, "ERROR", err.Error())
		return err
	}
	ticket.Status = model.TicketDestroyed
	ticket.ClosedAt = now()
	if err := s.save(ticket); err != nil {
		return err
	}
	_ = s.event(ticket.ID, "DESTROYED", "instance destroyed")
	return nil
}

func (s Service) Score(ticketID string) (model.ScoreAttempt, error) {
	ticket, err := s.Load(ticketID)
	if err != nil {
		return model.ScoreAttempt{}, err
	}
	score, err := s.Instances.Score(ticket.ProblemID, ticket.ID)
	if err != nil {
		_ = s.event(ticket.ID, "ERROR", err.Error())
		return model.ScoreAttempt{}, err
	}
	if score.Result == model.ScorePass {
		ticket.Status = model.TicketSolved
		ticket.SolvedAt = now()
		_ = s.save(ticket)
	}
	_ = s.event(ticket.ID, "SCORED", string(score.Result))
	return score, nil
}

func (s Service) Close(ticketID string) (*model.Ticket, error) {
	ticket, err := s.Load(ticketID)
	if err != nil {
		return nil, err
	}
	if ticket.Status == model.TicketDestroyed {
		return nil, fmt.Errorf("ticket %s is DESTROYED; issue a new ticket instead", ticket.ID)
	}
	if ticket.Status == model.TicketClosed {
		return ticket, nil
	}
	if _, err := s.StopInstances(ticket.ID); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = s.event(ticket.ID, "ERROR", err.Error())
		return nil, err
	}
	if err := s.Instances.ReleasePublishedPorts(ticket.ID); err != nil {
		_ = s.event(ticket.ID, "ERROR", err.Error())
		return nil, err
	}
	ticket.Status = model.TicketClosed
	ticket.ClosedAt = now()
	if err := s.save(ticket); err != nil {
		return nil, err
	}
	_ = s.event(ticket.ID, "CLOSED", "ticket closed and instance stopped")
	return ticket, nil
}

func ticketMatchesFilter(status model.TicketStatus, filter ListFilter) bool {
	terminal := status == model.TicketClosed || status == model.TicketDestroyed || status == model.TicketArchived
	switch filter {
	case ListAll:
		return true
	case ListClosedOnly:
		return terminal
	case ListActiveOnly, "":
		return !terminal
	default:
		return !terminal
	}
}

func (s Service) save(ticket *model.Ticket) error {
	if s.Store != nil {
		if err := s.Store.UpsertTicket(ticket); err != nil {
			return err
		}
	}
	return s.writeTicket(ticket)
}

func (s Service) mark(ticket *model.Ticket, status model.TicketStatus) error {
	ticket.Status = status
	return s.save(ticket)
}

func (s Service) writeTicket(ticket *model.Ticket) error {
	dir, err := safety.SafeJoin(s.Config.TicketsDir(), ticket.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ticket, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(filepath.Join(dir, "ticket.json"), b, 0644)
}

func (s Service) event(ticketID, eventType, message string) error {
	if s.Store == nil {
		return nil
	}
	return s.Store.InsertTicketEvent(model.TicketEvent{
		ID:        eventID(),
		TicketID:  ticketID,
		EventType: eventType,
		Message:   message,
		CreatedAt: now(),
	})
}

func NewID() string {
	return "tkt-" + time.Now().UTC().Format("20060102-150405") + "-" + randHex(3)
}

func ResolveUser(explicit string) (string, error) {
	if explicit != "" {
		if err := safety.ValidateID("user_id", explicit); err != nil {
			return "", err
		}
		return explicit, nil
	}
	if sudoUser := os.Getenv("SUDO_USER"); sudoUser != "" && sudoUser != "root" {
		if err := safety.ValidateID("user_id", sudoUser); err == nil {
			return sudoUser, nil
		}
	}
	current, err := user.Current()
	if err != nil {
		return "", err
	}
	if err := safety.ValidateID("user_id", current.Username); err != nil {
		return "", err
	}
	return current.Username, nil
}

func eventID() string {
	return "evt-" + time.Now().UTC().Format("20060102-150405") + "-" + randHex(4)
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "000000"
	}
	return hex.EncodeToString(b)
}

func now() string {
	return time.Now().Format(time.RFC3339)
}
