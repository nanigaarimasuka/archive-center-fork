package main

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
)

// block is a part of a Go file that is covered as a whole.
type block struct {
	from, to, statements int
	covered              bool
}

// coverage holds the blocks of each file. A block that several test runs
// report is covered if one of them ran it.
type coverage map[string]map[string]block

// read adds a coverage profile, or several one after the other.
func (c coverage) read(profile io.Reader) error {
	lines := bufio.NewScanner(profile)
	for number := 1; lines.Scan(); number++ {
		line := strings.TrimSpace(lines.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		file, place, one, err := parseBlock(line)
		if err != nil {
			return fmt.Errorf("line %d: %w", number, err)
		}
		if c[file] == nil {
			c[file] = map[string]block{}
		}
		one.covered = one.covered || c[file][place].covered
		c[file][place] = one
	}
	return lines.Err()
}

func (c coverage) readFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := c.read(file); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// String is the coverage as a profile.
func (c coverage) String() string {
	var text strings.Builder
	text.WriteString("mode: set\n")
	for _, file := range slices.Sorted(maps.Keys(c)) {
		for _, place := range slices.Sorted(maps.Keys(c[file])) {
			one, count := c[file][place], 0
			if one.covered {
				count = 1
			}
			fmt.Fprintf(&text, "%s:%s %d %d\n", file, place, one.statements, count)
		}
	}
	return text.String()
}

// parseBlock reads "path/file.go:12.3,14.5 2 1".
func parseBlock(line string) (file, place string, b block, err error) {
	bad := func() (string, string, block, error) {
		return "", "", block{}, fmt.Errorf("no coverage line: %q", line)
	}
	colon := strings.LastIndex(line, ":")
	if colon < 1 {
		return bad()
	}
	fields := strings.Fields(line[colon+1:])
	if len(fields) != 3 {
		return bad()
	}
	start, end, ok := strings.Cut(fields[0], ",")
	if !ok {
		return bad()
	}
	numbers := make([]int, 4)
	for i, text := range []string{start, end, fields[1], fields[2]} {
		if i < 2 {
			text, _, _ = strings.Cut(text, ".")
		}
		if numbers[i], err = strconv.Atoi(text); err != nil || numbers[i] < 0 {
			return bad()
		}
	}
	return line[:colon], fields[0], block{numbers[0], numbers[1], numbers[2], numbers[3] > 0}, nil
}

type fileCoverage struct {
	file              string
	statements, tests int // all of them, and those that tests run
}

func (f fileCoverage) missing() int { return f.statements - f.tests }

func (f fileCoverage) String() string {
	return fmt.Sprintf("%6d of %6d untested %6s  %s", f.missing(), f.statements, percent(f.tests, f.statements), f.file)
}

// percent never rounds up to 100%.
func percent(part, whole int) string {
	if whole == 0 || part == whole {
		return "100%"
	}
	return fmt.Sprintf("%d.%d%%", part*100/whole, part*1000/whole%10)
}

// files lists the files whose path holds filter, the least tested first, and
// their sum.
func (c coverage) files(filter string) ([]fileCoverage, fileCoverage) {
	all, sum := []fileCoverage{}, fileCoverage{file: "total"}
	for file, blocks := range c {
		if !strings.Contains(file, filter) {
			continue
		}
		one := fileCoverage{file: file}
		for _, b := range blocks {
			one.statements += b.statements
			if b.covered {
				one.tests += b.statements
			}
		}
		sum.statements += one.statements
		sum.tests += one.tests
		all = append(all, one)
	}
	slices.SortFunc(all, func(a, b fileCoverage) int {
		return cmp.Or(b.missing()-a.missing(), strings.Compare(a.file, b.file))
	})
	return all, sum
}

// untested are the lines of a file in blocks that no test runs.
func (c coverage) untested(file string) []int {
	lines := map[int]bool{}
	for _, b := range c[file] {
		if !b.covered && b.statements > 0 {
			for line := b.from; line <= b.to; line++ {
				lines[line] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(lines))
}

// showUntested prints the untested lines of a source file under the function
// they are in.
func showUntested(out io.Writer, source string, lines []int) {
	function, shown := "", ""
	for number, text := range strings.Split(source, "\n") {
		if strings.HasPrefix(text, "func ") {
			function = text
		}
		if _, untested := slices.BinarySearch(lines, number+1); !untested {
			continue
		}
		if function != shown {
			fmt.Fprintln(out, "##", strings.TrimSpace(function))
			shown = function
		}
		fmt.Fprintf(out, "%d %s\n", number+1, strings.TrimRight(text, "\r"))
	}
}
