package docs

import (
	"fmt"
	"sort"

	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

// Spec representa a estrutura OpenAPI 3.0.
type Spec struct {
	OpenAPI    string              `json:"openapi"`
	Info       specInfo            `json:"info"`
	Tags       []specTag           `json:"tags,omitempty"`
	Paths      map[string]pathItem `json:"paths"`
	Components components          `json:"components"`
}

type specInfo struct {
	Title   string `json:"title"`
	Version string `json:"version"`
}

type specTag struct {
	Name string `json:"name"`
}

type pathItem struct {
	Get    *operation `json:"get,omitempty"`
	Post   *operation `json:"post,omitempty"`
	Put    *operation `json:"put,omitempty"`
	Patch  *operation `json:"patch,omitempty"`
	Delete *operation `json:"delete,omitempty"`
}

type operation struct {
	Tags        []string              `json:"tags"`
	Summary     string                `json:"summary"`
	Description string                `json:"description,omitempty"`
	OperationID string                `json:"operationId"`
	Security    []map[string][]string `json:"security"`
	Parameters  []parameter           `json:"parameters,omitempty"`
	RequestBody *requestBody          `json:"requestBody,omitempty"`
	Responses   map[string]response   `json:"responses"`
}

type parameter struct {
	Name        string      `json:"name"`
	In          string      `json:"in"`
	Required    bool        `json:"required,omitempty"`
	Description string      `json:"description,omitempty"`
	Schema      schemaOrRef `json:"schema"`
}

type requestBody struct {
	Required bool                 `json:"required"`
	Content  map[string]mediaType `json:"content"`
}

type mediaType struct {
	Schema schemaOrRef `json:"schema"`
}

type response struct {
	Description string               `json:"description"`
	Content     map[string]mediaType `json:"content,omitempty"`
}

type schemaOrRef struct {
	Ref        string                 `json:"$ref,omitempty"`
	Type       string                 `json:"type,omitempty"`
	Format     string                 `json:"format,omitempty"`
	Enum       []string               `json:"enum,omitempty"`
	Properties map[string]schemaOrRef `json:"properties,omitempty"`
	Items      *schemaOrRef           `json:"items,omitempty"`
	Required   []string               `json:"required,omitempty"`
	ReadOnly   bool                   `json:"readOnly,omitempty"`
}

type components struct {
	Schemas         map[string]schemaOrRef    `json:"schemas"`
	SecuritySchemes map[string]securityScheme `json:"securitySchemes"`
}

type securityScheme struct {
	Type         string `json:"type"`
	Scheme       string `json:"scheme"`
	BearerFormat string `json:"bearerFormat"`
}

// Generate builds an OpenAPI 3.0 spec with all apps from the registry.
func Generate(apps []*registry.App) *Spec {
	return generate(apps)
}

// GenerateForApp builds an OpenAPI 3.0 spec filtered to a single app.
func GenerateForApp(app *registry.App) *Spec {
	return generate([]*registry.App{app})
}

func generate(apps []*registry.App) *Spec {
	spec := &Spec{
		OpenAPI: "3.0.3",
		Info: specInfo{
			Title:   "API Documentation",
			Version: "1.0.0",
		},
		Paths: make(map[string]pathItem),
		Components: components{
			Schemas: make(map[string]schemaOrRef),
			SecuritySchemes: map[string]securityScheme{
				"bearerAuth": {
					Type:         "http",
					Scheme:       "bearer",
					BearerFormat: "JWT",
				},
			},
		},
	}

	security := []map[string][]string{{"bearerAuth": []string{}}}

	sorted := make([]*registry.App, len(apps))
	copy(sorted, apps)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Config.Name < sorted[j].Config.Name
	})

	for _, app := range sorted {
		appName := app.Config.Name
		spec.Tags = append(spec.Tags, specTag{Name: appName})

		if app.Config.Auth.Providers.Email {
			addAuthPaths(spec, appName, security)
		} else {
			addAppTokenRefreshPath(spec, appName, security)
		}

		addAuthProvidersPath(spec, appName)
		if googleAuthEnabled(app) {
			addGoogleAuthPaths(spec, appName)
			if !app.Config.Auth.Providers.Email {
				addEndUserPaths(spec, appName, security)
			}
		}

		if app.StorageConfig != nil {
			addFilePaths(spec, appName, security)
		}

		tableNames := make([]string, 0, len(app.Tables))
		for name := range app.Tables {
			tableNames = append(tableNames, name)
		}
		sort.Strings(tableNames)

		for _, tableName := range tableNames {
			table := app.Tables[tableName]

			schemaName := fmt.Sprintf("%s_%s", appName, tableName)
			inputName := schemaName + "_input"
			listName := schemaName + "_list"

			spec.Components.Schemas[schemaName] = buildResponseSchema(table)
			spec.Components.Schemas[inputName] = buildInputSchema(table)
			spec.Components.Schemas[listName] = schemaOrRef{
				Type: "object",
				Properties: map[string]schemaOrRef{
					"data":   {Type: "array", Items: &schemaOrRef{Ref: "#/components/schemas/" + schemaName}},
					"count":  {Type: "integer"},
					"limit":  {Type: "integer"},
					"offset": {Type: "integer"},
				},
			}

			collectionPath := fmt.Sprintf("/%s/%s/", appName, tableName)
			itemPath := fmt.Sprintf("/%s/%s/{id}/", appName, tableName)

			idParam := parameter{
				Name:     "id",
				In:       "path",
				Required: true,
				Schema:   schemaOrRef{Type: "string", Format: "uuid"},
			}

			spec.Paths[collectionPath] = pathItem{
				Get: &operation{
					Tags:        []string{appName},
					Summary:     fmt.Sprintf("List %s", tableName),
					Description: "Supports filtering by any column via `?column=operator.value` (operators: eq., ne., gt., gte., lt., lte., like., ilike., in.; e.g. `?status=eq.active`, `?age=gte.18`, `?status=in.active,pending`). Unknown query parameters (not a real column, and not limit/offset/order/deleted) return 400.",
					OperationID: fmt.Sprintf("list_%s_%s", appName, tableName),
					Security:    security,
					Parameters: []parameter{
						{Name: "limit", In: "query", Schema: schemaOrRef{Type: "integer", Format: "int32"}},
						{Name: "offset", In: "query", Schema: schemaOrRef{Type: "integer", Format: "int32"}},
						{Name: "order", In: "query", Description: "Sort by a column; the direction suffix is required, e.g. `created_at.desc` or `created_at.asc`.", Schema: schemaOrRef{Type: "string"}},
						{Name: "deleted", In: "query", Description: "Only `true` is accepted (includes soft-deleted rows when soft delete is enabled). Any other value returns 400.", Schema: schemaOrRef{Type: "string", Enum: []string{"true"}}},
					},
					Responses: map[string]response{
						"200": {Description: "OK", Content: jsonContent(schemaOrRef{Ref: "#/components/schemas/" + listName})},
						"401": {Description: "Unauthorized"},
					},
				},
				Post: &operation{
					Tags:        []string{appName},
					Summary:     fmt.Sprintf("Create %s", tableName),
					Description: "Accepts two optional fields alongside the table's own columns for idempotent inserts against a unique constraint: `on_conflict` (`\"ignore\"` or `\"update\"`; omitted or `\"error\"` is a plain insert — a conflict 409s) and `conflict_columns` (array of column names; required for `\"update\"`, optional for `\"ignore\"`). `\"ignore\"` no-ops on a conflict: 200 with the existing row when `conflict_columns` was given, 204 otherwise. `\"update\"` upserts the conflicting row via `ON CONFLICT (...) DO UPDATE`, returning 201 if the row was actually inserted (no real conflict) or 200 if it was updated.",
					OperationID: fmt.Sprintf("create_%s_%s", appName, tableName),
					Security:    security,
					RequestBody: &requestBody{
						Required: true,
						Content:  jsonContent(schemaOrRef{Ref: "#/components/schemas/" + inputName}),
					},
					Responses: map[string]response{
						"201": {Description: "Created", Content: jsonContent(schemaOrRef{Ref: "#/components/schemas/" + schemaName})},
						"200": {Description: "OK (on_conflict:\"update\" upserted an existing row, or on_conflict:\"ignore\" no-opped and returned it)", Content: jsonContent(schemaOrRef{Ref: "#/components/schemas/" + schemaName})},
						"204": {Description: "No Content (on_conflict:\"ignore\" no-opped with no conflict_columns to fetch the existing row by)"},
						"400": {Description: "Bad Request: a required column is missing, a referenced row does not exist, or a value is invalid for its column type (the message names the column/constraint)"},
						"401": {Description: "Unauthorized"},
						"403": {Description: "Forbidden: a native row-level security policy denied the write"},
						"409": {Description: "Conflict: a unique constraint was violated (on_conflict omitted or \"error\"), or the on_conflict target row belongs to another tenant, is soft-deleted, or is denied by a native row policy (on_conflict \"ignore\"/\"update\")"},
					},
				},
			}

			spec.Paths[itemPath] = pathItem{
				Get: &operation{
					Tags:        []string{appName},
					Summary:     fmt.Sprintf("Get %s by ID", tableName),
					OperationID: fmt.Sprintf("get_%s_%s_by_id", appName, tableName),
					Security:    security,
					Parameters:  []parameter{idParam},
					Responses: map[string]response{
						"200": {Description: "OK", Content: jsonContent(schemaOrRef{Ref: "#/components/schemas/" + schemaName})},
						"401": {Description: "Unauthorized"},
						"404": {Description: "Not Found"},
					},
				},
				Patch: &operation{
					Tags:        []string{appName},
					Summary:     fmt.Sprintf("Update %s", tableName),
					OperationID: fmt.Sprintf("update_%s_%s", appName, tableName),
					Security:    security,
					Parameters:  []parameter{idParam},
					RequestBody: &requestBody{
						Required: true,
						Content:  jsonContent(schemaOrRef{Ref: "#/components/schemas/" + inputName}),
					},
					Responses: map[string]response{
						"200": {Description: "OK", Content: jsonContent(schemaOrRef{Ref: "#/components/schemas/" + schemaName})},
						"400": {Description: "Bad Request: a required column is set to null, a referenced row does not exist, or a value is invalid for its column type (the message names the column/constraint)"},
						"401": {Description: "Unauthorized"},
						"403": {Description: "Forbidden: a native row-level security policy denied the write"},
						"404": {Description: "Not Found"},
						"409": {Description: "Conflict: a unique constraint was violated"},
					},
				},
				Delete: &operation{
					Tags:        []string{appName},
					Summary:     fmt.Sprintf("Delete %s", tableName),
					OperationID: fmt.Sprintf("delete_%s_%s", appName, tableName),
					Security:    security,
					Parameters:  []parameter{idParam},
					Responses: map[string]response{
						"204": {Description: "No Content"},
						"401": {Description: "Unauthorized"},
						"404": {Description: "Not Found"},
						"409": {Description: "Conflict: the row is still referenced by another table's foreign key"},
					},
				},
			}
		}
	}

	return spec
}

