package knownfailures

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestUpdateDefaultRun(t *testing.T) {
	res := loadResults(t, "default-run.jsonl")
	orig := p1File()

	got, _, err := Update(orig, res, false)
	if err != nil {
		t.Fatal(err)
	}
	want := File{
		p1: {
			// Kept: failed, reason kept.
			"TestKnown":       {},
			"TestKnownParent": {Reason: "covers its subtests"},
			// Kept without --full: did not run, or skipped itself.
			"TestGone":     {Reason: "renamed upstream"},
			"TestSkipSelf": {},
			// Skip entries untouched, even one whose test would pass.
			"TestSkipped": {Skip: true, Reason: "hangs"},
			"TestPass":    {Skip: true, Reason: "skip entries are never judged"},
			// Added: judged failures no entry covers.
			"TestLeafFail":   {},
			"TestNested/a/b": {},
			"TestParent/bad": {},
			"TestParentOwn":  {},
			// Removed: TestKnownNowPasses passed.
		},
		"example.com/removed": {"TestX": {}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Update:\n got %v\nwant %v", got, want)
	}
	if !reflect.DeepEqual(orig, p1File()) {
		t.Fatalf("Update modified its input")
	}
	// With --full, entries whose test did not run are removed too, including a whole package.
	got, changes, err := Update(orig, res, true)
	if err != nil {
		t.Fatal(err)
	}
	delete(want[p1], "TestGone")
	delete(want[p1], "TestSkipSelf")
	delete(want, "example.com/removed")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Update --full:\n got %v\nwant %v", got, want)
	}
	// Grouped as Check reports them: passes first, then stale entries.
	assertFindings(t, changes[4:],
		"Unexpected pass|example.com/p1|TestKnownNowPasses",
		"Stale entry|example.com/p1|TestGone",
		"Stale entry|example.com/p1|TestSkipSelf",
		"Stale entry|example.com/removed|TestX",
	)

	// The result is now clean.
	findings, err := Check(got, res, true)
	if err != nil {
		t.Fatal(err)
	}
	assertFindings(t, findings)

	// Updating again changes nothing.
	again, changes, err := Update(got, res, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) > 0 || !reflect.DeepEqual(again, got) {
		t.Fatalf("second update changed something: %+v", changes)
	}
}

