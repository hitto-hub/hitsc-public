package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	problemsvc "github.com/hitto/hitsc/internal/problem"
	snapshotsvc "github.com/hitto/hitsc/internal/snapshot"
	"github.com/hitto/hitsc/internal/sshcmd"
	"github.com/hitto/hitsc/internal/store"
	ticketsvc "github.com/hitto/hitsc/internal/ticket"
	"github.com/hitto/hitsc/internal/webui"
)

func Main(args []string, stdout, stderr io.Writer) int {
	cfg := config.FromEnv()
	args, err := parseGlobalFlags(args, &cfg)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		printUsage(stdout)
		return 0
	}
	if args[0] == "completion" {
		return runCompletion(args[1:], stdout, stderr)
	}
	if args[0] == "doctor" {
		return runDoctor(args[1:], cfg, stdout, stderr)
	}

	switch args[0] {
	case "problem":
		st, closeStore, code := openStoreIfNeeded(cfg, stderr, problemNeedsStore(args[1:]))
		if code != 0 {
			return code
		}
		defer closeStore()
		return runProblem(args[1:], cfg, st, stdout, stderr)
	case "snapshot":
		return runSnapshot(args[1:], cfg, nil, stdout, stderr)
	case "server":
		st, closeStore, code := openStoreIfNeeded(cfg, stderr, serverNeedsStore(args[1:]))
		if code != 0 {
			return code
		}
		defer closeStore()
		return runServer(args[1:], cfg, st, stdout, stderr)
	case "ticket":
		st, closeStore, code := openStoreIfNeeded(cfg, stderr, true)
		if code != 0 {
			return code
		}
		defer closeStore()
		return runTicket(args[1:], cfg, st, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func openStoreIfNeeded(cfg config.Config, stderr io.Writer, needed bool) (*store.Store, func(), int) {
	if !needed {
		return nil, func() {}, 0
	}
	st, err := store.Open(cfg)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return nil, func() {}, 1
	}
	return st, func() { _ = st.Close() }, 0
}

func problemNeedsStore(args []string) bool {
	return len(args) > 1 && args[0] == "build" && !isHelpArg(args[1])
}

func serverNeedsStore(args []string) bool {
	return !(len(args) > 0 && isHelpArg(args[0]))
}

func parseGlobalFlags(args []string, cfg *config.Config) ([]string, error) {
	for len(args) > 0 {
		switch args[0] {
		case "--data-dir":
			if len(args) < 2 {
				return nil, fmt.Errorf("--data-dir requires a value")
			}
			cfg.DataDir = args[1]
			args = args[2:]
		case "--firecracker-bin":
			if len(args) < 2 {
				return nil, fmt.Errorf("--firecracker-bin requires a value")
			}
			cfg.FirecrackerBin = args[1]
			args = args[2:]
		case "--worker":
			if len(args) < 2 {
				return nil, fmt.Errorf("--worker requires a value")
			}
			cfg.WorkerName = args[1]
			args = args[2:]
		default:
			return args, nil
		}
	}
	return args, nil
}

func runServer(args []string, cfg config.Config, st *store.Store, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Fprintln(stdout, "usage: hitsc server [--bind 127.0.0.1:8080]")
		return 0
	}
	if st == nil {
		fmt.Fprintln(stderr, "server requires a metadata store")
		return 1
	}
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	fs.SetOutput(stderr)
	bind := fs.String("bind", webui.DefaultBind, "address to bind the Web UI server")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	fmt.Fprintf(stdout, "serving HITSC operator UI on http://%s\n", *bind)
	if err := webui.Serve(context.Background(), cfg, st, webui.Options{Bind: *bind}); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func runProblem(args []string, cfg config.Config, st *store.Store, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printProblemUsage(stderr)
		return 2
	}
	if isHelpArg(args[0]) {
		printProblemUsage(stdout)
		return 0
	}
	svc := problemsvc.NewService(cfg, st)
	switch args[0] {
	case "list":
		if len(args) == 2 && isHelpArg(args[1]) {
			fmt.Fprintln(stdout, "usage: hitsc problem list")
			return 0
		}
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: hitsc problem list")
			return 2
		}
		problems, err := svc.List()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tDIFFICULTY\tTITLE")
		for _, p := range problems {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", p.ID, p.Difficulty, p.Title)
		}
		_ = tw.Flush()
		return 0
	case "show":
		if len(args) == 2 && isHelpArg(args[1]) {
			fmt.Fprintln(stdout, "usage: hitsc problem show <problem-id>")
			return 0
		}
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: hitsc problem show <problem-id>")
			return 2
		}
		p, err := svc.Load(args[1])
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return printJSON(stdout, p)
	case "build":
		if len(args) == 2 && isHelpArg(args[1]) {
			fmt.Fprintln(stdout, "usage: hitsc problem build <problem-id>")
			return 0
		}
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: hitsc problem build <problem-id>")
			return 2
		}
		p, err := svc.Build(args[1])
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "built problem %s\n", p.ID)
		return 0
	case "validate":
		return runProblemValidate(args[1:], svc, stdout, stderr)
	case "init":
		return runProblemInit(args[1:], svc, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown problem command: %s\n", args[0])
		printProblemUsage(stderr)
		return 2
	}
}

