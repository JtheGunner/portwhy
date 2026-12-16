package kill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// confirm writes question to out and reads one line from in. Only "y" and
// "yes" (case-insensitive) count as consent; anything else, including end of
// input, is a no.
//
// A cancelled ctx wins over any answer: confirm ends the open prompt line and
// returns ctx.Err() without waiting for the read. The abandoned read keeps
// consuming in, so nothing may be asked afterwards.
func confirm(ctx context.Context, in io.Reader, out io.Writer, question string) (bool, error) {
	if in == nil || out == nil {
		return false, ErrNotInteractive
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := fmt.Fprint(out, question); err != nil {
		return false, err
	}

	type answer struct {
		line string
		err  error
	}
	read := make(chan answer, 1)
	go func() {
		line, err := readLine(in)
		read <- answer{line, err}
	}()

	var got answer
	select {
	case <-ctx.Done():
	case got = <-read:
	}
	// Checked again: the answer and the cancellation can arrive together.
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintln(out)
		return false, err
	}
	if got.err != nil {
		return false, got.err
	}
	switch strings.ToLower(strings.TrimSpace(got.line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// readLine reads up to the next newline one byte at a time, so that no input
// beyond the line is consumed (a later prompt may read from the same stream).
func readLine(in io.Reader) (string, error) {
	var sb strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := in.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return sb.String(), nil
			}
			sb.WriteByte(buf[0])
		}
		if errors.Is(err, io.EOF) {
			return sb.String(), nil
		}
		if err != nil {
			return "", err
		}
	}
}
