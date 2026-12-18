// Package knownfailures implements known-failures files: a list, kept in a homeserver's own
// repository, of the Complement tests that homeserver does not pass yet.
//
// See KNOWN-FAILURES.md in the repository root for the user documentation.
package knownfailures

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Entry is one line of a known-failures file.
type Entry struct {
	// Skip is true if the test must never run. Skip entries are written and removed by hand only.
	Skip bool `toml:"skip"`
	// Reason is a free-form note. It is required when Skip is true.
	Reason string `toml:"reason"`
}

// File is a parsed known-failures file: package import path -> test name -> entry.
type File map[string]map[string]Entry

// Read reads and parses the known-failures file at path. If the file does not exist, the
// returned error wraps fs.ErrNotExist.
func Read(path string) (File, error) {
	f, _, err := readWithLines(path)
	return f, err
}

// readWithLines is Read, and also returns the line of each entry in the file, as EntryLines does.
func readWithLines(path string) (File, map[string]map[string]int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("known-failures file: %w", err)
	}
	f, err := Parse(data)
	if err != nil {
		return nil, nil, fmt.Errorf("known-failures file %s: %w", path, err)
	}
	return f, EntryLines(data), nil
}

// EntryLines returns the line number (from 1) of each entry in the text of a known-failures file,
// as package -> test name -> line. TOML requires an inline table to fit on one line, so each entry
// is one line. Each line is decoded on its own to find its key, so the key's quoting does not
// matter. An entry it cannot place, e.g. one written as a sub-table, is missing from the result.
func EntryLines(data []byte) map[string]map[string]int {
	lines := map[string]map[string]int{}
	pkg := ""
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		var v map[string]any
		md, err := toml.Decode(line, &v)
		if err != nil {
			continue
		}
		keys := md.Keys() // in order of appearance: the line's own key comes first
		if len(keys) == 0 || len(keys[0]) != 1 {
			continue
		}
		if line[0] == '[' {
			pkg = keys[0][0]
			continue
		}
		if lines[pkg] == nil {
			lines[pkg] = map[string]int{}
		}
		lines[pkg][keys[0][0]] = i + 1
	}
	return lines
}

// ReadOrEmpty is like Read, but returns an empty File if the file does not exist.
func ReadOrEmpty(path string) (File, error) {
	f, err := Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, nil
	}
	return f, err
}

// Parse parses the contents of a known-failures file.
func Parse(data []byte) (File, error) {
	var f File
	md, err := toml.Decode(string(data), &f)
	if err != nil {
		return nil, err
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		// Only fields of an entry can be left undecoded: package tables and entries are maps.
		k := undecoded[0]
		return nil, fmt.Errorf("package %q, test %q: unknown field %q: only 'skip' and 'reason' are allowed", k[0], k[1], k[2])
	}
	for _, pkg := range sortedKeys(f) {
		// The decoder turns a top-level key with a non-table value into an empty package.
		if md.Type(pkg) != "Hash" {
			return nil, fmt.Errorf("top-level key %q is not a table: each top-level key must be a package table such as [%s]", pkg, quote(pkg))
		}
		if pkg == "" {
			return nil, fmt.Errorf("package table with an empty name")
		}
		for _, name := range sortedKeys(f[pkg]) {
			if name == "" {
				return nil, fmt.Errorf("package %q: entry with an empty test name", pkg)
			}
			if e := f[pkg][name]; e.Skip && strings.TrimSpace(e.Reason) == "" {
				return nil, fmt.Errorf("package %q, test %q: 'skip = true' requires a non-empty 'reason'", pkg, name)
			}
		}
	}
	if f == nil {
		f = File{}
	}
	return f, nil
}

// Format returns the canonical text of the file: packages sorted, entries sorted by test name,
// one line per entry, and a blank line between package tables. Packages with no entries are
// omitted. The output is deterministic.
//
// Names and reasons must be valid UTF-8; invalid bytes are written as U+FFFD.
func (f File) Format() []byte {
	var b bytes.Buffer
	first := true
	for _, pkg := range sortedKeys(f) {
		entries := f[pkg]
		if len(entries) == 0 {
			continue
		}
		if !first {
			b.WriteByte('\n')
		}
		first = false
		fmt.Fprintf(&b, "[%s]\n", quote(pkg))
		for _, name := range sortedKeys(entries) {
			e := entries[name]
			b.WriteString(quote(name))
			b.WriteString(" = ")
			switch {
			case e.Skip:
				fmt.Fprintf(&b, "{ skip = true, reason = %s }", quote(e.Reason))
			case e.Reason != "":
				fmt.Fprintf(&b, "{ reason = %s }", quote(e.Reason))
			default:
				b.WriteString("{}")
			}
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

// Write writes the canonical form of f to path.
func Write(path string, f File) error {
	return os.WriteFile(path, f.Format(), 0o644)
}

// quote returns s as a TOML basic string.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Covers reports whether an entry named entryName covers the test named test: the names are
// equal, or test is a subtest of entryName.
func Covers(entryName, test string) bool {
	return test == entryName || strings.HasPrefix(test, entryName+"/")
}

// Covering returns the entry that covers test, if any. When several entries cover it, the one
// with the longest name wins.
func Covering(entries map[string]Entry, test string) (name string, entry Entry, ok bool) {
	for n, e := range entries {
		if Covers(n, test) && (!ok || len(n) > len(name)) {
			name, entry, ok = n, e, true
		}
	}
	return name, entry, ok
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