func runProblemInit(args []string, svc problemsvc.Service, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		printProblemInitUsage(stderr)
		return 2
	}
	if isHelpArg(args[0]) {
		printProblemInitUsage(stdout)
		return 0
	}
	problemID := args[0]
	fs := flag.NewFlagSet("problem init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	templateName := fs.String("template", "", "problem scaffold template")
	title := fs.String("title", "", "problem title")
	difficulty := fs.String("difficulty", "", "problem difficulty")
	kernel := fs.String("kernel", "", "guest kernel path written to problem.yaml")
	baseRootFS := fs.String("base-rootfs", "", "base rootfs path referenced by scripts/build.sh")
	output := fs.String("output", "", "base directory for generated problem directory")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	result, err := svc.Init(problemsvc.InitOptions{
		ID:         problemID,
		Template:   *templateName,
		Title:      *title,
		Difficulty: *difficulty,
		Kernel:     *kernel,
		BaseRootFS: *baseRootFS,
		Output:     *output,
	})
	return printStateOrErr(result, err, stdout, stderr)
}

func runProblemValidate(args []string, svc problemsvc.Service, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		printProblemValidateUsage(stderr)
		return 2
	}
	if isHelpArg(args[0]) {
		printProblemValidateUsage(stdout)
		return 0
	}
	target := args[0]
	fs := flag.NewFlagSet("problem validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOutput := fs.Bool("json", false, "print validation report as JSON")
	strict := fs.Bool("strict", false, "treat warnings as failures")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	report, err := svc.Validate(target, problemsvc.ValidationOptions{Strict: *strict})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *jsonOutput {
		_ = printJSON(stdout, report)
	} else {
		printProblemValidationReport(stdout, report)
	}
	if report.HasFailure(*strict) {
		return 1
	}
	return 0
}