func buildResponseSchema(table *registry.Table) schemaOrRef {
	props := map[string]schemaOrRef{
		"id":         {Type: "string", Format: "uuid", ReadOnly: true},
		"created_at": {Type: "string", Format: "date-time", ReadOnly: true},
		"updated_at": {Type: "string", Format: "date-time", ReadOnly: true},
	}
	required := []string{"id", "created_at", "updated_at"}

	if config.HasOwnerColumn(table.RLS) {
		props["owner_id"] = schemaOrRef{Type: "string", Format: "uuid", ReadOnly: true}
		required = append(required, "owner_id")
	}

	for _, col := range table.Columns {
		t, f := openAPIType(col.Type)
		props[col.Name] = schemaOrRef{Type: t, Format: f, Enum: col.AllowedValues}
		if col.Required {
			required = append(required, col.Name)
		}
	}

	return schemaOrRef{Type: "object", Properties: props, Required: required}
}

func buildInputSchema(table *registry.Table) schemaOrRef {
	props := make(map[string]schemaOrRef, len(table.Columns))
	var required []string

	for _, col := range table.Columns {
		t, f := openAPIType(col.Type)
		props[col.Name] = schemaOrRef{Type: t, Format: f, Enum: col.AllowedValues}
		if col.Required {
			required = append(required, col.Name)
		}
	}

	return schemaOrRef{Type: "object", Properties: props, Required: required}
}

