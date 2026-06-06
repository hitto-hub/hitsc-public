package webui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	problemsvc "github.com/hitto/hitsc/internal/problem"
	"github.com/hitto/hitsc/internal/sshcmd"
	"github.com/hitto/hitsc/internal/store"
	ticketsvc "github.com/hitto/hitsc/internal/ticket"
)

const DefaultBind = "127.0.0.1:8080"

type Server struct {
	cfg      config.Config
	store    *store.Store
	problems problemsvc.Service
	tickets  ticketsvc.Service
	tpl      *template.Template
	csrf     string
}

type Options struct {
	Bind string
}

func Serve(ctx context.Context, cfg config.Config, st *store.Store, opts Options) error {
	bind := opts.Bind
	if bind == "" {
		bind = DefaultBind
	}
	srv := NewServer(cfg, st)
	httpServer := &http.Server{
		Addr:              bind,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()
	err := httpServer.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func NewServer(cfg config.Config, st *store.Store) *Server {
	return &Server{
		cfg:      cfg,
		store:    st,
		problems: problemsvc.NewService(cfg, st),
		tickets:  ticketsvc.NewService(cfg, st),
		tpl: template.Must(template.New("webui").Funcs(template.FuncMap{
			"statusClass":     statusClass,
			"dash":            dash,
			"nodeLabel":       nodeLabel,
			"sshCommand":      sshCommand,
			"instanceSummary": instanceSummary,
			"scoreSummary":    scoreSummary,
			"operatorHint":    operatorHint,
			"actionDisabled":  actionDisabled,
			"autoRefresh":     autoRefresh,
		}).Parse(templates)),
		csrf: newCSRFToken(),
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleDashboard)
	mux.HandleFunc("/problems", s.handleProblems)
	mux.HandleFunc("/problems/", s.handleProblemDetail)
	mux.HandleFunc("/tickets", s.handleTickets)
	mux.HandleFunc("/tickets/", s.handleTicketDetail)
	return mux
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	problems, tickets, instances, err := s.loadOverview()
	if err != nil {
		s.renderError(w, err)
		return
	}
	data := pageData{
		Title:     "Dashboard",
		ActiveNav: "dashboard",
		Config:    s.cfg,
		Problems:  problems,
		Tickets:   tickets,
		Instances: instances,
		Metrics:   buildMetrics(problems, tickets, instances),
	}
	s.render(w, "dashboard", data)
}

func (s *Server) handleProblems(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/problems" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	problems, err := s.problems.List()
	if err != nil {
		s.renderError(w, err)
		return
	}
	data := pageData{Title: "Problems", ActiveNav: "problems", Config: s.cfg, Problems: problems}
	s.render(w, "problems", data)
}

func (s *Server) handleProblemDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/problems/")
	if strings.HasSuffix(rest, "/issue") {
		id := strings.TrimSuffix(rest, "/issue")
		s.handleProblemIssue(w, r, id)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := rest
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	s.renderProblemDetail(w, id, "", "", http.StatusOK)
}

func (s *Server) handleProblemIssue(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderProblemDetail(w, id, "", "invalid form", http.StatusBadRequest)
		return
	}
	if err := s.requireCSRF(r); err != nil {
		s.renderProblemDetail(w, id, "", err.Error(), http.StatusForbidden)
		return
	}
	userID, err := ticketsvc.ResolveUser("")
	if err != nil {
		s.renderProblemDetail(w, id, "", err.Error(), http.StatusInternalServerError)
		return
	}
	ticket, err := s.tickets.Issue(id, userID, "issued from web ui")
	if err != nil {
		s.renderProblemDetail(w, id, "", err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/tickets/"+ticket.ID+"?notice=ticket-issued", http.StatusSeeOther)
}

func (s *Server) renderProblemDetail(w http.ResponseWriter, id, notice, flashError string, status int) {
	problem, err := s.problems.Load(id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "no such file") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		s.renderError(w, err)
		return
	}
	tickets, err := s.tickets.List("", ticketsvc.ListAll)
	if err != nil {
		s.renderError(w, err)
		return
	}
	related := make([]model.Ticket, 0)
	for _, ticket := range tickets {
		if ticket.ProblemID == problem.ID {
			related = append(related, ticket)
		}
	}
	data := pageData{
		Title:          "Problem " + problem.ID,
		ActiveNav:      "problems",
		Config:         s.cfg,
		Problem:        problem,
		Topology:       problem.EffectiveTopology(),
		RelatedTickets: related,
		CSRFToken:      s.csrf,
		Notice:         notice,
		FlashError:     flashError,
	}
	s.renderStatus(w, "problem_detail", data, status)
}

func (s *Server) handleTickets(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/tickets" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tickets, err := s.tickets.List("", ticketsvc.ListAll)
	if err != nil {
		s.renderError(w, err)
		return
	}
	data := pageData{Title: "Tickets", ActiveNav: "tickets", Config: s.cfg, Tickets: tickets}
	s.render(w, "tickets", data)
}

func (s *Server) handleTicketDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/tickets/")
	if before, action, ok := strings.Cut(rest, "/"); ok {
		s.handleTicketAction(w, r, before, action)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := rest
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	notice := ""
	notice = noticeMessage(r.URL.Query().Get("notice"))
	s.renderTicketDetail(w, id, notice, "", http.StatusOK)
}

func (s *Server) handleTicketAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id == "" || action == "" || strings.Contains(id, "/") || strings.Contains(action, "/") {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderTicketDetail(w, id, "", "invalid form", http.StatusBadRequest)
		return
	}
	if err := s.requireCSRF(r); err != nil {
		s.renderTicketDetail(w, id, "", err.Error(), http.StatusForbidden)
		return
	}
	notice, err := s.runTicketAction(r, id, action)
	if err != nil {
		status := http.StatusInternalServerError
		if isActionRequestError(err) {
			status = http.StatusBadRequest
		}
		s.renderTicketDetail(w, id, "", err.Error(), status)
		return
	}
	http.Redirect(w, r, "/tickets/"+id+"?notice="+notice, http.StatusSeeOther)
}

func (s *Server) runTicketAction(r *http.Request, id, action string) (string, error) {
	switch action {
	case "start":
		_, err := s.tickets.StartInstances(id)
		return "started", err
	case "stop":
		_, err := s.tickets.Stop(id)
		return "stopped", err
	case "refresh-status":
		_, err := s.tickets.Status(id)
		return "status-refreshed", err
	case "score":
		_, err := s.tickets.Score(id)
		return "score-completed", err
	case "reset-hard":
		if err := requireConfirm(r, action); err != nil {
			return "", err
		}
		_, err := s.tickets.Reset(id, true)
		return "reset-hard", err
	case "destroy":
		if err := requireConfirm(r, action); err != nil {
			return "", err
		}
		err := s.tickets.Destroy(id, r.PostForm.Get("keep_logs") == "1")
		return "destroyed", err
	case "close":
		if err := requireConfirm(r, action); err != nil {
			return "", err
		}
		_, err := s.tickets.Close(id)
		return "closed", err
	default:
		return "", fmt.Errorf("unknown ticket action: %s", action)
	}
}

func (s *Server) requireCSRF(r *http.Request) error {
	if r.PostForm.Get("csrf") != s.csrf {
		return fmt.Errorf("invalid CSRF token")
	}
	return nil
}

func requireConfirm(r *http.Request, action string) error {
	if r.PostForm.Get("confirm") != action {
		return fmt.Errorf("confirm %s before submitting", action)
	}
	return nil
}

func isActionRequestError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.HasPrefix(msg, "confirm ") || strings.HasPrefix(msg, "unknown ticket action:")
}

