package sshcmd

import (
	"fmt"
	"strings"
)

var defaultOptions = []string{
	"-o", "StrictHostKeyChecking=no",
	"-o", "UserKnownHostsFile=/dev/null",
	"-o", "GlobalKnownHostsFile=/dev/null",
	"-o", "LogLevel=ERROR",
}

func Args(user, host string, port int) []string {
	args := append([]string{}, defaultOptions...)
	if port > 0 && port != 22 {
		args = append(args, "-p", fmt.Sprintf("%d", port))
	}
	args = append(args, fmt.Sprintf("%s@%s", user, host))
	return args
}

func CommandText(namespace, user, host string, port int) string {
	args := append([]string{"ssh"}, Args(user, host, port)...)
	if namespace != "" {
		args = append([]string{"ip", "netns", "exec", namespace}, args...)
	}
	return strings.Join(args, " ")
}
