package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestJobStatus(t *testing.T) {
	dir := tree(t, map[string]string{"out.txt": "12345"})
	start := time.Now()
	for _, tc := range []struct {
		output string
		after  time.Duration
		want   string
	}{
		{"out.txt", 30 * time.Second, "build: 30s of about 1m0s, output 5 bytes"},
		{"none.txt", 60 * time.Second, "build: 1m0s of about 1m0s, no output yet"},
		{"out.txt", 61 * time.Second, "build: 1m1s of about 1m0s, output 5 bytes LATE, look into it"},
	} {
		if got := (job{"build", filepath.Join(dir, tc.output), time.Minute, start}).status(start.Add(tc.after)); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}

func TestWatch(t *testing.T) {
	dir := tree(t, map[string]string{"broken.job": "soon|x\n", "empty.job": "", "other.txt": "5|x"})
	if err := (job{name: "tests", output: "a|b.txt", expected: 90 * time.Second}).save(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "folder.job"), 0o755); err != nil {
		t.Fatal(err)
	}
	// One that ends between the listing and the reading is no problem.
	if running, problems := readJobs([]string{filepath.Join(dir, "ended.job")}); len(running)+len(problems) != 0 {
		t.Errorf("a job that ended: %v %v", running, problems)
	}
	running, problems := jobs(dir)
	if len(running) != 1 || running[0].name != "tests" || running[0].output != "a|b.txt" || running[0].expected != 90*time.Second || time.Since(running[0].started) > time.Minute || len(problems) != 3 {
		t.Fatalf("%+v %v", running, problems)
	}
	var out strings.Builder
	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	go func() {
		ticks <- time.Now()
		cancel()
	}()
	if err := watch(ctx, dir, ticks, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), "tests: "); got != 2 {
		t.Errorf("%d reports:\n%s", got, out.String())
	}
	check(t, "watch", out.String(), "broken: ", "empty: ", "folder: ")
	if at, err := strconv.ParseInt(strings.TrimSpace(read(t, filepath.Join(dir, "alive"))), 10, 64); err != nil || time.Since(time.Unix(at, 0)) > time.Minute {
		t.Errorf("alive %d %v", at, err)
	}
	if err := watch(context.Background(), filepath.Join(dir, "missing"), nil, &out); err == nil {
		t.Error("watched nothing without an error")
	}
}

func TestRunJob(t *testing.T) {
	dir := t.TempDir()
	j := job{name: "x", output: filepath.Join(dir, "out.txt"), expected: time.Minute}
	broken := errors.New("stopped")
	got, err := runJob(context.Background(), dir, j, command{}, func(_ context.Context, c command) (outcome, error) {
		c.log.Write([]byte("half"))
		if text := read(t, j.output); text != "half" {
			t.Errorf("the output so far is not in the file: %q", text)
		}
		if running, _ := jobs(dir); len(running) != 1 {
			t.Errorf("not listed while it runs: %v", running)
		}
		return outcome{"half", 3}, broken
	})
	if got.code != 3 || !errors.Is(err, broken) || read(t, j.output) != "half" {
		t.Errorf("%+v %v", got, err)
	}
	if running, _ := jobs(dir); len(running) != 0 {
		t.Errorf("still listed: %v", running)
	}
	if _, err := runJob(context.Background(), filepath.Join(dir, "missing"), j, command{}, nil); err == nil {
		t.Error("ran without a job file")
	}
	j.output = filepath.Join(dir, "missing", "out.txt")
	if _, err := runJob(context.Background(), dir, j, command{}, answers(nil, nil)); err == nil {
		t.Error("the lost output was not reported")
	}
}
