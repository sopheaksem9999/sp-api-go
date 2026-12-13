package schema

// RelationKind is how two tables relate.
type RelationKind string

const (
	KindBelongsTo     RelationKind = "belongsTo"
	KindHasOne        RelationKind = "hasOne"
	KindHasMany       RelationKind = "hasMany"
	KindBelongsToMany RelationKind = "belongsToMany"
)

// Relation points one table at another. Which keys apply depends on Kind:
//
//	belongsTo:     related.OwnerKey = this.ForeignKey
//	hasOne/hasMany: related.ForeignKey = this.LocalKey
//	belongsToMany: pivot.ForeignPivotKey = this.LocalKey and
//	               pivot.RelatedPivotKey = related.OwnerKey
type Relation struct {
	Name            string
	Kind            RelationKind
	Table           string
	ForeignKey      string
	OwnerKey        string // defaults to `id`
	LocalKey        string // defaults to `id`
	Pivot           string
	ForeignPivotKey string
	RelatedPivotKey string
}

// BelongsTo builds a belongsTo relation: this table holds foreignKey, the
// related table's ownerKey (default `id`) matches it.
func BelongsTo(name, table, foreignKey string) Relation {
	return Relation{Name: name, Kind: KindBelongsTo, Table: table, ForeignKey: foreignKey, OwnerKey: "id"}
}

// HasMany builds a hasMany relation: the related table holds foreignKey and it
// matches this table's `id`.
func HasMany(name, table, foreignKey string) Relation {
	return Relation{Name: name, Kind: KindHasMany, Table: table, ForeignKey: foreignKey, LocalKey: "id"}
}

// HasOne is HasMany for a single related row.
func HasOne(name, table, foreignKey string) Relation {
	rel := HasMany(name, table, foreignKey)
	rel.Kind = KindHasOne
	return rel
}

// BelongsToMany builds a many-to-many relation through a pivot table.
func BelongsToMany(name, table, pivot, foreignPivotKey, relatedPivotKey string) Relation {
	return Relation{
		Name: name, Kind: KindBelongsToMany, Table: table, Pivot: pivot,
		ForeignPivotKey: foreignPivotKey, RelatedPivotKey: relatedPivotKey,
		OwnerKey: "id", LocalKey: "id",
	}
}
