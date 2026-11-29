package schema

import (
	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// TestHealthFingerprint holds a normalized error found in test logs.
type TestHealthFingerprint struct {
	ent.Schema
}

// Fields of the TestHealthFingerprint.
func (TestHealthFingerprint) Fields() []ent.Field {
	return []ent.Field{
		// A 16 byte hash of the normalized error.
		field.Bytes("hash").Immutable(),

		// The kind of error (e.g. error line, exception or crash).
		field.String("kind"),

		field.String("exception_type").Default(""),
		field.String("normalized_message").Default(""),
		field.String("top_frame").Default(""),

		// Whether the fingerprint indicates a real problem, as opposed
		// to noise.
		field.Bool("bad").Default(false),

		// An example of the error, taken from the first occurrence.
		// Never updated afterwards.
		field.String("excerpt").Default(""),

		field.Time("first_seen"),
		field.Time("last_seen"),
	}
}

// Edges of the TestHealthFingerprint.
func (TestHealthFingerprint) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("instance_name", InstanceName.Type).
			Ref("test_health_fingerprints").
			Unique().
			Required(),
	}
}

// Indexes of the TestHealthFingerprint.
func (TestHealthFingerprint) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("hash").
			Edges("instance_name").
			Unique(),
		index.Fields("last_seen"),
		// Backs the foreign key, e.g. for deleting an instance name.
		index.Edges("instance_name"),
	}
}

// Annotations of the TestHealthFingerprint.
func (TestHealthFingerprint) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entgql.Skip(),
	}
}

// Mixin of the TestHealthFingerprint.
func (TestHealthFingerprint) Mixin() []ent.Mixin {
	return []ent.Mixin{
		Int64IdMixin{},
	}
}