func openAPIType(zeepType string) (typ, format string) {
	switch zeepType {
	case "integer":
		return "integer", "int32"
	case "bigint":
		return "integer", "int64"
	case "decimal", "numeric":
		return "number", "double"
	case "boolean":
		return "boolean", ""
	case "uuid":
		return "string", "uuid"
	case "timestamptz":
		return "string", "date-time"
	case "jsonb":
		return "object", ""
	case "enum":
		// enum is TEXT + CHECK at the DB layer (see provisioner.pgType) — the
		// allowed-values list is carried separately via schemaOrRef.Enum,
		// set by the caller from col.AllowedValues.
		return "string", ""
	default:
		return "string", ""
	}
}

func jsonContent(s schemaOrRef) map[string]mediaType {
	return map[string]mediaType{"application/json": {Schema: s}}
}

func addFilePaths(spec *Spec, appName string, security []map[string][]string) {
	base := fmt.Sprintf("/%s/files", appName)

	fileSchema := schemaOrRef{
		Type: "object",
		Properties: map[string]schemaOrRef{
			"id":         {Type: "string", Format: "uuid"},
			"name":       {Type: "string"},
			"size":       {Type: "integer", Format: "int64"},
			"mime_type":  {Type: "string"},
			"url":        {Type: "string"},
			"created_at": {Type: "string", Format: "date-time"},
		},
	}

	urlSchema := schemaOrRef{
		Type: "object",
		Properties: map[string]schemaOrRef{
			"url": {Type: "string"},
		},
	}

	idParam := parameter{
		Name:     "id",
		In:       "path",
		Required: true,
		Schema:   schemaOrRef{Type: "string", Format: "uuid"},
	}

	spec.Paths[base+"/"] = pathItem{
		Get: &operation{
			Tags:        []string{appName},
			Summary:     "List files",
			OperationID: fmt.Sprintf("list_files_%s", appName),
			Security:    security,
			Parameters: []parameter{
				{Name: "limit", In: "query", Schema: schemaOrRef{Type: "integer", Format: "int32"}},
				{Name: "offset", In: "query", Schema: schemaOrRef{Type: "integer", Format: "int32"}},
			},
			Responses: map[string]response{
				"200": {Description: "OK", Content: jsonContent(schemaOrRef{
					Type:  "array",
					Items: &schemaOrRef{Ref: "#/components/schemas/" + appName + "_file"},
				})},
				"401": {Description: "Unauthorized"},
			},
		},
		Post: &operation{
			Tags:        []string{appName},
			Summary:     "Upload file",
			OperationID: fmt.Sprintf("upload_file_%s", appName),
			Security:    security,
			RequestBody: &requestBody{
				Required: true,
				Content: map[string]mediaType{
					"multipart/form-data": {
						Schema: schemaOrRef{
							Type: "object",
							Properties: map[string]schemaOrRef{
								"file": {Type: "string", Format: "binary"},
							},
							Required: []string{"file"},
						},
					},
				},
			},
			Responses: map[string]response{
				"201": {Description: "Created", Content: jsonContent(schemaOrRef{Ref: "#/components/schemas/" + appName + "_file"})},
				"400": {Description: "Bad Request"},
				"401": {Description: "Unauthorized"},
			},
		},
	}

	spec.Paths[base+"/{id}"] = pathItem{
		Get: &operation{
			Tags:        []string{appName},
			Summary:     "Get file metadata",
			OperationID: fmt.Sprintf("get_file_%s", appName),
			Security:    security,
			Parameters:  []parameter{idParam},
			Responses: map[string]response{
				"200": {Description: "OK", Content: jsonContent(schemaOrRef{Ref: "#/components/schemas/" + appName + "_file"})},
				"401": {Description: "Unauthorized"},
				"404": {Description: "Not Found"},
			},
		},
		Delete: &operation{
			Tags:        []string{appName},
			Summary:     "Delete file",
			OperationID: fmt.Sprintf("delete_file_%s", appName),
			Security:    security,
			Parameters:  []parameter{idParam},
			Responses: map[string]response{
				"204": {Description: "No Content"},
				"401": {Description: "Unauthorized"},
				"404": {Description: "Not Found"},
			},
		},
	}

	spec.Paths[base+"/{id}/download"] = pathItem{
		Get: &operation{
			Tags:        []string{appName},
			Summary:     "Download file (redirects to signed URL)",
			OperationID: fmt.Sprintf("download_file_%s", appName),
			Security:    security,
			Parameters: []parameter{
				idParam,
				{Name: "ttl", In: "query", Schema: schemaOrRef{Type: "integer"}},
			},
			Responses: map[string]response{
				"302": {Description: "Redirect to signed S3 URL"},
				"401": {Description: "Unauthorized"},
				"404": {Description: "Not Found"},
			},
		},
	}

	spec.Paths[base+"/{id}/url"] = pathItem{
		Get: &operation{
			Tags:        []string{appName},
			Summary:     "Get signed URL for file",
			OperationID: fmt.Sprintf("signed_url_file_%s", appName),
			Security:    security,
			Parameters: []parameter{
				idParam,
				{Name: "ttl", In: "query", Schema: schemaOrRef{Type: "integer"}},
			},
			Responses: map[string]response{
				"200": {Description: "OK", Content: jsonContent(urlSchema)},
				"401": {Description: "Unauthorized"},
				"404": {Description: "Not Found"},
			},
		},
	}

	spec.Components.Schemas[appName+"_file"] = fileSchema
}

