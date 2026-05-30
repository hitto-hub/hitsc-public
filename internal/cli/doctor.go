package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/doctor"
)

func runDoctor(args []string, cfg config.Config, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOutput := fs.Bool("json", false, "print machine-readable JSON")
	strict := fs.Bool("strict", false, "return failure when any WARN check exists")
	problemID := fs.String("problem", "", "validate one problem definition")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unexpected args: %s\n", strings.Join(fs.Args(), " "))
		fmt.Fprintln(stderr, "usage: hitsc doctor [--json] [--strict] [--problem <problem-id>]")
		return 2
	}

	result := doctor.Run(context.Background(), cfg, doctor.Options{
		ProblemID: *problemID,
		Strict:    *strict,
	})
	if *jsonOutput {
		if code := printJSON(stdout, result); code != 0 {
			return code
		}
	} else {
		printDoctorText(stdout, result)
	}
	return result.ExitCode(*strict)
}

func printDoctorText(w io.Writer, result doctor.Result) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "STATUS\tGROUP\tID\tSUBJECT\tMESSAGE")
	for _, check := range result.Checks {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", check.Status, check.Group, check.ID, check.Subject, check.Message)
		if check.Detail != "" {
			for _, line := range strings.Split(check.Detail, "\n") {
				if line == "" {
					continue
				}
				fmt.Fprintf(tw, "\t\t\t\t%s\n", line)
			}
		}
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "summary: OK=%d WARN=%d FAIL=%d SKIP=%d TOTAL=%d\n",
		result.Summary.OK,
		result.Summary.Warn,
		result.Summary.Fail,
		result.Summary.Skip,
		result.Summary.Total,
	)
}
