package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// testRun runs all tests of a Go module in parts at the same time.
type testRun struct {
	module   string // the folder of go.mod
	out      string // a folder for test programs, logs and coverage profiles
	cover    string // the packages to measure, "" for none
	parallel int
	partSize int // how many tests of a package run in one part
	timeout  time.Duration
	run      runner
}

type testPackage struct{ path, dir, program string }

// testPart is some tests of a package, and what came of them.
type testPart struct {
	testPackage
	tests    []string
	outcome  outcome
	err      error
	took     time.Duration
	coverage string // the profile, "" for none
}

// testReport sums up a run. It passes only if everything was built, every
// test that exists ended by itself, and none failed.
type testReport struct {
	packages, tests, passed, skipped, failed int
	problems                                 []string
	profiles                                 []string
}

func (r testReport) ok() bool {
	return len(r.problems) == 0 && r.failed == 0 && r.tests > 0 && r.passed+r.skipped == r.tests
}

func (r testReport) String() string {
	verdict := "PASSED"
	if !r.ok() {
		verdict = "NOT PASSED"
	}
	text := strings.Join(r.problems, "\n")
	if text != "" {
		text += "\n"
	}
	return fmt.Sprintf("%s%s: %d packages, %d tests, %d passed, %d skipped, %d failed", text, verdict, r.packages, r.tests, r.passed, r.skipped, r.failed)
}

// inParallel calls do for each number below count, limit at a time.
func inParallel(count, limit int, do func(int)) {
	slots := make(chan struct{}, max(limit, 1))
	var all sync.WaitGroup
	for i := range count {
		slots <- struct{}{}
		all.Go(func() {
			defer func() { <-slots }()
			do(i)
		})
	}
	all.Wait()
}

func (t testRun) all(ctx context.Context) testReport {
	packages, err := t.packages(ctx)
	if err != nil {
		return testReport{problems: []string{err.Error()}}
	}
	report := testReport{packages: len(packages)}
	parts := make([][]*testPart, len(packages))
	problems := make([]error, len(packages))
	inParallel(len(packages), t.parallel, func(i int) { parts[i], problems[i] = t.build(ctx, &packages[i]) })
	for _, err := range problems {
		if err != nil {
			report.problems = append(report.problems, err.Error())
		}
	}
	every := slices.Concat(parts...)
	inParallel(len(every), t.parallel, func(i int) { t.runPart(ctx, i, every[i]) })
	for _, part := range every {
		report.add(part)
	}
	return report
}

// packages are those of the module that have tests.
func (t testRun) packages(ctx context.Context) ([]testPackage, error) {
	got, err := t.run(ctx, command{dir: t.module, name: "go", args: []string{"list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}|{{.Dir}}{{end}}", "./..."}})
	if err != nil || got.code != 0 {
		return nil, fmt.Errorf("the packages cannot be listed: %v %s", err, got.output)
	}
	all := []testPackage{}
	for line := range strings.Lines(got.output) {
		if path, dir, ok := strings.Cut(strings.TrimSpace(line), "|"); ok {
			all = append(all, testPackage{path: path, dir: dir})
		}
	}
	return all, nil
}

// build makes the test program of a package and divides its tests.
func (t testRun) build(ctx context.Context, p *testPackage) ([]*testPart, error) {
	p.program = filepath.Join(t.out, strings.NewReplacer("/", "_", "\\", "_").Replace(p.path)+".test.exe")
	args := []string{"test", "-c", "-o", p.program}
	if t.cover != "" {
		args = append(args, "-cover", "-coverpkg="+t.cover)
	}
	if got, err := t.run(ctx, command{dir: p.dir, name: "go", args: append(args, ".")}); err != nil || got.code != 0 {
		return nil, fmt.Errorf("BUILD FAILED %s: %v\n%s", p.path, err, firstLines(got.output, 20))
	}
	got, err := t.run(ctx, command{dir: p.dir, name: p.program, args: []string{"-test.list", "."}})
	if err != nil || got.code != 0 {
		return nil, fmt.Errorf("TESTS NOT LISTED %s: %v\n%s", p.path, err, firstLines(got.output, 20))
	}
	tests := []string{}
	for _, name := range strings.Fields(got.output) {
		if strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example") {
			tests = append(tests, name)
		}
	}
	parts := make([]*testPart, (len(tests)+max(t.partSize, 1)-1)/max(t.partSize, 1))
	for i := range parts {
		parts[i] = &testPart{testPackage: *p}
	}
	// Tests of one file stand together and often take equally long, so each
	// part gets one of them in turn.
	for i, name := range tests {
		part := parts[i%len(parts)]
		part.tests = append(part.tests, name)
	}
	return parts, nil
}

