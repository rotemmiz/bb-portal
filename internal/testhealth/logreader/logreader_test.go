package logreader_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	remoteexecution "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-portal/internal/testhealth/logreader"
	"github.com/buildbarn/bb-storage/pkg/cas"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/bytestream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type fakeServer struct {
	bytestream.UnimplementedByteStreamServer
	mu       sync.Mutex
	requests []*bytestream.ReadRequest
	handler  func(req *bytestream.ReadRequest, stream bytestream.ByteStream_ReadServer) error
}

func (f *fakeServer) Read(req *bytestream.ReadRequest, stream bytestream.ByteStream_ReadServer) error {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	return f.handler(req, stream)
}

func (f *fakeServer) lastRequest() *bytestream.ReadRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1]
}

func start(t *testing.T, srv *fakeServer) logreader.Reader {
	lis := bufconn.Listen(1 << 20)
	s := grpc.NewServer()
	bytestream.RegisterByteStreamServer(s, srv)
	go s.Serve(lis)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(); s.Stop() })
	return logreader.NewByteStreamReader(conn)
}

var hash = bytes.Repeat([]byte{0xab}, 32)

const hashHex = "abababababababababababababababababababababababababababababababab"

func TestByteStreamReads(t *testing.T) {
	srv := &fakeServer{handler: func(_ *bytestream.ReadRequest, st bytestream.ByteStream_ReadServer) error {
		for _, c := range []string{"hello ", "big ", "world"} {
			if err := st.Send(&bytestream.ReadResponse{Data: []byte(c)}); err != nil {
				return err
			}
		}
		return nil
	}}
	r := start(t, srv)
	rc, err := r.Open(context.Background(), "inst", remoteexecution.DigestFunction_SHA256, hash, 15)
	require.NoError(t, err)
	defer rc.Close()
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.Equal(t, "hello big world", string(data))
}

func TestCapCancelsStream(t *testing.T) {
	cancelled := make(chan struct{})
	srv := &fakeServer{handler: func(_ *bytestream.ReadRequest, st bytestream.ByteStream_ReadServer) error {
		chunk := make([]byte, 64<<10)
		for {
			if err := st.Send(&bytestream.ReadResponse{Data: chunk}); err != nil {
				close(cancelled)
				return err
			}
		}
	}}
	r := start(t, srv)
	rc, err := r.Open(context.Background(), "", remoteexecution.DigestFunction_SHA256, hash, 1<<40)
	require.NoError(t, err)
	capped := logreader.Capped(rc, 1<<20)
	data, err := io.ReadAll(capped)
	require.NoError(t, err)
	require.Len(t, data, 1<<20)
	require.NoError(t, capped.Close())
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("server did not observe cancellation")
	}
}

func TestNotFound(t *testing.T) {
	srv := &fakeServer{handler: func(*bytestream.ReadRequest, bytestream.ByteStream_ReadServer) error {
		return status.Error(codes.NotFound, "nope")
	}}
	r := start(t, srv)
	rc, err := r.Open(context.Background(), "inst", remoteexecution.DigestFunction_SHA256, hash, 5)
	if err == nil {
		_, err = io.ReadAll(rc)
		rc.Close()
	}
	require.True(t, errors.Is(err, logreader.ErrNotFound), "got %v", err)
}

func TestNoReadLimitSent(t *testing.T) {
	srv := &fakeServer{handler: func(_ *bytestream.ReadRequest, st bytestream.ByteStream_ReadServer) error {
		return st.Send(&bytestream.ReadResponse{Data: []byte("x")})
	}}
	r := start(t, srv)
	rc, err := r.Open(context.Background(), "inst", remoteexecution.DigestFunction_SHA256, hash, 1)
	require.NoError(t, err)
	_, _ = io.ReadAll(logreader.Capped(rc, 10))
	req := srv.lastRequest()
	require.Zero(t, req.ReadLimit)
	require.Zero(t, req.ReadOffset)
}

func TestResourceNameDigestFunctions(t *testing.T) {
	cases := []struct {
		inst string
		fn   remoteexecution.DigestFunction_Value
		hash []byte
		want string
	}{
		{"inst", remoteexecution.DigestFunction_SHA256, hash, "inst/blobs/" + hashHex + "/7"},
		{"", remoteexecution.DigestFunction_SHA256, hash, "blobs/" + hashHex + "/7"},
		// REv2: legacy digest functions are inferred from the hash
		// length and must not be named.
		{"a/b", remoteexecution.DigestFunction_SHA1, hash[:20], "a/b/blobs/" + hashHex[:40] + "/7"},
		{"inst", remoteexecution.DigestFunction_MD5, hash[:16], "inst/blobs/" + hashHex[:32] + "/7"},
		{"inst", remoteexecution.DigestFunction_SHA384, hash[:1], "inst/blobs/ab/7"},
		{"inst", remoteexecution.DigestFunction_BLAKE3, hash, "inst/blobs/blake3/" + hashHex + "/7"},
		{"inst", remoteexecution.DigestFunction_SHA256TREE, hash, "inst/blobs/sha256tree/" + hashHex + "/7"},
	}
	for _, c := range cases {
		srv := &fakeServer{handler: func(*bytestream.ReadRequest, bytestream.ByteStream_ReadServer) error { return nil }}
		r := start(t, srv)
		rc, err := r.Open(context.Background(), c.inst, c.fn, c.hash, 7)
		require.NoError(t, err)
		_, _ = io.ReadAll(rc)
		rc.Close()
		require.Equal(t, c.want, srv.lastRequest().ResourceName)
	}
}

type fakeChunks map[string][]byte

func (f fakeChunks) Read(_ context.Context, d digest.Digest) ([]byte, error) {
	if b, ok := f[d.GetHashString()]; ok {
		return b, nil
	}
	return nil, status.Error(codes.NotFound, "no chunk")
}

type fakeCDC struct{}

func (fakeCDC) FetchCDCParameters(context.Context, digest.InstanceName) (*remoteexecution.RepMaxCdcParams, error) {
	return &remoteexecution.RepMaxCdcParams{MinChunkSizeBytes: 1 << 20}, nil
}

// TestCASReaderSingleChunk covers the single-chunk path of the chunked
// CAS. Multi-chunk blobs need a chunk mapping store and are not covered.
func TestCASReaderSingleChunk(t *testing.T) {
	d := digest.MustNewDigest("inst", remoteexecution.DigestFunction_SHA256, hashHex, 5)
	r := logreader.NewCASReader(cas.ReadInfo{
		ChunkBytesReader:     fakeChunks{hashHex: []byte("hello")},
		CDCParametersFetcher: fakeCDC{},
	})
	rc, err := r.Open(context.Background(), d.GetInstanceName().String(), remoteexecution.DigestFunction_SHA256, hash, 5)
	require.NoError(t, err)
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	require.Equal(t, "hello", string(data))

	_, err = r.Open(context.Background(), "inst", remoteexecution.DigestFunction_SHA256, bytes.Repeat([]byte{1}, 32), 5)
	require.ErrorIs(t, err, logreader.ErrNotFound)
}