func addAuthPaths(spec *Spec, appName string, security []map[string][]string) {
	base := fmt.Sprintf("/%s/auth", appName)
	noSec := []map[string][]string{}

	tokenWithRefresh := schemaOrRef{
		Type: "object",
		Properties: map[string]schemaOrRef{
			"token":         {Type: "string"},
			"refresh_token": {Type: "string"},
		},
	}

	spec.Paths[base+"/register"] = pathItem{Post: &operation{
		Tags: []string{appName}, Summary: "Register", OperationID: "auth_register_" + appName,
		Security: noSec,
		RequestBody: &requestBody{Required: true, Content: jsonContent(schemaOrRef{
			Type: "object",
			Properties: map[string]schemaOrRef{
				"email":    {Type: "string"},
				"password": {Type: "string"},
				"name":     {Type: "string"},
				"phone":    {Type: "string"},
			},
			Required: []string{"email", "password"},
		})},
		Responses: map[string]response{
			"201": {Description: "Created", Content: jsonContent(tokenWithRefresh)},
			"400": {Description: "Bad Request"}, "409": {Description: "Conflict"},
		},
	}}

	spec.Paths[base+"/login"] = pathItem{Post: &operation{
		Tags: []string{appName}, Summary: "Login", OperationID: "auth_login_" + appName,
		Security: noSec,
		RequestBody: &requestBody{Required: true, Content: jsonContent(schemaOrRef{
			Type: "object",
			Properties: map[string]schemaOrRef{
				"email":    {Type: "string"},
				"password": {Type: "string"},
			},
			Required: []string{"email", "password"},
		})},
		Responses: map[string]response{
			"200": {Description: "OK", Content: jsonContent(tokenWithRefresh)},
			"401": {Description: "Unauthorized"},
		},
	}}

	addEndUserPaths(spec, appName, security)
}

