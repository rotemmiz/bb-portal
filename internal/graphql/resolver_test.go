package graphql

import (
	"testing"

	"github.com/buildbarn/bb-portal/internal/graphql/helpers"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestTargetDBIDFromGraphQLID(t *testing.T) {
	t.Run("Target", func(t *testing.T) {
		dbID, err := targetDBIDFromGraphQLID(helpers.GraphQLIDFromTypeAndID("Target", 42))
		require.NoError(t, err)
		require.Equal(t, int64(42), dbID)
	})

	t.Run("OtherType", func(t *testing.T) {
		_, err := targetDBIDFromGraphQLID(helpers.GraphQLIDFromTypeAndID("TestSummary", 42))
		require.Equal(t, codes.InvalidArgument, status.Code(err))
		require.ErrorContains(t, err, "TestSummary")
	})

	t.Run("Malformed", func(t *testing.T) {
		for _, id := range []string{"not base64!", "bm9jb2xvbg=="} {
			_, err := targetDBIDFromGraphQLID(id)
			require.Equal(t, codes.InvalidArgument, status.Code(err), id)
		}
	})
}
