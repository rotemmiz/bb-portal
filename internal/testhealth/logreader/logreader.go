// Package logreader opens Bazel test logs stored in a Content Addressable
// Storage for reading. Readers never write to the CAS and never set
// read_limit or read_offset, as older servers reject them; the byte cap is
// enforced client-side by Capped, which cancels the underlying stream.
package logreader

import (
	"context"
	"errors"
	"io"

	remoteexecution "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
)

// ErrNotFound is returned when the requested blob does not exist.
var ErrNotFound = errors.New("log not found")

// Reader opens a blob for streaming reads. Closing the returned
// ReadCloser releases (and cancels) the underlying stream.
type Reader interface {
	Open(ctx context.Context, instanceName string, digestFunction remoteexecution.DigestFunction_Value, hash []byte, sizeBytes int64) (io.ReadCloser, error)
}

type cappedReader struct {
	r         io.Reader
	closer    io.Closer
	remaining int64
}

// Capped returns a ReadCloser that reports EOF after max bytes. Close
// closes the underlying reader, which cancels its stream.
func Capped(r io.ReadCloser, max int64) io.ReadCloser {
	return &cappedReader{r: r, closer: r, remaining: max}
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}

func (c *cappedReader) Close() error { return c.closer.Close() }
