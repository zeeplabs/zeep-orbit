package config

type Config struct {
	Platform PlatformConfig `yaml:"platform"`
	Apps     []AppConfig    `yaml:"apps"`
}

type PlatformConfig struct {
	DatabaseURL string `yaml:"database_url"`
}

type AppConfig struct {
	Name      string           `yaml:"name"`
	Auth      AuthConfig       `yaml:"auth"`
	Tables    []TableConfig    `yaml:"tables"`
	Storage   *StorageConfig   `yaml:"storage,omitempty" json:"storage,omitempty"`
	RateLimit *RateLimitConfig `yaml:"rate_limit,omitempty" json:"rate_limit,omitempty"`
}

type RateLimitConfig struct {
	Enabled           bool `json:"enabled" yaml:"enabled"`
	RequestsPerMinute int  `json:"requests_per_minute" yaml:"requests_per_minute"`
}

type StorageConfig struct {
	Bucket          string `json:"bucket" yaml:"bucket"`
	Region          string `json:"region" yaml:"region"`
	Endpoint        string `json:"endpoint" yaml:"endpoint"`
	AccessKeyID     string `json:"access_key_id" yaml:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key,omitempty" yaml:"secret_access_key,omitempty"`
}

type AuthConfig struct {
	JWTSecret string        `yaml:"jwt_secret"`
	Providers AuthProviders `yaml:"providers"`
}

type AuthProviders struct {
	Email bool `yaml:"email"`
}

type TableConfig struct {
	Name    string         `yaml:"name"`
	RLS     string         `yaml:"rls"`
	Columns []ColumnConfig `yaml:"columns"`
	Indexes []IndexConfig  `yaml:"indexes,omitempty"`
}

type ColumnConfig struct {
	Name     string `json:"name" yaml:"name"`
	Type     string `json:"type" yaml:"type"`
	Required bool   `json:"required" yaml:"required"`
	Default  string `json:"default" yaml:"default"`
	// DefaultIsExpression marks Default as a raw SQL expression (e.g.
	// "now()", "gen_random_uuid()") instead of a literal value. Only
	// expressions on the defaultExpressions allowlist (validate.go) are
	// accepted — this is embedded unquoted into DDL, so it is never
	// treated as arbitrary user SQL.
	DefaultIsExpression bool             `json:"default_is_expression,omitempty" yaml:"default_is_expression,omitempty"`
	Unique              bool             `json:"unique" yaml:"unique"`
	RenameFrom          string           `json:"rename_from,omitempty" yaml:"rename_from,omitempty"`
	References          *ReferenceConfig `json:"references,omitempty" yaml:"references,omitempty"`
	// AllowedValues is the fixed set of values an "enum" column accepts. It is
	// only meaningful when Type == "enum", where it must be non-empty — the
	// provisioner turns it into a CHECK (col IN (...)) constraint.
	AllowedValues []string `json:"allowed_values,omitempty" yaml:"allowed_values,omitempty"`
}

// ReferenceConfig declares a foreign key from this column to another table
// in the same app (cross-app references are out of scope — schema-per-app
// isolation is an existing architectural boundary).
type ReferenceConfig struct {
	Table  string `json:"table" yaml:"table"`
	Column string `json:"column" yaml:"column"`
	// OnDelete: cascade|restrict|set_null|no_action. Empty defaults to no_action.
	OnDelete string `json:"on_delete,omitempty" yaml:"on_delete,omitempty"`
}

// Equal reports whether two References values (either may be nil) describe
// the same foreign key. Used only to detect a References *change* on an
// already-existing column — never to validate a reference's correctness.
func (r *ReferenceConfig) Equal(other *ReferenceConfig) bool {
	if r == nil || other == nil {
		return r == other // both nil is equal; exactly one nil is not
	}
	return r.Table == other.Table && r.Column == other.Column && r.OnDelete == other.OnDelete
}

type IndexConfig struct {
	Name    string   `json:"name" yaml:"name"`
	Columns []string `json:"columns" yaml:"columns"`
	Unique  bool     `json:"unique,omitempty" yaml:"unique,omitempty"`
	// Where turns the index into a partial index: only rows matching the
	// condition are indexed, so a unique index only enforces uniqueness among
	// them. It uses the same structured clause format as row policies
	// (provisioner.BuildIndexPredicate), literals only. Empty means a plain
	// index over every row.
	Where []IndexCondition `json:"where,omitempty" yaml:"where,omitempty" jsonschema:"optional condition that makes this a partial index (e.g. unique only among rows where status = 'open'); clauses are folded left to right by logic"`
}

// SameDefinition reports whether two indexes would build the same physical
// index: same columns in the same order, same uniqueness and the same Where
// condition. Name is not compared. Used to detect a definition *change* on an
// already-existing index, never to validate one.
func (i IndexConfig) SameDefinition(other IndexConfig) bool {
	if i.Unique != other.Unique || len(i.Columns) != len(other.Columns) || len(i.Where) != len(other.Where) {
		return false
	}
	for n := range i.Columns {
		if i.Columns[n] != other.Columns[n] {
			return false
		}
	}
	for n := range i.Where {
		a, b := i.Where[n], other.Where[n]
		// An empty value_source means literal.
		if a.ValueSource == "" {
			a.ValueSource = "literal"
		}
		if b.ValueSource == "" {
			b.ValueSource = "literal"
		}
		if a != b {
			return false
		}
	}
	return true
}

// IndexCondition is one clause of an index's Where condition. It mirrors a
// row policy clause, except that only literal values are accepted: JWT claims
// do not exist when an index is evaluated.
type IndexCondition struct {
	Column   string `json:"column" yaml:"column" jsonschema:"column of the same table"`
	Operator string `json:"operator" yaml:"operator" jsonschema:"one of =, !=, >, <, >=, <=, IN, NOT IN, IS NULL, IS NOT NULL"`
	Value    string `json:"value,omitempty" yaml:"value,omitempty" jsonschema:"literal value, cast to the column type; comma-separated list for IN/NOT IN; omit for IS NULL/IS NOT NULL"`
	// ValueSource only exists so a request that asks for a claim is refused
	// explicitly instead of silently treating the claim name as a literal.
	ValueSource string `json:"value_source,omitempty" yaml:"value_source,omitempty" jsonschema:"optional; only literal is accepted"`
	Logic       string `json:"logic,omitempty" yaml:"logic,omitempty" jsonschema:"AND or OR connecting this clause to the previous ones; omit on the first clause"`
}
