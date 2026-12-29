package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestCoverageOfSeveralRuns(t *testing.T) {
	c := coverage{}
	for _, profile := range []string{
		"mode: set\nm/a.go:1.2,3.4 2 0\nm/a.go:5.1,6.1 1 0\n\nm/b.go:1.1,1.9 4 1\n",
		"mode: atomic\nm/a.go:1.2,3.4 2 9\nm/a.go:5.1,6.1 1 0\nmode: set\nC:/x/c.go:1.1,2.2 0 0\n",
		"m/a.go:1.2,3.4 2 0\n", // not run here, but before
	} {
		if err := c.read(strings.NewReader(profile)); err != nil {
			t.Fatal(err)
		}
	}
	files, sum := c.files("")
	if want := []fileCoverage{{"m/a.go", 3, 2}, {"C:/x/c.go", 0, 0}, {"m/b.go", 4, 4}}; !reflect.DeepEqual(files, want) || sum != (fileCoverage{"total", 7, 6}) {
		t.Errorf("files %v, sum %v", files, sum)
	}
	if files, sum := c.files("b.go"); len(files) != 1 || sum.statements != 4 {
		t.Errorf("only b: %v %v", files, sum)
	}
	if got := c.untested("m/a.go"); !reflect.DeepEqual(got, []int{5, 6}) {
		t.Errorf("untested %v", got)
	}
	if got := c.untested("C:/x/c.go"); len(got) != 0 {
		t.Errorf("a block without statements: %v", got)
	}
	short := coverage{}
	if err := short.read(strings.NewReader("a:1.1,2.2 3 0\nb:1.1,2.2 1 0\nc:1.1,2.2 2 0\nd:1.1,2.2 2 0")); err != nil {
		t.Fatal(err)
	}
	if files, _ := short.files(""); len(files) != 4 || files[0].file+files[1].file+files[2].file+files[3].file != "acdb" {
		t.Errorf("the most untested is not first: %v", files)
	}
	again := coverage{}
	if err := again.read(strings.NewReader(c.String())); err != nil || !reflect.DeepEqual(again, c) {
		t.Errorf("written and read: %v %v", again, err)
	}
	check(t, "line", fileCoverage{"m/a.go", 3, 2}.String(), "1 of", "3 untested", "66.6%  m/a.go")
}

func TestBrokenCoverage(t *testing.T) {
	for _, line := range []string{"x", ":1.1,2.2 1 1", "a.go:1.1,2.2 1", "a.go:1.1 1 1", "a.go:x.1,2.2 1 1", "a.go:1.1,2.2 x 1", "a.go:1.1,2.2 1 -1", "a.go:1.1,2.2 1 1 1", "a.go:1.1,2.2 1.5 1"} {
		if err := (coverage{}).read(strings.NewReader("mode: set\n" + line)); err == nil || !strings.Contains(err.Error(), "line 2: no coverage line") {
			t.Errorf("%q: %v", line, err)
		}
	}
	broken := errors.New("read error")
	if err := (coverage{}).read(iotest.ErrReader(broken)); !errors.Is(err, broken) {
		t.Error(err)
	}
	if err := (coverage{}).readFile("missing.out"); err == nil {
		t.Error("a missing file was read")
	}
}

func TestPercentNeverRoundsUp(t *testing.T) {
	for _, tc := range []struct {
		part, whole int
		want        string
	}{{0, 0, "100%"}, {5, 5, "100%"}, {0, 5, "0.0%"}, {9999, 10000, "99.9%"}, {1, 3, "33.3%"}} {
		if got := percent(tc.part, tc.whole); got != tc.want {
			t.Errorf("%d of %d: %s", tc.part, tc.whole, got)
		}
	}
}

func TestShowUntested(t *testing.T) {
	var out strings.Builder
	showUntested(&out, "package a\r\nfunc A() {\r\n\tx()\r\n\ty()\r\n}\r\nfunc B() { z() }\r\n", []int{1, 3, 4, 6})
	if want := "1 package a\n## func A() {\n3 \tx()\n4 \ty()\n## func B() { z() }\n6 func B() { z() }\n"; out.String() != want {
		t.Errorf("%q", out.String())
	}
}
