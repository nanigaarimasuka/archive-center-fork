package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// unpacked are the names and contents of a .tgz file.
func unpacked(t *testing.T, path string) map[string]string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	zipped, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	for archive := tar.NewReader(zipped); ; {
		header, err := archive.Next()
		if err == io.EOF {
			return all
		}
		content, readErr := io.ReadAll(archive)
		if err := errors.Join(err, readErr); err != nil {
			t.Fatal(err)
		}
		all[header.Name] = string(content)
	}
}

func TestRemoteTest(t *testing.T) {
	dir := tree(t, map[string]string{"go-service/a.go": "package a", "한글 이름.txt": "x"})
	profile := filepath.Join(t.TempDir(), "all.cov")
	var lines []string
	var sent map[string]string
	run := func(_ context.Context, c command) (outcome, error) {
		line := c.name + " " + strings.Join(c.args, " ")
		lines = append(lines, line)
		switch {
		case c.name == "go":
			if c.dir != "tool" || !reflect.DeepEqual(c.env, []string{"GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0"}) {
				t.Errorf("built by %+v", c)
			}
		case c.name == "git":
			if c.dir != dir {
				t.Errorf("listed in %q", c.dir)
			}
			return outcome{output: "go-service/a.go\x00gone.go\x00한글 이름.txt\x00"}, nil
		case strings.Contains(line, "tree.tgz me@there"):
			sent = unpacked(t, c.args[len(c.args)-2])
		case strings.Contains(line, "/dev test"):
			return outcome{"FAILED m/a TestA\n", 1}, nil
		}
		return outcome{}, nil
	}
	code, out := call(run, "remote", "-host", "me@there", "-key", "k", "-dir", "/opt/it's", "-before", "nice", "-tool", "tool", "-tree", dir, "-profile", profile, "--", "-cover", "./...")
	if code != 1 || out != "FAILED m/a TestA\n" {
		t.Errorf("%d %q", code, out)
	}
	if want := map[string]string{"go-service/a.go": "package a", "한글 이름.txt": "x"}; !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %q", sent)
	}
	const options = "-o BatchMode=yes -o ConnectTimeout=15 -i k "
	const at = `'/opt/it'\''s'`
	if len(lines) != 8 {
		t.Fatalf("%d commands: %q", len(lines), lines)
	}
	for i, want := range map[int]string{
		2: "ssh " + options + "me@there rm -rf " + at + " && mkdir -p " + at + "/tree",
		5: "ssh " + options + "me@there cd " + at + " && tar -xzf tree.tgz -C tree && chmod +x dev",
		6: "ssh " + options + "me@there nice " + at + `/dev test -module '/opt/it'\''s/tree/go-service' -out ` + at + "/out -profile " + at + "/all.cov '-cover' './...'",
		7: "scp -q " + options + "me@there:/opt/it's/all.cov " + profile,
	} {
		if lines[i] != want {
			t.Errorf("command %d:\n%s\nwant\n%s", i, lines[i], want)
		}
	}
	// Without a key, limits and a profile.
	lines = nil
	call(run, "remote", "-host", "me@there", "-key", "", "-dir", "/opt/x", "-before", "", "-tool", "tool", "-tree", dir)
	if len(lines) != 7 || lines[6] != "ssh -o BatchMode=yes -o ConnectTimeout=15 me@there '/opt/x'/dev test -module '/opt/x/tree/go-service' -out '/opt/x'/out" {
		t.Errorf("%q", lines)
	}
}

func TestRemoteTestThatCannotRun(t *testing.T) {
	dir := tree(t, map[string]string{"a.go": "x", "folder/b": ""})
	broken := errors.New("no connection")
	list := map[string]outcome{"git": {"a.go", 0}}
	with := func(word string, got outcome) map[string]outcome {
		return map[string]outcome{"git": list["git"], word: got}
	}
	good := []string{"remote", "-host", "me@there", "-dir", "/opt/x", "-tree", dir, "-profile", filepath.Join(dir, "all.cov")}
	changed := func(flag, value string) []string { return append(append([]string{}, good...), flag, value) }
	for name, tc := range map[string]struct {
		args []string
		run  runner
		want string
	}{
		"unknown flag":     {changed("-fast", ""), nil, "not defined"},
		"no host":          {changed("-host", ""), nil, "remote needs"},
		"a flag as host":   {changed("-host", "-oProxyCommand=x"), nil, "remote needs"},
		"no folder":        {changed("-dir", ""), nil, "remote needs"},
		"a relative one":   {changed("-dir", "opt/x"), nil, "remote needs"},
		"everything":       {changed("-dir", "/opt/.."), nil, "remote needs"},
		"no target":        {changed("-target", "linux"), nil, "remote needs"},
		"no build":         {good, answers(with("build", outcome{"syntax error", 1}), nil), "the tool cannot be built: exit code 1\nsyntax error"},
		"no git":           {good, answers(nil, map[string]error{"ls-files": broken}), "the files cannot be listed: no connection"},
		"no files":         {good, answers(nil, nil), "there are no files to send"},
		"not a file":       {good, answers(map[string]outcome{"git": {"folder", 0}}, nil), "folder"},
		"no preparing":     {good, answers(list, map[string]error{"rm -rf": broken}), "the folder cannot be prepared: no connection"},
		"no sending":       {good, answers(list, map[string]error{"scp": broken}), "the files cannot be sent"},
		"no unpacking":     {good, answers(with("tar -xzf", outcome{"disk full", 2}), nil), "the files cannot be unpacked: exit code 2\ndisk full"},
		"no connection":    {good, answers(list, map[string]error{"/dev test": broken}), "dev: no connection"},
		"cannot run there": {good, answers(with("/dev test", outcome{"text", 255}), nil), "text\ndev: the tests could not run: exit code 255"},
		"no coverage":      {good, answers(list, map[string]error{"there:/opt/x/all.cov": broken}), "the coverage cannot be fetched"},
	} {
		code, out := call(tc.run, tc.args...)
		if code != 2 {
			t.Errorf("%s: ended with %d\n%s", name, code, out)
		}
		check(t, name, out, tc.want)
	}
	if err := pack(dir, nil, filepath.Join(dir, "missing", "x.tgz")); err == nil {
		t.Error("packed into a missing folder")
	}
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, filepath.Join(dir, "missing"))
	}
	if code, out := call(answers(list, nil), good...); code != 2 {
		t.Errorf("without a temporary folder: %d %s", code, out)
	}
}
