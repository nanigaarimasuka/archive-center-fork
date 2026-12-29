package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
)

// command is a program to run in dir, with env added to the environment.
type command struct {
	dir  string
	env  []string
	name string
	args []string
	log  io.Writer // gets the output while the program runs, nil for none
}

// outcome is what a program wrote and how it ended.
type outcome struct {
	output string
	code   int
}

// runner runs a program. An error means that it did not run to its end.
type runner func(context.Context, command) (outcome, error)

func runProgram(ctx context.Context, c command) (outcome, error) {
	program := exec.CommandContext(ctx, c.name, c.args...)
	program.Dir, program.Env = c.dir, append(os.Environ(), c.env...)
	var output bytes.Buffer
	program.Stdout = &output
	if c.log != nil {
		program.Stdout = io.MultiWriter(&output, c.log)
	}
	program.Stderr = program.Stdout
	err := program.Run()
	if ctx.Err() != nil {
		return outcome{output.String(), -1}, ctx.Err()
	}
	if ended, ok := errors.AsType[*exec.ExitError](err); ok {
		return outcome{output.String(), ended.ExitCode()}, nil
	}
	return outcome{output.String(), 0}, err
}
