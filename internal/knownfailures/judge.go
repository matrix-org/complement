package knownfailures

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"
)

// Kind is the kind of a Finding, as shown in reports.
type Kind string

// The kinds of finding, in report order.
const (
	// UnexpectedFailure: a test that no entry covers failed.
	UnexpectedFailure Kind = "Unexpected failure"
	// UnexpectedPass: a test with an entry (without skip) passed.
	UnexpectedPass Kind = "Unexpected pass"
	// StaleEntry: with --full, a test with an entry (without skip) neither passed nor failed.
	StaleEntry Kind = "Stale entry"
	// PackageError: a build error, panic or timeout, or a failure outside any test.
	PackageError Kind = "Package error"
)

var kindOrder = []Kind{UnexpectedFailure, UnexpectedPass, StaleEntry, PackageError}

// Finding is one problem reported by Check.
type Finding struct {
	Kind    Kind
	Package string
	// Test is the test name, or "" for a package error.
	Test string
	// Detail explains a package error.
	Detail string
}

// ErrRefused is returned when the input cannot be used for the requested operation.
var ErrRefused = errors.New("refused")

// refusePartial returns an error if not every test ran: fast mode, -run or -skip.
func refusePartial(res *Results, what string) error {
	if len(res.Partial) == 0 {
		return nil
	}
	var pkgs []string
	for _, pkg := range sortedKeys(res.Partial) {
		pkgs = append(pkgs, pkg+" ("+res.Partial[pkg]+")")
	}
	return fmt.Errorf("%w: the results come from a partial run (fast mode, -run or -skip), so they cannot be used with %s. "+
		"Do a default run of the whole suite instead. Partial packages: %s", ErrRefused, what, strings.Join(pkgs, ", "))
}

// packageErrors returns the package errors in the results, sorted by package.
func packageErrors(res *Results) []Finding {
	var findings []Finding
	for _, pkg := range sortedKeys(res.Packages) {
		p := res.Packages[pkg]
		unfinished := p.unfinished()
		detail := ""
		switch {
		case !p.Completed && (p.Failed || len(unfinished) > 0):
			detail = "the test binary did not finish: build failure, panic or timeout (see its output)"
			if len(unfinished) > 0 {
				detail += "; unfinished tests: " + strings.Join(unfinished, ", ")
			}
		case p.Failed && !p.anyTestFailed():
			detail = "package failed outside any test (see its output)"
		default:
			continue
		}
		findings = append(findings, Finding{Kind: PackageError, Package: pkg, Detail: detail})
	}
	return findings
}

// Check judges results against a known-failures file. With full, entries whose test did not run
// are reported as stale; only use it when the whole suite ran. With full, it returns an error
// wrapping ErrRefused if the results come from a partial run.
func Check(f File, res *Results, full bool) ([]Finding, error) {
	if full {
		if err := refusePartial(res, "--full"); err != nil {
			return nil, err
		}
	}
	pkgErrs := packageErrors(res)
	hasPkgErr := map[string]bool{}
	for _, e := range pkgErrs {
		hasPkgErr[e.Package] = true
	}

	var findings []Finding
	// Unexpected failures.
	for _, pkg := range sortedKeys(res.Packages) {
		for _, name := range res.Packages[pkg].judgedFailures() {
			if _, _, ok := Covering(f[pkg], name); !ok {
				findings = append(findings, Finding{Kind: UnexpectedFailure, Package: pkg, Test: name})
			}
		}
	}
	// Unexpected passes and stale entries.
	for _, pkg := range sortedKeys(f) {
		var tests map[string]Status
		if p := res.Packages[pkg]; p != nil {
			tests = p.Tests
		}
		for _, name := range sortedKeys(f[pkg]) {
			if f[pkg][name].Skip {
				continue
			}
			status, ran := tests[name]
			switch {
			case ran && status == StatusPass:
				findings = append(findings, Finding{Kind: UnexpectedPass, Package: pkg, Test: name})
			case full && (!ran || status == StatusSkip) && !hasPkgErr[pkg]:
				// Entries in a package with a package error are not reported as stale: the
				// package error is the cause, and it is reported.
				findings = append(findings, Finding{Kind: StaleEntry, Package: pkg, Test: name})
			}
		}
	}
	findings = append(findings, pkgErrs...)
	sort.SliceStable(findings, func(i, j int) bool {
		return slices.Index(kindOrder, findings[i].Kind) < slices.Index(kindOrder, findings[j].Kind)
	})
	return findings, nil
}

