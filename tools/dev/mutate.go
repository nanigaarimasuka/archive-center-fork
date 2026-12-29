package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// mutation is a change that breaks the code, and the tests that must notice.
type mutation struct{ file, old, new, pkg, tests string }

// parseMutations reads lines of "file ||| old ||| new ||| package ||| tests".
func parseMutations(text string) ([]mutation, error) {
	all := []mutation{}
	number := 0
	for line := range strings.Lines(text) {
		number++
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "|||")
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		if len(fields) != 5 || fields[0] == "" || fields[1] == "" || fields[3] == "" || fields[4] == "" || fields[1] == fields[2] {
			return nil, fmt.Errorf("line %d is no mutation: %s", number, line)
		}
		all = append(all, mutation{fields[0], fields[1], fields[2], fields[3], fields[4]})
	}
	if len(all) == 0 {
		return nil, errors.New("there are no mutations")
	}
	return all, nil
}

// What can come of a mutation. Only caught is good.
const (
	caught       = "CAUGHT"
	missed       = "MISSED"       // the tests pass with the broken code
	notFound     = "NOT FOUND"    // the file does not hold the old code
	doesNotBuild = "NO BUILD"     // the broken code does not compile
	noTests      = "NO TESTS"     // the pattern matches none
	failsAnyway  = "FAILS ANYWAY" // the tests fail with the right code too
	notRun       = "NOT RUN"
)

// mutationRun breaks a copy of the tree, one mutation at a time.
type mutationRun struct {
	tree     string // the copy, which is changed
	scratch  string // a folder for broken Go files
	module   string // the Go module in it
	parallel int
	run      runner
}

func (m mutationRun) all(ctx context.Context, mutations []mutation) []string {
	results := make([]string, len(mutations))
	// A test that fails with the right code would seem to catch everything.
	type target struct{ pkg, tests string }
	right := map[target]string{}
	targets := []target{}
	for _, one := range mutations {
		if key := (target{one.pkg, one.tests}); right[key] == "" {
			right[key] = notRun
			targets = append(targets, key)
		}
	}
	verdicts := make([]string, len(targets))
	inParallel(len(targets), m.parallel, func(i int) { verdicts[i] = m.test(ctx, targets[i].pkg, targets[i].tests) })
	for i, key := range targets {
		if right[key] = verdicts[i]; verdicts[i] == caught {
			right[key] = failsAnyway
		}
	}
	// A Go file is replaced for one build only. Other files are changed in the
	// copy, so nothing else may run meanwhile.
	overlaid, changed := []int{}, []int{}
	for i, one := range mutations {
		switch state := right[target{one.pkg, one.tests}]; {
		case state != missed:
			results[i] = state
		case strings.HasSuffix(one.file, ".go"):
			overlaid = append(overlaid, i)
		default:
			changed = append(changed, i)
		}
	}
	inParallel(len(overlaid), m.parallel, func(i int) { results[overlaid[i]] = m.one(ctx, overlaid[i], mutations[overlaid[i]]) })
	for _, i := range changed {
		results[i] = m.one(ctx, i, mutations[i])
	}
	return results
}

// one breaks the code, runs the tests, and mends it.
func (m mutationRun) one(ctx context.Context, number int, one mutation) string {
	path := filepath.Join(m.tree, filepath.FromSlash(one.file))
	source, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(source), one.old) {
		return notFound
	}
	broken := []byte(strings.Replace(string(source), one.old, one.new, 1))
	if !strings.HasSuffix(one.file, ".go") {
		if err := os.WriteFile(path, broken, 0o644); err != nil {
			return notRun + " " + err.Error()
		}
		verdict := m.test(ctx, one.pkg, one.tests)
		if err := os.WriteFile(path, source, 0o644); err != nil {
			return notRun + " " + err.Error()
		}
		return verdict
	}
	name := filepath.Join(m.scratch, strconv.Itoa(number))
	replacement, overlay := name+".go", name+".json"
	replaced, _ := json.Marshal(map[string]any{"Replace": map[string]string{path: replacement}})
	if err := errors.Join(os.WriteFile(replacement, broken, 0o644), os.WriteFile(overlay, replaced, 0o644)); err != nil {
		return notRun + " " + err.Error()
	}
	return m.test(ctx, one.pkg, one.tests, "-overlay", overlay)
}

// test tells whether the tests notice something.
func (m mutationRun) test(ctx context.Context, pkg, tests string, more ...string) string {
	args := append(append([]string{"test", "-v", "-count=1", "-vet=off"}, more...), "-run", tests, pkg)
	got, err := m.run(ctx, command{dir: filepath.Join(m.tree, m.module), name: "go", args: args})
	switch {
	case err != nil:
		return notRun + " " + err.Error()
	case strings.Contains(got.output, "[build failed]") || strings.Contains(got.output, "[setup failed]"):
		return doesNotBuild + " " + firstLines(got.output, 5)
	case !strings.Contains(got.output, "=== RUN "):
		return noTests
	case got.code != 0:
		return caught
	}
	return missed
}

// copyTree copies a tree without its .git folder. The copy must not stand in
// the tree: it would be copied into itself without an end.
func copyTree(from, to string) error {
	source, sourceErr := filepath.Abs(from)
	target, targetErr := filepath.Abs(to)
	inside, insideErr := filepath.Rel(source, target)
	if err := errors.Join(sourceErr, targetErr); err != nil || insideErr == nil && filepath.IsLocal(inside) {
		return errors.Join(err, fmt.Errorf("%s cannot be copied into itself, to %s", source, target))
	}
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relative, _ := filepath.Rel(from, path)
		target := filepath.Join(to, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		content, err := os.ReadFile(path)
		return errors.Join(err, os.WriteFile(target, content, 0o644))
	})
}
