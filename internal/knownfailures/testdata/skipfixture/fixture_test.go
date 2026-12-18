// Package skipfixture_test is run by the knownfailures tests to pin how Go applies the -test.skip
// pattern that the known-failures hook sets. It is an external test package (`_test` suffix) on
// purpose, to check that the hook finds the right package name for one.
//
// It cannot call complement.TestMain, which needs Docker, so it calls the same hook directly,
// configured by environment variables.
package skipfixture_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/matrix-org/complement/internal/knownfailures"
)

func TestMain(m *testing.M) {
	if path := os.Getenv("KNOWN_FAILURES_FIXTURE_FILE"); path != "" {
		fast := os.Getenv("KNOWN_FAILURES_FIXTURE_FAST") == "1"
		if err := knownfailures.ApplySkips(path, fast, os.Stdout); err != nil {
			fmt.Println("Error:", err)
			os.Exit(1)
		}
		// hook_test.go checks that this arrives as package-level output, not as output of the
		// last test the hook reported as skipped.
		fmt.Println("fixture: after ApplySkips")
	}
	os.Exit(m.Run())
}

// Hostile subtest names. hook_test.go refers to some of them by the name Go gives them.
var names = []string{
	"plain name",
	"plain name", // becomes "plain_name#01"
	"plain name (extended)",
	"GET /_matrix/client/v3/publicRooms",
	"trailing slash/",
	"double//slash",
	"a|b",
	"[bracket] and (paren)",
	"unbalanced ( paren",
	"regex .* + ? {2} ^ $",
	`back\slash\\es`,
	"Unicode ünïcødé ☃ 日本",
	"",
	"a",
	"aa",
}

func TestFixture(t *testing.T) {
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Run("child", func(t *testing.T) {})
		})
	}
}

func TestOther(t *testing.T) {}

func TestOtherPrefix(t *testing.T) {}
