package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseMutations(t *testing.T) {
	got, err := parseMutations("\n# a note\na.go ||| x < 1 ||| x <= 1 ||| ./a ||| TestX\r\nb.txt|||y||||||./b|||.\n")
	if want := []mutation{{"a.go", "x < 1", "x <= 1", "./a", "TestX"}, {"b.txt", "y", "", "./b", "."}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%q %v", got, err)
	}
	if _, err := parseMutations("# a note\n\na ||| b\n"); err == nil || err.Error() != "line 3 is no mutation: a ||| b" {
		t.Errorf("the wrong line: %v", err)
	}
	for _, text := range []string{"", "# only a note", "a ||| b ||| c ||| d", " ||| b ||| c ||| d ||| e", "a ||| ||| c ||| d ||| e", "a ||| b ||| c ||| ||| e", "a ||| b ||| c ||| d ||| ", "a ||| b ||| b ||| d ||| e", "a|||b|||c|||d|||e|||f"} {
		if got, err := parseMutations(text); err == nil {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestMutationsOfARealModule(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"data.txt":    "seven",
		"m/go.mod":    goMod,
		"m/a.go":      "package m\n\nfunc Less(a, b int) bool { return a < b }\n\nfunc Loop(n int) {\n\tfor n > 0 {\n\t\tn--\n\t}\n}\n",
		"m/a_test.go": "package m\n\nimport (\"os\"; \"testing\")\n\nfunc TestLess(t *testing.T) { if !Less(1, 2) { t.Fail() } }\nfunc TestText(t *testing.T) { if text, _ := os.ReadFile(\"../data.txt\"); string(text) != \"seven\" { t.Fail() } }\nfunc TestBroken(t *testing.T) { t.Fail() }\nfunc TestExit(t *testing.T) { if !Less(1, 2) { os.Exit(0) } }\nfunc TestExitCode(t *testing.T) { if !Less(1, 2) { os.Exit(5) } }\n",
	}
	dir := tree(t, files)
	mutations := []mutation{
		{"m/a.go", "a < b", "a > b", ".", "TestLess"}, {"m/a.go", "a < b", "a <= b", ".", "TestLess"}, {"m/a.go", "a < b", "a <", ".", "TestLess"},
		{"m/a.go", "a == b", "a > b", ".", "TestLess"}, {"m/a.go", "a < b", "a > b", ".", "TestNone"}, {"m/a.go", "a < b", "a <= b", ".", "TestBroken"},
		{"data.txt", "seven", "eight", ".", "TestText"}, {"data.txt", "seven", "seve", ".", "TestLess"}, {"missing.go", "x", "y", ".", "TestLess"},
		{"m/a.go", "a < b", "func() bool { panic(1) }()", ".", "TestLess"}, {"m/a.go", "a < b", "a > b", ".", "TestExitCode"}, {"m/a.go", "a < b", "a > b", "./none", "TestLess"},
	}
	got := mutationRun{tree: dir, scratch: t.TempDir(), module: "m", parallel: 2, run: runProgram}.all(context.Background(), mutations)
	for i, want := range []string{caught, missed, doesNotBuild, notFound, noTests, failsAnyway, caught, missed, notFound, caught, caught, doesNotBuild} {
		if got[i] != want && !strings.HasPrefix(got[i], want+" ") {
			t.Errorf("%v: %s, want %s", mutations[i], got[i], want)
		}
	}
	for name, content := range files {
		if read(t, filepath.Join(dir, name)) != content {
			t.Errorf("%s was left changed", name)
		}
	}
}

func TestMutationsThatCannotRun(t *testing.T) {
	broken := errors.New("go is missing")
	one := mutation{"a.txt", "x", "y", ".", "T"}
	if got := (mutationRun{tree: tree(t, map[string]string{"a.txt": "x"}), run: answers(nil, map[string]error{"go": broken})}).all(context.Background(), []mutation{one, one}); got[0] != "NOT RUN go is missing" || got[1] != got[0] {
		t.Errorf("%q", got)
	}
	// The file cannot be broken, or not be mended.
	fine := outcome{output: "=== RUN T\n"}
	dir := tree(t, map[string]string{"a.txt": "x"})
	path := filepath.Join(dir, "a.txt")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if got := (mutationRun{tree: dir, run: answers(map[string]outcome{"go": fine}, nil)}).one(context.Background(), 0, one); !strings.HasPrefix(got, notRun) {
		t.Errorf("a file that cannot be written: %q", got)
	}
	os.Chmod(path, 0o644)
	if got := (mutationRun{tree: dir, run: func(context.Context, command) (outcome, error) {
		return fine, os.Chmod(path, 0o444)
	}}).one(context.Background(), 0, one); !strings.HasPrefix(got, notRun) {
		t.Errorf("a file that cannot be mended: %q", got)
	}
	os.Chmod(path, 0o644)
	// There is no place for the broken Go file.
	dir = tree(t, map[string]string{"a.go": "x"})
	if got := (mutationRun{tree: dir, scratch: filepath.Join(dir, "missing")}).one(context.Background(), 0, mutation{"a.go", "x", "y", ".", "T"}); !strings.HasPrefix(got, notRun) {
		t.Errorf("no temporary folder: %q", got)
	}
}

func TestCopyTree(t *testing.T) {
	from := tree(t, map[string]string{"a.txt": "1", "b/c.txt": "2", ".git/config": "3", "b/.git": "gitdir: elsewhere"})
	to := filepath.Join(t.TempDir(), "new")
	if err := copyTree(from, to); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(to, "a.txt")) != "1" || read(t, filepath.Join(to, "b", "c.txt")) != "2" {
		t.Error("the content differs")
	}
	for _, name := range []string{".git", "b/.git"} {
		if _, err := os.Stat(filepath.Join(to, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was copied: %v", name, err)
		}
	}
	if err := copyTree(filepath.Join(from, "missing"), to); err == nil {
		t.Error("a missing tree was copied")
	}
	for _, inside := range []string{from, filepath.Join(from, "b", "new"), filepath.Join(from, "..new", "x")} {
		if err := copyTree(from, inside); err == nil || !strings.Contains(err.Error(), "into itself") {
			t.Errorf("copied to %s: %v", inside, err)
		}
	}
	if _, err := os.Stat(filepath.Join(from, "b", "new")); err == nil {
		t.Error("a part was copied into the tree")
	}
	// A neighbour with a longer name is not inside.
	if err := copyTree(from, from+"-neighbour"); err != nil {
		t.Error(err)
	}
	if err := copyTree(from, filepath.Join(to, "a.txt", "x")); err == nil {
		t.Error("copied into a file")
	}
}
