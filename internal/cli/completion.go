package cli

import (
	"fmt"
	"io"
)

func runCompletion(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: hitsc completion <bash|zsh|fish>")
		return 2
	}
	switch args[0] {
	case "bash":
		_, _ = io.WriteString(stdout, bashCompletionScript)
	case "zsh":
		_, _ = io.WriteString(stdout, zshCompletionScript)
	case "fish":
		_, _ = io.WriteString(stdout, fishCompletionScript)
	default:
		fmt.Fprintf(stderr, "unknown completion shell: %s\n", args[0])
		fmt.Fprintln(stderr, "usage: hitsc completion <bash|zsh|fish>")
		return 2
	}
	return 0
}

const bashCompletionScript = `# bash completion for hitsc

_hitsc_bin() {
  local i
  for ((i = 0; i < ${#COMP_WORDS[@]}; i++)); do
    case "${COMP_WORDS[i]}" in
      hitsc|*/hitsc)
        printf '%s\n' "${COMP_WORDS[i]}"
        return 0
        ;;
    esac
  done
  printf '%s\n' "${COMP_WORDS[0]}"
}

_hitsc_run_list() {
  local bin
  bin="$(_hitsc_bin)"
  if [[ "${COMP_WORDS[0]}" == "sudo" ]]; then
    sudo -n "${bin}" "$@" 2>/dev/null
    return 0
  fi
  "${bin}" "$@" 2>/dev/null || sudo -n "${bin}" "$@" 2>/dev/null
}

_hitsc_problem_ids() {
  _hitsc_run_list problem list | awk 'NR > 1 { print $1 }'
}

_hitsc_ticket_ids() {
  _hitsc_run_list ticket list | awk 'NR > 1 { print $1 }'
}

_hitsc_snapshot_ids() {
  local problem_id
  problem_id="$1"
  [[ -z "${problem_id}" ]] && return 0
  _hitsc_run_list snapshot list "${problem_id}" | awk 'NR > 1 { print $1 }'
}

_hitsc_completion() {
  local cur prev cmd subcmd cmd_index hitsc_index
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"

  case "${prev}" in
    --data-dir)
      COMPREPLY=( $(compgen -d -- "${cur}") )
      return 0
      ;;
    --firecracker-bin)
      COMPREPLY=( $(compgen -c -- "${cur}") )
      return 0
      ;;
    --kernel|--base-rootfs)
      COMPREPLY=( $(compgen -f -- "${cur}") )
      return 0
      ;;
    --output)
      COMPREPLY=( $(compgen -d -- "${cur}") )
      return 0
      ;;
    --template)
      COMPREPLY=( $(compgen -W "single-vm single-node-topology multi-vm" -- "${cur}") )
      return 0
      ;;
    --worker|--assign-to|--user|--purpose|--node|--id|--timeout|--title|--difficulty|--bind)
      return 0
      ;;
    --profile)
      COMPREPLY=( $(compgen -W "snapshot-fast snapshot-reunique snapshot-strict" -- "${cur}") )
      return 0
      ;;
    --ready-point)
      COMPREPLY=( $(compgen -W "ssh_ready reunique_waiting" -- "${cur}") )
      return 0
      ;;
    --problem)
      COMPREPLY=( $(compgen -W "$(_hitsc_problem_ids)" -- "${cur}") )
      return 0
      ;;
    completion)
      COMPREPLY=( $(compgen -W "bash zsh fish" -- "${cur}") )
      return 0
      ;;
  esac

  hitsc_index=0
  local i
  for ((i = 0; i < ${#COMP_WORDS[@]}; i++)); do
    case "${COMP_WORDS[i]}" in
      hitsc|*/hitsc)
        hitsc_index=${i}
        break
        ;;
    esac
  done

  i=$((hitsc_index + 1))
  while [[ ${i} -lt ${COMP_CWORD} ]]; do
    case "${COMP_WORDS[i]}" in
      --data-dir|--firecracker-bin|--worker)
        i=$((i + 2))
        ;;
      --*)
        i=$((i + 1))
        ;;
      *)
        cmd="${COMP_WORDS[i]}"
        cmd_index=${i}
        break
        ;;
    esac
  done

  if [[ -z "${cmd}" ]]; then
    COMPREPLY=( $(compgen -W "doctor problem server snapshot ticket completion help --data-dir --firecracker-bin --worker --help -h" -- "${cur}") )
    return 0
  fi

  case "${cmd}" in
    doctor)
      COMPREPLY=( $(compgen -W "--json --strict --problem" -- "${cur}") )
      ;;
    server)
      COMPREPLY=( $(compgen -W "--bind" -- "${cur}") )
      ;;
    problem)
      if [[ ${COMP_CWORD} -eq $((cmd_index + 1)) ]]; then
        COMPREPLY=( $(compgen -W "list show build validate init" -- "${cur}") )
        return 0
      fi
      subcmd="${COMP_WORDS[cmd_index+1]}"
      case "${subcmd}" in
        show|build|validate)
          if [[ ${COMP_CWORD} -eq $((cmd_index + 2)) ]]; then
            COMPREPLY=( $(compgen -W "$(_hitsc_problem_ids)" -- "${cur}") )
          fi
          if [[ "${subcmd}" == "validate" && ${COMP_CWORD} -gt $((cmd_index + 2)) ]]; then
            COMPREPLY=( $(compgen -W "--json --strict" -- "${cur}") )
          fi
          ;;
        init)
          if [[ ${COMP_CWORD} -gt $((cmd_index + 2)) ]]; then
            COMPREPLY=( $(compgen -W "--template --title --difficulty --kernel --base-rootfs --output" -- "${cur}") )
          fi
          ;;
      esac
      ;;
    snapshot)
      if [[ ${COMP_CWORD} -eq $((cmd_index + 1)) ]]; then
        COMPREPLY=( $(compgen -W "prepare list show" -- "${cur}") )
        return 0
      fi
      subcmd="${COMP_WORDS[cmd_index+1]}"
      case "${subcmd}" in
        prepare|list|show)
          if [[ ${COMP_CWORD} -eq $((cmd_index + 2)) ]]; then
            COMPREPLY=( $(compgen -W "$(_hitsc_problem_ids)" -- "${cur}") )
            return 0
          fi
          if [[ "${subcmd}" == "show" && ${COMP_CWORD} -eq $((cmd_index + 3)) ]]; then
            COMPREPLY=( $(compgen -W "$(_hitsc_snapshot_ids "${COMP_WORDS[cmd_index+2]}")" -- "${cur}") )
            return 0
          fi
          local opts=""
          [[ "${subcmd}" == "prepare" ]] && opts="--id --profile --ready-point --timeout --force"
          COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
          ;;
      esac
      ;;
    ticket)
      if [[ ${COMP_CWORD} -eq $((cmd_index + 1)) ]]; then
        COMPREPLY=( $(compgen -W "issue list show start status ssh score stop reset destroy close" -- "${cur}") )
        return 0
      fi
      subcmd="${COMP_WORDS[cmd_index+1]}"
      case "${subcmd}" in
        issue)
          if [[ ${COMP_CWORD} -eq $((cmd_index + 2)) ]]; then
            COMPREPLY=( $(compgen -W "$(_hitsc_problem_ids)" -- "${cur}") )
            return 0
          fi
          COMPREPLY=( $(compgen -W "--assign-to --purpose" -- "${cur}") )
          ;;
        show|start|status|ssh|score|stop|reset|destroy|close)
          if [[ ${COMP_CWORD} -eq $((cmd_index + 2)) ]]; then
            COMPREPLY=( $(compgen -W "$(_hitsc_ticket_ids)" -- "${cur}") )
            return 0
          fi
          local opts=""
          case "${subcmd}" in
            ssh) opts="${opts} --print --node" ;;
            reset) opts="${opts} --soft --hard" ;;
            destroy) opts="${opts} --keep-logs" ;;
          esac
          COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
          ;;
        list)
          COMPREPLY=( $(compgen -W "--user --all --closed" -- "${cur}") )
          ;;
      esac
      ;;
  esac
}

_hitsc_sudo_completion() {
  if [[ ${#COMP_WORDS[@]} -ge 2 ]]; then
    case "${COMP_WORDS[1]}" in
      hitsc|*/hitsc)
        _hitsc_completion
        return 0
        ;;
    esac
  fi

  local cur
  cur="${COMP_WORDS[COMP_CWORD]}"
  if [[ ${COMP_CWORD} -eq 1 ]]; then
    COMPREPLY=( $(compgen -c -- "${cur}") )
  else
    COMPREPLY=()
  fi
}

complete -F _hitsc_completion hitsc

if ! complete -p sudo 2>/dev/null | grep -q -- ' -F _sudo\| -F __sudo'; then
  complete -F _hitsc_sudo_completion sudo
fi
`