func (s *Server) renderTicketDetail(w http.ResponseWriter, id, notice, flashError string, status int) {
	detail, err := s.loadTicketDetailStatic(id)
	if err != nil {
		if store.IsNotFound(err) || strings.Contains(err.Error(), "not found") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		s.renderError(w, err)
		return
	}
	data := pageData{
		Title:        "Ticket " + id,
		ActiveNav:    "tickets",
		Config:       s.cfg,
		TicketDetail: detail,
		CSRFToken:    s.csrf,
		Notice:       notice,
		FlashError:   flashError,
	}
	if s.store != nil {
		events, err := s.store.ListTicketEvents(id, 8)
		if err != nil {
			s.renderError(w, err)
			return
		}
		data.TicketEvents = events
	}
	s.renderStatus(w, "ticket_detail", data, status)
}

func (s *Server) loadTicketDetailStatic(id string) (*model.TicketDetail, error) {
	ticket, err := s.tickets.Load(id)
	if err != nil {
		return nil, err
	}
	detail := &model.TicketDetail{Ticket: ticket}
	if s.store == nil {
		return detail, nil
	}

	instances, err := s.store.ListInstances()
	if err != nil {
		return nil, err
	}
	detail.SSHCommands = map[string]string{}
	detail.SSHPasswords = map[string]string{}
	for _, instance := range instances {
		if instance.TicketID != ticket.ID {
			continue
		}
		detail.Instances = append(detail.Instances, instance)
		key := nodeKey(instance)
		if command := sshCommand(instance); command != "" {
			detail.SSHCommands[key] = command
		}
		if instance.SSHPassword != "" {
			detail.SSHPasswords[key] = instance.SSHPassword
		}
	}

	ports, err := s.store.ListPublishedPortsByTicket(ticket.ID, false)
	if err != nil {
		return nil, err
	}
	detail.PublishedPorts = ports
	if score, err := s.store.LastScoreAttempt(ticket.ID); err == nil {
		detail.LastScore = score
	} else if !store.IsNotFound(err) {
		return nil, err
	}
	return detail, nil
}

