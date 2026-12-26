// Command shall manages requirements in a Git repository.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"unsafe"

	"shall/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "shall:", err)
		os.Exit(cli.ExitFailed)
	}
	code := cli.Run(ctx, cli.Env{
		Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv,
		Terminal: isTerminal(os.Stdout), StdinTerminal: isTerminal(os.Stdin),
	}, os.Args[1:])
	stop()
	os.Exit(code)
}

// isTerminal asks for the terminal attributes, which only a terminal has. A
// check for a character device would also match /dev/null.
func isTerminal(f *os.File) bool {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS,
		uintptr(unsafe.Pointer(&termios)))
	return errno == 0
}
