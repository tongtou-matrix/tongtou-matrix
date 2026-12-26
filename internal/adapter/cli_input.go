package adapter

import (
	"bytes"
	"fmt"
	"io"
)

// CLIInput lets os/exec close stdin at EOF while preserving broken-pipe
// failures that Cmd.Wait otherwise suppresses on a successful child exit.
func CLIInput(data []byte) io.Reader { return cliInput{bytes.NewReader(data)} }

type cliInput struct{ *bytes.Reader }

func (in cliInput) WriteTo(dst io.Writer) (int64, error) {
	n, err := in.Reader.WriteTo(dst)
	if err != nil {
		return n, fmt.Errorf("incomplete CLI stdin: %w", err)
	}
	return n, nil
}
