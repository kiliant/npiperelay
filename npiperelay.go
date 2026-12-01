//go:build windows

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// errorPipeNotConnected is the Windows error returned when the server end of
// a connected pipe is no longer available. x/sys/windows does not currently
// expose a symbolic constant for it.
const errorPipeNotConnected syscall.Errno = 233

const busyPipeTimeout = 2 * time.Second

var (
	poll            = flag.Bool("p", false, "wait until a missing or busy pipe becomes available")
	closeWrite      = flag.Bool("s", false, "send a zero-length message after standard input reaches EOF")
	closeOnEOF      = flag.Bool("ep", false, "exit when pipe output reaches EOF without waiting for standard input")
	closeOnStdinEOF = flag.Bool("ei", false, "exit when standard input reaches EOF without waiting for pipe output")
	verbose         = flag.Bool("v", false, "log connection and relay lifecycle events to standard error")
)

// dialPipe opens a local Windows named pipe and retries a busy pipe for up to
// busyPipeTimeout. With poll, it retries missing and busy pipes until ctx is done.
func dialPipe(ctx context.Context, path string, poll bool) (io.ReadWriteCloser, error) {
	path, err := normalizePipePath(path)
	if err != nil {
		return nil, err
	}

	path16, err := windows.UTF16FromString(path)
	if err != nil {
		return nil, err
	}

	var busyDeadline time.Time
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		handle, err := windows.CreateFile(
			&path16[0],
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS,
			0,
		)
		if err == nil {
			conn, err := winio.NewOpenFile(handle)
			if err != nil {
				_ = windows.Close(handle)
				return nil, fmt.Errorf("initialize asynchronous pipe I/O: %w", err)
			}
			return conn, nil
		}

		var delay time.Duration
		switch {
		case errors.Is(err, windows.ERROR_PIPE_BUSY):
			delay = 10 * time.Millisecond
			if !poll {
				if busyDeadline.IsZero() {
					busyDeadline = time.Now().Add(busyPipeTimeout)
				}
				remaining := time.Until(busyDeadline)
				if remaining <= 0 {
					return nil, &os.PathError{Path: path, Op: "open", Err: err}
				}
				delay = min(delay, remaining)
			}
		case poll && os.IsNotExist(err):
			delay = 200 * time.Millisecond
		default:
			return nil, &os.PathError{Path: path, Op: "open", Err: err}
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// isPipeClosed reports whether err means the server end of a pipe has closed.
func isPipeClosed(err error) bool {
	return errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, errorPipeNotConnected)
}

// usage prints command syntax and the accepted named-pipe path forms.
func usage() {
	output := flag.CommandLine.Output()
	fmt.Fprintf(output, "Usage: %s [options] PIPE\n\n", filepath.Base(os.Args[0]))
	fmt.Fprintln(output, "Relay standard input and output to a local Windows named pipe.")
	fmt.Fprintln(output, `PIPE must start with //./pipe/ or \\.\pipe\`)
	fmt.Fprintf(output, "Retries a busy pipe for up to %s by default.\n", busyPipeTimeout)
	fmt.Fprintln(output)
	fmt.Fprintln(output, "Options:")
	flag.PrintDefaults()
}

// run parses the command line, connects to the requested pipe, and relays data
// until both streams finish, an early-exit option applies, or a signal arrives.
func run() error {
	flag.Usage = usage
	flag.Parse()
	args := flag.Args()
	if len(args) != 1 {
		flag.Usage()
		return fmt.Errorf("expected exactly one named pipe path")
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	if *verbose {
		log.Println("connecting to", args[0])
	}

	conn, err := dialPipe(ctx, args[0], *poll)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}

	if *verbose {
		log.Println("connected")
	}

	relayErr := relay(ctx, conn, os.Stdin, os.Stdout, relayOptions{
		closeWrite:         *closeWrite,
		closeOnEOF:         *closeOnEOF,
		closeOnStdinEOF:    *closeOnStdinEOF,
		verbose:            *verbose,
		isConnectionClosed: isPipeClosed,
	})
	closeErr := conn.Close()
	if relayErr != nil {
		return relayErr
	}
	if closeErr != nil {
		return fmt.Errorf("close pipe failed: %w", closeErr)
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Println(err)
		os.Exit(1)
	}
}