func (s *Server) loadOverview() ([]*model.Problem, []model.Ticket, []model.InstanceState, error) {
	problems, err := s.problems.List()
	if err != nil {
		return nil, nil, nil, err
	}
	tickets, err := s.tickets.List("", ticketsvc.ListAll)
	if err != nil {
		return nil, nil, nil, err
	}
	var instances []model.InstanceState
	if s.store != nil {
		instances, err = s.store.ListInstances()
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return problems, tickets, instances, nil
}

func (s *Server) render(w http.ResponseWriter, name string, data pageData) {
	s.renderStatus(w, name, data, http.StatusOK)
}

func (s *Server) renderStatus(w http.ResponseWriter, name string, data pageData, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	if err := s.tpl.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) renderError(w http.ResponseWriter, err error) {
	s.renderStatus(w, "error", pageData{Title: "Error", ActiveNav: "", Config: s.cfg, Error: err}, http.StatusInternalServerError)
}

type pageData struct {
	Title          string
	ActiveNav      string
	Config         config.Config
	Problems       []*model.Problem
	Tickets        []model.Ticket
	Instances      []model.InstanceState
	Metrics        metrics
	Problem        *model.Problem
	Topology       model.TopologyConfig
	RelatedTickets []model.Ticket
	TicketDetail   *model.TicketDetail
	TicketEvents   []model.TicketEvent
	CSRFToken      string
	Notice         string
	FlashError     string
	Error          error
}

type metrics struct {
	Problems         int
	Tickets          int
	ActiveTickets    int
	ErrorTickets     int
	RunningInstances int
	ErrorInstances   int
	Firecracker      int
	Namespaces       int
}

func buildMetrics(problems []*model.Problem, tickets []model.Ticket, instances []model.InstanceState) metrics {
	m := metrics{Problems: len(problems), Tickets: len(tickets)}
	namespaces := map[string]struct{}{}
	for _, ticket := range tickets {
		switch ticket.Status {
		case model.TicketActive, model.TicketOpen:
			m.ActiveTickets++
		case model.TicketError:
			m.ErrorTickets++
		}
	}
	for _, instance := range instances {
		if instance.Status == model.StatusRunning {
			m.RunningInstances++
		}
		if instance.Status == model.StatusError || instance.Status == model.StatusNetworkFailed {
			m.ErrorInstances++
		}
		if instance.PID != 0 && instance.Status != model.StatusDestroyed {
			m.Firecracker++
		}
		if instance.Namespace != "" {
			namespaces[instance.Namespace] = struct{}{}
		}
	}
	m.Namespaces = len(namespaces)
	return m
}

func statusClass(status any) string {
	value := fmt.Sprint(status)
	switch value {
	case "PASS", "SOLVED", "RUNNING":
		return "ok"
	case "ACTIVE", "OPEN", "STARTING", "CREATED", "STOPPED":
		return "info"
	case "WARN", "WARNING", "TIMEOUT":
		return "warn"
	case "FAIL", "ERROR", "NETWORK_FAILED":
		return "bad"
	default:
		return "info"
	}
}

func dash(value any) string {
	s := strings.TrimSpace(fmt.Sprint(value))
	if s == "" || s == "0" {
		return "-"
	}
	return s
}

func instanceSummary(detail *model.TicketDetail) string {
	if detail == nil || len(detail.Instances) == 0 {
		return "not provisioned"
	}
	if len(detail.Instances) == 1 {
		state := detail.Instances[0]
		return fmt.Sprintf("%s / %s", nodeKey(state), state.Status)
	}
	counts := map[model.InstanceStatus]int{}
	for _, state := range detail.Instances {
		counts[state.Status]++
	}
	var parts []string
	for _, status := range []model.InstanceStatus{
		model.StatusRunning,
		model.StatusStarting,
		model.StatusStopped,
		model.StatusNetworkFailed,
		model.StatusError,
		model.StatusDestroyed,
		model.StatusCreated,
	} {
		if counts[status] > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", status, counts[status]))
		}
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%d instances", len(detail.Instances))
	}
	return strings.Join(parts, " / ")
}

func scoreSummary(detail *model.TicketDetail) string {
	if detail == nil || detail.LastScore == nil {
		return "not scored"
	}
	return fmt.Sprintf("%s / %d", detail.LastScore.Result, detail.LastScore.Score)
}

func operatorHint(detail *model.TicketDetail) string {
	if detail == nil || detail.Ticket == nil {
		return "Open a ticket to manage it."
	}
	if detail.Ticket.Status == model.TicketSolved {
		return "Solved. You can stop or close the ticket when finished."
	}
	if detail.Ticket.Status == model.TicketClosed || detail.Ticket.Status == model.TicketDestroyed {
		return "Terminal ticket. Issue a new ticket for another attempt."
	}
	if len(detail.Instances) == 0 {
		return "Start creates the Firecracker instance for this ticket."
	}
	for _, state := range detail.Instances {
		if state.Status == model.StatusStarting {
			return "Instance is starting. Use Refresh Status after a moment."
		}
		if state.Status == model.StatusNetworkFailed || state.Status == model.StatusError {
			return "Investigate logs or reset the ticket if the instance is broken."
		}
	}
	for _, state := range detail.Instances {
		if state.Status == model.StatusRunning {
			return "Instance is running. SSH into it or run Score."
		}
	}
	return "Use Start or Refresh Status to continue."
}

func actionDisabled(detail *model.TicketDetail, action string) bool {
	if detail == nil || detail.Ticket == nil {
		return true
	}
	ticket := detail.Ticket
	terminal := ticket.Status == model.TicketClosed || ticket.Status == model.TicketDestroyed || ticket.Status == model.TicketArchived
	hasInstances := len(detail.Instances) > 0
	hasRunning := hasInstanceStatus(detail, model.StatusRunning)
	hasStarting := hasInstanceStatus(detail, model.StatusStarting)
	hasStopping := hasInstanceStatus(detail, model.StatusStopping)
	hasResetting := hasInstanceStatus(detail, model.StatusResetting)
	hasTransient := hasStarting || hasStopping || hasResetting

	switch action {
	case "start":
		return terminal || hasRunning || hasTransient
	case "refresh-status":
		return !hasInstances || ticket.Status == model.TicketDestroyed || ticket.Status == model.TicketArchived
	case "score":
		return terminal || !hasRunning
	case "stop":
		return terminal || (!hasRunning && !hasStarting)
	case "reset-hard":
		return terminal || !hasInstances || hasTransient
	case "destroy":
		return ticket.Status == model.TicketDestroyed || !hasInstances || hasTransient
	case "close":
		return ticket.Status == model.TicketClosed || ticket.Status == model.TicketDestroyed || ticket.Status == model.TicketArchived || hasTransient
	default:
		return true
	}
}

