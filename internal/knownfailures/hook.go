package knownfailures

import (
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
)

// PartialRunMarker starts a line printed by TestMain when not every test runs: in fast mode
// (COMPLEMENT_SKIP_KNOWN_FAILURES=1), or when the user filtered the run with -run or -skip. The
// rest of the line says why. In `go test -json` output it arrives as a package-level `output`
// event, which is how the command knows to refuse the results for `update` and `check --full`.
const PartialRunMarker = "known-failures: partial run:"

// testPackage returns the import path of the running test binary's package. It matches the
// `Package` field of `go test -json`, also for external test packages (`package foo_test`).
func testPackage() (string, error) {
	bi, ok := debug.ReadBuildInfo()
	if !ok || !strings.HasSuffix(bi.Path, ".test") {
		return "", fmt.Errorf("known-failures: cannot find the test package: not running in a test binary")
	}
	return strings.TrimSuffix(bi.Path, ".test"), nil
}

// ExactPattern returns a `-test.skip` pattern which matches exactly the named tests and their
// subtests, and nothing else. names must be sorted.
//
// Why sorted: Go tries the alternatives of a -skip pattern in order and stops at the first that
// matches at all, even partially, and a partial match means "do not skip". For the pattern
// "^A$/^B$|^A$", test A partially matches the first alternative, so A itself runs (only its
// subtests are skipped), though the second alternative would skip it. Each alternative here is
// anchored and quoted, so it matches a test fully only if its name is the test's name or a parent
// of it, and partially only if it is a subtest of it. A parent sorts before its subtests, so the
// first alternative to match is always a full match when there is one.
func ExactPattern(names []string) string {
	alts := make([]string, 0, len(names))
	for _, name := range names {
		parts := strings.Split(name, "/")
		for i, p := range parts {
			parts[i] = "^" + regexp.QuoteMeta(p) + "$"
		}
		alts = append(alts, strings.Join(parts, "/"))
	}
	return strings.Join(alts, "|")
}

// SelectSkips returns the names of the entries to skip, sorted: those with `skip = true`, or
// every entry in fast mode.
func SelectSkips(entries map[string]Entry, fast bool) []string {
	var names []string
	for _, name := range sortedKeys(entries) {
		if fast || entries[name].Skip {
			names = append(names, name)
		}
	}
	return names
}

// ApplySkips reads the known-failures file at path and arranges for the tests it says to skip in
// the running test package not to run, by setting the `-test.skip` flag. It must be called from
// TestMain before m.Run(). It prints PartialRunMarker in fast mode or if the user gave -run or
// -skip, and reports each test it skips, because Go prints nothing for tests it filters out: see
// reportSkips.
//
// Any `-skip` pattern the user gave is kept, ahead of the file's pattern, but the ordering
// guarantee of ExactPattern does not extend to it: if the user's pattern partially matches a test
// the file skips, e.g. `-skip TestFoo/a` with a `skip = true` entry for TestFoo, Go stops at the
// user's alternative, so TestFoo itself runs and only its subtests are skipped.
func ApplySkips(path string, fast bool, out io.Writer) error {
	pkg, err := testPackage()
	if err != nil {
		return err
	}
	f, lines, err := readWithLines(path)
	if err != nil {
		return err
	}
	if !flag.Parsed() {
		flag.Parse()
	}
	runFlag, skipFlag, verboseFlag := flag.Lookup("test.run"), flag.Lookup("test.skip"), flag.Lookup("test.v")
	if runFlag == nil || skipFlag == nil || verboseFlag == nil {
		return fmt.Errorf("known-failures: the -test.run, -test.skip and -test.v flags are not registered; ApplySkips must be called from TestMain")
	}
	userSkip := skipFlag.Value.String()
	var partial []string
	if fast {
		partial = append(partial, "fast mode")
	}
	if run := runFlag.Value.String(); run != "" {
		partial = append(partial, "-run="+strconv.Quote(run))
	}
	if userSkip != "" {
		partial = append(partial, "-skip="+strconv.Quote(userSkip))
	}
	if len(partial) > 0 {
		fmt.Fprintln(out, PartialRunMarker+" "+strings.Join(partial, " "))
	}
	entries := f[pkg]
	names := SelectSkips(entries, fast)
	if fast {
		baseline := 0
		for _, name := range names {
			if !entries[name].Skip {
				baseline++
			}
		}
		fmt.Fprintf(out, "known-failures: fast mode: skipping %d known failure(s) in %s\n", baseline, pkg)
	}
	if len(names) == 0 {
		return nil
	}
	reportSkips(out, verboseFlag.Value.String(), filepath.Base(path), names, entries, lines[pkg])

	pattern := ExactPattern(names)
	if userSkip != "" {
		pattern = userSkip + "|" + pattern
	}
	if err := flag.Set("test.skip", pattern); err != nil {
		return fmt.Errorf("known-failures: setting -test.skip: %w", err)
	}
	return nil
}

// reportSkips reports the tests named in names, which the file skips. verbose is the value of the
// -test.v flag: "false", "true", or "test2json" under `go test -json`.
//
// In verbose mode it prints, for each test, the lines Go prints for a test which calls t.Skip,
// with the file and line of its entry in place of the source position:
//
//	=== RUN   TestFoo
//	    known-failures.toml:12: known failure: <reason>
//	--- SKIP: TestFoo (0.00s)
//
// Under `go test -json` each framing line starts with the ^V marker that test2json looks for, so
// the test is reported as skipped with its reason, like a test which calls t.Skip, and tools
// such as gotestsum show it so. The block then ends with an empty "=== NAME" line, which tells
// test2json that later output belongs to the package again, not to the last skipped test.
//
// Outside verbose mode Go does not report skipped tests, so it prints only a line for each
// `skip = true` entry, which never runs at all.
func reportSkips(out io.Writer, verbose, file string, names []string, entries map[string]Entry, lines map[string]int) {
	if verbose != "true" && verbose != "test2json" {
		for _, name := range names {
			if e := entries[name]; e.Skip {
				fmt.Fprintf(out, "known-failures: skipping %s: %s\n", name, e.Reason)
			}
		}
		return
	}
	marker := ""
	if verbose == "test2json" {
		marker = "\x16" // ^V, as in testing's chattyPrinter
	}
	for _, name := range names {
		where := file
		if line := lines[name]; line > 0 {
			where += ":" + strconv.Itoa(line)
		}
		msg := "known failure"
		if reason := entries[name].Reason; reason != "" {
			msg += ": " + reason
		}
		fmt.Fprintf(out, "%s=== RUN   %s\n", marker, name)
		fmt.Fprintf(out, "    %s: %s\n", where, msg)
		fmt.Fprintf(out, "%s--- SKIP: %s (0.00s)\n", marker, name)
	}
	if marker != "" {
		fmt.Fprintf(out, "%s=== NAME  \n", marker)
	}
}
