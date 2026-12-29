// Command dev holds the tools for the tests of this repository:
//
//	dev test    runs all tests of a Go module in parts, and tells for sure whether they passed
//	dev remote  sends the tree to another computer and runs "dev test" there
//	dev cover   sums up coverage profiles and shows the lines that no test runs
//	dev mutate  breaks the code in given places and tells which breaks the tests miss
//	dev run     runs a command that "dev watch" reports on
//	dev watch   reports once a minute on the running commands
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var exit = os.Exit

func main() { exit(dev(context.Background(), os.Args[1:], os.Stdout, runProgram)) }

const usage = "usage: dev test|remote|cover|mutate|run|watch [flags]"

// dev runs one of the tools: 0 all is well, 1 the tool found something, 2 it
// could not do its work.
func dev(ctx context.Context, args []string, out io.Writer, run runner) int {
	tools := map[string]func(context.Context, *flag.FlagSet, []string, io.Writer, runner) (bool, error){
		"test": testTool, "cover": coverTool, "mutate": mutateTool, "remote": remoteTool, "run": runTool, "watch": watchTool,
	}
	if len(args) == 0 || tools[args[0]] == nil {
		fmt.Fprintln(out, usage)
		return 2
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(out)
	ok, err := tools[args[0]](ctx, flags, args[1:], out, run)
	switch {
	case err != nil:
		fmt.Fprintln(out, "dev:", err)
		return 2
	case !ok:
		return 1
	}
	return 0
}

func testTool(ctx context.Context, flags *flag.FlagSet, args []string, out io.Writer, run runner) (bool, error) {
	t := testRun{run: run}
	flags.StringVar(&t.module, "module", ".", "folder of go.mod")
	flags.StringVar(&t.out, "out", "", "folder for programs, logs and coverage profiles; a temporary one if empty")
	flags.StringVar(&t.cover, "cover", "", "packages to measure, for example ./internal/...")
	flags.IntVar(&t.parallel, "parallel", 2, "how many parts run at once")
	flags.IntVar(&t.partSize, "part", 100, "how many tests run in one part")
	flags.DurationVar(&t.timeout, "timeout", 5*time.Minute, "how long a part may take")
	profile := flags.String("profile", "", "file for the coverage of all parts")
	if err := flags.Parse(args); err != nil {
		return false, err
	}
	if t.out == "" {
		dir, err := os.MkdirTemp("", "dev-test")
		if err != nil {
			return false, err
		}
		defer os.RemoveAll(dir)
		t.out = dir
	}
	var err error
	t.out, err = filepath.Abs(t.out)
	if err := errors.Join(err, os.MkdirAll(t.out, 0o755)); err != nil {
		return false, err
	}
	report := t.all(ctx)
	fmt.Fprintln(out, report)
	if *profile == "" {
		return report.ok(), nil
	}
	merged := coverage{}
	for _, path := range report.profiles {
		if err := merged.readFile(path); err != nil {
			return false, err
		}
	}
	return report.ok(), os.WriteFile(*profile, []byte(merged.String()), 0o644)
}

func coverTool(_ context.Context, flags *flag.FlagSet, args []string, out io.Writer, _ runner) (bool, error) {
	filter := flags.String("files", "", "only files whose path holds this text")
	top := flags.Int("top", 20, "how many files to list")
	lines := flags.Bool("lines", false, "show the untested lines")
	module := flags.String("module", ".", "folder of go.mod, for the lines")
	if err := flags.Parse(args); err != nil {
		return false, err
	}
	if flags.NArg() == 0 {
		return false, errors.New("no coverage profile is given")
	}
	all := coverage{}
	for _, path := range flags.Args() {
		if err := all.readFile(path); err != nil {
			return false, err
		}
	}
	files, sum := all.files(*filter)
	if len(files) == 0 {
		return false, fmt.Errorf("no file matches %q", *filter)
	}
	for _, file := range files[:min(max(*top, 0), len(files))] {
		if file.missing() > 0 {
			fmt.Fprintln(out, file)
		}
	}
	fmt.Fprintln(out, sum)
	if *lines {
		name, err := moduleName(*module)
		if err != nil {
			return false, err
		}
		for _, file := range files {
			if file.missing() == 0 {
				continue
			}
			source, err := os.ReadFile(filepath.Join(*module, filepath.FromSlash(strings.TrimPrefix(file.file, name+"/"))))
			if err != nil {
				return false, err
			}
			fmt.Fprintln(out, "==", file.file)
			showUntested(out, string(source), all.untested(file.file))
		}
	}
	return sum.missing() == 0, nil
}

var moduleLine = regexp.MustCompile(`(?m)^module\s+(\S+)`)

func moduleName(folder string) (string, error) {
	content, err := os.ReadFile(filepath.Join(folder, "go.mod"))
	if err != nil {
		return "", err
	}
	match := moduleLine.FindSubmatch(content)
	if match == nil {
		return "", errors.New("go.mod names no module")
	}
	return string(match[1]), nil
}

func mutateTool(ctx context.Context, flags *flag.FlagSet, args []string, out io.Writer, run runner) (bool, error) {
	tree := flags.String("tree", ".", "folder that holds the module; it is copied, and only the copy is broken")
	module := flags.String("module", ".", "folder of go.mod in the tree")
	parallel := flags.Int("parallel", 2, "how many tests run at once")
	if err := flags.Parse(args); err != nil {
		return false, err
	}
	if flags.NArg() != 1 {
		return false, errors.New("give one file with mutations")
	}
	text, err := os.ReadFile(flags.Arg(0))
	if err != nil {
		return false, err
	}
	mutations, err := parseMutations(string(text))
	if err != nil {
		return false, err
	}
	dir, err := os.MkdirTemp("", "dev-mutate")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	copied, scratch := filepath.Join(dir, "tree"), filepath.Join(dir, "scratch")
	if err := errors.Join(copyTree(*tree, copied), os.Mkdir(scratch, 0o755)); err != nil {
		return false, err
	}
	good := 0
	for i, verdict := range (mutationRun{tree: copied, scratch: scratch, module: *module, parallel: *parallel, run: run}).all(ctx, mutations) {
		fmt.Fprintf(out, "%s: %s: %s\n", verdict, mutations[i].file, mutations[i].old)
		if verdict == caught {
			good++
		}
	}
	fmt.Fprintf(out, "%d of %d caught\n", good, len(mutations))
	return good == len(mutations), nil
}

func jobsFolder(flags *flag.FlagSet) *string {
	return flags.String("jobs", filepath.Join(os.TempDir(), "watch"), "folder that lists the running commands")
}

func runTool(ctx context.Context, flags *flag.FlagSet, args []string, out io.Writer, run runner) (bool, error) {
	folder := jobsFolder(flags)
	var j job
	flags.StringVar(&j.name, "name", "", "name of the job")
	flags.StringVar(&j.output, "out", "", "file for the output")
	flags.DurationVar(&j.expected, "expect", time.Minute, "how long it should take")
	if err := flags.Parse(args); err != nil {
		return false, err
	}
	if j.name == "" || j.output == "" || flags.NArg() == 0 {
		return false, errors.New("run needs -name, -out and a command")
	}
	got, err := runJob(ctx, *folder, j, command{name: flags.Arg(0), args: flags.Args()[1:]}, run)
	if err != nil {
		return false, err
	}
	fmt.Fprint(out, got.output)
	return got.code == 0, nil
}

func watchTool(ctx context.Context, flags *flag.FlagSet, args []string, out io.Writer, _ runner) (bool, error) {
	folder := jobsFolder(flags)
	every := flags.Duration("every", time.Minute, "time between two reports")
	if err := flags.Parse(args); err != nil {
		return false, err
	}
	if *every <= 0 {
		return false, errors.New("-every must be positive")
	}
	ticker := time.NewTicker(*every)
	defer ticker.Stop()
	return true, watch(ctx, *folder, ticker.C, out)
}
