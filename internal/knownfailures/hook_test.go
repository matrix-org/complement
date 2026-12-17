package knownfailures

import (
	"bufio"
	"bytes"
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
	ran := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		if name, ok := strings.CutPrefix(scanner.Text(), "=== RUN   "); ok {
			ran[name] = true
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
		if !strings.Contains(out, "known-failures: skipping "+name+": testing "+name) {
			t.Errorf("skipping %q: skip line not printed", name)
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
	goTestJSON := func(env string, args ...string) *Results {
		t.Helper()
		cmd := exec.Command("go", append([]string{"test", "-json", "-count=1"}, append(args, "./testdata/skipfixture")...)...)
		cmd.Env = append(os.Environ(), "KNOWN_FAILURES_FIXTURE_FILE="+path, env)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go test -json: %s\n%s", err, out)
		}
		res, err := ParseResults(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	res := goTestJSON("KNOWN_FAILURES_FIXTURE_FAST=1")
	want := map[string]Status{"TestOtherPrefix": StatusPass}
	if p := res.Packages[fixturePkg]; p == nil || !reflect.DeepEqual(p.Tests, want) {
		t.Errorf("fast mode: got %+v, want only TestOtherPrefix to run", p)
	}
	if got := res.Partial[fixturePkg]; got != "fast mode" {
		t.Errorf("fast-mode marker not recognised: %v", res.Partial)
	}

	res = goTestJSON("", "-run", "TestOther")
	if got := res.Partial[fixturePkg]; got != `-run="TestOther"` {
		t.Errorf("filtered-run marker not recognised: %v", res.Partial)
	}
}