func (t testRun) runPart(ctx context.Context, number int, part *testPart) {
	args := []string{"-test.count=1", "-test.v=test2json", "-test.timeout=" + t.timeout.String(), "-test.run=^(" + strings.Join(part.tests, "|") + ")$"}
	name := fmt.Sprintf("part-%03d", number)
	if t.cover != "" {
		part.coverage = filepath.Join(t.out, name+".cov")
		args = append(args, "-test.coverprofile="+part.coverage)
	}
	start := time.Now()
	part.outcome, part.err = t.run(ctx, command{dir: part.dir, name: part.program, args: args})
	part.took = time.Since(start)
	part.err = errors.Join(part.err, os.WriteFile(filepath.Join(t.out, name+".log"), []byte(part.outcome.output), 0o644))
}

// ended matches the end of a test. The mark in front of it is only written by
// the testing package, not by what a test prints.
var ended = regexp.MustCompile(`\x16--- (PASS|SKIP|FAIL): (\S+) \(`)

func (r *testReport) add(part *testPart) {
	r.tests += len(part.tests)
	ends := map[string]string{}
	for _, match := range ended.FindAllStringSubmatch(part.outcome.output, -1) {
		ends[match[2]] = match[1]
	}
	failed, unfinished := []string{}, []string{}
	for _, name := range part.tests {
		switch ends[name] {
		case "PASS":
			r.passed++
		case "SKIP":
			r.skipped++
		case "FAIL":
			r.failed++
			failed = append(failed, name)
		default:
			unfinished = append(unfinished, name)
		}
	}
	for _, name := range failed {
		r.problems = append(r.problems, "FAILED "+part.path+" "+name+"\n"+firstLines(testOutput(part.outcome.output, name), 40))
	}
	if len(unfinished) > 0 {
		r.problems = append(r.problems, fmt.Sprintf("NOT FINISHED %s %s\n%s", part.path, strings.Join(unfinished, " "), firstLines(crash(part.outcome.output), 40)))
	}
	switch panicked := part.outcome.code != 0 && strings.Contains(part.outcome.output, "\npanic: "); {
	case panicked && len(unfinished) == 0:
		r.problems = append(r.problems, "CRASHED "+part.path+"\n"+firstLines(crash(part.outcome.output), 40))
	case part.err != nil:
		r.problems = append(r.problems, fmt.Sprintf("STOPPED %s: %v", part.path, part.err))
	case part.outcome.code != 0 && len(failed)+len(unfinished) == 0:
		r.problems = append(r.problems, fmt.Sprintf("EXIT CODE %d %s though every test passed\n%s", part.outcome.code, part.path, lastLines(part.outcome.output, 20)))
	}
	if part.coverage != "" {
		r.profiles = append(r.profiles, part.coverage)
	}
}

// testOutput is what stands between the start and the end of a test.
func testOutput(output, name string) string {
	_, after, _ := strings.Cut(output, "\x16=== RUN   "+name+"\n")
	before, _, _ := strings.Cut(after, "\x16--- FAIL: "+name+" (")
	return strings.ReplaceAll(before, "\x16", "")
}

// crash is the output from the panic on, or its end if there is none.
func crash(output string) string {
	if at := strings.Index(output, "\npanic: "); at >= 0 {
		return output[at+1:]
	}
	return lastLines(output, 20)
}

func firstLines(text string, count int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[:min(count, len(lines))], "\n")
}

func lastLines(text string, count int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-count):], "\n")
}
