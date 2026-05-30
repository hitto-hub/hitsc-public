package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/model"
	problemsvc "github.com/hitto/hitsc/internal/problem"
	"github.com/hitto/hitsc/internal/store"
	ticketsvc "github.com/hitto/hitsc/internal/ticket"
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

	st, err := store.Open(cfg)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()

	switch args[0] {
	case "problem":
		return runProblem(args[1:], cfg, st, stdout, stderr)
	case "ticket":
		return runTicket(args[1:], cfg, st, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n\n", args[0])
		printUsage(stderr)
		return 2
	}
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

func runProblem(args []string, cfg config.Config, st *store.Store, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printProblemUsage(stderr)
		return 2
	}
	svc := problemsvc.NewService(cfg, st)
	switch args[0] {
	case "list":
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
	default:
		fmt.Fprintf(stderr, "unknown problem command: %s\n", args[0])
		printProblemUsage(stderr)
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
	args := append([]string{"ssh"}, sshArgs(state)...)
	if state.Namespace != "" {
		args = append([]string{"ip", "netns", "exec", state.Namespace}, args...)
	}
	return strings.Join(args, " ")
}

func sshArgs(state *model.InstanceState) []string {
	target := fmt.Sprintf("%s@%s", state.SSHUser, state.GuestIP)
	if state.SSHPort > 0 && state.SSHPort != 22 {
		return []string{"-p", fmt.Sprintf("%d", state.SSHPort), target}
	}
	return []string{target}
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

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `hitsc: HITSC Firecracker worker CLI

Usage:
  hitsc [--data-dir DIR] [--firecracker-bin PATH] doctor [--json] [--strict] [--problem <problem-id>]
  hitsc [--data-dir DIR] [--firecracker-bin PATH] problem <command>
  hitsc [--data-dir DIR] [--firecracker-bin PATH] ticket <command>
  hitsc completion <bash|zsh|fish>

Doctor commands:
  doctor
  doctor --strict
  doctor --json
  doctor --problem <problem-id>

Problem commands:
  problem list
  problem show <problem-id>
  problem build <problem-id>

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
	fmt.Fprintln(w, "usage: hitsc problem {list|show|build}")
}

func printTicketUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hitsc ticket {issue|list|show|start|status|ssh|score|stop|reset|destroy|close}")
}
