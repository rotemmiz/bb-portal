package schema

import (
	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// TestHealthScan records that an invocation has been claimed by a test
// health analyzer, and whether its scan has finished. It is the only
// test health table that cascades from invocations.
type TestHealthScan struct {
	ent.Schema
}

// Fields of the TestHealthScan.
func (TestHealthScan) Fields() []ent.Field {
	return []ent.Field{
		// running: claimed by an analyzer; done: rolled up.
		field.Enum("state").
			Values("running", "done").
			Default("running"),

		// When the scan was (last) claimed. A running scan with an old
		// claim is considered abandoned and may be claimed again.
		field.Time("claimed_at"),

		// Identifies the analyzer instance holding the claim.
		field.String("claimed_by"),

		field.Time("completed_at").Optional().Nillable(),

		field.Int64("logs_scanned").Default(0),
		field.Int64("bytes_read").Default(0),
		field.Int64("read_errors").Default(0),
	}
}

// Edges of the TestHealthScan.
func (TestHealthScan) Edges() []ent.Edge {
	return []ent.Edge{
		// Unique: one claim record per invocation.
		edge.From("bazel_invocation", BazelInvocation.Type).
			Ref("test_health_scan").
			Unique().
			Required(),
	}
}

// Annotations of the TestHealthScan.
func (TestHealthScan) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entgql.Skip(),
	}
}

// Mixin of the TestHealthScan.
func (TestHealthScan) Mixin() []ent.Mixin {
	return []ent.Mixin{
		Int64IdMixin{},
	}
}
