package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func call(run runner, args ...string) (int, string) {
	var out strings.Builder
	code := dev(context.Background(), args, &out, run)
	return code, out.String()
}

func TestMainEndsWithTheResult(t *testing.T) {
	oldExit, oldArgs := exit, os.Args
	defer func() { exit, os.Args = oldExit, oldArgs }()
	code := -1
	exit = func(got int) { code = got }
	os.Args = []string{"dev"}
	main()
	if code != 2 {
		t.Errorf("ended with %d", code)
	}
}

func TestDevCommands(t *testing.T) {
	dir := tree(t, map[string]string{
		"m/go.mod": goMod, "m/a.go": "package m\nfunc A() {}\n", "bad/go.mod": "go 1.26\n",
		"all.cov": "mode: set\nexample.test/m/a.go:2.1,2.9 1 1\n", "some.cov": "example.test/m/a.go:2.1,2.9 1 0\nexample.test/m/b.go:1.1,1.2 1 1\n", "broken.cov": "x",
		"gone.cov":  "example.test/m/gone.go:1.1,1.2 1 0\n",
		"mutations": "m/a.go ||| A ||| B ||| . ||| TestA\n", "none": "", "file": "",
	})
	at := func(name string) string { return filepath.Join(dir, name) }
	listed := map[string]outcome{"go list": {"m/a|" + dir, 0}, "-test.list": {"TestA", 0}, "-test.run": {"\x16--- PASS: TestA (0s)", 0}}
	failing := map[string]outcome{"go list": listed["go list"], "-test.list": listed["-test.list"], "-test.run": {"\x16--- FAIL: TestA (0s)", 1}}
	fine, breaks := outcome{output: "=== RUN  TestA\n"}, outcome{"=== RUN  TestA\n--- FAIL: TestA", 1}
	for name, tc := range map[string]struct {
		args  []string
		run   runner
		code  int
		wants []string
	}{
		"nothing":       {nil, nil, 2, []string{usage}},
		"unknown":       {[]string{"fly"}, nil, 2, []string{usage}},
		"unknown flag":  {[]string{"test", "-fast"}, nil, 2, []string{"not defined"}},
		"cover flag":    {[]string{"cover", "-fast"}, nil, 2, []string{"not defined"}},
		"mutate flag":   {[]string{"mutate", "-fast"}, nil, 2, []string{"not defined"}},
		"run flag":      {[]string{"run", "-fast"}, nil, 2, []string{"not defined"}},
		"watch flag":    {[]string{"watch", "-fast"}, nil, 2, []string{"not defined"}},
		"tests pass":    {[]string{"test"}, answers(listed, nil), 0, []string{"PASSED: 1 packages, 1 tests, 1 passed"}},
		"tests fail":    {[]string{"test", "-out", at("out")}, answers(failing, nil), 1, []string{"FAILED m/a TestA", "NOT PASSED"}},
		"no out folder": {[]string{"test", "-out", at("file/x")}, answers(listed, nil), 2, []string{"dev: "}},
		"lost profile":  {[]string{"test", "-cover", "./...", "-profile", at("p.cov")}, answers(listed, nil), 2, []string{"part-000.cov"}},
		"no profile":    {[]string{"cover"}, nil, 2, []string{"no coverage profile"}},
		"no such file":  {[]string{"cover", at("no.cov")}, nil, 2, []string{"dev: "}},
		"broken file":   {[]string{"cover", at("broken.cov")}, nil, 2, []string{"broken.cov: line 1"}},
		"no match":      {[]string{"cover", "-files", "zzz", at("all.cov")}, nil, 2, []string{`no file matches "zzz"`}},
		"all covered":   {[]string{"cover", at("some.cov"), at("all.cov")}, nil, 0, []string{"0 of", "100%  total", "!a.go"}},
		"some covered":  {[]string{"cover", "-lines", "-module", at("m"), at("some.cov")}, nil, 1, []string{"0.0%  example.test/m/a.go", "50.0%  total", "== example.test/m/a.go", "2 func A() {}", "!b.go"}},
		"top none":      {[]string{"cover", "-top", "-1", at("some.cov")}, nil, 1, []string{"total", "!a.go"}},
		"no module":     {[]string{"cover", "-lines", "-module", at("x"), at("some.cov")}, nil, 2, []string{"go.mod"}},
		"no name":       {[]string{"cover", "-lines", "-module", at("bad"), at("some.cov")}, nil, 2, []string{"names no module"}},
		"no source":     {[]string{"cover", "-lines", "-module", at("m"), at("gone.cov")}, nil, 2, []string{"gone.go"}},
		"no mutations":  {[]string{"mutate"}, nil, 2, []string{"give one file"}},
		"no such list":  {[]string{"mutate", at("x")}, nil, 2, []string{"dev: "}},
		"empty list":    {[]string{"mutate", at("none")}, nil, 2, []string{"there are no mutations"}},
		"no such tree":  {[]string{"mutate", "-tree", at("x"), at("mutations")}, nil, 2, []string{"dev: "}},
		"a miss":        {[]string{"mutate", "-tree", dir, "-module", "m", at("mutations")}, answers(map[string]outcome{"go": fine}, nil), 1, []string{"MISSED: m/a.go: A", "0 of 1 caught"}},
		"a catch": {[]string{"mutate", "-tree", dir, at("mutations")}, func(ctx context.Context, c command) (outcome, error) {
			if strings.Contains(strings.Join(c.args, " "), "-overlay") {
				return breaks, nil
			}
			return fine, nil
		}, 0, []string{"CAUGHT: m/a.go: A", "1 of 1 caught"}},
		"no command":  {[]string{"run", "-name", "x", "-out", at("o")}, nil, 2, []string{"needs -name"}},
		"no job name": {[]string{"run", "-out", at("o"), "go"}, nil, 2, []string{"needs -name"}},
		"no output":   {[]string{"run", "-name", "x", "go"}, nil, 2, []string{"needs -name"}},
		"it fails":    {[]string{"run", "-jobs", dir, "-name", "x", "-out", at("o"), "go", "-v"}, answers(map[string]outcome{"go -v": {"text", 3}}, nil), 1, []string{"text"}},
		"it works":    {[]string{"run", "-jobs", dir, "-name", "x", "-out", at("o"), "go", "-v"}, answers(map[string]outcome{"go -v": {"text", 0}}, nil), 0, []string{"text"}},
		"it is lost":  {[]string{"run", "-jobs", dir, "-name", "x", "-out", at("o"), "go"}, answers(nil, map[string]error{"go": errors.New("gone")}), 2, []string{"dev: gone"}},
		"no time":     {[]string{"watch", "-every", "0s"}, nil, 2, []string{"must be positive"}},
		"no folder":   {[]string{"watch", "-jobs", at("x")}, nil, 2, []string{"dev: "}},
	} {
		code, out := call(tc.run, tc.args...)
		if code != tc.code {
			t.Errorf("%s: ended with %d, want %d\n%s", name, code, tc.code, out)
		}
		check(t, name, out, tc.wants...)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code := dev(ctx, []string{"watch", "-jobs", dir}, &strings.Builder{}, nil); code != 0 {
		t.Errorf("a watch that is ended: %d", code)
	}
	// No temporary folder.
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, at("missing"))
	}
	if code, out := call(nil, "test"); code != 2 {
		t.Errorf("tests without a folder: %d %s", code, out)
	}
	if code, out := call(nil, "mutate", at("mutations")); code != 2 {
		t.Errorf("mutations without a folder: %d %s", code, out)
	}
}

