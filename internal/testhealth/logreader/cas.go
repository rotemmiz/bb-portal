package logreader

import (
	"context"
	"encoding/hex"
	"io"

	remoteexecution "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type casReader struct {
	readInfo cas.ReadInfo
}

// NewCASReader returns a Reader backed by bb-storage's chunked CAS API,
// using the same cas.ReadInfo that the file server uses. It is read-only.
func NewCASReader(readInfo cas.ReadInfo) Reader {
	return &casReader{readInfo: readInfo}
}

type casStream struct {
	io.Reader
	cancel context.CancelFunc
}

func (c *casStream) Close() error {
	c.cancel()
	return nil
}

func (c *casReader) Open(ctx context.Context, instanceName string, fn remoteexecution.DigestFunction_Value, hash []byte, size int64) (io.ReadCloser, error) {
	in, err := digest.NewInstanceName(instanceName)
	if err != nil {
		return nil, err
	}
	df, err := in.GetDigestFunction(fn, 0)
	if err != nil {
		return nil, err
	}
	d, err := df.NewDigest(hex.EncodeToString(hash), size)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	params, err := c.readInfo.CDCParametersFetcher.FetchCDCParameters(ctx, in)
	if err != nil {
		cancel()
		return nil, mapCASErr(err)
	}
	r, err := cas.GetReader(ctx, c.readInfo.ChunkBytesReader, c.readInfo.ChunkMappingFetcher, params, d, 0)
	if err != nil {
		cancel()
		return nil, mapCASErr(err)
	}
	return &casStream{Reader: r, cancel: cancel}, nil
}

func mapCASErr(err error) error {
	if status.Code(err) == codes.NotFound {
		return mapErr(err)
	}
	return err
}