// addEndUserPaths documents the routes that act on the signed-in end user
// (POST /refresh, POST /logout, GET/PATCH /me). They exist for every app with end-user
// sign-in — email/password or Google — so addAuthPaths calls this and the
// generator also calls it for Google-only apps.
func addEndUserPaths(spec *Spec, appName string, security []map[string][]string) {
	base := fmt.Sprintf("/%s/auth", appName)

	tokenWithRefresh := schemaOrRef{
		Type: "object",
		Properties: map[string]schemaOrRef{
			"token":         {Type: "string"},
			"refresh_token": {Type: "string"},
		},
	}

	spec.Paths[base+"/refresh"] = pathItem{Post: &operation{
		Tags: []string{appName}, Summary: "Refresh token", OperationID: "auth_refresh_" + appName,
		Security: []map[string][]string{},
		RequestBody: &requestBody{Required: true, Content: jsonContent(schemaOrRef{
			Type: "object",
			Properties: map[string]schemaOrRef{
				"refresh_token": {Type: "string"},
			},
			Required: []string{"refresh_token"},
		})},
		Responses: map[string]response{
			"200": {Description: "OK", Content: jsonContent(tokenWithRefresh)},
			"401": {Description: "Unauthorized"},
		},
	}}

	userSchema := schemaOrRef{
		Type: "object",
		Properties: map[string]schemaOrRef{
			"id":         {Type: "string", Format: "uuid"},
			"email":      {Type: "string"},
			"phone":      {Type: "string"},
			"name":       {Type: "string"},
			"avatar_url": {Type: "string"},
			// Read from the database, not the token: the JWT role claim only
			// changes at the next sign-in.
			"role":       {Type: "string", ReadOnly: true},
			"created_at": {Type: "string", Format: "date-time"},
			"updated_at": {Type: "string", Format: "date-time"},
		},
	}

	sessionSchema := schemaOrRef{
		Type: "object",
		Properties: map[string]schemaOrRef{
			"id":           {Type: "string", Format: "uuid"},
			"name":         {Type: "string"},
			"created_at":   {Type: "string", Format: "date-time"},
			"last_used_at": {Type: "string", Format: "date-time"},
			"expires_at":   {Type: "string", Format: "date-time"},
			"current":      {Type: "boolean"},
		},
	}
	spec.Paths[base+"/sessions"] = pathItem{Get: &operation{
		Tags: []string{appName}, Summary: "List the current user's sessions", OperationID: "auth_sessions_list_" + appName,
		Security: security,
		Responses: map[string]response{
			"200": {Description: "OK", Content: jsonContent(schemaOrRef{
				Type:       "object",
				Properties: map[string]schemaOrRef{"sessions": {Type: "array", Items: &sessionSchema}},
			})},
			"401": {Description: "Unauthorized"},
		},
	}}
	spec.Paths[base+"/sessions/{sessionId}"] = pathItem{Delete: &operation{
		Tags: []string{appName}, Summary: "Revoke one session", OperationID: "auth_sessions_revoke_" + appName,
		Security:   security,
		Parameters: []parameter{{Name: "sessionId", In: "path", Required: true, Schema: schemaOrRef{Type: "string", Format: "uuid"}}},
		Responses: map[string]response{
			"204": {Description: "No Content"},
			"401": {Description: "Unauthorized"},
			"404": {Description: "Not Found"},
		},
	}}

	spec.Paths[base+"/logout"] = pathItem{Post: &operation{
		Tags:        []string{appName},
		Summary:     "Logout",
		OperationID: "auth_logout_" + appName,
		Security:    security,
		Responses: map[string]response{
			"204": {Description: "No Content"},
			"401": {Description: "Unauthorized"},
		},
	}}

	// PUT and PATCH are the same operation (the server routes PUT to the
	// PATCH handler; the SDK clients send PUT), so both are documented.
	// The PATCH operation used to be named "auth_me_put_<app>"; that id now
	// belongs to the PUT operation, which behaves identically.
	updateMe := func(operationID string) *operation {
		return &operation{
			Tags: []string{appName}, Summary: "Update current user", OperationID: operationID,
			Security: security,
			RequestBody: &requestBody{Required: true, Content: jsonContent(schemaOrRef{
				Type: "object",
				Properties: map[string]schemaOrRef{
					"name":       {Type: "string"},
					"phone":      {Type: "string"},
					"avatar_url": {Type: "string"},
				},
			})},
			Responses: map[string]response{"200": {Description: "OK", Content: jsonContent(userSchema)}, "401": {Description: "Unauthorized"}},
		}
	}

	spec.Paths[base+"/me"] = pathItem{
		Get: &operation{
			Tags: []string{appName}, Summary: "Get current user", OperationID: "auth_me_get_" + appName,
			Security:  security,
			Responses: map[string]response{"200": {Description: "OK", Content: jsonContent(userSchema)}, "401": {Description: "Unauthorized"}},
		},
		Put:   updateMe("auth_me_put_" + appName),
		Patch: updateMe("auth_me_patch_" + appName),
	}
}