func TestDevTestStopsTestsThatHang(t *testing.T) {
	got := ""
	call(func(_ context.Context, c command) (outcome, error) {
		line := strings.Join(c.args, " ")
		switch {
		case c.name == "go" && c.args[0] == "list":
			return outcome{output: "m/a|."}, nil
		case strings.Contains(line, "-test.list"):
			return outcome{output: "TestA"}, nil
		case strings.Contains(line, "-test.run"):
			got = line
		}
		return outcome{}, nil
	}, "test")
	if want := "-test.count=1 -test.v=test2json -test.timeout=5m0s -test.run=^(TestA)$"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestDevTestWritesTheMergedProfile(t *testing.T) {
	t.Parallel()
	module := tree(t, map[string]string{"go.mod": goMod, "a.go": "package m\nfunc A() {}\n", "a_test.go": "package m\nimport \"testing\"\nfunc TestA(t *testing.T) { A() }\nfunc TestB(t *testing.T) {}\n"})
	profile := filepath.Join(t.TempDir(), "all.cov")
	if code, out := call(runProgram, "test", "-module", module, "-cover", "./...", "-part", "1", "-profile", profile); code != 0 {
		t.Fatalf("%d %s", code, out)
	}
	if code, out := call(nil, "cover", profile); code != 0 || !strings.Contains(out, "100%  total") {
		t.Errorf("%d %s", code, out)
	}
}
