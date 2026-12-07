// Package shell runs commands in a session's sandbox over the WebSocket of
// the API's exec request, which speaks Kubernetes' exec protocol: a shell in
// a terminal, or a command with this process's input and outputs.
package shell

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"

	"github.com/coder/websocket"
	"github.com/muesli/cancelreader"
)

// The channels of the protocol.
const (
	input       = 0
	output      = 1
	errorOutput = 2
	status      = 3
	resize      = 4
	closing     = 255
)

// Size is the size of a terminal, as the protocol tells it.
type Size struct {
	Width  int `json:"Width"`
	Height int `json:"Height"`
}

// Run passes in, if it is not nil, to the command that runs over conn, and its
// output and error output to out and errs, until the command ends, and
// returns its exit code.
// It tells the command each size that sizes sends, if it is not nil. It
// returns an error if the command does not start, or if the WebSocket closes
// before the command ends, with the reason that it closed for. It closes
// conn.
func Run(ctx context.Context, conn *websocket.Conn, in io.Reader, out, errs io.Writer, sizes <-chan Size) (int, error) {
	ctx, cancel := context.WithCancel(ctx)
	send := func(channel byte, data []byte) error {
		return conn.Write(ctx, websocket.MessageBinary, append([]byte{channel}, data...))
	}
	stopInput := func() {}
	if in != nil {
		stopInput = pass(in, send)
	}
	defer func() {
		cancel()
		conn.CloseNow()
		stopInput()
	}()
	if sizes != nil {
		go func() {
			for {
				select {
				case size := <-sizes:
					told, _ := json.Marshal(size)
					if send(resize, told) != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	code, ended := 0, false
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			var closed websocket.CloseError
			switch {
			case ended:
				return code, nil
			case errors.As(err, &closed) && closed.Reason != "":
				return 0, errors.New(closed.Reason)
			}
			return 0, err
		}
		if len(data) == 0 {
			continue
		}
		switch data[0] {
		case output:
			_, _ = out.Write(data[1:])
		case errorOutput:
			_, _ = errs.Write(data[1:])
		case status:
			if code, err = exitCode(data[1:]); err != nil {
				return 0, err
			}
			ended = true
		}
	}
}

// pass sends the command what in reads, and closes the command's input once
// in ends. The function that it returns stops it: a read that waits is
// cancelled where the input allows it, so that a terminal's next keys go to
// what reads the terminal after the command, such as the terminal UI.
func pass(in io.Reader, send func(byte, []byte) error) func() {
	reader, err := cancelreader.NewReader(in)
	if err != nil {
		reader = unwatched{in}
	}
	reading := make(chan struct{})
	go func() {
		defer close(reading)
		read := make([]byte, 32<<10)
		for {
			n, err := reader.Read(read)
			if n > 0 && send(input, read[:n]) != nil {
				return
			}
			if err != nil {
				if !errors.Is(err, cancelreader.ErrCanceled) {
					_ = send(closing, []byte{input})
				}
				return
			}
		}
	}()
	return func() {
		if reader.Cancel() {
			<-reading
		}
		_ = reader.Close()
	}
}

// unwatched is input that cancelreader does not watch, such as a regular
// file, whose reads do not wait.
type unwatched struct{ io.Reader }

func (unwatched) Cancel() bool { return false }
func (unwatched) Close() error { return nil }

// exitCode returns the exit code of a command that ended as the status, a
// Status of Kubernetes, tells, or an error if the command did not start.
func exitCode(told []byte) (int, error) {
	var ended struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Details struct {
			Causes []struct{ Reason, Message string } `json:"causes"`
		} `json:"details"`
	}
	if err := json.Unmarshal(told, &ended); err != nil {
		return 0, err
	}
	if ended.Status == "Success" {
		return 0, nil
	}
	for _, cause := range ended.Details.Causes {
		if code, err := strconv.Atoi(cause.Message); cause.Reason == "ExitCode" && err == nil {
			return code, nil
		}
	}
	return 0, errors.New(ended.Message)
}
