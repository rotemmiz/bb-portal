package schema

import (
	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// TestHealthDaily holds the per-day rollup of the uncached runs of one
// test label within one source (e.g. a branch or a build kind). It has
// no foreign keys to invocations or targets, so that it can outlive
// them.
type TestHealthDaily struct {
	ent.Schema
}

// Fields of the TestHealthDaily.
func (TestHealthDaily) Fields() []ent.Field {
	return []ent.Field{
		// Where the runs came from, as determined by the analyzer.
		field.String("source"),

		// The label of the test, e.g. //foo:bar.
		field.String("label"),

		// The UTC date of the start of the invocations.
		field.Time("day").
			SchemaType(map[string]string{dialect.Postgres: "date"}),

		field.Int64("uncached_runs").Default(0),
		field.Int64("passed").Default(0),
		field.Int64("failed").Default(0),
		field.Int64("flaky").Default(0),
		field.Int64("timeouts").Default(0),
		field.Int64("crashes").Default(0),

		field.Int64("duration_sum_ms").Default(0),

		// Fixed log-scale histogram of run durations. Histograms are
		// summed to compute approximate medians over a window.
		// Stored as a jsonb array.
		field.Ints("duration_histogram"),

		field.Int64("logs_scanned").Default(0),
		field.Int64("error_lines").Default(0),
		field.Int64("exceptions").Default(0),
	}
}

// Edges of the TestHealthDaily.
func (TestHealthDaily) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("instance_name", InstanceName.Type).
			Ref("test_health_dailies").
			Unique().
			Required(),
	}
}

// Indexes of the TestHealthDaily.
func (TestHealthDaily) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("source", "label", "day").
			Edges("instance_name").
			Unique(),
		index.Fields("day"),
		// Backs the foreign key, e.g. for deleting an instance name.
		index.Edges("instance_name"),
	}
}

// Annotations of the TestHealthDaily.
func (TestHealthDaily) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entgql.Skip(),
	}
}

// Mixin of the TestHealthDaily.
func (TestHealthDaily) Mixin() []ent.Mixin {
	return []ent.Mixin{
		Int64IdMixin{},
	}
}