func runSnapshot(args []string, cfg config.Config, st *store.Store, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printSnapshotUsage(stderr)
		return 2
	}
	svc := snapshotsvc.NewService(cfg, st)
	switch args[0] {
	case "prepare":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: hitsc snapshot prepare <problem-id> [--id <snapshot-id>] [--profile snapshot-fast|snapshot-reunique|snapshot-strict] [--ready-point ssh_ready|reunique_waiting] [--timeout <seconds>] [--force]")
			return 2
		}
		problemID := args[1]
		fs := flag.NewFlagSet("snapshot prepare", flag.ContinueOnError)
		fs.SetOutput(stderr)
		snapshotID := fs.String("id", "", "snapshot id")
		profile := fs.String("profile", "", "snapshot profile")
		readyPoint := fs.String("ready-point", "", "snapshot ready point")
		timeoutSeconds := fs.Int("timeout", 60, "ready timeout seconds")
		force := fs.Bool("force", false, "replace an existing snapshot id")
		if err := fs.Parse(args[2:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 {
			fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
			return 2
		}
		if *timeoutSeconds <= 0 {
			fmt.Fprintln(stderr, "--timeout must be positive")
			return 2
		}
		meta, err := svc.Prepare(context.Background(), problemID, snapshotsvc.PrepareOptions{
			SnapshotID:    *snapshotID,
			Profile:       *profile,
			ReadyPoint:    *readyPoint,
			ReadyPointSet: flagWasSet(fs, "ready-point"),
			ReadyTimeout:  time.Duration(*timeoutSeconds) * time.Second,
			Force:         *force,
		})
		return printStateOrErr(meta, err, stdout, stderr)
	case "list":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: hitsc snapshot list <problem-id>")
			return 2
		}
		items, err := svc.List(args[1])
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "SNAPSHOT\tPROFILE\tREADY\tPROBLEM\tCREATED")
		for _, item := range items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", item.SnapshotID, item.Profile, item.ReadyPoint, item.ProblemID, item.CreatedAt)
		}
		_ = tw.Flush()
		return 0
	case "show":
		if len(args) < 2 || len(args) > 3 {
			fmt.Fprintln(stderr, "usage: hitsc snapshot show <problem-id> [snapshot-id]")
			return 2
		}
		snapshotID := snapshotsvc.LatestID
		if len(args) == 3 {
			snapshotID = args[2]
		}
		meta, err := svc.Show(args[1], snapshotID)
		return printStateOrErr(meta, err, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown snapshot command: %s\n", args[0])
		printSnapshotUsage(stderr)
		return 2
	}
}

func runTicket(args []string, cfg config.Config, st *store.Store, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printTicketUsage(stderr)
		return 2
	}
	svc := ticketsvc.NewService(cfg, st)
	switch args[0] {
	case "issue":
		return runTicketIssue(args[1:], svc, stdout, stderr)
	case "list":
		fs := flag.NewFlagSet("ticket list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		userID := fs.String("user", "", "filter by assigned user id")
		all := fs.Bool("all", false, "show all tickets")
		closed := fs.Bool("closed", false, "show only closed/destroyed/archived tickets")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 {
			fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
			return 2
		}
		if *all && *closed {
			fmt.Fprintln(stderr, "--all and --closed are mutually exclusive")
			return 2
		}
		filter := ticketsvc.ListActiveOnly
		if *all {
			filter = ticketsvc.ListAll
		}
		if *closed {
			filter = ticketsvc.ListClosedOnly
		}
		items, err := svc.List(*userID, filter)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TICKET\tSTATUS\tPROBLEM\tUSER\tCREATED")
		for _, item := range items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", item.ID, item.Status, item.ProblemID, item.AssignedUserID, item.CreatedAt)
		}
		_ = tw.Flush()
		return 0
	case "show", "start", "status", "ssh", "score", "stop", "reset", "destroy", "close":
		if len(args) < 2 {
			fmt.Fprintf(stderr, "usage: hitsc ticket %s <ticket-id>\n", args[0])
			return 2
		}
		return runTicketAction(args[0], args[1], args[2:], svc, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown ticket command: %s\n", args[0])
		printTicketUsage(stderr)
		return 2
	}
}

func runTicketIssue(args []string, svc ticketsvc.Service, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, "usage: hitsc ticket issue <problem-id> [--assign-to <user-id>] [--purpose <memo>]")
		return 2
	}
	problemID := args[0]
	fs := flag.NewFlagSet("ticket issue", flag.ContinueOnError)
	fs.SetOutput(stderr)
	assignTo := fs.String("assign-to", "", "assigned user id")
	purpose := fs.String("purpose", "", "purpose or memo")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	userID, err := ticketsvc.ResolveUser(*assignTo)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ticket, err := svc.Issue(problemID, userID, *purpose)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return printJSON(stdout, ticket)
}