func TestUpdateFromEmpty(t *testing.T) {
	res := loadResults(t, "default-run.jsonl")
	got, _, err := Update(File{}, res, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `["example.com/p1"]
"TestKnown" = {}
"TestKnownParent/sub" = {}
"TestLeafFail" = {}
"TestNested/a/b" = {}
"TestParent/bad" = {}
"TestParentOwn" = {}
`
	if s := string(got.Format()); s != want {
		t.Fatalf("got:\n%s\nwant:\n%s", s, want)
	}
}

func TestUpdateSkipLinesUntouched(t *testing.T) {
	res := loadResults(t, "default-run.jsonl")
	skipLines := []string{
		`"TestLeafFail" = { skip = true, reason = "a skip entry is never replaced by a baseline one" }`,
		`"TestPass" = { skip = true, reason = "passes, but skip entries are never removed" }`,
		`"TestVanished" = { skip = true, reason = "did not run, but never stale" }`,
	}
	input := "[\"example.com/p1\"]\n" + strings.Join(skipLines, "\n") + "\n"
	f, err := Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	got, changes, err := Update(f, res, true)
	if err != nil {
		t.Fatal(err)
	}
	out := string(got.Format())
	for _, line := range skipLines {
		if !strings.Contains(out, "\n"+line+"\n") {
			t.Errorf("skip line not kept byte-for-byte: %s\nfile:\n%s", line, out)
		}
	}
	// TestLeafFail is covered by its skip entry.
	assertFindings(t, changes,
		"Unexpected failure|example.com/p1|TestKnown",
		"Unexpected failure|example.com/p1|TestKnownParent/sub",
		"Unexpected failure|example.com/p1|TestNested/a/b",
		"Unexpected failure|example.com/p1|TestParent/bad",
		"Unexpected failure|example.com/p1|TestParentOwn",
	)
}

func TestUpdateRefuses(t *testing.T) {
	for _, fixture := range []string{"fast-mode.jsonl", "build-fail.jsonl", "timeout.jsonl", "package-fail.jsonl", "panic.jsonl"} {
		for _, full := range []bool{false, true} {
			res := loadResults(t, fixture)
			_, _, err := Update(File{}, res, full)
			if !errors.Is(err, ErrRefused) {
				t.Errorf("%s full=%v: want ErrRefused, got %v", fixture, full, err)
			}
		}
	}
	// The refusal lists the unfinished tests.
	_, _, err := Update(File{}, loadResults(t, "timeout.jsonl"), true)
	if err == nil || !strings.Contains(err.Error(), "TestHang/sub") {
		t.Errorf("refusal does not name the unfinished test: %v", err)
	}
}

// A parent test which fails for a reason of its own, after its subtests failed, is not recorded
// by Update. In fast mode its subtests are skipped and it fails alone, and AddFailures records
// it. Each level of nesting takes one more fast run.
func TestAddFailuresParentOwnFailure(t *testing.T) {
	const pkg = "example.com/own"
	defaultRun := loadResults(t, "parent-own-default.jsonl")
	f, _, err := Update(File{}, defaultRun, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := (File{pkg: {"TestOwn/a": {}, "TestOwn/b": {}, "TestNest/P/x": {}}}); !reflect.DeepEqual(f, want) {
		t.Fatalf("Update:\n got %v\nwant %v", f, want)
	}
	// An entry with a reason, and an entry for a test which passes in fast mode: AddFailures
	// neither edits nor removes either of them.
	f[pkg]["TestOwn/a"] = Entry{Reason: "kept"}
	f[pkg]["TestOther"] = Entry{}

	steps := []struct {
		fixture string
		added   []string
	}{
		{"parent-own-fast-1.jsonl", []string{
			"Unexpected failure|example.com/own|TestNest/P",
			"Unexpected failure|example.com/own|TestOwn",
		}},
		{"parent-own-fast-2.jsonl", []string{"Unexpected failure|example.com/own|TestNest"}},
		{"parent-own-fast-3.jsonl", nil},
	}
	for _, step := range steps {
		res := loadResults(t, step.fixture)
		if _, _, err := Update(f, res, false); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: Update accepted a fast-mode run: %v", step.fixture, err)
		}
		before := f
		var changes []Finding
		f, changes, err = AddFailures(f, res)
		if err != nil {
			t.Fatalf("%s: %s", step.fixture, err)
		}
		assertFindings(t, changes, step.added...)
		if before[pkg]["TestOwn/a"].Reason != "kept" || len(before[pkg]) != len(f[pkg])-len(step.added) {
			t.Fatalf("%s: AddFailures modified its input or removed an entry", step.fixture)
		}
	}
	want := File{pkg: {
		"TestNest":     {},
		"TestNest/P":   {},
		"TestNest/P/x": {},
		"TestOther":    {},
		"TestOwn":      {},
		"TestOwn/a":    {Reason: "kept"},
		"TestOwn/b":    {},
	}}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("after AddFailures:\n got %v\nwant %v", f, want)
	}

	// The subtest entries are kept, so a default run still judges them one by one. Here the only
	// finding is TestOther, which AddFailures added for this test and which passes.
	findings, err := Check(f, defaultRun, true)
	if err != nil {
		t.Fatal(err)
	}
	assertFindings(t, findings, "Unexpected pass|example.com/own|TestOther")
	delete(f[pkg], "TestOther")
	findings, err = Check(f, defaultRun, true)
	if err != nil {
		t.Fatal(err)
	}
	assertFindings(t, findings)
	// And a default update does not undo what AddFailures added.
	again, changes, err := Update(f, defaultRun, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) > 0 || !reflect.DeepEqual(again, f) {
		t.Fatalf("default update after AddFailures changed something: %+v", changes)
	}
}

func TestAddFailuresRefusesPackageErrors(t *testing.T) {
	for _, fixture := range []string{"build-fail.jsonl", "timeout.jsonl", "package-fail.jsonl", "panic.jsonl"} {
		if _, _, err := AddFailures(File{}, loadResults(t, fixture)); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: want ErrRefused, got %v", fixture, err)
		}
	}
}

