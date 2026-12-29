package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const goMod = "module example.test/m\n\ngo 1.26\n"

func testRunOf(t *testing.T, module string, cover string) testRun {
	return testRun{module: module, out: t.TempDir(), cover: cover, parallel: 2, partSize: 2, timeout: 3 * time.Second, run: runProgram}
}

func TestAllTestsPass(t *testing.T) {
	t.Parallel()
	module := tree(t, map[string]string{
		"go.mod": goMod,
		"a/a.go": "package a\n\nfunc Two(more bool) int {\n\tif more {\n\t\treturn 3\n\t}\n\treturn 2\n}\n",
		"a/a_test.go": `package a

import ("fmt"; "os"; "testing")

func TestOne(t *testing.T) { t.Run("sub test", func(t *testing.T) {}); fmt.Print("no line end") }
func TestTwo(t *testing.T) { if Two(false) != 2 { t.Fatal() } }
func TestThree(t *testing.T) { if Two(true) != 3 { t.Fatal() } }
func TestSkipped(t *testing.T) { t.Skip("later") }
func TestFolder(t *testing.T) { if _, err := os.Stat("a.go"); err != nil { t.Fatal(err) } }
func FuzzSeed(f *testing.F) { f.Add(1); f.Fuzz(func(*testing.T, int) {}) }
func BenchmarkNothing(b *testing.B) {}
func ExampleTwo() { fmt.Println(Two(false)) // Output: 2
}
`,
		"b/b.go": "package b\n", // has no tests
	})
	run := testRunOf(t, module, "./...")
	report := run.all(context.Background())
	if !report.ok() || report.packages != 1 || report.tests != 7 || report.passed != 6 || report.skipped != 1 || report.failed != 0 || len(report.profiles) != 4 {
		t.Fatalf("%s\n%+v", report, report)
	}
	check(t, "report", report.String(), "PASSED: 1 packages, 7 tests, 6 passed, 1 skipped, 0 failed", "!NOT")
	all := coverage{}
	for _, path := range report.profiles {
		if err := all.readFile(path); err != nil {
			t.Fatal(err)
		}
	}
	// Each half of Two is run by another part.
	if files, sum := all.files(""); len(files) != 1 || sum.statements != 3 || sum.missing() != 0 {
		t.Errorf("coverage %v %v", files, sum)
	}
}

func TestEveryKindOfFailureIsNoticed(t *testing.T) {
	t.Parallel()
	test := func(body string) string {
		return "package p\n\nimport (\"os\"; \"testing\"; \"time\")\n\nvar _ = os.Exit\nvar _ = time.Now\n\nfunc TestFine(t *testing.T) {}\nfunc TestBad(t *testing.T) { " + body + " }\n"
	}
	module := tree(t, map[string]string{
		"go.mod":               goMod,
		"fails/x_test.go":      test(`t.Log("the reason"); t.Error("wrong")`),
		"panics/x_test.go":     test(`panic("too far")`),
		"exits/x_test.go":      test(`os.Exit(0)`),
		"hangs/x_test.go":      test(`time.Sleep(time.Hour)`),
		"pretends/x_test.go":   test("print(\"--- PASS: TestBad (0.00s)\\n\"); os.Exit(0)"),
		"nobuild/x_test.go":    test(`undefined()`),
		"nolist/x_test.go":     strings.Replace(test(""), "TestFine(t *testing.T) {}", "init() { os.Exit(3) }", 1),
		"afterwards/x_test.go": test("") + "\nfunc TestMain(m *testing.M) { if code := m.Run(); code != 0 || len(os.Args) > 3 { print(\"cleaning failed\\n\"); os.Exit(4) } }\n",
	})
	report := testRunOf(t, module, "").all(context.Background())
	if report.ok() || report.packages != 8 || report.tests != 12 || report.passed != 7 || report.failed != 2 || len(report.profiles) != 0 {
		t.Errorf("%+v", report)
	}
	check(t, "report", report.String(), "\nNOT PASSED: 8 packages", "FAILED example.test/m/fails TestBad\n", "the reason", "wrong",
		"FAILED example.test/m/panics TestBad", "CRASHED example.test/m/panics\npanic: too far", "NOT FINISHED example.test/m/exits TestBad", "NOT FINISHED example.test/m/hangs TestBad\npanic: test timed out",
		"NOT FINISHED example.test/m/pretends TestBad", "BUILD FAILED example.test/m/nobuild", "undefined: undefined", "TESTS NOT LISTED example.test/m/nolist",
		"EXIT CODE 4 example.test/m/afterwards though every test passed", "cleaning failed")
}