func autoRefresh(detail *model.TicketDetail) bool {
	if detail == nil || detail.Ticket == nil {
		return false
	}
	if detail.Ticket.Status == model.TicketClosed || detail.Ticket.Status == model.TicketDestroyed || detail.Ticket.Status == model.TicketArchived {
		return false
	}
	return hasInstanceStatus(detail, model.StatusStarting) ||
		hasInstanceStatus(detail, model.StatusStopping) ||
		hasInstanceStatus(detail, model.StatusResetting)
}

func hasInstanceStatus(detail *model.TicketDetail, status model.InstanceStatus) bool {
	if detail == nil {
		return false
	}
	for _, state := range detail.Instances {
		if state.Status == status {
			return true
		}
	}
	return false
}

func noticeMessage(key string) string {
	switch key {
	case "ticket-issued":
		return "ticket issued"
	case "started":
		return "ticket start requested"
	case "stopped":
		return "ticket stopped"
	case "status-refreshed":
		return "status refreshed"
	case "score-completed":
		return "score completed"
	case "reset-hard":
		return "hard reset completed"
	case "destroyed":
		return "ticket destroyed"
	case "closed":
		return "ticket closed"
	default:
		return ""
	}
}

func nodeLabel(state model.InstanceState) string {
	return nodeKey(state)
}

func nodeKey(state model.InstanceState) string {
	if strings.TrimSpace(state.NodeName) != "" {
		return state.NodeName
	}
	return "default"
}

func sshCommand(state model.InstanceState) string {
	if state.GuestIP == "" || state.SSHUser == "" {
		return ""
	}
	return sshcmd.CommandText(state.Namespace, state.SSHUser, state.GuestIP, state.SSHPort)
}

func newCSRFToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

