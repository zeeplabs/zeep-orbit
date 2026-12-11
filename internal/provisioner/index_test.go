package provisioner

import (
	"errors"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/config"
)

func indexTestColumns() []config.ColumnConfig {
	return []config.ColumnConfig{
		{Name: "email", Type: "text"},
		{Name: "status", Type: "text"},
		{Name: "priority", Type: "integer"},
		{Name: "closed_at", Type: "timestamptz"},
	}
}

func TestBuildIndexPredicate_SingleLiteral(t *testing.T) {
	got, err := BuildIndexPredicate([]config.IndexCondition{
		{Column: "status", Operator: "=", Value: "open"},
	}, indexTestColumns())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := `"status" = 'open'::TEXT`; got != want {
		t.Fatalf("predicate = %q, want %q", got, want)
	}
}

func TestBuildIndexPredicate_ExplicitLiteralSourceAccepted(t *testing.T) {
	got, err := BuildIndexPredicate([]config.IndexCondition{
		{Column: "priority", Operator: ">=", ValueSource: "literal", Value: "3"},
	}, indexTestColumns())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := `"priority" >= '3'::INTEGER`; got != want {
		t.Fatalf("predicate = %q, want %q", got, want)
	}
}

func TestBuildIndexPredicate_FoldsLogicAndUnary(t *testing.T) {
	got, err := BuildIndexPredicate([]config.IndexCondition{
		{Column: "status", Operator: "IN", Value: "open, pending"},
		{Column: "closed_at", Operator: "IS NULL", Logic: "AND"},
		{Column: "priority", Operator: "=", Value: "1", Logic: "OR"},
	}, indexTestColumns())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := `(("status" IN ('open'::TEXT, 'pending'::TEXT) AND "closed_at" IS NULL) OR "priority" = '1'::INTEGER)`
	if got != want {
		t.Fatalf("predicate = %q, want %q", got, want)
	}
}

func TestBuildIndexPredicate_EscapesLiteral(t *testing.T) {
	got, err := BuildIndexPredicate([]config.IndexCondition{
		{Column: "status", Operator: "=", Value: "o'pen); DROP TABLE x; --"},
	}, indexTestColumns())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := `"status" = 'o''pen); DROP TABLE x; --'::TEXT`; got != want {
		t.Fatalf("predicate = %q, want %q", got, want)
	}
}

func TestBuildIndexPredicate_Rejections(t *testing.T) {
	cases := []struct {
		name  string
		where []config.IndexCondition
		want  string
	}{
		{"claim value source", []config.IndexCondition{{Column: "email", Operator: "=", ValueSource: "claim", Value: "email"}}, "JWT claims"},
		{"unknown value source", []config.IndexCondition{{Column: "email", Operator: "=", ValueSource: "expr", Value: "now()"}}, "invalid value_source"},
		{"operator outside allowlist", []config.IndexCondition{{Column: "status", Operator: "LIKE", Value: "o%"}}, "invalid operator"},
		{"unknown column", []config.IndexCondition{{Column: "nope", Operator: "=", Value: "x"}}, "unknown column"},
		{"invalid column identifier", []config.IndexCondition{{Column: `status" OR 1=1 --`, Operator: "=", Value: "x"}}, "invalid column name"},
		{"empty literal", []config.IndexCondition{{Column: "status", Operator: "=", Value: ""}}, "must not be empty"},
		{"unary with value", []config.IndexCondition{{Column: "status", Operator: "IS NULL", Value: "x"}}, "unary"},
		{"logic on first clause", []config.IndexCondition{{Column: "status", Operator: "=", Value: "open", Logic: "AND"}}, "must not have logic"},
		{"missing logic on second clause", []config.IndexCondition{
			{Column: "status", Operator: "=", Value: "open"},
			{Column: "priority", Operator: "=", Value: "1"},
		}, "invalid logic"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildIndexPredicate(tc.where, indexTestColumns())
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			var valErr *ValidationError
			if !errors.As(err, &valErr) {
				t.Fatalf("expected *ValidationError, got %T: %v", err, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want it to contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestBuildIndexPredicate_EmptyWhereIsNoPredicate(t *testing.T) {
	got, err := BuildIndexPredicate(nil, indexTestColumns())
	if err != nil || got != "" {
		t.Fatalf("BuildIndexPredicate(nil) = %q, %v; want \"\", nil", got, err)
	}
}