func runTicketAction(action, ticketID string, args []string, svc ticketsvc.Service, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ticket "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	soft := fs.Bool("soft", false, "soft reset: restart without replacing rootfs")
	hard := fs.Bool("hard", false, "hard reset: replace rootfs from template")
	keepLogs := fs.Bool("keep-logs", false, "keep stdout/stderr logs on destroy")
	printOnly := fs.Bool("print", false, "print ssh command instead of executing it")
	nodeName := fs.String("node", "", "topology node name for multi-VM tickets")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	switch action {
	case "show", "status":
		detail, err := svc.Status(ticketID)
		return printStateOrErr(detail, err, stdout, stderr)
	case "start":
		states, err := svc.StartInstances(ticketID)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if len(states) == 1 {
			state := states[0]
			fmt.Fprintf(stdout, "starting %s\n%s\n", state.TicketID, sshCommandText(&state))
			if state.SSHPassword != "" {
				fmt.Fprintf(stdout, "password: %s\n", state.SSHPassword)
			}
			return 0
		}
		fmt.Fprintf(stdout, "starting %s\n", ticketID)
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NODE\tSTATUS\tSSH")
		for _, state := range states {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", state.NodeName, state.Status, sshCommandText(&state))
		}
		_ = tw.Flush()
		for _, state := range states {
			if state.SSHPassword != "" {
				fmt.Fprintf(stdout, "%s password: %s\n", state.NodeName, state.SSHPassword)
			}
		}
		return 0
	case "ssh":
		detail, err := svc.Status(ticketID)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		state := selectSSHState(detail, *nodeName)
		if state == nil {
			fmt.Fprintf(stderr, "ticket %s has no instance; start it before SSH\n", ticketID)
			return 1
		}
		if state.Status != "RUNNING" {
			fmt.Fprintf(stderr, "ticket %s instance is %s; wait a moment and check status before SSH\n", ticketID, state.Status)
			return 1
		}
		return runSSH(state, *printOnly, stdout, stderr)
	case "score":
		score, err := svc.Score(ticketID)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return printJSON(stdout, score)
	case "stop":
		state, err := svc.Stop(ticketID)
		return printStateOrErr(state, err, stdout, stderr)
	case "reset":
		if *soft && *hard {
			fmt.Fprintln(stderr, "--soft and --hard are mutually exclusive")
			return 2
		}
		state, err := svc.Reset(ticketID, !*soft)
		return printStateOrErr(state, err, stdout, stderr)
	case "destroy":
		if err := svc.Destroy(ticketID, *keepLogs); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "destroyed %s\n", ticketID)
		return 0
	// TODO(hitsc): Add "purge" command to physically delete ticket history.
	// See docs/design/ticket-lifecycle.md.
	case "close":
		ticket, err := svc.Close(ticketID)
		return printStateOrErr(ticket, err, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown ticket action: %s\n", action)
		return 2
	}
}

func runSSH(state *model.InstanceState, printOnly bool, stdout, stderr io.Writer) int {
	fmt.Fprintln(stdout, sshCommandText(state))
	if state.SSHPassword != "" {
		fmt.Fprintf(stdout, "password: %s\n", state.SSHPassword)
	}
	if printOnly || !stdinIsTerminal() {
		return 0
	}
	args := sshArgs(state)
	cmd := exec.Command("ssh", args...)
	if state.Namespace != "" {
		nsArgs := append([]string{"netns", "exec", state.Namespace, "ssh"}, args...)
		cmd = exec.Command("ip", nsArgs...)
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func sshCommandText(state *model.InstanceState) string {
	if state == nil {
		return "ssh"
	}
	return sshcmd.CommandText(state.Namespace, state.SSHUser, state.GuestIP, state.SSHPort)
}

func sshArgs(state *model.InstanceState) []string {
	return sshcmd.Args(state.SSHUser, state.GuestIP, state.SSHPort)
}

func selectSSHState(detail *model.TicketDetail, nodeName string) *model.InstanceState {
	if detail == nil {
		return nil
	}
	if nodeName != "" {
		for i := range detail.Instances {
			if detail.Instances[i].NodeName == nodeName || (nodeName == "default" && detail.Instances[i].NodeName == "") {
				return &detail.Instances[i]
			}
		}
		return nil
	}
	if len(detail.Instances) == 0 {
		return nil
	}
	for i := range detail.Instances {
		if detail.Instances[i].NodeName == "server" {
			return &detail.Instances[i]
		}
	}
	return &detail.Instances[0]
}

func stdinIsTerminal() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	seen := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			seen = true
		}
	})
	return seen
}

