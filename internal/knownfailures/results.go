package knownfailures

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Status is the final status of one test in a `go test -json` stream.
type Status string

const (
	// StatusUnfinished means the test started and never passed, failed or skipped: it hung, or the
	// test binary died.
	StatusUnfinished Status = ""
	StatusPass       Status = "pass"
	StatusFail       Status = "fail"
	StatusSkip       Status = "skip"
)

// PackageResults holds the results of one package.
type PackageResults struct {
	// Tests maps test name to its last status.
	Tests map[string]Status
	// Failed is true if the package as a whole failed.
	Failed bool
	// Completed is true if m.Run finished and printed its package-level PASS or FAIL line. It is
	// false if the package failed to build, the test binary died from a panic or a -timeout, or
	// it exited from TestMain before running the tests.
	Completed bool
}

// Results holds the results of a `go test -json` stream.
type Results struct {
	Packages map[string]*PackageResults
	// Partial maps each package which printed PartialRunMarker to the reason it gave.
	Partial map[string]string
}

type testEvent struct {
	Action  string
	Package string
	Test    string
	Output  string
}

// ParseResults reads a `go test -json` stream. Lines which are not JSON objects are ignored, so
// that stray output (e.g. from `2>&1`) does not break parsing, but a stream with no events at all
// is an error.
func ParseResults(r io.Reader) (*Results, error) {
	res := &Results{Packages: map[string]*PackageResults{}, Partial: map[string]string{}}
	pkg := func(name string) *PackageResults {
		p := res.Packages[name]
		if p == nil {
			p = &PackageResults{Tests: map[string]Status{}}
			res.Packages[name] = p
		}
		return p
	}
	events := 0
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("line %d: not a go test -json event: %w", lineNum, err)
		}
		events++
		switch ev.Action {
		case "run":
			if ev.Test != "" {
				pkg(ev.Package).Tests[ev.Test] = StatusUnfinished
			}
		case "pass", "fail", "skip":
			p := pkg(ev.Package)
			if ev.Test != "" {
				p.Tests[ev.Test] = Status(ev.Action)
			} else if ev.Action == "fail" {
				p.Failed = true
			}
		case "output":
			line := strings.TrimRight(ev.Output, "\r\n")
			if ev.Test != "" {
				break
			}
			if line == "PASS" || line == "FAIL" {
				// m.Run prints this once every test has finished. A binary which panics or
				// times out never does.
				pkg(ev.Package).Completed = true
			} else if reason, ok := strings.CutPrefix(line, PartialRunMarker); ok {
				res.Partial[ev.Package] = strings.TrimSpace(reason)
			}
		case "start":
			pkg(ev.Package)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading go test -json output: %w", err)
	}
	if events == 0 {
		return nil, fmt.Errorf("no go test -json events found in the input: was `go test` run with -json?")
	}
	return res, nil
}

// judgedFailures returns, sorted, the failed tests that count as failures: failed leaves, and
// failed parents with no failed test beneath them.
func (p *PackageResults) judgedFailures() []string {
	var failed []string
	for _, name := range sortedKeys(p.Tests) {
		if p.Tests[name] == StatusFail {
			failed = append(failed, name)
		}
	}
	var judged []string
	for _, name := range failed {
		hasFailedChild := false
		for _, other := range failed {
			if strings.HasPrefix(other, name+"/") {
				hasFailedChild = true
				break
			}
		}
		if !hasFailedChild {
			judged = append(judged, name)
		}
	}
	return judged
}

func (p *PackageResults) anyTestFailed() bool {
	for _, s := range p.Tests {
		if s == StatusFail {
			return true
		}
	}
	return false
}

func (p *PackageResults) unfinished() []string {
	var names []string
	for _, name := range sortedKeys(p.Tests) {
		if p.Tests[name] == StatusUnfinished {
			names = append(names, name)
		}
	}
	return names
}