// WriteReport writes a human-readable report of findings, as returned by Check, to w.
func WriteReport(w io.Writer, findings []Finding) {
	if len(findings) == 0 {
		fmt.Fprintln(w, "known-failures check: OK, no findings.")
		return
	}
	counts := map[Kind]int{}
	for _, f := range findings {
		counts[f.Kind]++
	}
	for i, f := range findings {
		if i == 0 || f.Kind != findings[i-1].Kind {
			fmt.Fprintf(w, "%s (%d):\n", f.Kind, counts[f.Kind])
		}
		line := "  " + f.Package
		if f.Test != "" {
			line += " " + f.Test
		}
		if f.Detail != "" {
			line += ": " + f.Detail
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "known-failures check: %d finding(s). See KNOWN-FAILURES.md for what to do.\n", len(findings))
}

// Update resynchronises the baseline entries of f (those without skip) with the results, by
// fixing what Check reports: it adds an entry for each unexpected failure and removes the entry
// of each unexpected pass and, with full, each stale entry. Entries with skip are never added,
// removed or edited. It returns the new file and the findings it fixed. It returns an error
// wrapping ErrRefused if the results come from a partial run or have package errors. f is not
// modified.
func Update(f File, res *Results, full bool) (File, []Finding, error) {
	if err := refusePartial(res, "update"); err != nil {
		return nil, nil, err
	}
	return update(f, res, full, false)
}

// AddFailures is Update without removals: it adds an entry for each unexpected failure and
// changes nothing else. Because it never removes an entry, it accepts results from a partial
// run (fast mode, -run or -skip), where a test that did not run says nothing about its entry.
//
// Its main use is a fast-mode run on a file that Update just wrote. Update records only the
// failed tests with no failed subtest, so a parent test which fails for a reason of its own, e.g.
// an assertion after its subtests, is not recorded when its subtests failed too. In fast mode
// those subtests are skipped, the parent fails alone, and AddFailures records it.
//
// It returns the new file and the findings it fixed, or an error wrapping ErrRefused if the
// results have package errors. f is not modified.
func AddFailures(f File, res *Results) (File, []Finding, error) {
	return update(f, res, false, true)
}

func update(f File, res *Results, full, addOnly bool) (File, []Finding, error) {
	findings, err := Check(f, res, full)
	if err != nil {
		return nil, nil, err
	}

	out := File{}
	for pkg, entries := range f {
		out[pkg] = maps.Clone(entries)
	}
	var fixed []Finding
	var pkgErrs strings.Builder
	for _, fd := range findings {
		switch fd.Kind {
		case UnexpectedFailure:
			if out[fd.Package] == nil {
				out[fd.Package] = map[string]Entry{}
			}
			out[fd.Package][fd.Test] = Entry{}
			fixed = append(fixed, fd)
		case UnexpectedPass, StaleEntry:
			if !addOnly {
				delete(out[fd.Package], fd.Test)
				fixed = append(fixed, fd)
			}
		case PackageError:
			pkgErrs.WriteString("\n  " + fd.Package + ": " + fd.Detail)
		}
	}
	if pkgErrs.Len() > 0 {
		return nil, nil, fmt.Errorf("%w: the results are incomplete, so the file was not written. Package errors:%s", ErrRefused, pkgErrs.String())
	}
	for pkg, entries := range out {
		if len(entries) == 0 {
			delete(out, pkg)
		}
	}
	return out, fixed, nil
}

// WriteUpdateReport writes a human-readable summary of the findings Update fixed to w.
func WriteUpdateReport(w io.Writer, findings []Finding) {
	added := 0
	for _, f := range findings {
		verb := "removed"
		if f.Kind == UnexpectedFailure {
			verb = "added  "
			added++
		}
		fmt.Fprintf(w, "%s  %s %s (%s)\n", verb, f.Package, f.Test, strings.ToLower(string(f.Kind)))
	}
	fmt.Fprintf(w, "known-failures update: %d added, %d removed.\n", added, len(findings)-added)
}
