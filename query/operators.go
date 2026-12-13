package query

// Operator is a canonical filter operator name. A `not.` prefix is resolved to
// the negated operator at parse time, so a Condition never carries a negation.
type Operator string

// names lists every operator token the engine understands, negated forms
// included. It mirrors FilterOperatorCatalog::NAMES in the PHP package.
var names = map[Operator]struct{}{}

func init() {
	for _, n := range []Operator{
		"is", "eq", "neq", "like", "ilike", "gt", "lt", "gte", "lte", "in", "contains",
		"between", "not_between", "starts_with", "ends_with", "not_starts_with", "not_ends_with", "not_like", "not_in", "is_not",
		"regex", "not_regex", "match", "not_match", "imatch", "not_imatch", "not_ilike",
		"date_eq", "date_neq", "date_gt", "date_lt", "date_gte", "date_lte", "empty", "not_empty",
		"fts", "not_fts", "plfts", "not_plfts", "phfts", "not_phfts", "wfts", "not_wfts",
		"cs", "not_cs", "cd", "not_cd", "ov", "not_ov", "sl", "not_sl", "sr", "not_sr",
		"nxl", "not_nxl", "nxr", "not_nxr", "adj", "not_adj",
	} {
		names[n] = struct{}{}
	}
}

// negations is what `not.{operator}` turns an operator into
// (FilterOperatorCatalog::NEGATIONS). An operator without an entry has no
// negated form and `not.` on it is a 422.
var negations = map[Operator]Operator{
	"eq": "neq", "neq": "eq", "in": "not_in", "not_in": "in",
	"like": "not_like", "contains": "not_like",
	"starts_with": "not_starts_with", "not_starts_with": "starts_with",
	"ends_with": "not_ends_with", "not_ends_with": "ends_with",
	"date_eq": "date_neq", "date_neq": "date_eq",
	"date_gt": "date_lte", "date_gte": "date_lt", "date_lt": "date_gte", "date_lte": "date_gt",
	"ilike": "not_ilike", "is": "is_not", "is_not": "is",
	"gt": "lte", "gte": "lt", "lt": "gte", "lte": "gt",
	"between": "not_between", "not_between": "between",
	"empty": "not_empty", "not_empty": "empty",
	"regex": "not_regex", "match": "not_match", "imatch": "not_imatch",
	"fts": "not_fts", "plfts": "not_plfts", "phfts": "not_phfts", "wfts": "not_wfts",
	"cs": "not_cs", "cd": "not_cd", "ov": "not_ov",
	"sl": "not_sl", "sr": "not_sr", "nxl": "not_nxl", "nxr": "not_nxr", "adj": "not_adj",
}

// Negate returns the operator `not.` stands for.
func (o Operator) Negate() (Operator, bool) {
	n, ok := negations[o]
	return n, ok
}

// Known reports whether the token is an operator at all.
func (o Operator) Known() bool {
	_, ok := names[o]
	return ok
}

// operatorFamily groups the operators whose SQL depends on the database.
type operatorFamily int

const (
	familyPortable operatorFamily = iota
	familyRegex                   // MySQL, MariaDB, PostgreSQL
	familyPostgres                // PostgreSQL only
)

func (o Operator) family() operatorFamily {
	switch o {
	case "regex", "not_regex", "match", "not_match", "imatch", "not_imatch":
		return familyRegex
	case "fts", "not_fts", "plfts", "not_plfts", "phfts", "not_phfts", "wfts", "not_wfts",
		"cs", "not_cs", "cd", "not_cd", "ov", "not_ov", "sl", "not_sl", "sr", "not_sr",
		"nxl", "not_nxl", "nxr", "not_nxr", "adj", "not_adj":
		return familyPostgres
	}
	return familyPortable
}