func TestTestsThatCannotRun(t *testing.T) {
	t.Parallel()
	listed := outcome{output: "m/a|" + t.TempDir() + "\nwarning: something\n"}
	broken := errors.New("the disk is full")
	good := outcome{output: "\x16--- PASS: TestA (0.00s)\n"}
	for name, tc := range map[string]struct {
		outcomes map[string]outcome
		errs     map[string]error
		want     string
	}{
		"go is missing":        {nil, map[string]error{"go list": broken}, "cannot be listed: the disk is full"},
		"no module":            {map[string]outcome{"go list": {"go: go.mod file not found", 1}}, nil, "cannot be listed: <nil> go: go.mod"},
		"no packages":          {nil, nil, "NOT PASSED: 0 packages, 0 tests"},
		"no build":             {map[string]outcome{"go list": listed}, map[string]error{"test -c": broken}, "BUILD FAILED m/a: the disk is full"},
		"no list":              {map[string]outcome{"go list": listed}, map[string]error{"-test.list": broken}, "TESTS NOT LISTED m/a: the disk is full"},
		"no tests in the list": {map[string]outcome{"go list": listed, "-test.list": {"BenchmarkA\n", 0}}, nil, "NOT PASSED: 1 packages, 0 tests"},
		"stopped":              {map[string]outcome{"go list": listed, "-test.list": {"TestA\n", 0}}, map[string]error{"-test.run": broken}, "STOPPED m/a: the disk is full"},
		"good":                 {map[string]outcome{"go list": listed, "-test.list": {"TestA\n", 0}, "-test.run": good}, nil, "PASSED: 1 packages, 1 tests, 1 passed"},
	} {
		// A part of no size is one of a single test.
		run := testRun{module: ".", out: t.TempDir(), run: answers(tc.outcomes, tc.errs)}
		report := run.all(context.Background())
		check(t, name, report.String(), tc.want)
		if report.ok() != (name == "good") {
			t.Errorf("%s: ok is %v", name, report.ok())
		}
	}
	// The log cannot be kept: that is no success.
	run := testRun{module: ".", out: filepath.Join(t.TempDir(), "missing"), run: answers(map[string]outcome{"go list": listed, "-test.list": {"TestA\n", 0}, "-test.run": good}, nil)}
	if report := run.all(context.Background()); report.ok() || report.passed != 1 {
		t.Errorf("no log: %s", report)
	}
	// Neither reason hides the other.
	run.run = answers(map[string]outcome{"go list": listed, "-test.list": {"TestA\n", 0}}, map[string]error{"-test.run": broken})
	check(t, "stopped, and no log", run.all(context.Background()).String(), "the disk is full", "part-000.log")
}

func TestReportNeedsEverything(t *testing.T) {
	for _, tc := range []struct {
		report testReport
		ok     bool
	}{
		{testReport{tests: 2, passed: 1, skipped: 1}, true}, {testReport{}, false}, {testReport{tests: 2, passed: 1}, false},
		{testReport{tests: 1, passed: 1, problems: []string{"x"}}, false}, {testReport{tests: 1, failed: 1}, false}, {testReport{tests: 1, passed: 1, failed: 1}, false},
	} {
		if tc.report.ok() != tc.ok {
			t.Errorf("%+v", tc.report)
		}
	}
}

