package schema

import (
	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// TestHealthTargetFingerprintDaily holds how often a fingerprint was
// seen in the logs of one test label within one source on one day.
// It has no foreign keys to invocations or targets.
type TestHealthTargetFingerprintDaily struct {
	ent.Schema
}

// Fields of the TestHealthTargetFingerprintDaily.
func (TestHealthTargetFingerprintDaily) Fields() []ent.Field {
	return []ent.Field{
		field.String("source"),
		field.String("label"),
		field.Int64("fingerprint_id").Immutable(),

		// The UTC date of the start of the invocations.
		field.Time("day").
			SchemaType(map[string]string{dialect.Postgres: "date"}),

		// Number of attempts whose log contained the fingerprint.
		field.Int64("runs_with").Default(0),
		field.Int64("occurrences").Default(0),
		field.Int64("retry_lines").Default(0),

		// An invocation and log that contain the fingerprint. Not a
		// foreign key, as the invocation may be deleted.
		field.UUID("example_invocation_id", uuid.UUID{}).Optional().Nillable(),
		field.String("example_log_digest").Default(""),
	}
}

// Edges of the TestHealthTargetFingerprintDaily.
func (TestHealthTargetFingerprintDaily) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("instance_name", InstanceName.Type).
			Ref("test_health_target_fingerprint_dailies").
			Unique().
			Required(),
		edge.To("fingerprint", TestHealthFingerprint.Type).
			Unique().
			Required().
			Immutable().
			Field("fingerprint_id").
			Annotations(
				entsql.OnDelete(entsql.Cascade),
			),
	}
}

// Indexes of the TestHealthTargetFingerprintDaily.
func (TestHealthTargetFingerprintDaily) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("source", "label", "fingerprint_id", "day").
			Edges("instance_name").
			Unique(),
		index.Fields("fingerprint_id"),
		index.Fields("day"),
		// Backs the foreign key, e.g. for deleting an instance name.
		index.Edges("instance_name"),
	}
}

// Annotations of the TestHealthTargetFingerprintDaily.
func (TestHealthTargetFingerprintDaily) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entgql.Skip(),
	}
}

// Mixin of the TestHealthTargetFingerprintDaily.
func (TestHealthTargetFingerprintDaily) Mixin() []ent.Mixin {
	return []ent.Mixin{
		Int64IdMixin{},
	}
}