func isHelpArg(arg string) bool {
	return arg == "help" || arg == "--help" || arg == "-h"
}

func printStateOrErr(v any, err error, stdout, stderr io.Writer) int {
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return printJSON(stdout, v)
}

func printJSON(stdout io.Writer, v any) int {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	fmt.Fprintln(stdout, string(b))
	return 0
}

func printProblemValidationReport(w io.Writer, report *problemsvc.ValidationReport) {
	if report == nil {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "STATUS\tID\tSUBJECT\tMESSAGE")
	for _, check := range report.Checks {
		message := check.Message
		if check.Detail != "" {
			message = message + " (" + check.Detail + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", check.Status, check.ID, check.Subject, message)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "summary: OK=%d WARN=%d FAIL=%d TOTAL=%d\n", report.Summary.OK, report.Summary.Warn, report.Summary.Fail, report.Summary.Total)
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `hitsc: HITSC Firecracker worker CLI

Usage:
  hitsc [--data-dir DIR] [--firecracker-bin PATH] doctor [--json] [--strict] [--problem <problem-id>]
  hitsc [--data-dir DIR] [--firecracker-bin PATH] problem <command>
  hitsc [--data-dir DIR] [--firecracker-bin PATH] server [--bind 127.0.0.1:8080]
  hitsc [--data-dir DIR] [--firecracker-bin PATH] snapshot <command>
  hitsc [--data-dir DIR] [--firecracker-bin PATH] ticket <command>
  hitsc completion <bash|zsh|fish>

Doctor commands:
  doctor
  doctor --strict
  doctor --json
  doctor --problem <problem-id>

Server commands:
  server [--bind 127.0.0.1:8080]

Problem commands:
  problem list
  problem show <problem-id>
  problem build <problem-id>
  problem validate <problem-id|problem-dir|problem.yaml> [--json] [--strict]
  problem init <problem-id> [--template single-vm|single-node-topology|multi-vm] [--title <title>] [--difficulty <difficulty>] [--kernel <path>] [--base-rootfs <path>] [--output <dir>]

Snapshot commands:
  snapshot prepare <problem-id> [--id <snapshot-id>] [--profile snapshot-fast|snapshot-reunique|snapshot-strict] [--ready-point ssh_ready|reunique_waiting] [--timeout <seconds>] [--force]
  snapshot list <problem-id>
  snapshot show <problem-id> [snapshot-id]

Ticket commands:
  ticket issue <problem-id> [--assign-to <user-id>] [--purpose <memo>]
  ticket list [--user <user-id>] [--all|--closed]
  ticket show <ticket-id>
  ticket start <ticket-id>
  ticket status <ticket-id>
  ticket ssh <ticket-id> [--node <node-name>] [--print]
  ticket score <ticket-id>
  ticket stop <ticket-id>
  ticket reset <ticket-id> [--soft|--hard]
  ticket destroy <ticket-id> [--keep-logs]
  ticket close <ticket-id>

Completion commands:
  completion bash
  completion zsh
  completion fish`)
}

func printProblemUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hitsc problem {list|show|build|validate|init}")
}

func printProblemInitUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hitsc problem init <problem-id> [--template single-vm|single-node-topology|multi-vm] [--title <title>] [--difficulty <difficulty>] [--kernel <path>] [--base-rootfs <path>] [--output <dir>]")
}

func printProblemValidateUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hitsc problem validate <problem-id|problem-dir|problem.yaml> [--json] [--strict]")
}

func printSnapshotUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hitsc snapshot {prepare|list|show}")
}

func printTicketUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hitsc ticket {issue|list|show|start|status|ssh|score|stop|reset|destroy|close}")
}
