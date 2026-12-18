// Command known-failures checks `go test -json` results against a known-failures file, or
// updates the file from them. See KNOWN-FAILURES.md.
//
//	go run ./cmd/known-failures check  --file <path> [--full] < results.jsonl
//	go run ./cmd/known-failures update --file <path> [--full] < results.jsonl
package main

import (
	"os"

	"github.com/matrix-org/complement/internal/knownfailures"
)

func main() {
	os.Exit(knownfailures.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