// googleAuthEnabled reports whether Google OAuth is configured and enabled
// for the app. Mirrors the enabled-check in AppGoogleHandler.getGoogleConfig
// (internal/auth/google.go) exactly, including the client_id requirement —
// enabled:true with no client_id still makes getGoogleConfig fail and
// /google/login 503, so the doc must not advertise the routes for that case.
func googleAuthEnabled(app *registry.App) bool {
	if app.AuthProviders == nil {
		return false
	}
	cfg, ok := app.AuthProviders["google"].(map[string]any)
	if !ok {
		return false
	}
	enabled, _ := cfg["enabled"].(bool)
	if !enabled {
		return false
	}
	clientID, _ := cfg["client_id"].(string)
	return clientID != ""
}

// addAuthProvidersPath documents GET /{app}/auth/providers, which
// AppGoogleHandler.ListProviders (internal/auth/google.go) registers
// unconditionally for every app (internal/server/server.go) regardless of
// which providers are enabled — so, unlike addAuthPaths/addGoogleAuthPaths,
// this must always be added, not gated on any provider's enabled flag.
func addAuthProvidersPath(spec *Spec, appName string) {
	base := fmt.Sprintf("/%s/auth", appName)
	noSec := []map[string][]string{}

	providersSchema := schemaOrRef{
		Type: "object",
		Properties: map[string]schemaOrRef{
			"google": {
				Type: "object",
				Properties: map[string]schemaOrRef{
					"enabled":   {Type: "boolean"},
					"client_id": {Type: "string"},
				},
			},
			"email": {
				Type: "object",
				Properties: map[string]schemaOrRef{
					"enabled": {Type: "boolean"},
				},
			},
		},
	}

	spec.Paths[base+"/providers"] = pathItem{Get: &operation{
		Tags: []string{appName}, Summary: "List enabled auth providers", OperationID: "auth_providers_" + appName,
		Security: noSec,
		Responses: map[string]response{
			"200": {Description: "OK", Content: jsonContent(providersSchema)},
			"404": {Description: "App not found"},
		},
	}}
}

