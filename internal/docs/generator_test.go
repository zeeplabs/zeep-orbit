package docs

import (
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

// TestBuildResponseSchema_PolicyRLSExposesOwnerID covers T8's "Done when":
// a table with rls "policy" must expose owner_id in the OpenAPI response
// schema (spec.md Edge Cases: "o gerador de documentação OpenAPI ...
// processa uma tabela rls: 'policy' ... o schema de resposta SHALL incluir
// a propriedade owner_id (tipo uuid, somente leitura)").
func TestBuildResponseSchema_PolicyRLSExposesOwnerID(t *testing.T) {
	table := &registry.Table{Name: "posts", RLS: "policy"}

	schema := buildResponseSchema(table)

	prop, ok := schema.Properties["owner_id"]
	if !ok {
		t.Fatal("expected owner_id property to be present for rls: policy")
	}
	if prop.Type != "string" || prop.Format != "uuid" || !prop.ReadOnly {
		t.Fatalf("expected owner_id to be {type: string, format: uuid, readOnly: true}, got %+v", prop)
	}

	found := false
	for _, r := range schema.Required {
		if r == "owner_id" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected owner_id to be in required list, got %v", schema.Required)
	}
}

// TestBuildResponseSchema_OwnerRLSExposesOwnerID is a regression test: the
// predicate swap (table.RLS == "owner" -> config.HasOwnerColumn) must keep
// producing the exact same schema for rls: "owner" tables.
func TestBuildResponseSchema_OwnerRLSExposesOwnerID(t *testing.T) {
	table := &registry.Table{Name: "posts", RLS: "owner"}

	schema := buildResponseSchema(table)

	if _, ok := schema.Properties["owner_id"]; !ok {
		t.Fatal("expected owner_id property to be present for rls: owner")
	}
}

// TestBuildResponseSchema_EnabledRLSExposesOwnerID covers the pre-existing
// gap fixed for free by the same predicate swap (design.md: "enabled"
// tables also have an owner_id column and were previously not exposing it).
func TestBuildResponseSchema_EnabledRLSExposesOwnerID(t *testing.T) {
	table := &registry.Table{Name: "posts", RLS: "enabled"}

	schema := buildResponseSchema(table)

	if _, ok := schema.Properties["owner_id"]; !ok {
		t.Fatal("expected owner_id property to be present for rls: enabled")
	}
}

// TestBuildResponseSchema_NoRLSDoesNotExposeOwnerID covers the negative
// case: a table with no RLS at all has no owner_id column and must not
// expose it in the schema.
func TestBuildResponseSchema_NoRLSDoesNotExposeOwnerID(t *testing.T) {
	table := &registry.Table{Name: "posts", RLS: ""}

	schema := buildResponseSchema(table)

	if _, ok := schema.Properties["owner_id"]; ok {
		t.Fatal("expected owner_id property to be absent for rls: \"\"")
	}
}

// TestBuildResponseSchema_EnumColumnExposesAllowedValues covers a gap found
// by the v1.6.0..HEAD release-readiness audit: an enum column's CHECK
// constraint exists in Postgres, the Dashboard UI, and the MCP tools, but
// the generated OpenAPI spec dropped it entirely — openAPIType had no
// "enum" case, so it fell to the default ("string", no enum list),
// indistinguishable from a plain text column. Both the response and input
// schema must carry the allowed-values list.
func TestBuildResponseSchema_EnumColumnExposesAllowedValues(t *testing.T) {
	table := &registry.Table{Name: "assets", Columns: []registry.Column{
		{Name: "status", Type: "enum", AllowedValues: []string{"pending", "active", "closed"}},
	}}

	respSchema := buildResponseSchema(table)
	prop, ok := respSchema.Properties["status"]
	if !ok {
		t.Fatal("expected status property to be present")
	}
	if prop.Type != "string" {
		t.Fatalf("expected enum column to be OpenAPI type string, got %q", prop.Type)
	}
	if len(prop.Enum) != 3 || prop.Enum[0] != "pending" || prop.Enum[1] != "active" || prop.Enum[2] != "closed" {
		t.Fatalf("expected enum list [pending active closed], got %v", prop.Enum)
	}

	inputSchema := buildInputSchema(table)
	inputProp, ok := inputSchema.Properties["status"]
	if !ok {
		t.Fatal("expected status property to be present in the input schema")
	}
	if len(inputProp.Enum) != 3 {
		t.Fatalf("expected input schema to also carry the enum list, got %v", inputProp.Enum)
	}
}

// TestBuildResponseSchema_NonEnumColumnHasNoEnumList is the negative
// control: a plain text column must not get an empty-but-present "enum"
// key in the marshaled JSON (schemaOrRef.Enum's omitempty depends on it
// being nil, not an empty non-nil slice, for a text column).
func TestBuildResponseSchema_NonEnumColumnHasNoEnumList(t *testing.T) {
	table := &registry.Table{Name: "posts", Columns: []registry.Column{
		{Name: "title", Type: "text"},
	}}

	schema := buildResponseSchema(table)
	if schema.Properties["title"].Enum != nil {
		t.Fatalf("expected no Enum list for a text column, got %v", schema.Properties["title"].Enum)
	}
}

// TestGenerate_GoogleAuthEnabledExposesPaths covers the gap reported by a
// user integrating a frontend against an app with Google login enabled: the
// generated spec included the email/password auth paths but silently
// omitted /auth/google/login, /auth/google/callback and /auth/providers,
// because generate() only ever checked app.Config.Auth.Providers.Email and
// never looked at app.AuthProviders["google"].
func TestGenerate_GoogleAuthEnabledExposesPaths(t *testing.T) {
	app := &registry.App{
		Config: config.AppConfig{Name: "myapp"},
		AuthProviders: map[string]any{
			"google": map[string]any{"enabled": true, "client_id": "abc"},
		},
	}

	spec := GenerateForApp(app)

	for _, path := range []string{"/myapp/auth/providers", "/myapp/auth/google/login", "/myapp/auth/google/callback"} {
		if _, ok := spec.Paths[path]; !ok {
			t.Fatalf("expected path %q to be present when Google auth is enabled, got paths: %v", path, keysOf(spec.Paths))
		}
	}
	login := spec.Paths["/myapp/auth/google/login"].Get
	if _, ok := login.Responses["400"]; !ok {
		t.Fatalf("expected /google/login to document the 400 for a disallowed redirect")
	}
	var redirectDoc string
	for _, p := range login.Parameters {
		if p.Name == "redirect" {
			redirectDoc = p.Description
		}
	}
	if !strings.Contains(redirectDoc, "redirect allowlist") {
		t.Fatalf("expected the redirect parameter to mention the allowlist, got %q", redirectDoc)
	}
}

// TestGenerate_GoogleAuthDisabledOmitsPaths is the negative control: no
// AuthProviders configured at all must omit the Google-specific paths, but
// /auth/providers must still be present — AppGoogleHandler.ListProviders
// (internal/auth/google.go) is registered unconditionally for every app
// (internal/server/server.go), regardless of which providers are enabled.
func TestGenerate_GoogleAuthDisabledOmitsPaths(t *testing.T) {
	app := &registry.App{Config: config.AppConfig{Name: "myapp"}}

	spec := GenerateForApp(app)

	for _, path := range []string{"/myapp/auth/google/login", "/myapp/auth/google/callback"} {
		if _, ok := spec.Paths[path]; ok {
			t.Fatalf("expected path %q to be absent when Google auth is not configured", path)
		}
	}
	if _, ok := spec.Paths["/myapp/auth/providers"]; !ok {
		t.Fatal("expected /auth/providers to always be present, regardless of which providers are enabled")
	}
}

// TestGenerate_GoogleAuthExplicitlyDisabledOmitsGooglePaths covers
// AuthProviders["google"] present but {"enabled": false} — a real state (the
// Dashboard write path can toggle it off without deleting the key).
func TestGenerate_GoogleAuthExplicitlyDisabledOmitsGooglePaths(t *testing.T) {
	app := &registry.App{
		Config: config.AppConfig{Name: "myapp"},
		AuthProviders: map[string]any{
			"google": map[string]any{"enabled": false, "client_id": "abc"},
		},
	}

	spec := GenerateForApp(app)

	if _, ok := spec.Paths["/myapp/auth/google/login"]; ok {
		t.Fatal("expected Google auth paths to be absent when enabled is false")
	}
}

// TestGenerate_GoogleAuthEnabledWithoutClientIDOmitsGooglePaths mirrors
// AppGoogleHandler.getGoogleConfig (internal/auth/google.go), which treats
// enabled:true with an empty client_id as not configured (Login/Callback
// both 503 in that state) — the doc must not advertise routes that 503.
func TestGenerate_GoogleAuthEnabledWithoutClientIDOmitsGooglePaths(t *testing.T) {
	app := &registry.App{
		Config: config.AppConfig{Name: "myapp"},
		AuthProviders: map[string]any{
			"google": map[string]any{"enabled": true},
		},
	}

	spec := GenerateForApp(app)

	if _, ok := spec.Paths["/myapp/auth/google/login"]; ok {
		t.Fatal("expected Google auth paths to be absent when client_id is empty, even with enabled: true")
	}
}

// TestGenerate_GoogleAuthMalformedConfigOmitsGooglePaths covers
// AuthProviders["google"] set to a non-map value (e.g. corrupted JSONB) —
// must degrade to "not configured", never panic.
func TestGenerate_GoogleAuthMalformedConfigOmitsGooglePaths(t *testing.T) {
	app := &registry.App{
		Config: config.AppConfig{Name: "myapp"},
		AuthProviders: map[string]any{
			"google": "not-a-map",
		},
	}

	spec := GenerateForApp(app)

	if _, ok := spec.Paths["/myapp/auth/google/login"]; ok {
		t.Fatal("expected Google auth paths to be absent when the provider config is malformed")
	}
}

// TestGenerate_EmailOnlyAppKeepsProvidersPathAndAuthPaths is a regression
// control for the pre-existing email/password path: it must keep working
// exactly as before, and /auth/providers must coexist with it.
func TestGenerate_EmailOnlyAppKeepsProvidersPathAndAuthPaths(t *testing.T) {
	app := &registry.App{
		Config: config.AppConfig{Name: "myapp", Auth: config.AuthConfig{Providers: config.AuthProviders{Email: true}}},
	}

	spec := GenerateForApp(app)

	for _, path := range []string{"/myapp/auth/providers", "/myapp/auth/login", "/myapp/auth/register"} {
		if _, ok := spec.Paths[path]; !ok {
			t.Fatalf("expected path %q to be present for an email-auth app, got paths: %v", path, keysOf(spec.Paths))
		}
	}
	for _, path := range []string{"/myapp/auth/google/login", "/myapp/auth/google/callback"} {
		if _, ok := spec.Paths[path]; ok {
			t.Fatalf("expected path %q to be absent for an email-only app", path)
		}
	}
}

func keysOf(m map[string]pathItem) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// Google-only apps have end users too (same _auth_users table), so the
// spec must document /auth/me and /auth/logout for them, not only the
// Google routes.
func TestGenerate_GoogleOnlyAppDocumentsEndUserPaths(t *testing.T) {
	app := &registry.App{
		Config: config.AppConfig{Name: "myapp"},
		AuthProviders: map[string]any{
			"google": map[string]any{"enabled": true, "client_id": "abc"},
		},
	}
	spec := GenerateForApp(app)
	for _, path := range []string{"/myapp/auth/me", "/myapp/auth/logout"} {
		if _, ok := spec.Paths[path]; !ok {
			t.Fatalf("expected %q for a Google-only app, got paths: %v", path, keysOf(spec.Paths))
		}
	}
	for _, path := range []string{"/myapp/auth/register", "/myapp/auth/login"} {
		if _, ok := spec.Paths[path]; ok {
			t.Fatalf("expected %q to be absent for a Google-only app", path)
		}
	}
}

// /me documents PUT (what the SDK clients send) and PATCH with distinct
// operation ids, and the user schema carries the role.
func TestGenerate_MeDocumentsPutPatchAndRole(t *testing.T) {
	app := &registry.App{
		Config: config.AppConfig{Name: "myapp", Auth: config.AuthConfig{Providers: config.AuthProviders{Email: true}}},
	}
	spec := GenerateForApp(app)
	me, ok := spec.Paths["/myapp/auth/me"]
	if !ok || me.Get == nil || me.Put == nil || me.Patch == nil {
		t.Fatalf("/myapp/auth/me must document GET, PUT and PATCH, got %+v", me)
	}
	ids := map[string]bool{me.Get.OperationID: true, me.Put.OperationID: true, me.Patch.OperationID: true}
	if len(ids) != 3 {
		t.Fatalf("operation ids must be unique: %q %q %q", me.Get.OperationID, me.Put.OperationID, me.Patch.OperationID)
	}
	userSchema := me.Get.Responses["200"].Content["application/json"].Schema
	if userSchema.Properties["role"].Type != "string" {
		t.Fatalf("user schema must include role, got %+v", userSchema.Properties)
	}
}