const zshCompletionScript = `#compdef hitsc

_hitsc_problem_ids() {
  local -a ids
  ids=("${(@f)$($words[1] problem list 2>/dev/null | awk 'NR > 1 { print $1 }')}")
  _describe 'problem id' ids
}

_hitsc_ticket_ids() {
  local -a ids
  ids=("${(@f)$($words[1] ticket list 2>/dev/null | awk 'NR > 1 { print $1 }')}")
  _describe 'ticket id' ids
}

_hitsc_snapshot_ids() {
  local -a ids
  ids=("${(@f)$($words[1] snapshot list $words[4] 2>/dev/null | awk 'NR > 1 { print $1 }')}")
  _describe 'snapshot id' ids
}

_hitsc() {
  local -a global_commands problem_commands problem_validate_options problem_init_options problem_init_templates snapshot_commands ticket_commands completion_shells doctor_options server_options
  global_commands=(
    'doctor:run non-destructive worker health checks'
    'problem:manage problem definitions'
    'server:serve the local operator Web UI'
    'snapshot:prepare and inspect Firecracker snapshots'
    'ticket:manage issued problem environments'
    'completion:generate shell completion'
    'help:show help'
  )
  doctor_options=(
    '--json:print JSON'
    '--strict:treat warnings as exit-code failure'
    '--problem:validate one problem'
  )
  server_options=(
    '--bind:bind address'
  )
  problem_commands=(
    'list:list problems'
    'show:show problem definition'
    'build:build problem rootfs template'
    'validate:validate a problem directory'
    'init:create a problem scaffold'
  )
  problem_validate_options=(
    '--json:print JSON'
    '--strict:treat warnings as exit-code failure'
  )
  problem_init_options=(
    '--template:scaffold template'
    '--title:problem title'
    '--difficulty:problem difficulty'
    '--kernel:kernel path'
    '--base-rootfs:base rootfs path for build.sh'
    '--output:output base directory'
  )
  problem_init_templates=(
    'single-vm'
    'single-node-topology'
    'multi-vm'
  )
  snapshot_commands=(
    'prepare:prepare a Firecracker snapshot for a problem'
    'list:list snapshots for a problem'
    'show:show snapshot metadata'
  )
  ticket_commands=(
    'issue:issue a ticket'
    'list:list tickets'
    'show:show ticket detail'
    'start:start ticket instance'
    'status:show ticket status'
    'ssh:ssh into a ticket instance'
    'score:score a ticket'
    'stop:stop ticket instance'
    'reset:reset ticket instance'
    'destroy:destroy ticket instance'
    'close:close ticket'
  )
  completion_shells=('bash' 'zsh' 'fish')

  _arguments -C \
    '--data-dir[set data directory]:directory:_directories' \
    '--firecracker-bin[set Firecracker binary]:command:_command_names -e' \
    '--worker[set worker name]:worker:' \
    '1:command:->command' \
    '*::arg:->args'

  case $state in
    command)
      _describe 'command' global_commands
      ;;
    args)
      case $words[2] in
        doctor)
          if [[ $words[CURRENT-1] == --problem ]]; then
            _hitsc_problem_ids
          else
            _describe 'doctor option' doctor_options
          fi
          ;;
        server)
          _describe 'server option' server_options
          ;;
        problem)
          if [[ $words[CURRENT-1] == --template ]]; then
            _describe 'problem template' problem_init_templates
          elif [[ $words[CURRENT-1] == --kernel || $words[CURRENT-1] == --base-rootfs ]]; then
            _files
          elif [[ $words[CURRENT-1] == --output ]]; then
            _directories
          elif (( CURRENT == 3 )); then
            _describe 'problem command' problem_commands
          elif [[ $words[3] == show || $words[3] == build ]]; then
            _hitsc_problem_ids
          elif [[ $words[3] == validate && CURRENT == 4 ]]; then
            _alternative 'problem id:problem id:_hitsc_problem_ids' 'directory:problem directory:_directories' 'file:problem.yaml:_files'
          elif [[ $words[3] == validate && CURRENT -gt 4 ]]; then
            _describe 'problem validate option' problem_validate_options
          elif [[ $words[3] == init && CURRENT -gt 4 ]]; then
            _describe 'problem init option' problem_init_options
          fi
          ;;
        snapshot)
          if [[ $words[CURRENT-1] == --profile ]]; then
            local -a profiles
            profiles=('snapshot-fast' 'snapshot-reunique' 'snapshot-strict')
            _describe 'snapshot profile' profiles
          elif [[ $words[CURRENT-1] == --ready-point ]]; then
            local -a ready_points
            ready_points=('ssh_ready' 'reunique_waiting')
            _describe 'ready point' ready_points
          elif (( CURRENT == 3 )); then
            _describe 'snapshot command' snapshot_commands
          elif (( CURRENT == 4 )); then
            _hitsc_problem_ids
          elif (( CURRENT == 5 )) && [[ $words[3] == show ]]; then
            _hitsc_snapshot_ids
          else
            local -a opts
            opts=()
            [[ $words[3] == prepare ]] && opts+=('--id' '--profile' '--ready-point' '--timeout' '--force')
            _describe 'option' opts
          fi
          ;;
        ticket)
          if (( CURRENT == 3 )); then
            _describe 'ticket command' ticket_commands
          elif (( CURRENT == 4 )) && [[ $words[3] == issue ]]; then
            _hitsc_problem_ids
          elif (( CURRENT == 4 )) && [[ $words[3] != list ]]; then
            _hitsc_ticket_ids
          else
            local -a opts
            opts=()
            [[ $words[3] == issue ]] && opts+=('--assign-to' '--purpose')
            [[ $words[3] == list ]] && opts+=('--user' '--all' '--closed')
            [[ $words[3] == ssh ]] && opts+=('--print' '--node')
            [[ $words[3] == reset ]] && opts+=('--soft' '--hard')
            [[ $words[3] == destroy ]] && opts+=('--keep-logs')
            _describe 'option' opts
          fi
          ;;
        completion)
          _describe 'shell' completion_shells
          ;;
      esac
      ;;
  esac
}

_hitsc "$@"
`

