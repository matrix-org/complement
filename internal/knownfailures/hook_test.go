package knownfailures

import (
	"bufio"
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fixturePkg = "github.com/matrix-org/complement/internal/knownfailures/testdata/skipfixture"

// runFixture runs the compiled testdata/skipfixture binary with the given known-failures file
// (nil for none) and extra arguments. It returns the tests which ran and the output.
func runFixture(t *testing.T, bin string, f File, args ...string) (map[string]bool, string) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"-test.v"}, args...)...)
	cmd.Env = os.Environ()
	if f != nil {
		path := filepath.Join(t.TempDir(), "known-failures.toml")
		if err := Write(path, f); err != nil {
			t.Fatal(err)
		}
		cmd.Env = append(cmd.Env, "KNOWN_FAILURES_FIXTURE_FILE="+path)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("running fixture: %s\n%s", err, out)
	}
	// A test ran if it has a PASS or FAIL result line: tests the file skips have "=== RUN" lines
	// too, printed by reportSkips. Go names contain no spaces, so the last " (" starts the time.
	ran := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimLeft(scanner.Text(), " ")
		for _, prefix := range []string{"--- PASS: ", "--- FAIL: "} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				if i := strings.LastIndex(rest, " ("); i >= 0 {
					ran[rest[:i]] = true
				}
			}
		}
	}
	return ran, string(out)
}

func without(all map[string]bool, remove ...string) map[string]bool {
	out := maps.Clone(all)
	for _, r := range remove {
		delete(out, r)
	}
	return out
}

// TestSkipPatternEndToEnd pins the Go behaviour the feature depends on: setting -test.skip from
// TestMain, with the exact pattern, skips exactly the named test and its subtests, for hostile
// subtest names.
func TestSkipPatternEndToEnd(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "skipfixture.test")
	if out, err := exec.Command("go", "test", "-c", "-o", bin, "./testdata/skipfixture").CombinedOutput(); err != nil {
		t.Fatalf("building fixture: %s\n%s", err, out)
	}
	assertRan := func(what string, f File, want map[string]bool, args ...string) string {
		t.Helper()
		got, out := runFixture(t, bin, f, args...)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: ran\n%v\nwant\n%v", what, got, want)
		}
		return out
	}
	skipFile := func(names ...string) File {
		entries := map[string]Entry{}
		for _, n := range names {
			entries[n] = Entry{Skip: true, Reason: "testing " + n}
		}
		return File{fixturePkg: entries}
	}

	baseline, _ := runFixture(t, bin, nil)
	var names []string // TestFixture's subtests, as Go names them
	for name := range baseline {
		if strings.HasPrefix(name, "TestFixture/") && !strings.HasSuffix(name, "/child") {
			names = append(names, name)
		}
	}
	if len(names) != 15 || !baseline["TestOther"] {
		t.Fatalf("unexpected baseline run: %v", baseline)
	}
	// Default mode does not skip baseline entries.
	assertRan("baseline entry", File{fixturePkg: {"TestFixture": {}}}, baseline)

	for _, name := range names {
		out := assertRan("skipping "+name, skipFile(name), without(baseline, name, name+"/child"))
		// The file has one entry, on line 2, after the package table's header.
		want := "=== RUN   " + name + "\n    known-failures.toml:2: known failure: testing " + name + "\n--- SKIP: " + name + " (0.00s)\n"
		if !strings.Contains(out, want) {
			t.Errorf("skipping %q: skip not reported; want\n%s\ngot\n%s", name, want, out)
		}
	}
	// A parent covers all its subtests.
	var parentRemoved []string
	for name := range baseline {
		if strings.HasPrefix(name, "TestFixture") {
			parentRemoved = append(parentRemoved, name)
		}
	}
	assertRan("skipping a parent", skipFile("TestFixture"), without(baseline, parentRemoved...))
	// Several at once: no prefix matching on top-level tests, a child alone, and a parent with its
	// own child, which only works if the parent's alternative comes first (see ExactPattern).
	assertRan("skipping several", skipFile("TestOther", "TestFixture/a|b", "TestFixture/a/child", "TestFixture/aa", "TestFixture/aa/child"),
		without(baseline, "TestOther", "TestFixture/a|b", "TestFixture/a|b/child", "TestFixture/a/child", "TestFixture/aa", "TestFixture/aa/child"))
	// A user-supplied -skip still applies alongside.
	assertRan("with a user -skip", skipFile("TestFixture/a"),
		without(baseline, "TestFixture/a", "TestFixture/a/child", "TestFixture/aa", "TestFixture/aa/child", "TestOtherPrefix"),
		"-test.skip=TestFixture/^aa$|TestOtherPrefix")
}

