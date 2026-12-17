package knownfailures

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The fixtures in testdata/results were recorded with `go test -json` from small scratch packages,
// with timings and the output events which ParseResults ignores removed:
//
//   - default-run.jsonl: example.com/p1 (mixed passes, failures, skips and subtests) and
//     example.com/p2 (an external test package which passes).
//   - build-fail.jsonl: example.com/bf, whose external test package does not compile.
//   - timeout.jsonl: example.com/to, where TestHang/sub hangs until -timeout.
//   - package-fail.jsonl: example.com/pf, whose TestMain exits non-zero after every test passed.
//   - panic.jsonl: example.com/pn, where TestPanics/sub panics, so TestAfter never runs.
//   - fast-mode.jsonl: example.com/fm, which prints PartialRunMarker for fast mode, and
//     example.com/p2.

const p1 = "example.com/p1"

func loadResults(t *testing.T, name string) *Results {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "results", name))
	if err != nil {
		t.Fatal(err)
	}
	res, err := ParseResults(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("ParseResults(%s): %s", name, err)
	}
	return res
}

func findingStrings(findings []Finding) []string {
	out := make([]string, 0, len(findings))
	for _, f := range findings {
		s := fmt.Sprintf("%s|%s|%s", f.Kind, f.Package, f.Test)
		out = append(out, s)
	}
	return out
}

func assertFindings(t *testing.T, got []Finding, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if gotS := findingStrings(got); !reflect.DeepEqual(gotS, want) {
		t.Fatalf("findings:\n got %q\nwant %q", gotS, want)
	}
}

func TestParseResults(t *testing.T) {
	if _, err := ParseResults(strings.NewReader("ok  \texample.com/p1\t0.1s\n")); err == nil {
		t.Errorf("ParseResults of non-JSON output: want error")
	}
	if _, err := ParseResults(strings.NewReader("{not json\n")); err == nil {
		t.Errorf("ParseResults of broken JSON: want error")
	}
	// Stray non-JSON lines (e.g. from 2>&1) are ignored.
	if _, err := ParseResults(strings.NewReader("go: downloading x\n{\"Action\":\"start\",\"Package\":\"p\"}\n")); err != nil {
		t.Errorf("ParseResults with a stray line: %s", err)
	}
}

// p1File is a known-failures file matched against default-run.jsonl.
func p1File() File {
	return File{
		p1: {
			"TestKnown":          {},
			"TestKnownNowPasses": {Reason: "was broken"},
			"TestKnownParent":    {Reason: "covers its subtests"},
			"TestGone":           {Reason: "renamed upstream"},
			"TestSkipSelf":       {},
			"TestSkipped":        {Skip: true, Reason: "hangs"},
			"TestPass":           {Skip: true, Reason: "skip entries are never judged"},
		},
		"example.com/removed": {
			"TestX": {},
		},
	}
}

func TestCheckDefaultRun(t *testing.T) {
	res := loadResults(t, "default-run.jsonl")

	findings, err := Check(p1File(), res, false)
	if err != nil {
		t.Fatal(err)
	}
	assertFindings(t, findings,
		"Unexpected failure|example.com/p1|TestLeafFail",
		"Unexpected failure|example.com/p1|TestNested/a/b",
		"Unexpected failure|example.com/p1|TestParent/bad",
		"Unexpected failure|example.com/p1|TestParentOwn",
		"Unexpected pass|example.com/p1|TestKnownNowPasses",
	)

	findings, err = Check(p1File(), res, true)
	if err != nil {
		t.Fatal(err)
	}
	assertFindings(t, findings,
		"Unexpected failure|example.com/p1|TestLeafFail",
		"Unexpected failure|example.com/p1|TestNested/a/b",
		"Unexpected failure|example.com/p1|TestParent/bad",
		"Unexpected failure|example.com/p1|TestParentOwn",
		"Unexpected pass|example.com/p1|TestKnownNowPasses",
		"Stale entry|example.com/p1|TestGone",
		"Stale entry|example.com/p1|TestSkipSelf",
		"Stale entry|example.com/removed|TestX",
	)
}

func TestCheckParentEntries(t *testing.T) {
	res := loadResults(t, "default-run.jsonl")
	// An entry for a parent whose failure comes from a subtest: the parent's own result is fail,
	// so the entry is not an unexpected pass, and it covers the failing subtest.
	// An entry for a subtest that passed while its sibling failed: unexpected pass.
	f := File{p1: {
		"TestParent":      {},
		"TestParent/ok":   {},
		"TestLeafFail":    {},
		"TestParentOwn":   {},
		"TestKnown":       {},
		"TestKnownParent": {},
		"TestNested":      {},
	}}
	findings, err := Check(f, res, true)
	if err != nil {
		t.Fatal(err)
	}
	assertFindings(t, findings, "Unexpected pass|example.com/p1|TestParent/ok")
}

func TestCheckPackageErrors(t *testing.T) {
	testCases := []struct {
		fixture string
		file    File
		want    []string
		detail  string
	}{
		{
			fixture: "build-fail.jsonl",
			// Not reported as stale: the package error is the cause.
			file:   File{"example.com/bf": {"TestX": {}}},
			want:   []string{"Package error|example.com/bf|"},
			detail: "did not finish",
		},
		{
			fixture: "timeout.jsonl",
			file:    File{},
			want:    []string{"Package error|example.com/to|"},
			detail:  "unfinished tests: TestHang, TestHang/sub",
		},
		{
			fixture: "panic.jsonl",
			// TestAfter never ran because TestPanics/sub panicked: its entry is not stale.
			file:   File{"example.com/pn": {"TestPanics": {}, "TestAfter": {}}},
			want:   []string{"Package error|example.com/pn|"},
			detail: "did not finish",
		},
		{
			fixture: "package-fail.jsonl",
			file:    File{},
			want:    []string{"Package error|example.com/pf|"},
			detail:  "outside any test",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.fixture, func(t *testing.T) {
			res := loadResults(t, tc.fixture)
			findings, err := Check(tc.file, res, true)
			if err != nil {
				t.Fatal(err)
			}
			assertFindings(t, findings, tc.want...)
			if !strings.Contains(findings[0].Detail, tc.detail) {
				t.Errorf("detail %q does not contain %q", findings[0].Detail, tc.detail)
			}
		})
	}

	// A stream cut off mid-run, with no package-level fail event, is a package error too.
	res, err := ParseResults(strings.NewReader(`{"Action":"run","Package":"x","Test":"TestA"}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	findings, _ := Check(File{}, res, false)
	assertFindings(t, findings, "Package error|x|")
}