const fishCompletionScript = `# fish completion for hitsc

function __hitsc_problem_ids
    command hitsc problem list 2>/dev/null | awk 'NR > 1 { print $1 }'
end

function __hitsc_ticket_ids
    command hitsc ticket list 2>/dev/null | awk 'NR > 1 { print $1 }'
end

function __hitsc_snapshot_ids
    command hitsc snapshot list $argv[1] 2>/dev/null | awk 'NR > 1 { print $1 }'
end

complete -c hitsc -f
complete -c hitsc -l data-dir -r -d 'Set data directory'
complete -c hitsc -l firecracker-bin -r -d 'Set Firecracker binary'
complete -c hitsc -l worker -r -d 'Set worker name'

complete -c hitsc -n '__fish_use_subcommand' -a problem -d 'Manage problem definitions'
complete -c hitsc -n '__fish_use_subcommand' -a server -d 'Serve the local operator Web UI'
complete -c hitsc -n '__fish_use_subcommand' -a snapshot -d 'Prepare and inspect Firecracker snapshots'
complete -c hitsc -n '__fish_use_subcommand' -a ticket -d 'Manage issued problem environments'
complete -c hitsc -n '__fish_use_subcommand' -a doctor -d 'Run non-destructive worker health checks'
complete -c hitsc -n '__fish_use_subcommand' -a completion -d 'Generate shell completion'
complete -c hitsc -n '__fish_use_subcommand' -a help -d 'Show help'

complete -c hitsc -n '__fish_seen_subcommand_from doctor' -l json -d 'Print JSON'
complete -c hitsc -n '__fish_seen_subcommand_from doctor' -l strict -d 'Treat warnings as exit-code failure'
complete -c hitsc -n '__fish_seen_subcommand_from doctor' -l problem -r -a '(__hitsc_problem_ids)' -d 'Validate one problem'

complete -c hitsc -n '__fish_seen_subcommand_from server' -l bind -r -d 'Bind address'

complete -c hitsc -n '__fish_seen_subcommand_from completion' -a 'bash zsh fish'

complete -c hitsc -n '__fish_seen_subcommand_from problem; and not __fish_seen_subcommand_from list show build validate init' -a list -d 'List problems'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and not __fish_seen_subcommand_from list show build validate init' -a show -d 'Show problem definition'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and not __fish_seen_subcommand_from list show build validate init' -a build -d 'Build problem rootfs template'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and not __fish_seen_subcommand_from list show build validate init' -a validate -d 'Validate a problem directory'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and not __fish_seen_subcommand_from list show build validate init' -a init -d 'Create a problem scaffold'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from show build validate' -a '(__hitsc_problem_ids)'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from validate' -l json -d 'Print JSON'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from validate' -l strict -d 'Treat warnings as exit-code failure'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from init' -l template -r -a 'single-vm single-node-topology multi-vm' -d 'Scaffold template'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from init' -l title -r -d 'Problem title'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from init' -l difficulty -r -d 'Problem difficulty'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from init' -l kernel -r -d 'Kernel path'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from init' -l base-rootfs -r -d 'Base rootfs path for build.sh'
complete -c hitsc -n '__fish_seen_subcommand_from problem; and __fish_seen_subcommand_from init' -l output -r -d 'Output base directory'

complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and not __fish_seen_subcommand_from prepare list show' -a prepare -d 'Prepare a Firecracker snapshot'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and not __fish_seen_subcommand_from prepare list show' -a list -d 'List snapshots'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and not __fish_seen_subcommand_from prepare list show' -a show -d 'Show snapshot metadata'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and __fish_seen_subcommand_from prepare list show' -a '(__hitsc_problem_ids)'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and __fish_seen_subcommand_from prepare' -l id -r -d 'Snapshot ID'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and __fish_seen_subcommand_from prepare' -l profile -r -a 'snapshot-fast snapshot-reunique snapshot-strict' -d 'Snapshot profile'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and __fish_seen_subcommand_from prepare' -l ready-point -r -a 'ssh_ready reunique_waiting' -d 'Ready point'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and __fish_seen_subcommand_from prepare' -l timeout -r -d 'Ready timeout seconds'
complete -c hitsc -n '__fish_seen_subcommand_from snapshot; and __fish_seen_subcommand_from prepare' -l force -d 'Replace existing snapshot'

complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a issue -d 'Issue a ticket'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a list -d 'List tickets'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a show -d 'Show ticket detail'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a start -d 'Start a ticket instance'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a status -d 'Show ticket status'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a ssh -d 'SSH into a ticket instance'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a score -d 'Score a ticket'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a stop -d 'Stop a ticket instance'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a reset -d 'Reset a ticket instance'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a destroy -d 'Destroy a ticket instance'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and not __fish_seen_subcommand_from issue list show start status ssh score stop reset destroy close' -a close -d 'Close a ticket'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and __fish_seen_subcommand_from issue' -a '(__hitsc_problem_ids)'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and __fish_seen_subcommand_from show start status ssh score stop reset destroy close' -a '(__hitsc_ticket_ids)'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and __fish_seen_subcommand_from issue' -l assign-to -r -d 'Assigned user ID'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and __fish_seen_subcommand_from issue' -l purpose -r -d 'Purpose or memo'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and __fish_seen_subcommand_from list' -l user -r -d 'Filter by user ID'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and __fish_seen_subcommand_from list' -l all -d 'Show all tickets'
complete -c hitsc -n '__fish_seen_subcommand_from ticket; and __fish_seen_subcommand_from list' -l closed -d 'Show closed tickets'
complete -c hitsc -n '__fish_seen_subcommand_from ssh' -l print -d 'Print SSH command only'
complete -c hitsc -n '__fish_seen_subcommand_from ssh' -l node -r -d 'Topology node name'
complete -c hitsc -n '__fish_seen_subcommand_from reset' -l soft -d 'Soft reset'
complete -c hitsc -n '__fish_seen_subcommand_from reset' -l hard -d 'Hard reset'
complete -c hitsc -n '__fish_seen_subcommand_from destroy' -l keep-logs -d 'Keep stdout/stderr logs'
`