// TestFixtureUnderGoTestJSON checks, through `go test -json`, that the hook finds the package of an
// external test package, that fast mode skips every entry, and that the partial-run marker arrives
// as a package-level output event that ParseResults recognises.
func TestFixtureUnderGoTestJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known-failures.toml")
	if err := Write(path, File{fixturePkg: {
		"TestOther":   {Skip: true, Reason: "r"},
		"TestFixture": {},
	}}); err != nil {
		t.Fatal(err)
	}
	var out []byte
	goTestJSON := func(env string, args ...string) *Results {
		t.Helper()
		cmd := exec.Command("go", append([]string{"test", "-json", "-count=1"}, append(args, "./testdata/skipfixture")...)...)
		cmd.Env = append(os.Environ(), "KNOWN_FAILURES_FIXTURE_FILE="+path, env)
		var err error
		out, err = cmd.Output()
		if err != nil {
			t.Fatalf("go test -json: %s\n%s", err, out)
		}
		res, err := ParseResults(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// outputOf returns the test whose output event contains text, or "" for package-level output.
	outputOf := func(text string) (string, bool) {
		t.Helper()
		for _, line := range bytes.Split(out, []byte("\n")) {
			var ev testEvent
			if json.Unmarshal(line, &ev) == nil && ev.Action == "output" && strings.Contains(ev.Output, text) {
				return ev.Test, true
			}
		}
		return "", false
	}

	res := goTestJSON("KNOWN_FAILURES_FIXTURE_FAST=1")
	want := map[string]Status{"TestOtherPrefix": StatusPass, "TestOther": StatusSkip, "TestFixture": StatusSkip}
	if p := res.Packages[fixturePkg]; p == nil || !reflect.DeepEqual(p.Tests, want) {
		t.Errorf("fast mode: got %+v, want only TestOtherPrefix to run, and the entries reported as skipped", p)
	}
	if got := res.Partial[fixturePkg]; got != "fast mode" {
		t.Errorf("fast-mode marker not recognised: %v", res.Partial)
	}
	// Each reason is output of its skipped test, as with t.Skip. Write puts TestFixture on line 2
	// and TestOther on line 3.
	for text, wantTest := range map[string]string{
		"known-failures.toml:2: known failure\n":    "TestFixture",
		"known-failures.toml:3: known failure: r\n": "TestOther",
		"fixture: after ApplySkips":                 "",
	} {
		if got, ok := outputOf(text); !ok || got != wantTest {
			t.Errorf("output %q: found=%v, attributed to %q, want %q", text, ok, got, wantTest)
		}
	}

	res = goTestJSON("", "-run", "TestOther")
	if got := res.Partial[fixturePkg]; got != `-run="TestOther"` {
		t.Errorf("filtered-run marker not recognised: %v", res.Partial)
	}
}

func TestEntryLines(t *testing.T) {
	data := `# A comment.
["github.com/matrix-org/complement/tests"]
"TestA" = {}

'TestB/sub' = { reason = "literal key" }
TestC = { skip = true, reason = "bare key" }
"TestD/a\\b \"quoted\"" = { reason = "escapes" }

["github.com/matrix-org/complement/tests/csapi"]
"TestA" = { reason = "same name, other package" }
`
	f, err := Parse([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	got := EntryLines([]byte(data))
	want := map[string]map[string]int{
		"github.com/matrix-org/complement/tests": {
			"TestA": 3, "TestB/sub": 5, "TestC": 6, `TestD/a\b "quoted"`: 7,
		},
		"github.com/matrix-org/complement/tests/csapi": {"TestA": 10},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EntryLines:\ngot  %v\nwant %v", got, want)
	}
	// Every entry Parse finds has a line.
	for pkg, entries := range f {
		for name := range entries {
			if got[pkg][name] == 0 {
				t.Errorf("no line for %s %s", pkg, name)
			}
		}
	}
}

func TestReportSkips(t *testing.T) {
	entries := map[string]Entry{
		"TestA":     {},
		"TestB/sub": {Skip: true, Reason: "flaky"},
		"TestC":     {Reason: "not implemented"},
	}
	names := []string{"TestA", "TestB/sub", "TestC"}
	lines := map[string]int{"TestA": 2, "TestB/sub": 3} // TestC has no known line
	for _, tc := range []struct {
		verbose, want string
	}{
		{"false", "known-failures: skipping TestB/sub: flaky\n"},
		{"true", "" +
			"=== RUN   TestA\n    kf.toml:2: known failure\n--- SKIP: TestA (0.00s)\n" +
			"=== RUN   TestB/sub\n    kf.toml:3: known failure: flaky\n--- SKIP: TestB/sub (0.00s)\n" +
			"=== RUN   TestC\n    kf.toml: known failure: not implemented\n--- SKIP: TestC (0.00s)\n"},
		{"test2json", "" +
			"\x16=== RUN   TestA\n    kf.toml:2: known failure\n\x16--- SKIP: TestA (0.00s)\n" +
			"\x16=== RUN   TestB/sub\n    kf.toml:3: known failure: flaky\n\x16--- SKIP: TestB/sub (0.00s)\n" +
			"\x16=== RUN   TestC\n    kf.toml: known failure: not implemented\n\x16--- SKIP: TestC (0.00s)\n" +
			"\x16=== NAME  \n"},
	} {
		var buf bytes.Buffer
		reportSkips(&buf, tc.verbose, "kf.toml", names, entries, lines)
		if got := buf.String(); got != tc.want {
			t.Errorf("-test.v=%s:\ngot\n%q\nwant\n%q", tc.verbose, got, tc.want)
		}
	}
}
