package integrationtest

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"sort"
	"testing"
	"time"

	gqlgen "github.com/99designs/gqlgen/graphql"
	"github.com/buildbarn/bb-portal/ent/gen/ent/bazelinvocation"
	"github.com/buildbarn/bb-portal/ent/gen/ent/testhealthscan"
	"github.com/buildbarn/bb-portal/internal/api/http/bepuploader"
	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/buildeventrecorder"
	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/embedded"
	"github.com/buildbarn/bb-portal/internal/graphql"
	"github.com/buildbarn/bb-portal/internal/graphql/testhealth"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/buildbarn/bb-portal/internal/testhealth/sources"
	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/buildbarn/bb-portal/pkg/authmetadataextraction"
	"github.com/buildbarn/bb-portal/pkg/proto/configuration/bb_portal"
	"github.com/buildbarn/bb-storage/pkg/auth"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/jmespath"
	jmespath_config "github.com/buildbarn/bb-storage/pkg/proto/configuration/jmespath"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

var dbProvider *embedded.DatabaseProvider

func TestMain(m *testing.M) {
	var err error
	dbProvider, err = embedded.NewDatabaseProvider(os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Could not start embedded DB: %v\n", err)
		os.Exit(1)
	}
	defer dbProvider.Cleanup()
	m.Run()
}

func setupTestBepUploader(t *testing.T, db database.Client, testCase testCase) *bepuploader.BepUploader {
	dataExtractors := &buildeventrecorder.DataExtractors{
		AuthMetadataExtractors:      nil,
		InvocationMetadataExtractor: nil,
	}
	if testCase.dataExtractors != nil && testCase.dataExtractors.authMetadataExtractors != nil {
		authMetadataExtractors, err := authmetadataextraction.AuthMetadataExtractorsFromConfiguration(testCase.dataExtractors.authMetadataExtractors, nil)
		require.NoError(t, err)
		dataExtractors.AuthMetadataExtractors = authMetadataExtractors
	}
	if testCase.dataExtractors != nil && testCase.dataExtractors.invocationMetadataExtractor != nil {
		invocationMetadataExtractor, err := jmespath.NewExpressionFromConfiguration(testCase.dataExtractors.invocationMetadataExtractor, nil, clock.SystemClock)
		require.NoError(t, err)
		dataExtractors.InvocationMetadataExtractor = invocationMetadataExtractor
	}

	authorizer := auth.NewStaticAuthorizer(func(in digest.InstanceName) bool { return true })
	besConfig := &bb_portal.BuildEventStreamService{
		SaveDataLevel: testCase.saveDataLevel,
		BuildKey:      testCase.buildKey,
	}

	bepUploader, err := bepuploader.NewBepUploader(db, besConfig, authorizer, dataExtractors, nil, nil, noop.NewTracerProvider())
	require.NoError(t, err)
	return bepUploader
}

// testHealthNow is the time the test health queries are answered at. The
// seeded rollups fall on the days before it.
var testHealthNow = time.Date(2025, 3, 20, 12, 0, 0, 0, time.UTC)

var testHealthConfig = testhealth.ServiceConfig{
	PageDefaultSource: "main",
	LogScanning:       true,
	// Low enough for the few labels of the BEP files to share a
	// fingerprint.
	SharedMinTargets: 2,
	// Every invocation is of the seeded source.
	Classifier: sources.Classifier{Default: "main"},
	Now:        func() time.Time { return testHealthNow },
}

// seededInvocation is an invocation whose tests are written to the test
// health rollups daysAgo days before testHealthNow.
type seededInvocation struct {
	bepFile bepFile
	daysAgo int
}

