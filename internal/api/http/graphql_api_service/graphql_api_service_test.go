package graphqlapiservice

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGzipUnlessZstd(t *testing.T) {
	body := strings.Repeat(`{"data":"x"}`, 1000)
	handler := gzipUnlessZstd(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	encodingFor := func(acceptEncoding string) string {
		req := httptest.NewRequest(http.MethodPost, "/graphql", nil)
		req.Header.Set("Accept-Encoding", acceptEncoding)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Header().Get("Content-Encoding")
	}

	require.Equal(t, "gzip", encodingFor("gzip, deflate, br"))
	// zstd is left to the server-wide middleware.
	require.Equal(t, "", encodingFor("gzip, deflate, br, zstd"))
	require.Equal(t, "", encodingFor(""))
}
