package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// remote is another computer that runs this tool on a copy of a tree.
type remote struct {
	host, key string
	folder    string // a folder there that belongs to this tool; it is emptied
	before    string // shell text in front of the command, for example limits
	target    string // GOOS/GOARCH
	source    string // the folder of this tool's code
	run       runner
}

// call runs a program here and tells anything but success as an error.
func (r remote) call(ctx context.Context, what string, c command) (string, error) {
	got, err := r.run(ctx, c)
	if err == nil && got.code != 0 {
		err = fmt.Errorf("exit code %d", got.code)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w\n%s", what, err, lastLines(got.output, 20))
	}
	return got.output, nil
}

func (r remote) options() []string {
	options := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}
	if r.key != "" {
		options = append(options, "-i", r.key)
	}
	return options
}

func (r remote) ssh(script string) command {
	return command{name: "ssh", args: append(r.options(), r.host, script)}
}

func (r remote) copy(from, to string) command {
	return command{name: "scp", args: append(append([]string{"-q"}, r.options()...), from, to)}
}

// quoted makes one word of the shell from any text.
func quoted(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }

// test sends the tree and this tool, runs "test" there with args, and brings
// the coverage to profile unless that is empty.
func (r remote) test(ctx context.Context, tree, module, profile string, args []string) (outcome, error) {
	system, processor, ok := strings.Cut(r.target, "/")
	if !ok || r.host == "" || strings.HasPrefix(r.host, "-") || !path.IsAbs(r.folder) || path.Clean(r.folder) == "/" {
		return outcome{}, errors.New("remote needs -host, -dir with an absolute folder and -target as system/processor")
	}
	local, err := os.MkdirTemp("", "dev-remote")
	if err != nil {
		return outcome{}, err
	}
	defer os.RemoveAll(local)
	tool, packed := filepath.Join(local, "dev"), filepath.Join(local, "tree.tgz")
	build := command{dir: r.source, env: []string{"GOOS=" + system, "GOARCH=" + processor, "CGO_ENABLED=0"}, name: "go", args: []string{"build", "-o", tool, "."}}
	if _, err := r.call(ctx, "the tool cannot be built", build); err != nil {
		return outcome{}, err
	}
	// What git ignores can be private, and stays here.
	listed, err := r.call(ctx, "the files cannot be listed", command{dir: tree, name: "git", args: []string{"ls-files", "-z", "--cached", "--others", "--exclude-standard"}})
	if err != nil {
		return outcome{}, err
	}
	names := strings.FieldsFunc(listed, func(c rune) bool { return c == 0 })
	if len(names) == 0 {
		return outcome{}, errors.New("there are no files to send")
	}
	if err := pack(tree, names, packed); err != nil {
		return outcome{}, err
	}
	at := quoted(r.folder)
	if _, err := r.call(ctx, "the folder cannot be prepared", r.ssh("rm -rf "+at+" && mkdir -p "+at+"/tree")); err != nil {
		return outcome{}, err
	}
	for _, file := range []string{tool, packed} {
		if _, err := r.call(ctx, "the files cannot be sent", r.copy(file, r.host+":"+r.folder+"/")); err != nil {
			return outcome{}, err
		}
	}
	if _, err := r.call(ctx, "the files cannot be unpacked", r.ssh("cd "+at+" && tar -xzf tree.tgz -C tree && chmod +x dev")); err != nil {
		return outcome{}, err
	}
	words := []string{r.before, at + "/dev", "test", "-module", quoted(path.Join(r.folder, "tree", filepath.ToSlash(module))), "-out", at + "/out"}
	if profile != "" {
		words = append(words, "-profile", at+"/all.cov")
	}
	for _, arg := range args {
		words = append(words, quoted(arg))
	}
	got, err := r.run(ctx, r.ssh(strings.TrimSpace(strings.Join(words, " "))))
	// 1 tells that tests failed: their coverage is still of use.
	if err != nil || got.code > 1 || profile == "" {
		return got, err
	}
	_, err = r.call(ctx, "the coverage cannot be fetched", r.copy(r.host+":"+r.folder+"/all.cov", profile))
	return got, err
}

// pack writes files of a tree to a .tgz file. Those that are gone are left out.
func pack(tree string, names []string, to string) (err error) {
	file, err := os.Create(to)
	if err != nil {
		return err
	}
	zipped := gzip.NewWriter(file)
	archive := tar.NewWriter(zipped)
	defer func() { err = errors.Join(err, archive.Close(), zipped.Close(), file.Close()) }()
	for _, name := range names {
		content, err := os.ReadFile(filepath.Join(tree, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		headErr := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Format: tar.FormatPAX})
		_, writeErr := archive.Write(content)
		if err := errors.Join(err, headErr, writeErr); err != nil {
			return err
		}
	}
	return nil
}

// remoteTool is "dev remote": what stands after the flags goes to "dev test"
// on the other computer.
func remoteTool(ctx context.Context, flags *flag.FlagSet, args []string, out io.Writer, run runner) (bool, error) {
	r := remote{run: run}
	flags.StringVar(&r.host, "host", os.Getenv("DEV_REMOTE_HOST"), "user@host")
	flags.StringVar(&r.key, "key", os.Getenv("DEV_REMOTE_KEY"), "file of the ssh key")
	flags.StringVar(&r.folder, "dir", os.Getenv("DEV_REMOTE_DIR"), "folder there; everything in it is deleted")
	flags.StringVar(&r.before, "before", os.Getenv("DEV_REMOTE_BEFORE"), "shell text in front of the command, for limits and environment")
	flags.StringVar(&r.target, "target", "linux/arm64", "system/processor there")
	flags.StringVar(&r.source, "tool", "tools/dev", "folder of this tool's code")
	tree := flags.String("tree", ".", "folder to send")
	module := flags.String("module", "go-service", "folder of go.mod in the tree")
	profile := flags.String("profile", "", "file for the coverage of all parts")
	if err := flags.Parse(args); err != nil {
		return false, err
	}
	got, err := r.test(ctx, *tree, *module, *profile, flags.Args())
	fmt.Fprintln(out, strings.TrimSpace(got.output))
	if err == nil && got.code > 1 {
		err = fmt.Errorf("the tests could not run: exit code %d", got.code)
	}
	return got.code == 0, err
}
