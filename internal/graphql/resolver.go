package graphql

import (
	"github.com/99designs/gqlgen/graphql"
	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/graphql/helpers"
	"github.com/buildbarn/bb-portal/internal/graphql/testhealth"
	"github.com/buildbarn/bb-portal/internal/graphql/testinsights"
	"github.com/buildbarn/bb-storage/pkg/util"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// This file will not be regenerated automatically.
//
// It serves as dependency injection for your app, add any dependencies you require here.

// The Resolver Type for DI
type Resolver struct {
	db         database.Client
	insights   *testinsights.Service
	testHealth *testhealth.Service
}

// NewSchema creates a graphql executable schema.
func NewSchema(db database.Client, testHealthConfig testhealth.ServiceConfig) graphql.ExecutableSchema {
	return NewExecutableSchema(Config{
		Resolvers: &Resolver{
			db:         db,
			insights:   testinsights.NewService(db),
			testHealth: testhealth.NewService(db, testHealthConfig),
		},
	})
}

// targetDBIDFromGraphQLID decodes the GraphQL ID of a Target into its
// database ID.
func targetDBIDFromGraphQLID(id string) (int64, error) {
	objType, dbID, err := helpers.GraphQLTypeAndIntIDFromID(id)
	if err != nil {
		return 0, util.StatusWrapWithCode(err, codes.InvalidArgument, "Failed to parse graphql ID")
	}
	if objType != "Target" {
		return 0, status.Errorf(codes.InvalidArgument, "Expected the ID of a Target, got the ID of a %s", objType)
	}
	return dbID, nil
}

// intOrZero returns the value of an optional integer argument, or zero to
// select the default.
func intOrZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}
