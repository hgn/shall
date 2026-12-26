package gitx

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/hgn/shall/internal/history"
)

// Objects reads objects through one git process, however many are asked for.
type Objects struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr bytes.Buffer
}

// Objects starts the process. Close ends it.
func (r Repo) Objects(ctx context.Context) (*Objects, error) {
	// Replacement objects would let the history be other than it is.
	o := &Objects{cmd: exec.CommandContext(ctx, "git", "-C", r.Dir, "--no-replace-objects",
		"cat-file", "--batch")}
	o.cmd.Stderr = &o.stderr
	stdin, err := o.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := o.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	o.stdin, o.stdout = stdin, bufio.NewReader(stdout)
	if err := o.cmd.Start(); err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	return o, nil
}

// Get returns the kind and the content of an object.
func (o *Objects) Get(id string) (string, []byte, error) {
	fail := func(err error) (string, []byte, error) {
		return "", nil, fmt.Errorf("git cat-file %s: %w %s", id, err,
			strings.TrimSpace(o.stderr.String()))
	}
	if _, err := io.WriteString(o.stdin, id+"\n"); err != nil {
		return fail(err)
	}
	header, err := o.stdout.ReadString('\n')
	if err != nil {
		return fail(err)
	}
	fields := strings.Fields(header)
	if len(fields) == 2 && fields[1] == "missing" {
		return "", nil, history.ErrMissing
	}
	if len(fields) != 3 {
		return fail(fmt.Errorf("unexpected header %q", header))
	}
	size, err := strconv.Atoi(fields[2])
	if err != nil {
		return fail(err)
	}
	data := make([]byte, size+1) // followed by a newline
	if _, err := io.ReadFull(o.stdout, data); err != nil {
		return fail(err)
	}
	return fields[1], data[:size], nil
}

// Close ends the process.
func (o *Objects) Close() error {
	if err := o.stdin.Close(); err != nil {
		return err
	}
	// Git must not block on output that was not read after an error.
	if _, err := io.Copy(io.Discard, o.stdout); err != nil {
		return err
	}
	return o.cmd.Wait()
}
