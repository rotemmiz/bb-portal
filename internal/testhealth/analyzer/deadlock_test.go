package analyzer

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestIsDeadlock(t *testing.T) {
	require.True(t, isDeadlock(fmt.Errorf("write rollups: %w", &pgconn.PgError{Code: "40P01"})))
	require.False(t, isDeadlock(&pgconn.PgError{Code: "23505"}))
	require.False(t, isDeadlock(errors.New("deadlock")))
	require.False(t, isDeadlock(nil))
}
