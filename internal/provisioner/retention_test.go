package provisioner

import (
	"errors"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/config"
)

func retentionColumns() []config.ColumnConfig {
	return []config.ColumnConfig{
		{Name: "expires_at", Type: "timestamptz"},
		{Name: "status", Type: "text"},
		{Name: "attempts", Type: "integer"},
	}
}

func TestBuildRetentionWhere_UserTimestamptzColumn(t *testing.T) {
	got, err := BuildRetentionWhere("expires_at", 30, nil, retentionColumns())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := `("expires_at" IS NOT NULL AND "expires_at" < now() - make_interval(days => 30))`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildRetentionWhere_SystemTimestampColumns(t *testing.T) {
	for _, col := range []string{"created_at", "updated_at", "deleted_at"} {
		got, err := BuildRetentionWhere(col, 90, nil, retentionColumns())
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", col, err)
		}
		if !strings.Contains(got, `"`+col+`" < now() - make_interval(days => 90)`) {
			t.Fatalf("%s: got %q", col, got)
		}
	}
}

func TestBuildRetentionWhere_WithLiteralClauses(t *testing.T) {
	clauses := []PolicyClause{
		{Column: "status", Operator: "IN", ValueSource: "literal", Value: "closed, it's done"},
		{Column: "attempts", Operator: ">=", ValueSource: "literal", Value: "3", Logic: "OR"},
		{Column: "expires_at", Operator: "IS NOT NULL", Logic: "AND"},
	}
	got, err := BuildRetentionWhere("created_at", 7, clauses, retentionColumns())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := `("created_at" IS NOT NULL AND "created_at" < now() - make_interval(days => 7)) AND ((("status" IN ('closed'::TEXT, 'it''s done'::TEXT) OR "attempts" >= '3'::INTEGER) AND "expires_at" IS NOT NULL))`
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestBuildRetentionWhere_ConditionOnSystemColumn(t *testing.T) {
	clauses := []PolicyClause{{Column: "deleted_at", Operator: "IS NOT NULL"}}
	if _, err := BuildRetentionWhere("updated_at", 1, clauses, retentionColumns()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildRetentionWhere_Rejections(t *testing.T) {
	cases := []struct {
		name    string
		column  string
		days    int
		clauses []PolicyClause
		wantMsg string
	}{
		{"unknown column", "missing_at", 30, nil, "unknown column"},
		{"non-timestamptz column", "status", 30, nil, "must be a timestamptz column"},
		{"invalid identifier", `x"; drop table t; --`, 30, nil, "invalid column name"},
		{"empty column", "", 30, nil, "invalid column name"},
		{"days zero", "expires_at", 0, nil, "days must be between 1 and 36500"},
		{"days negative", "expires_at", -5, nil, "days must be between 1 and 36500"},
		{"days too large", "expires_at", 36501, nil, "days must be between 1 and 36500"},
		{"claim source", "expires_at", 30, []PolicyClause{{Column: "status", Operator: "=", ValueSource: "claim", Value: "sub"}}, "only literal values"},
		{"claim in later clause", "expires_at", 30, []PolicyClause{
			{Column: "status", Operator: "=", ValueSource: "literal", Value: "x"},
			{Column: "status", Operator: "=", ValueSource: "claim", Value: "role", Logic: "AND"},
		}, "only literal values"},
		{"unknown clause column", "expires_at", 30, []PolicyClause{{Column: "nope", Operator: "=", ValueSource: "literal", Value: "x"}}, "unknown column"},
		{"bad operator", "expires_at", 30, []PolicyClause{{Column: "status", Operator: "LIKE", ValueSource: "literal", Value: "x"}}, "invalid operator"},
		{"owner_id not addressable", "expires_at", 30, []PolicyClause{{Column: "owner_id", Operator: "IS NULL"}}, "unknown column"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildRetentionWhere(tc.column, tc.days, tc.clauses, retentionColumns())
			if err == nil {
				t.Fatalf("expected error containing %q", tc.wantMsg)
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("error %v is not a *ValidationError", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestRetentionReferenceColumns(t *testing.T) {
	got := RetentionReferenceColumns(retentionColumns())
	want := []string{"created_at", "updated_at", "deleted_at", "expires_at"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}
