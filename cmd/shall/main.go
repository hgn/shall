// Command shall manages requirements in a Git repository.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"unsafe"

	"github.com/hgn/shall/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "shall:", err)
		os.Exit(cli.ExitFailed)
	}
	terminal, width := isTerminal(os.Stdout), 0
	if terminal {
		width = columns(os.Stdout)
	}
	code := cli.Run(ctx, cli.Env{
		Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv,
		Terminal: terminal, StdinTerminal: isTerminal(os.Stdin), Width: width,
	}, os.Args[1:])
	stop()
	os.Exit(code)
}

// columns is the width of a terminal, 0 if it does not say.
func columns(f *os.File) int {
	var size struct{ rows, cols, x, y uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ,
		uintptr(unsafe.Pointer(&size)))
	if errno != 0 {
		return 0
	}
	return int(size.cols)
}

// isTerminal asks for the terminal attributes, which only a terminal has. A
// check for a character device would also match /dev/null.
func isTerminal(f *os.File) bool {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS,
		uintptr(unsafe.Pointer(&termios)))
	return errno == 0
}
