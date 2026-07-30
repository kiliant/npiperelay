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
	"syscall"
	"time"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const cERROR_PIPE_NOT_CONNECTED syscall.Errno = 233

var (
	poll            = flag.Bool("p", false, "poll until the named pipe exists")
	closeWrite      = flag.Bool("s", false, "send a 0-byte message to the pipe after EOF on stdin")
	closeOnEOF      = flag.Bool("ep", false, "terminate on EOF reading from the pipe, even if there is more data to write")
	closeOnStdinEOF = flag.Bool("ei", false, "terminate on EOF reading from stdin, even if there is more data to write")
	verbose         = flag.Bool("v", false, "verbose output on stderr")
)

func dialPipe(ctx context.Context, path string, poll bool) (io.ReadWriteCloser, error) {
	path, err := normalizePipePath(path)
	if err != nil {
		return nil, err
	}

	path16, err := windows.UTF16FromString(path)
	if err != nil {
		return nil, err
	}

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

		retryable := os.IsNotExist(err) || errors.Is(err, windows.ERROR_PIPE_BUSY)
		if !poll || !retryable {
			return nil, &os.PathError{Path: path, Op: "open", Err: err}
		}

		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func isPipeClosed(err error) bool {
	return errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, cERROR_PIPE_NOT_CONNECTED)
}

func run() error {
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
