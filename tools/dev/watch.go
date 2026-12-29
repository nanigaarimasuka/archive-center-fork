package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// job is a running command. Its file holds "expected seconds|output file" and
// is as old as the command.
type job struct {
	name, output string
	expected     time.Duration
	started      time.Time
}

func (j job) path(folder string) string { return filepath.Join(folder, j.name+".job") }

func (j job) save(folder string) error {
	return os.WriteFile(j.path(folder), fmt.Appendf(nil, "%d|%s\n", int(j.expected.Seconds()), j.output), 0o644)
}

// jobs are the running commands, and what is wrong with the files of others.
func jobs(folder string) ([]job, []error) {
	paths, _ := filepath.Glob(filepath.Join(folder, "*.job")) // the pattern is right
	return readJobs(paths)
}

func readJobs(paths []string) ([]job, []error) {
	all, problems := []job{}, []error{}
	for _, path := range paths {
		one := job{name: strings.TrimSuffix(filepath.Base(path), ".job")}
		content, err := os.ReadFile(path)
		info, infoErr := os.Stat(path)
		if errors.Is(errors.Join(err, infoErr), os.ErrNotExist) {
			continue // it ended just now
		}
		seconds, output, _ := strings.Cut(strings.TrimSpace(string(content)), "|")
		expected, numberErr := strconv.Atoi(seconds)
		if err := errors.Join(err, infoErr, numberErr); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", one.name, err))
			continue
		}
		one.expected, one.output, one.started = time.Duration(expected)*time.Second, output, info.ModTime()
		all = append(all, one)
	}
	return all, problems
}

// status is one line about a job at that time.
func (j job) status(now time.Time) string {
	size := "no output yet"
	if info, err := os.Stat(j.output); err == nil {
		size = fmt.Sprintf("output %d bytes", info.Size())
	}
	running := now.Sub(j.started).Round(time.Second)
	late := ""
	if running > j.expected {
		late = " LATE, look into it"
	}
	return fmt.Sprintf("%s: %s of about %s, %s%s", j.name, running, j.expected, size, late)
}

// watch prints the status of all jobs at each tick, and leaves the time in the
// file "alive", so that others see that it still runs.
func watch(ctx context.Context, folder string, ticks <-chan time.Time, out io.Writer) error {
	for {
		now := time.Now()
		if err := os.WriteFile(filepath.Join(folder, "alive"), fmt.Appendln(nil, now.Unix()), 0o644); err != nil {
			return err
		}
		running, problems := jobs(folder)
		for _, one := range running {
			fmt.Fprintln(out, one.status(now))
		}
		for _, problem := range problems {
			fmt.Fprintln(out, problem)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
		}
	}
}

// runJob runs a command as a job, which others can watch, and keeps its output.
func runJob(ctx context.Context, folder string, j job, c command, run runner) (outcome, error) {
	if err := j.save(folder); err != nil {
		return outcome{}, err
	}
	defer os.Remove(j.path(folder))
	log, err := os.Create(j.output)
	if err != nil {
		return outcome{}, err
	}
	c.log = log
	got, err := run(ctx, c)
	return got, errors.Join(err, log.Close())
}
