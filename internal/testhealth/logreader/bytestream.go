package logreader

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	remoteexecution "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/genproto/googleapis/bytestream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type byteStreamReader struct {
	client bytestream.ByteStreamClient
}

// NewByteStreamReader returns a Reader that reads blobs with the plain
// REv2 google.bytestream.ByteStream/Read API.
func NewByteStreamReader(conn grpc.ClientConnInterface) Reader {
	return &byteStreamReader{client: bytestream.NewByteStreamClient(conn)}
}

// legacyDigestFunctions are the digest functions that REv2 requires to be
// left out of resource names: servers infer them from the hash length.
var legacyDigestFunctions = map[remoteexecution.DigestFunction_Value]bool{
	remoteexecution.DigestFunction_UNKNOWN: true,
	remoteexecution.DigestFunction_MD5:     true,
	remoteexecution.DigestFunction_MURMUR3: true,
	remoteexecution.DigestFunction_SHA1:    true,
	remoteexecution.DigestFunction_SHA256:  true,
	remoteexecution.DigestFunction_SHA384:  true,
	remoteexecution.DigestFunction_SHA512:  true,
	remoteexecution.DigestFunction_VSO:     true,
}

func resourceName(instanceName string, fn remoteexecution.DigestFunction_Value, hash []byte, size int64) string {
	var sb strings.Builder
	if instanceName != "" {
		sb.WriteString(strings.Trim(instanceName, "/"))
		sb.WriteString("/")
	}
	sb.WriteString("blobs/")
	if !legacyDigestFunctions[fn] {
		sb.WriteString(strings.ToLower(fn.String()))
		sb.WriteString("/")
	}
	fmt.Fprintf(&sb, "%s/%d", hex.EncodeToString(hash), size)
	return sb.String()
}

func (b *byteStreamReader) Open(ctx context.Context, instanceName string, fn remoteexecution.DigestFunction_Value, hash []byte, size int64) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	stream, err := b.client.Read(ctx, &bytestream.ReadRequest{
		ResourceName: resourceName(instanceName, fn, hash, size),
	})
	if err != nil {
		cancel()
		return nil, mapErr(err)
	}
	r := &streamReader{stream: stream, cancel: cancel}
	// Receive the first message eagerly so that NOT_FOUND surfaces from Open.
	if err := r.fill(); err != nil && err != io.EOF {
		cancel()
		return nil, err
	}
	return r, nil
}

func mapErr(err error) error {
	if status.Code(err) == codes.NotFound {
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return err
}

type streamReader struct {
	stream bytestream.ByteStream_ReadClient
	cancel context.CancelFunc
	buf    []byte
	err    error
}

func (s *streamReader) fill() error {
	for len(s.buf) == 0 {
		if s.err != nil {
			return s.err
		}
		resp, err := s.stream.Recv()
		if err != nil {
			if err != io.EOF {
				err = mapErr(err)
			}
			s.err = err
			return err
		}
		s.buf = resp.Data
	}
	return nil
}

func (s *streamReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := s.fill(); err != nil {
		return 0, err
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	return n, nil
}

func (s *streamReader) Close() error {
	s.cancel()
	return nil
}