func runMain(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Main(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestMainCommand(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("testdata", "results", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "kf.toml")

	// Usage errors.
	for _, args := range [][]string{nil, {"bogus"}, {"check"}, {"update", "--file"}, {"check", "--file", path, "extra"}, {"check", "--nope"}} {
		if code, _, _ := runMain(t, "", args...); code != ExitError {
			t.Errorf("%q: exit %d, want %d", args, code, ExitError)
		}
	}

	// check with a missing file: error.
	if code, _, stderr := runMain(t, read("default-run.jsonl"), "check", "--file", path); code != ExitError || !strings.Contains(stderr, "no such file") {
		t.Errorf("check with missing file: exit %d, stderr %q", code, stderr)
	}

	// update with a missing file starts empty.
	code, stdout, stderr := runMain(t, read("default-run.jsonl"), "update", "--full", "--file", path)
	if code != ExitOK {
		t.Fatalf("update: exit %d\n%s%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "6 added, 0 removed") {
		t.Errorf("update output: %s", stdout)
	}

	// check is now clean.
	code, stdout, stderr = runMain(t, read("default-run.jsonl"), "check", "--full", "--file", path)
	if code != ExitOK {
		t.Fatalf("check after update: exit %d\n%s%s", code, stdout, stderr)
	}

	// Findings exit 1.
	if err := os.WriteFile(path, []byte("[\"example.com/p2\"]\n\"TestFine\" = {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = runMain(t, read("default-run.jsonl"), "check", "--file", path)
	if code != ExitFindings || !strings.Contains(stdout, "Unexpected pass (1)") {
		t.Errorf("check with findings: exit %d\n%s", code, stdout)
	}

	// Fast-mode input: check --full and update refuse, and the file is not written.
	before, _ := os.ReadFile(path)
	if code, _, stderr := runMain(t, read("fast-mode.jsonl"), "check", "--full", "--file", path); code != ExitError || !strings.Contains(stderr, "fast mode") {
		t.Errorf("check --full on fast mode: exit %d, %s", code, stderr)
	}
	// Plain check accepts it: example.com/p2 was not in fast mode, so TestFine is an unexpected pass.
	if code, _, _ := runMain(t, read("fast-mode.jsonl"), "check", "--file", path); code != ExitFindings {
		t.Errorf("check on fast mode without --full: exit %d", code)
	}
	for _, args := range [][]string{{"update", "--file", path}, {"update", "--full", "--file", path}} {
		if code, _, _ := runMain(t, read("fast-mode.jsonl"), args...); code != ExitError {
			t.Errorf("%q on fast mode: exit %d", args, code)
		}
	}
	if code, _, _ := runMain(t, read("timeout.jsonl"), "update", "--file", path); code != ExitError {
		t.Errorf("update on timeout: exit %d", code)
	}
	// --add-only is only for update, and not with --full.
	for _, args := range [][]string{{"check", "--add-only", "--file", path}, {"update", "--add-only", "--full", "--file", path}} {
		if code, _, _ := runMain(t, read("fast-mode.jsonl"), args...); code != ExitError {
			t.Errorf("%q: exit %d, want %d", args, code, ExitError)
		}
	}
	if code, _, _ := runMain(t, read("timeout.jsonl"), "update", "--add-only", "--file", path); code != ExitError {
		t.Errorf("update --add-only on timeout: exit %d", code)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Errorf("refused update wrote the file")
	}

	// update --add-only accepts fast mode. It adds the parent with a failure of its own, and keeps
	// TestFine, which passed.
	if err := os.WriteFile(path, []byte("[\"example.com/p2\"]\n\"TestFine\" = {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runMain(t, read("parent-own-fast-1.jsonl"), "update", "--add-only", "--file", path)
	if code != ExitOK || !strings.Contains(stdout, "2 added, 0 removed") {
		t.Fatalf("update --add-only: exit %d\n%s%s", code, stdout, stderr)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	want := File{"example.com/p2": {"TestFine": {}}, "example.com/own": {"TestOwn": {}, "TestNest/P": {}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("update --add-only wrote:\n got %v\nwant %v", got, want)
	}
}