func TestInParallel(t *testing.T) {
	for _, limit := range []int{-1, 0, 1, 3} {
		var now, most, done atomic.Int64
		inParallel(12, limit, func(int) {
			n := now.Add(1)
			for {
				if old := most.Load(); n <= old || most.CompareAndSwap(old, n) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			now.Add(-1)
			done.Add(1)
		})
		if done.Load() != 12 || most.Load() > int64(max(limit, 1)) || limit == 3 && most.Load() < 2 {
			t.Errorf("limit %d: %d done, %d at once", limit, done.Load(), most.Load())
		}
	}
	inParallel(0, 1, func(int) { t.Error("called for nothing") })
}

func TestLines(t *testing.T) {
	for _, tc := range []struct {
		text        string
		count       int
		first, last string
	}{{"a\nb\nc\n", 2, "a\nb", "b\nc"}, {" a ", 5, "a", "a"}, {"", 1, "", ""}, {"a\nb", 2, "a\nb", "a\nb"}} {
		if first, last := firstLines(tc.text, tc.count), lastLines(tc.text, tc.count); first != tc.first || last != tc.last {
			t.Errorf("%q: %q %q", tc.text, first, last)
		}
	}
	if got := testOutput("\x16=== RUN   TestA\nx\n\x16=== RUN   TestAB\nreason\n\x16--- FAIL: TestAB (0s)\n\x16--- FAIL: TestA (0s)", "TestAB"); got != "reason\n" {
		t.Errorf("output %q", got)
	}
	if long := "\npanic: b" + strings.Repeat("\nc", 30); crash(long) != long[1:] {
		t.Errorf("a panic at the start: %q", crash(long))
	}
	if got := crash("a\npanic: b\nc"); got != "panic: b\nc" {
		t.Errorf("crash %q", got)
	}
}

func TestRunProgram(t *testing.T) {
	if os.Getenv("DEV_CHILD") != "" {
		if os.Getenv("DEV_CHILD") == "slow" {
			time.Sleep(time.Minute)
		}
		dir, _ := os.Getwd()
		os.Stdout.WriteString("in " + dir)
		os.Stderr.WriteString(" and wrong")
		os.Exit(7)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child := command{dir: dir, env: []string{"DEV_CHILD=1"}, name: os.Args[0], args: []string{"-test.run=^TestRunProgram$"}}
	var log strings.Builder
	child.log = &log
	if got, err := runProgram(context.Background(), child); err != nil || got.code != 7 || !strings.HasPrefix(got.output, "in "+dir+" and wrong") {
		t.Errorf("%+v %v", got, err)
	}
	if want := "in " + dir + " and wrong"; !strings.HasPrefix(log.String(), want) {
		t.Errorf("logged %q", log.String())
	}
	if got, err := runProgram(context.Background(), command{name: "go", args: []string{"version"}}); err != nil || got.code != 0 || !strings.HasPrefix(got.output, "go version") {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := runProgram(context.Background(), command{name: "no-such-program"}); err == nil {
		t.Error("a missing program ran")
	}
	child.env = []string{"DEV_CHILD=slow"}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if got, err := runProgram(ctx, child); !errors.Is(err, context.DeadlineExceeded) || got.code != -1 {
		t.Errorf("a stopped program: %+v %v", got, err)
	}
}

// One test fails and another ends the program: both are named, and nothing says
// that every test passed.
func TestReportOfFailedAndUnfinished(t *testing.T) {
	report := testReport{}
	report.add(&testPart{testPackage: testPackage{path: "p"}, tests: []string{"TestA", "TestB"},
		outcome: outcome{code: 1, output: "\x16=== RUN   TestA\nwrong\n\x16--- FAIL: TestA (0.00s)\n\x16=== RUN   TestB\n"}})
	if got := strings.Join(report.problems, "\n"); len(report.problems) != 2 || !strings.Contains(got, "FAILED p TestA\nwrong") || !strings.Contains(got, "NOT FINISHED p TestB") {
		t.Errorf("%q", got)
	}
}
