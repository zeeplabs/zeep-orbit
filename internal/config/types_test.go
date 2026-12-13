package config

import "testing"

func TestReferenceConfig_Equal_BothNil(t *testing.T) {
	var a, b *ReferenceConfig
	if !a.Equal(b) {
		t.Fatalf("expected both-nil references to be equal")
	}
}

func TestReferenceConfig_Equal_Identical(t *testing.T) {
	a := &ReferenceConfig{Table: "customers", Column: "id", OnDelete: "cascade"}
	b := &ReferenceConfig{Table: "customers", Column: "id", OnDelete: "cascade"}
	if !a.Equal(b) {
		t.Fatalf("expected identical references to be equal")
	}
}

func TestReferenceConfig_Equal_DifferingField(t *testing.T) {
	base := &ReferenceConfig{Table: "customers", Column: "id", OnDelete: "cascade"}

	cases := []struct {
		name  string
		other *ReferenceConfig
	}{
		{"table differs", &ReferenceConfig{Table: "orders", Column: "id", OnDelete: "cascade"}},
		{"column differs", &ReferenceConfig{Table: "customers", Column: "uuid", OnDelete: "cascade"}},
		{"on_delete differs", &ReferenceConfig{Table: "customers", Column: "id", OnDelete: "restrict"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if base.Equal(tc.other) {
				t.Fatalf("expected references differing on %s to not be equal", tc.name)
			}
		})
	}
}

func TestReferenceConfig_Equal_ExactlyOneNil(t *testing.T) {
	a := &ReferenceConfig{Table: "customers", Column: "id"}
	var b *ReferenceConfig

	if a.Equal(b) {
		t.Fatalf("expected non-nil vs nil to not be equal")
	}
	if b.Equal(a) {
		t.Fatalf("expected nil vs non-nil to not be equal")
	}
}

func TestIndexConfigSameDefinition(t *testing.T) {
	base := IndexConfig{
		Name: "one_open_per_email", Columns: []string{"email"}, Unique: true,
		Where: []IndexCondition{{Column: "status", Operator: "=", Value: "open"}},
	}
	literal := base
	literal.Where = []IndexCondition{{Column: "status", Operator: "=", Value: "open", ValueSource: "literal"}}
	renamed := base
	renamed.Name = "other"

	cases := []struct {
		name  string
		other IndexConfig
		want  bool
	}{
		{"identical", base, true},
		{"empty value_source equals literal", literal, true},
		{"name is not part of the definition", renamed, true},
		{"different where value", IndexConfig{Columns: []string{"email"}, Unique: true, Where: []IndexCondition{{Column: "status", Operator: "=", Value: "closed"}}}, false},
		{"where removed", IndexConfig{Columns: []string{"email"}, Unique: true}, false},
		{"unique changed", IndexConfig{Columns: []string{"email"}, Where: base.Where}, false},
		{"column order changed", IndexConfig{Columns: []string{"b", "a"}, Unique: true}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := base
			if c.name == "column order changed" {
				a = IndexConfig{Columns: []string{"a", "b"}, Unique: true}
			}
			if got := a.SameDefinition(c.other); got != c.want {
				t.Fatalf("SameDefinition = %v, want %v", got, c.want)
			}
		})
	}
}
