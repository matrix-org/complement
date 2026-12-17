package knownfailures

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	data := `
# comments are allowed when reading
["github.com/matrix-org/complement/tests/csapi"]
"TestRoomState/Parallel/GET_/publicRooms_lists_rooms" = {}
"TestRoomAlias#01" = { reason = "issue 123" }
"TestPartialStateJoin" = { skip = true, reason = "hangs the server" }
`
	got, err := Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse: %s", err)
	}
	want := File{"github.com/matrix-org/complement/tests/csapi": {
		"TestRoomState/Parallel/GET_/publicRooms_lists_rooms": {},
		"TestRoomAlias#01":     {Reason: "issue 123"},
		"TestPartialStateJoin": {Skip: true, Reason: "hangs the server"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse:\n got %#v\nwant %#v", got, want)
	}

	for data, wantErr := range map[string]string{
		"[\"pkg\"]\n\"TestA\" = { flaky = true }\n": `unknown field "flaky"`,
		"[\"pkg\"]\n\"TestA\" = { skip = true }\n":  "requires a non-empty 'reason'",
		"\"TestA\" = true\n":                        "not a table",
		"[\"pkg\"]\n\"TestA\" = {\n":                "line",
	} {
		if _, err := Parse([]byte(data)); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("Parse(%q): want error containing %q, got %v", data, wantErr, err)
		}
	}
}

func TestFormat(t *testing.T) {
	f := File{
		"b/pkg": {
			"TestZ":       {},
			"TestA":       {Reason: "issue 123"},
			"TestA/sub#1": {Skip: true, Reason: "hangs"},
		},
		"a/pkg": {
			`TestQuote/"q"`:         {Reason: `say "hi" \o/`},
			"TestControl\x01\x7f\t": {Reason: "line1\nline2"},
			"TestUnicode/ünïcødé_☃": {},
		},
		"c/empty": {},
	}
	want := `["a/pkg"]
"TestControl\u0001\u007F\u0009" = { reason = "line1\u000Aline2" }
"TestQuote/\"q\"" = { reason = "say \"hi\" \\o/" }
"TestUnicode/ünïcødé_☃" = {}

["b/pkg"]
"TestA" = { reason = "issue 123" }
"TestA/sub#1" = { skip = true, reason = "hangs" }
"TestZ" = {}
`
	got := f.Format()
	if string(got) != want {
		t.Fatalf("Format:\n got:\n%s\nwant:\n%s", got, want)
	}
	parsed, err := Parse(got)
	delete(f, "c/empty")
	if err != nil || !reflect.DeepEqual(parsed, f) {
		t.Fatalf("Parse(Format()) differs from the original: %v", err)
	}
}

func TestCovering(t *testing.T) {
	entries := map[string]Entry{"TestA": {}, "TestA/sub": {}}
	for test, want := range map[string]string{"TestA/sub/x": "TestA/sub", "TestA/subway": "TestA", "TestAB": ""} {
		if name, _, _ := Covering(entries, test); name != want {
			t.Errorf("Covering(%q) = %q, want %q", test, name, want)
		}
	}
}