const templates = `
{{define "layout_start"}}
<!doctype html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}} - HITSC</title>
  <style>
    :root{color-scheme:light;--bg:#f4f6f8;--surface:#fff;--surface-muted:#f8fafc;--line:#d7dde5;--line-strong:#b8c2cf;--text:#17202a;--muted:#5e6b7a;--accent:#1463ff;--ok:#0c7a43;--ok-soft:#e7f6ee;--info:#235a8f;--info-soft:#e8f2fb;--warn:#9b6200;--warn-soft:#fff3d8;--bad:#b42318;--bad-soft:#ffebe8;--shadow:0 1px 2px rgba(16,24,40,.06)}
    *{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:14px/1.45 Inter,ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;letter-spacing:0}a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}.app{display:grid;grid-template-columns:224px minmax(0,1fr);min-height:100vh}.sidebar{background:#182230;color:#d7dde5;padding:18px 14px}.brand{display:flex;align-items:center;gap:10px;margin-bottom:24px;color:#fff;font-weight:700}.brand-mark{display:grid;width:30px;height:30px;place-items:center;border:1px solid #526071;border-radius:6px;font-size:12px}.nav-title{color:#9aa7b7;font-size:11px;font-weight:700;margin:18px 10px 8px;text-transform:uppercase}.nav-link{display:flex;align-items:center;justify-content:space-between;min-height:34px;padding:0 10px;border-radius:6px;color:#d7dde5}.nav-link.active,.nav-link:hover{background:#243247;color:#fff;text-decoration:none}.main{min-width:0}.topbar{display:flex;align-items:center;justify-content:space-between;min-height:58px;padding:0 24px;border-bottom:1px solid var(--line);background:var(--surface)}.topbar h1{margin:0;font-size:18px}.topbar-meta{display:flex;gap:14px;color:var(--muted);font-size:13px}.content{padding:20px 24px 32px}.page-header{display:flex;align-items:flex-start;justify-content:space-between;gap:16px;margin-bottom:16px}.page-header h2{margin:0 0 4px;font-size:20px}.page-header p{margin:0;color:var(--muted)}.toolbar{display:flex;flex-wrap:wrap;gap:8px}.grid{display:grid;gap:14px}.grid-2{grid-template-columns:minmax(0,1.3fr) minmax(320px,.7fr)}.grid-3{grid-template-columns:repeat(3,minmax(0,1fr))}.grid-4{grid-template-columns:repeat(4,minmax(0,1fr))}.panel{min-width:0;background:var(--surface);border:1px solid var(--line);border-radius:8px;box-shadow:var(--shadow)}.panel-header{display:flex;align-items:center;justify-content:space-between;min-height:44px;padding:10px 14px;border-bottom:1px solid var(--line)}.panel-title{margin:0;font-size:14px}.panel-body{padding:14px}.metric{min-height:88px;padding:14px}.metric-label{color:var(--muted);font-size:12px}.metric-value{margin-top:8px;font-size:24px;font-weight:750}.metric-note{margin-top:6px;color:var(--muted);font-size:12px}.table-wrap{overflow-x:auto}table{width:100%;border-collapse:collapse}th,td{padding:10px 12px;border-bottom:1px solid var(--line);text-align:left;vertical-align:middle;white-space:nowrap}th{color:var(--muted);background:var(--surface-muted);font-size:12px}.status{display:inline-flex;align-items:center;min-height:22px;padding:0 8px;border-radius:999px;font-size:12px;font-weight:700}.status.ok{background:var(--ok-soft);color:var(--ok)}.status.info{background:var(--info-soft);color:var(--info)}.status.warn{background:var(--warn-soft);color:var(--warn)}.status.bad{background:var(--bad-soft);color:var(--bad)}.button{display:inline-flex;align-items:center;justify-content:center;min-height:30px;padding:0 10px;border:1px solid var(--line-strong);border-radius:6px;background:var(--surface);color:var(--text);font:inherit;font-size:13px}.button.primary{border-color:var(--accent);background:var(--accent);color:#fff}.button.bad{border-color:#f2b8b5;background:var(--bad-soft);color:var(--bad)}.mono{font-family:"SFMono-Regular",Consolas,"Liberation Mono",monospace}.command{display:block;overflow-x:auto;padding:10px 12px;border:1px solid var(--line);border-radius:6px;background:#101828;color:#e6edf7;white-space:nowrap}.kv{display:grid;grid-template-columns:150px minmax(0,1fr);gap:8px 12px;margin:0}.kv dt{color:var(--muted)}.kv dd{margin:0;min-width:0}.empty{padding:28px;color:var(--muted);text-align:center}.button-row{display:flex;flex-wrap:wrap;gap:8px}.inline-form{display:inline-flex;align-items:center;gap:8px;margin:0}.action-form{display:flex;align-items:center;gap:8px;min-height:34px;padding:6px 8px;border:1px solid var(--line);border-radius:6px;background:var(--surface-muted)}.check-label{display:inline-flex;align-items:center;gap:5px;color:var(--muted);font-size:12px}.flash{padding:10px 12px;border-radius:8px;margin-bottom:14px}.flash.ok{border:1px solid #9bd7b6;background:var(--ok-soft);color:var(--ok)}.flash.bad{border:1px solid #f2b8b5;background:var(--bad-soft);color:var(--bad)}@media(max-width:1080px){.app{grid-template-columns:1fr}.sidebar{display:none}.grid-2,.grid-3,.grid-4{grid-template-columns:1fr}.topbar,.page-header{align-items:flex-start;flex-direction:column}}
    .button:disabled{opacity:.55;cursor:not-allowed}.state-strip{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:1px;background:var(--line);overflow:hidden}.state-item{min-height:82px;padding:14px;background:var(--surface)}.state-label{color:var(--muted);font-size:12px;font-weight:700;text-transform:uppercase}.state-value{margin-top:8px;font-size:18px;font-weight:750}.state-note{margin-top:6px;color:var(--muted);font-size:12px}.action-group{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px}.action-card{display:flex;flex-direction:column;justify-content:space-between;gap:12px;min-height:126px;padding:14px;border:1px solid var(--line);border-radius:8px;background:var(--surface-muted)}.action-card.disabled{opacity:.68}.action-card.is-submitting{border-color:var(--accent);background:#f0f5ff}.action-card h4{margin:0;font-size:14px}.action-card p{margin:6px 0 0;color:var(--muted);font-size:12px}.danger-zone{border-color:#f2b8b5}.danger-zone .panel-header{background:var(--bad-soft)}.ssh-cell{min-width:280px;max-width:620px;white-space:normal}.mini-command{display:block;overflow-wrap:anywhere;white-space:normal;font-size:12px}.message-box{max-height:150px;overflow:auto;white-space:pre-wrap}.activity-list{display:grid;gap:8px}.activity-item{display:grid;grid-template-columns:160px 110px minmax(0,1fr);gap:10px;align-items:start;padding:8px 0;border-bottom:1px solid var(--line)}.activity-item:last-child{border-bottom:0}.activity-time,.activity-message{color:var(--muted);font-size:12px}.activity-type{font-weight:700}@media(max-width:1280px){.state-strip,.action-group{grid-template-columns:repeat(2,minmax(0,1fr))}}@media(max-width:760px){.state-strip,.action-group,.activity-item{grid-template-columns:1fr}}
  </style>
</head>
<body>
<div class="app">
  <aside class="sidebar">
    <div class="brand"><span class="brand-mark">HC</span><span>HITSC</span></div>
    <div class="nav-title">Operate</div>
    <a class="nav-link {{if eq .ActiveNav "dashboard"}}active{{end}}" href="/">Dashboard</a>
    <a class="nav-link {{if eq .ActiveNav "problems"}}active{{end}}" href="/problems">Problems</a>
    <a class="nav-link {{if eq .ActiveNav "tickets"}}active{{end}}" href="/tickets">Tickets</a>
    <div class="nav-title">Boundary</div>
    <span class="nav-link">localhost only</span>
    <span class="nav-link">POST actions</span>
  </aside>
  <main class="main">
    <header class="topbar">
      <h1>{{.Title}}</h1>
      <div class="topbar-meta"><span>{{.Config.WorkerName}}</span><span>{{.Config.DataDir}}</span></div>
    </header>
    <section class="content">
{{end}}

{{define "layout_end"}}
    </section>
  </main>
</div>
<script>
(function(){
  document.addEventListener('submit', function(event){
    var form = event.target;
    if (!form.matches('form[data-action-form]')) return;
    form.classList.add('is-submitting');
    var label = form.getAttribute('data-busy-label') || 'Working...';
    form.querySelectorAll('button').forEach(function(button){
      button.textContent = label;
      button.disabled = true;
      button.setAttribute('aria-busy', 'true');
    });
  });
  var refresh = document.querySelector('form[data-auto-refresh="true"]');
  if (refresh) {
    window.setTimeout(function(){
      if (document.hidden) return;
      if (refresh.requestSubmit) refresh.requestSubmit();
      else refresh.submit();
    }, 5000);
  }
})();
</script>
</body>
</html>
{{end}}

{{define "dashboard"}}
{{template "layout_start" .}}
<div class="page-header">
  <div><h2>Worker Overview</h2><p>Operator dashboard for worker state, problem templates, and ticket lifecycle.</p></div>
  <div class="toolbar"><a class="button" href="/problems">Problems</a><a class="button" href="/tickets">Tickets</a></div>
</div>
<div class="grid grid-4">
  <section class="panel metric"><div class="metric-label">Problems</div><div class="metric-value">{{.Metrics.Problems}}</div><div class="metric-note">loaded from problems/</div></section>
  <section class="panel metric"><div class="metric-label">Tickets</div><div class="metric-value">{{.Metrics.Tickets}}</div><div class="metric-note">active {{.Metrics.ActiveTickets}} / error {{.Metrics.ErrorTickets}}</div></section>
  <section class="panel metric"><div class="metric-label">Instances</div><div class="metric-value">{{.Metrics.RunningInstances}}</div><div class="metric-note">running / error {{.Metrics.ErrorInstances}}</div></section>
  <section class="panel metric"><div class="metric-label">Firecracker</div><div class="metric-value">{{.Metrics.Firecracker}}</div><div class="metric-note">known PIDs / netns {{.Metrics.Namespaces}}</div></section>
</div>
<div class="grid grid-2" style="margin-top:14px">
  <section class="panel">
    <div class="panel-header"><h3 class="panel-title">Recent Tickets</h3><a href="/tickets">All tickets</a></div>
    {{template "ticket_table" .Tickets}}
  </section>
  <section class="panel">
    <div class="panel-header"><h3 class="panel-title">Problems</h3><a href="/problems">All problems</a></div>
    {{template "problem_table" .Problems}}
  </section>
</div>
{{template "layout_end" .}}
{{end}}

{{define "problems"}}
{{template "layout_start" .}}
<div class="page-header"><div><h2>Problems</h2><p>Problem templates discovered under the configured data directory.</p></div></div>
<section class="panel">{{template "problem_table" .Problems}}</section>
{{template "layout_end" .}}
{{end}}

{{define "problem_detail"}}
{{template "layout_start" .}}
{{$problem := .Problem}}
{{if .Notice}}<div class="flash ok">{{.Notice}}</div>{{end}}
{{if .FlashError}}<div class="flash bad">{{.FlashError}}</div>{{end}}
<div class="page-header">
  <div><h2 class="mono">{{$problem.ID}}</h2><p>{{$problem.Title}} / {{dash $problem.Difficulty}} / version {{dash $problem.Version}}</p></div>
  <div class="toolbar">
    <form class="inline-form" method="post" action="/problems/{{$problem.ID}}/issue"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button class="button primary" type="submit">Issue Ticket</button></form>
    <a class="button" href="/problems">Back to problems</a>
  </div>
</div>
<div class="grid grid-3">
  <section class="panel metric"><div class="metric-label">Nodes</div><div class="metric-value">{{len .Topology.Nodes}}</div><div class="metric-note">{{if $problem.IsMultiVM}}topology{{else}}single node{{end}}</div></section>
  <section class="panel metric"><div class="metric-label">Networks</div><div class="metric-value">{{len .Topology.Networks}}</div><div class="metric-note">effective topology</div></section>
  <section class="panel metric"><div class="metric-label">Scoring</div><div class="metric-value" style="font-size:18px">{{dash $problem.Scoring.Type}}</div><div class="metric-note">{{dash $problem.Scoring.Command}}</div></section>
</div>
<div class="grid grid-2" style="margin-top:14px">
  <section class="panel">
    <div class="panel-header"><h3 class="panel-title">Runtime / Image</h3></div>
    <div class="panel-body">
      <dl class="kv">
        <dt>Kernel</dt><dd class="mono">{{dash $problem.Image.Kernel}}</dd>
        <dt>RootFS</dt><dd class="mono">{{dash $problem.Image.RootFSTemplate}}</dd>
        <dt>vCPU</dt><dd>{{dash $problem.Runtime.VCPU}}</dd>
        <dt>Memory</dt><dd>{{dash $problem.Runtime.MemoryMiB}} MiB</dd>
        <dt>Kernel Args</dt><dd class="mono">{{dash $problem.Runtime.KernelArgs}}</dd>
      </dl>
    </div>
  </section>
  <section class="panel">
    <div class="panel-header"><h3 class="panel-title">Description</h3></div>
    <div class="panel-body"><p>{{dash $problem.Description}}</p></div>
  </section>
</div>
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Networks</h3></div>
  <div class="table-wrap"><table><thead><tr><th>Name</th><th>Mode</th><th>CIDR</th><th>Host IP</th><th>Purpose</th><th>NAT</th></tr></thead><tbody>
  {{range .Topology.Networks}}<tr><td>{{.Name}}</td><td>{{dash .Mode}}</td><td class="mono">{{dash .CIDR}}</td><td class="mono">{{dash .HostIP}}</td><td>{{dash .Purpose}}</td><td>{{.NAT}}</td></tr>{{else}}<tr><td colspan="6" class="empty">No networks.</td></tr>{{end}}
  </tbody></table></div>
</section>
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Nodes</h3></div>
  <div class="table-wrap"><table><thead><tr><th>Node</th><th>Role</th><th>vCPU</th><th>Memory</th><th>Interfaces</th></tr></thead><tbody>
  {{range .Topology.Nodes}}<tr><td>{{.Name}}</td><td>{{dash .Role}}</td><td>{{dash .Runtime.VCPU}}</td><td>{{dash .Runtime.MemoryMiB}} MiB</td><td>{{range .Interfaces}}<span class="mono">{{.Name}}={{.Network}} {{.GuestIP}}</span><br>{{end}}</td></tr>{{else}}<tr><td colspan="5" class="empty">No nodes.</td></tr>{{end}}
  </tbody></table></div>
</section>
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Related Tickets</h3></div>
  {{template "ticket_table" .RelatedTickets}}
</section>
{{template "layout_end" .}}
{{end}}

{{define "tickets"}}
{{template "layout_start" .}}
<div class="page-header"><div><h2>Tickets</h2><p>Ticket list from SQLite. Lifecycle actions are available from each ticket detail page.</p></div></div>
<section class="panel">{{template "ticket_table" .Tickets}}</section>
{{template "layout_end" .}}
{{end}}

{{define "ticket_detail"}}
{{template "layout_start" .}}
{{$ticket := .TicketDetail.Ticket}}
{{if .Notice}}<div class="flash ok">{{.Notice}}</div>{{end}}
{{if .FlashError}}<div class="flash bad">{{.FlashError}}</div>{{end}}
<div class="page-header">
  <div><h2 class="mono">{{$ticket.ID}}</h2><p>{{$ticket.ProblemID}} / assigned to {{dash $ticket.AssignedUserID}} / created {{$ticket.CreatedAt}}</p></div>
  <div class="toolbar">
    <a class="button" href="/tickets">Back to tickets</a>
  </div>
</div>
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">State</h3><span class="metric-note">GET views are read-only</span></div>
  <div class="state-strip">
    <div class="state-item"><div class="state-label">Ticket</div><div class="state-value"><span class="status {{statusClass $ticket.Status}}">{{$ticket.Status}}</span></div><div class="state-note">{{$ticket.ProblemID}}</div></div>
    <div class="state-item"><div class="state-label">Instance</div><div class="state-value">{{instanceSummary .TicketDetail}}</div><div class="state-note">Refresh Status runs active checks.</div></div>
    <div class="state-item"><div class="state-label">Last Score</div><div class="state-value">{{scoreSummary .TicketDetail}}</div><div class="state-note">{{if .TicketDetail.LastScore}}{{dash .TicketDetail.LastScore.FinishedAt}}{{else}}No attempts yet.{{end}}</div></div>
    <div class="state-item"><div class="state-label">Operator Hint</div><div class="state-value" style="font-size:14px">{{operatorHint .TicketDetail}}</div></div>
  </div>
</section>
{{if autoRefresh .TicketDetail}}<div class="flash ok" style="margin-top:14px">Transient instance state detected. Refresh Status will run automatically in a few seconds.</div>{{end}}
<div class="grid grid-2" style="margin-top:14px">
  <section class="panel">
    <div class="panel-header"><h3 class="panel-title">Ticket Metadata</h3></div>
    <div class="panel-body">
      <dl class="kv">
        <dt>Problem</dt><dd>{{$ticket.ProblemID}}</dd>
        <dt>Version</dt><dd>{{dash $ticket.ProblemVersion}}</dd>
        <dt>User</dt><dd>{{dash $ticket.AssignedUserID}}</dd>
        <dt>Started</dt><dd>{{dash $ticket.StartedAt}}</dd>
        <dt>Solved</dt><dd>{{dash $ticket.SolvedAt}}</dd>
      </dl>
    </div>
  </section>
  <section class="panel">
    <div class="panel-header"><h3 class="panel-title">Last Score</h3>{{if .TicketDetail.LastScore}}<span class="status {{statusClass .TicketDetail.LastScore.Result}}">{{.TicketDetail.LastScore.Result}}</span>{{end}}</div>
    <div class="panel-body">
      {{if .TicketDetail.LastScore}}
      <div class="metric-value" style="font-size:22px">{{.TicketDetail.LastScore.Score}} / 100</div>
      <pre class="metric-note message-box">{{dash .TicketDetail.LastScore.Message}}</pre>
      {{else}}<div class="empty">No score attempts yet.</div>{{end}}
    </div>
  </section>
</div>
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Activity</h3><span class="metric-note">latest ticket events</span></div>
  <div class="panel-body">
    <div class="activity-list">
      {{range .TicketEvents}}
      <div class="activity-item"><div class="activity-time">{{.CreatedAt}}</div><div class="activity-type">{{.EventType}}</div><div class="activity-message">{{dash .Message}}</div></div>
      {{else}}<div class="empty">No ticket events yet.</div>{{end}}
    </div>
  </div>
</section>
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Run Controls</h3><span class="metric-note">POST only / CSRF protected</span></div>
  <div class="panel-body">
    <div class="action-group">
      <form class="action-card {{if actionDisabled .TicketDetail "start"}}disabled{{end}}" method="post" action="/tickets/{{$ticket.ID}}/start" data-action-form data-busy-label="Starting..."><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div><h4>Start</h4><p>Create or start Firecracker instances for this ticket.</p></div><button class="button primary" type="submit" {{if actionDisabled .TicketDetail "start"}}disabled{{end}}>Start</button></form>
      <form class="action-card {{if actionDisabled .TicketDetail "refresh-status"}}disabled{{end}}" method="post" action="/tickets/{{$ticket.ID}}/refresh-status" data-action-form data-busy-label="Refreshing..." {{if autoRefresh .TicketDetail}}data-auto-refresh="true"{{end}}><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div><h4>Refresh Status</h4><p>Run explicit process, network, and readiness checks.</p></div><button class="button" type="submit" {{if actionDisabled .TicketDetail "refresh-status"}}disabled{{end}}>Refresh Status</button></form>
      <form class="action-card {{if actionDisabled .TicketDetail "score"}}disabled{{end}}" method="post" action="/tickets/{{$ticket.ID}}/score" data-action-form data-busy-label="Scoring..."><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div><h4>Score</h4><p>Run the external checker and update score history.</p></div><button class="button primary" type="submit" {{if actionDisabled .TicketDetail "score"}}disabled{{end}}>Score</button></form>
      <form class="action-card {{if actionDisabled .TicketDetail "stop"}}disabled{{end}}" method="post" action="/tickets/{{$ticket.ID}}/stop" data-action-form data-busy-label="Stopping..."><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div><h4>Stop</h4><p>Stop the guest while keeping the ticket and rootfs.</p></div><button class="button" type="submit" {{if actionDisabled .TicketDetail "stop"}}disabled{{end}}>Stop</button></form>
    </div>
  </div>
</section>
<section class="panel danger-zone" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Danger Zone</h3><span class="metric-note">confirmation required</span></div>
  <div class="panel-body">
    <div class="action-group">
      <form class="action-card {{if actionDisabled .TicketDetail "reset-hard"}}disabled{{end}}" method="post" action="/tickets/{{$ticket.ID}}/reset-hard" data-action-form data-busy-label="Resetting..."><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div><h4>Hard Reset</h4><p>Stop the VM, replace rootfs from template, and start again.</p></div><label class="check-label"><input type="checkbox" name="confirm" value="reset-hard"> confirm hard reset</label><button class="button bad" type="submit" {{if actionDisabled .TicketDetail "reset-hard"}}disabled{{end}}>Hard Reset</button></form>
      <form class="action-card {{if actionDisabled .TicketDetail "destroy"}}disabled{{end}}" method="post" action="/tickets/{{$ticket.ID}}/destroy" data-action-form data-busy-label="Destroying..."><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div><h4>Destroy</h4><p>Clean Firecracker, network, socket, and rootfs resources.</p></div><label class="check-label"><input type="checkbox" name="keep_logs" value="1" checked> keep logs</label><label class="check-label"><input type="checkbox" name="confirm" value="destroy"> confirm destroy</label><button class="button bad" type="submit" {{if actionDisabled .TicketDetail "destroy"}}disabled{{end}}>Destroy</button></form>
      <form class="action-card {{if actionDisabled .TicketDetail "close"}}disabled{{end}}" method="post" action="/tickets/{{$ticket.ID}}/close" data-action-form data-busy-label="Closing..."><input type="hidden" name="csrf" value="{{.CSRFToken}}"><div><h4>Close</h4><p>Stop the instance and mark the ticket closed without deleting history.</p></div><label class="check-label"><input type="checkbox" name="confirm" value="close"> confirm close</label><button class="button bad" type="submit" {{if actionDisabled .TicketDetail "close"}}disabled{{end}}>Close</button></form>
    </div>
  </div>
</section>
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Instances</h3></div>
  <div class="table-wrap"><table><thead><tr><th>Node</th><th>Status</th><th>Guest IP</th><th>Namespace</th><th>PID</th><th>SSH</th></tr></thead><tbody>
    {{range .TicketDetail.Instances}}
    <tr><td>{{nodeLabel .}}</td><td><span class="status {{statusClass .Status}}">{{.Status}}</span></td><td class="mono">{{dash .GuestIP}}</td><td class="mono">{{dash .Namespace}}</td><td>{{dash .PID}}</td><td class="ssh-cell"><code class="mini-command mono">{{dash (sshCommand .)}}</code></td></tr>
    {{else}}<tr><td colspan="6" class="empty">No instances yet. Use Start in Run Controls.</td></tr>{{end}}
  </tbody></table></div>
</section>
{{if .TicketDetail.PublishedPorts}}
<section class="panel" style="margin-top:14px">
  <div class="panel-header"><h3 class="panel-title">Published Ports</h3></div>
  <div class="table-wrap"><table><thead><tr><th>Name</th><th>Status</th><th>Bind</th><th>Target</th><th>Namespace</th></tr></thead><tbody>
    {{range .TicketDetail.PublishedPorts}}<tr><td>{{.Name}}</td><td><span class="status {{statusClass .Status}}">{{.Status}}</span></td><td class="mono">{{.BindAddr}}:{{.PublishedPort}}</td><td class="mono">{{.TargetIP}}:{{.TargetPort}}</td><td class="mono">{{.Namespace}}</td></tr>{{end}}
  </tbody></table></div>
</section>
{{end}}
{{template "layout_end" .}}
{{end}}

{{define "error"}}
{{template "layout_start" .}}
<section class="panel"><div class="panel-header"><h3 class="panel-title">Error</h3><span class="status bad">ERROR</span></div><div class="panel-body"><pre class="mono">{{.Error}}</pre></div></section>
{{template "layout_end" .}}
{{end}}

{{define "problem_table"}}
<div class="table-wrap"><table><thead><tr><th>ID</th><th>Difficulty</th><th>Title</th><th>Version</th><th>RootFS</th></tr></thead><tbody>
{{range .}}<tr><td class="mono"><a href="/problems/{{.ID}}">{{.ID}}</a></td><td>{{dash .Difficulty}}</td><td>{{.Title}}</td><td>{{dash .Version}}</td><td class="mono">{{dash .Image.RootFSTemplate}}</td></tr>{{else}}<tr><td colspan="5" class="empty">No problems found.</td></tr>{{end}}
</tbody></table></div>
{{end}}

{{define "ticket_table"}}
<div class="table-wrap"><table><thead><tr><th>Ticket</th><th>Status</th><th>Problem</th><th>User</th><th>Created</th><th>Started</th></tr></thead><tbody>
{{range .}}<tr><td class="mono"><a href="/tickets/{{.ID}}">{{.ID}}</a></td><td><span class="status {{statusClass .Status}}">{{.Status}}</span></td><td>{{.ProblemID}}</td><td>{{dash .AssignedUserID}}</td><td>{{.CreatedAt}}</td><td>{{dash .StartedAt}}</td></tr>{{else}}<tr><td colspan="6" class="empty">No tickets found.</td></tr>{{end}}
</tbody></table></div>
{{end}}
`