// seedTestHealth writes test health rollups of the given invocations, as
// the analyzer would. All attempts count as uncached, so that every label
// of the BEP files gets a rollup. Every label gets a fingerprint shared by
// all labels, and the first label of each invocation also a bad one of its
// own.
func seedTestHealth(invocations ...seededInvocation) func(ctx context.Context, t *testing.T, db database.Client) {
	return func(ctx context.Context, t *testing.T, db database.Client) {
		ctx = dbauthservice.NewContextWithDbAuthServiceBypass(ctx)
		shared := extract.Finding{
			Hash:       [16]byte{1},
			Kind:       extract.KindError,
			Message:    "connection to <HOST> refused",
			Count:      2,
			RetryLines: 1,
			Excerpt:    "ERROR: connection to localhost:1234 refused",
		}
		specific := extract.Finding{
			Hash:          [16]byte{2},
			Kind:          extract.KindException,
			ExceptionType: "NullPointerException",
			Message:       "value is <N>",
			TopFrame:      "example.Widget.render",
			Bad:           true,
			Count:         1,
			Excerpt:       "NullPointerException: value is 0\n\tat example.Widget.render",
		}
		for _, seeded := range invocations {
			invocationID := uuid.MustParse(seeded.bepFile.invocationID)
			inv, err := db.Ent().BazelInvocation.Query().Where(bazelinvocation.InvocationID(invocationID)).Only(ctx)
			require.NoError(t, err)
			attempts, err := db.Sqlc().ListInvocationTestAttempts(ctx, inv.ID)
			require.NoError(t, err)
			for i := range attempts {
				attempts[i].Cached = false
			}
			rollups := store.BuildRollups(attempts)
			labels := make([]string, 0, len(rollups))
			for label := range rollups {
				labels = append(labels, label)
			}
			sort.Strings(labels)
			findings := map[string][]store.LogFindings{}
			for j, label := range labels {
				logFindings := store.LogFindings{Digest: "0123abcd-10", Findings: []extract.Finding{shared}}
				if j == 0 {
					logFindings.Findings = append(logFindings.Findings, specific)
				}
				findings[label] = []store.LogFindings{logFindings}
				for _, a := range attempts {
					if a.Label == label {
						rollups[label].AddLog(a, extract.Result{ErrorLines: 2, Exceptions: len(logFindings.Findings) - 1})
						break
					}
				}
			}
			day := testHealthNow.AddDate(0, 0, -seeded.daysAgo)
			require.NoError(t, (&store.Store{}).WriteInvocation(ctx, db, day, "main", rollups, findings, invocationID))
			// As the analyzer leaves it: started on that day, with a
			// completed scan. An invocation seeded twice keeps its
			// last day.
			require.NoError(t, db.Ent().BazelInvocation.UpdateOne(inv).SetStartedAt(day).Exec(ctx))
			scanned, err := db.Ent().TestHealthScan.Query().Where(testhealthscan.HasBazelInvocationWith(bazelinvocation.ID(inv.ID))).Exist(ctx)
			require.NoError(t, err)
			if !scanned {
				require.NoError(t, db.Ent().TestHealthScan.Create().
					SetBazelInvocation(inv).
					SetState(testhealthscan.StateDone).
					SetClaimedAt(day).
					SetClaimedBy("seed").
					SetCompletedAt(day).
					Exec(ctx))
			}
		}
	}
}

func startGraphqlHTTPServer(t *testing.T, db database.Client) *httptest.Server {
	srv := graphql.NewGraphqlHandler(db, trace.NewNoopTracerProvider(), testHealthConfig)

	// Bypass DB auth service for integration tests.
	srv.AroundOperations(func(ctx context.Context, next gqlgen.OperationHandler) gqlgen.ResponseHandler {
		return next(dbauthservice.NewContextWithDbAuthServiceBypass(ctx))
	})

	server := httptest.NewServer(srv)
	t.Cleanup(func() { server.Close() })
	return server
}

func checkIfErrorMatches(t *testing.T, wantErr, err error) {
	if wantErr != nil {
		require.Error(t, err)
		if !assert.Contains(t, err.Error(), wantErr.Error()) {
			require.NoError(t, err, "unexpected error received")
		}
	} else {
		require.NoError(t, err)
	}
}

func githubActionsExtractor() *jmespath_config.Expression {
	s := ""

	// This was the easiest way to build this string. We cannot use multiline
	// strings since it contains backticks
	s += "{"
	s += "  \"username\": env.USER"
	s += "  \"hostname\": env.HOSTNAME"
	s += "  \"sourceControls\": ["
	s += "    {"
	s += "      \"repo\": env.GITHUB_REPOSITORY"
	s += "      \"repoUrl\": (env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY) && join('/', [env.GITHUB_SERVER_URL , env.GITHUB_REPOSITORY]) || `null`"
	s += "      \"ref\": env.GITHUB_REF"
	s += "      \"refUrl\": (env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY && env.GITHUB_REF) && join('/', [env.GITHUB_SERVER_URL, env.GITHUB_REPOSITORY, 'tree', env.GITHUB_REF]) || `null`"
	s += "      \"commit\": env.GITHUB_SHA"
	s += "      \"commitUrl\": (env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY && env.GITHUB_SHA) && join('/', [env.GITHUB_SERVER_URL, env.GITHUB_REPOSITORY, 'commit', env.GITHUB_SHA]) || `null`"
	s += "    }"
	s += "  ]"
	s += "  \"invocationTags\": {"
	s += "    \"workflow\": env.GITHUB_WORKFLOW"
	s += "    \"workflow_url\": (env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY && env.GITHUB_RUN_ID) && join('/', [env.GITHUB_SERVER_URL , env.GITHUB_REPOSITORY, 'actions', 'runs', env.GITHUB_RUN_ID]) || `null`"
	s += "    \"job\": env.GITHUB_JOB"
	s += "    \"action\": env.GITHUB_ACTION"
	s += "  }"
	s += "  \"buildTags\": {"
	s += "    \"repo\": env.GITHUB_REPOSITORY"
	s += "    \"repo_url\": (env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY) && join('/', [env.GITHUB_SERVER_URL , env.GITHUB_REPOSITORY]) || `null`"
	s += "    \"workflow\": env.GITHUB_WORKFLOW"
	s += "    \"workflow_url\": (env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY && env.GITHUB_RUN_ID) && join('/', [env.GITHUB_SERVER_URL , env.GITHUB_REPOSITORY, 'actions', 'runs', env.GITHUB_RUN_ID]) || `null`"
	s += "    \"build_id\": (env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY && env.GITHUB_RUN_ID) && join('/', [env.GITHUB_SERVER_URL , env.GITHUB_REPOSITORY, 'actions', 'runs', env.GITHUB_RUN_ID]) || `null`"
	s += "  }"
	s += "}"

	expr := jmespath_config.Expression{Expression: s}
	return &expr
}