func addGoogleAuthPaths(spec *Spec, appName string) {
	base := fmt.Sprintf("/%s/auth", appName)
	noSec := []map[string][]string{}

	spec.Paths[base+"/google/login"] = pathItem{Get: &operation{
		Tags:        []string{appName},
		Summary:     "Start Google OAuth sign-in (redirects to Google)",
		OperationID: "auth_google_login_" + appName,
		Security:    noSec,
		Parameters: []parameter{
			{
				Name:        "redirect",
				In:          "query",
				Description: "Where to send the tokens after sign-in (as `#token=...&refresh_token=...`). Must match an entry of the app's Google redirect allowlist (Dashboard → App → Login → Allowed redirect URLs); an empty allowlist rejects every value. Omit it to receive the tokens as JSON from the callback.",
				Schema:      schemaOrRef{Type: "string"},
			},
		},
		Responses: map[string]response{
			"302": {Description: "Redirect to Google's consent screen"},
			"400": {Description: "redirect URL not allowed (not in the app's redirect allowlist)"},
			"503": {Description: "Google OAuth not configured for this app"},
		},
	}}

	spec.Paths[base+"/google/callback"] = pathItem{Get: &operation{
		Tags:        []string{appName},
		Summary:     "Google OAuth callback. Redirects to the caller's `redirect` URL with the JWT and refresh token in the fragment (`#token=...&refresh_token=...`), or `#error=...` on failure. The `redirect` is checked again against the app's current redirect allowlist; if it is no longer allowed, answers 400 without redirecting and without issuing a token. If no `redirect` was passed to /google/login, returns `token` and `refresh_token` as JSON instead.",
		OperationID: "auth_google_callback_" + appName,
		Security:    noSec,
		Parameters: []parameter{
			{Name: "code", In: "query", Schema: schemaOrRef{Type: "string"}},
			{Name: "state", In: "query", Schema: schemaOrRef{Type: "string"}},
			{Name: "error", In: "query", Schema: schemaOrRef{Type: "string"}},
		},
		Responses: map[string]response{
			"200": {Description: "OK (only when no redirect was requested)", Content: jsonContent(schemaOrRef{
				Type:       "object",
				Properties: map[string]schemaOrRef{"token": {Type: "string"}},
			})},
			"302": {Description: "Redirect to the app's frontend with token/error in the URL fragment"},
			"400": {Description: "Bad Request"},
			"403": {Description: "Email domain not allowed"},
			"500": {Description: "Internal Server Error"},
			"503": {Description: "Google OAuth not configured for this app"},
		},
	}}
}

func addAppTokenRefreshPath(spec *Spec, appName string, security []map[string][]string) {
	base := fmt.Sprintf("/%s/auth", appName)

	spec.Paths[base+"/token/refresh"] = pathItem{Post: &operation{
		Tags:        []string{appName},
		Summary:     "Refresh app token — for apps without email/password auth only. App tokens are created and revoked from the dashboard, not this API; this endpoint only reissues an existing one with the same jti and a renewed expiration.",
		OperationID: "auth_token_refresh_" + appName,
		Security:    security,
		Responses: map[string]response{
			"200": {Description: "OK", Content: jsonContent(schemaOrRef{
				Type: "object",
				Properties: map[string]schemaOrRef{
					"token": {Type: "string"},
				},
			})},
			"401": {Description: "Unauthorized"},
		},
	}}
}
