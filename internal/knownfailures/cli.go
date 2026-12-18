package knownfailures

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// Exit codes of the known-failures command.
const (
	ExitOK       = 0
	ExitFindings = 1
	ExitError    = 2
)

const usage = `Usage:
  known-failures check  --file <path> [--full] < results.jsonl
  known-failures update --file <path> [--full] < results.jsonl
  known-failures update --file <path> --add-only < results.jsonl

Reads the output of 'go test -json' on stdin.

  check   reports tests whose result does not match the file. Exits 0 if there
          are no findings, 1 if there are, 2 on a usage error or refused input.
  update  rewrites the file to match the results: adds tests that failed and
          removes tests that passed. Lines with 'skip = true' are never touched.

  --full      the whole suite ran: entries whose test did not run are stale.
  --add-only  update only adds tests that failed, and never removes a line.

update and check --full refuse output from a partial run: fast mode
(COMPLEMENT_SKIP_KNOWN_FAILURES=1), or a run filtered with -run or -skip.
update --add-only accepts it. After creating the file, run fast mode and
give its output to update --add-only, until fast mode passes: it adds the
parent tests which fail for a reason of their own.

See KNOWN-FAILURES.md.
`

// Main runs the known-failures command and returns its exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "check" && args[0] != "update") {
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
			fmt.Fprint(stdout, usage)
			return ExitOK
		}
		fmt.Fprint(stderr, usage)
		return ExitError
	}
	cmd := args[0]
	fs := flag.NewFlagSet("known-failures "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	path := fs.String("file", "", "path to the known-failures file")
	full := fs.Bool("full", false, "the whole suite ran")
	addOnly := fs.Bool("add-only", false, "update only adds tests that failed")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitError
	}
	if *path == "" || fs.NArg() > 0 {
		fmt.Fprintf(stderr, "known-failures %s: --file is required and no positional arguments are accepted\n\n", cmd)
		fmt.Fprint(stderr, usage)
		return ExitError
	}
	if *addOnly && (cmd != "update" || *full) {
		fmt.Fprintf(stderr, "known-failures %s: --add-only is only accepted by update, and not with --full\n\n", cmd)
		fmt.Fprint(stderr, usage)
		return ExitError
	}

	fail := func(err error) int {
		fmt.Fprintf(stderr, "known-failures %s: %s\n", cmd, err)
		return ExitError
	}

	res, err := ParseResults(stdin)
	if err != nil {
		return fail(err)
	}

	switch cmd {
	case "check":
		f, err := Read(*path)
		if err != nil {
			return fail(err)
		}
		findings, err := Check(f, res, *full)
		if err != nil {
			return fail(err)
		}
		WriteReport(stdout, findings)
		if len(findings) > 0 {
			return ExitFindings
		}
		return ExitOK
	default: // update
		f, err := ReadOrEmpty(*path)
		if err != nil {
			return fail(err)
		}
		var updated File
		var changes []Finding
		if *addOnly {
			updated, changes, err = AddFailures(f, res)
		} else {
			updated, changes, err = Update(f, res, *full)
		}
		if err != nil {
			return fail(err)
		}
		if err := Write(*path, updated); err != nil {
			return fail(err)
		}
		WriteUpdateReport(stdout, changes)
		fmt.Fprintf(stdout, "Wrote %s\n", *path)
		return ExitOK
	}
}
