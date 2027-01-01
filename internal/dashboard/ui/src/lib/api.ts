import { useEffect, useRef } from 'react'
import {
  useQuery,
  useMutation,
  useQueryClient,
  keepPreviousData,
  UseQueryResult,
  UseMutationResult,
} from '@tanstack/react-query'
import { toast } from 'sonner'


export interface ReferenceDef {
  table: string
  column: string
  on_delete?: '' | 'cascade' | 'restrict' | 'set_null' | 'no_action'
}

export interface ColumnDef {
  name: string
  type: string
  required: boolean
  default: string
  default_is_expression?: boolean
  unique: boolean
  references?: ReferenceDef | null
  // allowed_values is the fixed set of values a "enum"-type column accepts
  // (column-enum-type T1's Go counterpart: config.ColumnConfig.AllowedValues).
  // Only meaningful when type === "enum".
  allowed_values?: string[]
}

// One clause of a partial index's condition. Literal values only — the
// backend refuses JWT claims here (issue #78).
export interface IndexCondition {
  column: string
  operator: string
  value?: string
  logic?: string
}

export interface IndexDef {
  name: string
  columns: string[]
  unique?: boolean
  where?: IndexCondition[]
}

export interface TableDef {
  id?: string
  name: string
  rls: string
  columns: ColumnDef[]
  indexes?: IndexDef[]
}

export interface AppDef {
  id: string
  name: string
  jwt_secret: string
  auth_email_enabled: boolean
  enduser_roles_config: string[]
  default_enduser_role: string
  /** Per-provider login config (google, ...); `enabled` says whether that login is on. */
  auth_providers?: Record<string, { enabled?: boolean } | undefined>
  owner_id: string
  owner_email?: string
  owner_name?: string
  created_at: string
  tables: TableDef[]
  can_write?: boolean
}

export interface CreateAppInput {
  name: string
  auth_email_enabled: boolean
}


export interface PublicConfig {
  theme: string
  google_oauth_enabled: boolean
}

export function usePublicConfig() {
  return useQuery({
    queryKey: ['public-config'],
    queryFn: () =>
      fetch('/dashboard/api/config').then((r) => r.json()) as Promise<PublicConfig>,
    staleTime: 60000,
  })
}

export interface SystemConfig {
  soft_delete_enabled: boolean
  max_csv_export_rows: number
  statement_timeout_ms: number
  require_rls_default: boolean
  retention_days: number
}

export function useSystemConfig(): UseQueryResult<SystemConfig> {
  return useQuery({
    queryKey: ['system-config'],
    queryFn: () => apiFetch<SystemConfig>('/dashboard/api/config/system'),
    staleTime: 60000,
  })
}

let redirectingToLogin = false

// An expired or revoked session answers 401 on every API call, but nothing told the
// user: pages just showed a generic error. Send them to /login and bring them back to
// the same screen afterwards. A full navigation (not the router) is deliberate: it
// drops the query cache with the dead session, and it cannot be held back by the
// unsaved-changes blocker, which would otherwise trap a user whose edits can't be saved.
export function redirectToLoginOnUnauthorized(): void {
  const { pathname, search } = window.location
  if (redirectingToLogin || pathname.startsWith('/dashboard/login')) return
  redirectingToLogin = true
  const returnTo = encodeURIComponent(pathname + search)
  window.location.assign(`/dashboard/login?return_to=${returnTo}`)
  // With unsaved edits the browser asks before leaving. If the user stays (to copy what
  // they typed), the page is still here: let the next 401 try again instead of never.
  setTimeout(() => {
    redirectingToLogin = false
  }, 2000)
}

// Drop-in `fetch` that sends the session on 401 to the login screen. For call sites that
// need the raw Response (custom error handling); everything else should use apiFetch.
export async function authFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const res = await fetch(input, init)
  if (res.status === 401 && (await isSessionExpired(res))) redirectToLoginOnUnauthorized()
  return res
}

// Not every 401 means the session is gone: changing a password with a wrong current
// password also answers 401 ("current password is incorrect"). Only the auth middleware's
// body, {"error":"unauthorized"}, is a dead session.
async function isSessionExpired(res: Response): Promise<boolean> {
  try {
    const body = await res.clone().json()
    return body?.error === 'unauthorized'
  } catch {
    return false
  }
}

// ApiError is what apiFetch throws for a non-2xx answer. It is still an Error whose
// message is the server's English `error` string (so `toast.error(e.message)` keeps
// working), and it also carries the HTTP status and the machine-readable `reason` some
// routes add next to `error` (e.g. the builder publish 409s), so UIs can branch on a code
// instead of parsing text.
export class ApiError extends Error {
  readonly status: number
  readonly reason: string | undefined
  /** The parsed JSON error body, for routes that add structured fields next to `error`/`reason`. */
  readonly details: Record<string, unknown> | undefined

  constructor(message: string, status: number, reason?: string, details?: Record<string, unknown>) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.reason = reason
    this.details = details
  }
}

async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await authFetch(path, { credentials: 'include', ...init })
  if (!res.ok) {
    let message = `HTTP ${res.status}`
    let reason: string | undefined
    let details: Record<string, unknown> | undefined
    try {
      const body = await res.json()
      message = body.error ?? body.message ?? message
      if (typeof body.reason === 'string') reason = body.reason
      if (body && typeof body === 'object' && !Array.isArray(body)) details = body
    } catch {
    }
    throw new ApiError(message, res.status, reason, details)
  }
  if (res.status === 204) return undefined as unknown as T
  return res.json() as Promise<T>
}


export function useApps(): UseQueryResult<AppDef[]> {
  return useQuery({
    queryKey: ['apps'],
    queryFn: () => apiFetch<AppDef[]>('/dashboard/api/apps'),
  })
}

export function useApp(id: string): UseQueryResult<AppDef> {
  return useQuery({
    queryKey: ['apps', id],
    queryFn: () => apiFetch<AppDef>(`/dashboard/api/apps/${id}`),
    enabled: Boolean(id),
  })
}

export function useCreateApp(): UseMutationResult<AppDef, Error, CreateAppInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: CreateAppInput) =>
      apiFetch<AppDef>('/dashboard/api/apps', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

export function useUpdateApp(): UseMutationResult<AppDef, Error, { id: string } & CreateAppInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...input }) =>
      apiFetch<AppDef>(`/dashboard/api/apps/${id}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

export function useDeleteApp(): UseMutationResult<void, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) =>
      apiFetch<void>(`/dashboard/api/apps/${id}`, { method: 'DELETE' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

export function useCreateAppTable(appId: string): UseMutationResult<TableDef, Error, TableDef> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (table: TableDef) =>
      apiFetch<TableDef>(`/dashboard/api/apps/${appId}/tables`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(table),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

export function useUpdateAppTable(
  appId: string,
): UseMutationResult<TableDef, Error, { tableId: string; rls: string; columns: ColumnDef[]; indexes?: IndexDef[] }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ tableId, ...input }) =>
      apiFetch<TableDef>(`/dashboard/api/apps/${appId}/tables/${tableId}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

// useUpdateColumnEnumValues calls the dedicated PATCH endpoint for
// widening/narrowing an existing enum column's allowed values — the generic
// useUpdateAppTable's PUT path can't apply this change (the REST handler
// rejects an AllowedValues change on an existing column, see AGENTS.md's
// column-enum-type notes).
export function useUpdateColumnEnumValues(
  appId: string,
  tableId: string,
): UseMutationResult<void, Error, { columnName: string; values: string[] }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ columnName, values }) =>
      apiFetch<void>(
        `/dashboard/api/apps/${appId}/tables/${tableId}/columns/${encodeURIComponent(columnName)}/enum-values`,
        {
          method: 'PATCH',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ allowed_values: values }),
        },
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useDeleteAppTable(appId: string): UseMutationResult<void, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (tableId: string) =>
      apiFetch<void>(`/dashboard/api/apps/${appId}/tables/${tableId}`, { method: 'DELETE' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}


export interface PolicyClause {
  column: string
  operator: string
  value_source?: string
  value?: string
  logic?: string
}

export interface PolicyDef {
  name: string
  action: string
  roles: string[]
  clauses: PolicyClause[]
}

export interface TablePolicyRow {
  id: string
  table_name: string
  action: string
  roles: string[]
  clauses: PolicyClause[]
  pg_policy_name: string
  created_at: string
  created_by: string
  updated_at: string | null
  updated_by: string | null
}

export function useTablePolicies(appId: string, table: string): UseQueryResult<TablePolicyRow[]> {
  return useQuery({
    queryKey: ['table-policies', appId, table],
    queryFn: () =>
      apiFetch<TablePolicyRow[]>(`/dashboard/api/apps/${appId}/tables/${table}/policies`),
    enabled: Boolean(appId) && Boolean(table),
  })
}

export function useCreateTablePolicy(
  appId: string,
  table: string,
): UseMutationResult<TablePolicyRow, Error, PolicyDef> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (def: PolicyDef) =>
      apiFetch<TablePolicyRow>(`/dashboard/api/apps/${appId}/tables/${table}/policies`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(def),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['table-policies', appId, table] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useUpdateTablePolicy(
  appId: string,
  table: string,
): UseMutationResult<TablePolicyRow, Error, { policyId: string; def: PolicyDef }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ policyId, def }) =>
      apiFetch<TablePolicyRow>(
        `/dashboard/api/apps/${appId}/tables/${table}/policies/${policyId}`,
        {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(def),
        },
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['table-policies', appId, table] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useDeleteTablePolicy(
  appId: string,
  table: string,
): UseMutationResult<{ message: string }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (policyId: string) =>
      apiFetch<{ message: string }>(
        `/dashboard/api/apps/${appId}/tables/${table}/policies/${policyId}`,
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['table-policies', appId, table] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// ----------------------------------------------------------------------------
// Table row retention (table-row-retention T8). Mirrors the retention handlers
// in internal/dashboard (admin only). Clauses use literal values only.
// ----------------------------------------------------------------------------

export type RetentionOutcome = 'ok' | 'partial' | 'error'
export type RetentionErrorCode = 'invalid_config' | 'fk_violation' | 'timeout' | 'internal'

export interface TableRetention {
  app_id: string
  table_name: string
  column: string
  days: number
  clauses: PolicyClause[]
  enabled: boolean
  last_run_at: string | null
  last_deleted: number | null
  last_outcome: RetentionOutcome | null
  created_at: string
  updated_at: string
}

/** PUT/preview body. Full replace: `clauses` is always sent (an empty array clears them). */
export interface TableRetentionInput {
  column: string
  days: number
  clauses: PolicyClause[]
  enabled?: boolean
}

export interface RetentionRun {
  id: string
  table_name: string
  started_at: string
  finished_at: string
  rows_deleted: number
  status: RetentionOutcome
  error_code?: RetentionErrorCode
}

const retentionPath = (appId: string, table: string) =>
  `/dashboard/api/apps/${appId}/tables/${table}/retention`

export function useTableRetention(
  appId: string,
  table: string,
): UseQueryResult<TableRetention | null> {
  return useQuery({
    queryKey: ['table-retention', appId, table],
    queryFn: () => apiFetch<TableRetention | null>(retentionPath(appId, table)),
    enabled: Boolean(appId) && Boolean(table),
    // 403 (not an app admin) and 404 will not change on a retry.
    retry: (count, error) =>
      !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
  })
}

export function useSetTableRetention(
  appId: string,
  table: string,
): UseMutationResult<TableRetention, Error, TableRetentionInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: TableRetentionInput) =>
      apiFetch<TableRetention>(retentionPath(appId, table), {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...input, clauses: input.clauses ?? [] }),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['table-retention', appId, table] })
      qc.invalidateQueries({ queryKey: ['table-retention-runs', appId, table] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useDeleteTableRetention(
  appId: string,
  table: string,
): UseMutationResult<void, Error, void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => apiFetch<void>(retentionPath(appId, table), { method: 'DELETE' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['table-retention', appId, table] })
      qc.invalidateQueries({ queryKey: ['table-retention-runs', appId, table] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/** Counts the rows a (possibly unsaved) config would delete right now. Deletes nothing. */
export function usePreviewTableRetention(
  appId: string,
  table: string,
): UseMutationResult<{ count: number }, Error, TableRetentionInput> {
  return useMutation({
    mutationFn: (input: TableRetentionInput) =>
      apiFetch<{ count: number }>(`${retentionPath(appId, table)}/preview`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...input, clauses: input.clauses ?? [] }),
      }),
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useTableRetentionRuns(
  appId: string,
  table: string,
  limit = 20,
  offset = 0,
): UseQueryResult<RetentionRun[]> {
  return useQuery({
    queryKey: ['table-retention-runs', appId, table, limit, offset],
    queryFn: () =>
      apiFetch<RetentionRun[]>(
        `${retentionPath(appId, table)}/runs?limit=${limit}&offset=${offset}`,
      ),
    enabled: Boolean(appId) && Boolean(table),
    placeholderData: keepPreviousData,
  })
}


export interface UserDef {
  id: string
  email: string
  name?: string
  role: string
  created_at: string
  /** Derived sign-in method: "google" when the account is linked to Google, "email" otherwise. */
  sign_in?: string
}

export interface CreateUserInput {
  email: string
  name?: string
  password: string
  role: string
}

export function useUsers(): UseQueryResult<UserDef[]> {
  return useQuery({
    queryKey: ['users'],
    queryFn: () => apiFetch<UserDef[]>('/dashboard/api/users'),
  })
}

export function useCreateUser(): UseMutationResult<
  { id: string; email: string; role: string },
  Error,
  CreateUserInput
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input) =>
      apiFetch('/dashboard/api/users', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['users'] })
    },
  })
}

export function useDeleteUser(): UseMutationResult<void, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) =>
      apiFetch<void>(`/dashboard/api/users/${id}`, { method: 'DELETE' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['users'] })
    },
  })
}


export interface AppUserSummary {
  id: string
  email: string
  name: string | null
  phone: string | null
  avatar_url: string | null
  provider: string
  role: string
  active: boolean
  last_sign_in_at: string | null
  created_at: string
}

export interface AppUserProviderCount {
  provider: string
  count: number
}

export interface AppUserListResponse {
  data: AppUserSummary[]
  total: number
  limit: number
  offset: number
  providerCounts: AppUserProviderCount[]
}

export function useAppUsers(
  appId: string,
  search?: string,
  limit?: number,
  offset?: number,
): UseQueryResult<AppUserListResponse> {
  return useQuery({
    queryKey: ['app-users', appId, search, limit, offset],
    queryFn: () => {
      const params = new URLSearchParams()
      if (search) params.set('search', search)
      if (limit) params.set('limit', String(limit))
      if (offset) params.set('offset', String(offset))
      const qs = params.toString()
      return apiFetch<AppUserListResponse>(
        `/dashboard/api/apps/${appId}/users${qs ? '?' + qs : ''}`,
      )
    },
    enabled: Boolean(appId),
  })
}

export function useDeactivateAppUser(): UseMutationResult<
  { message: string },
  Error,
  { appId: string; userId: string }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ appId, userId }) =>
      apiFetch(`/dashboard/api/apps/${appId}/users/${userId}/deactivate`, {
        method: 'PUT',
      }),
    onSuccess: (_data, variables) => {
      qc.invalidateQueries({ queryKey: ['app-users', variables.appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useActivateAppUser(): UseMutationResult<
  { message: string },
  Error,
  { appId: string; userId: string }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ appId, userId }) =>
      apiFetch(`/dashboard/api/apps/${appId}/users/${userId}/activate`, {
        method: 'PUT',
      }),
    onSuccess: (_data, variables) => {
      qc.invalidateQueries({ queryKey: ['app-users', variables.appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useUpdateAppUser(): UseMutationResult<
  { message: string },
  Error,
  { appId: string; userId: string; email: string; phone: string; role: string }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ appId, userId, email, phone, role }) =>
      apiFetch(`/dashboard/api/apps/${appId}/users/${userId}`, {
        method: 'PUT',
        body: JSON.stringify({ email, phone, role }),
      }),
    onSuccess: (_data, variables) => {
      qc.invalidateQueries({ queryKey: ['app-users', variables.appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// roles is always sent when given (an empty list clears it); default_role is
// omitted to keep the stored default and can only be replaced, never cleared.
export function useUpdateAppEnduserRoles(): UseMutationResult<
  { roles: string[]; default_role: string },
  Error,
  { id: string; roles?: string[]; default_role?: string }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, roles, default_role }) =>
      apiFetch<{ roles: string[]; default_role: string }>(`/dashboard/api/apps/${id}/roles`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          ...(roles !== undefined ? { roles } : {}),
          ...(default_role !== undefined ? { default_role } : {}),
        }),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useResetAppUserSessions(): UseMutationResult<
  { message: string },
  Error,
  { appId: string; userId: string }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ appId, userId }) =>
      apiFetch(`/dashboard/api/apps/${appId}/users/${userId}/reset-sessions`, {
        method: 'POST',
      }),
    onSuccess: (_data, variables) => {
      qc.invalidateQueries({ queryKey: ['app-users', variables.appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}


export interface BootstrapStatus {
  bootstrapped: boolean
}

export interface BrandConfig {
  theme: string
  company_name: string
  logo_url: string
  google_oauth_enabled: boolean
}

export function useBootstrapStatus(): UseQueryResult<BootstrapStatus> {
  return useQuery({
    queryKey: ['bootstrap-status'],
    queryFn: () => apiFetch<BootstrapStatus>('/dashboard/api/bootstrap/status'),
    staleTime: Infinity,
    retry: false,
  })
}

export function useBootstrap(): UseMutationResult<
  { message: string; email: string },
  Error,
  { secret: string; email: string; name: string; password: string }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input) =>
      apiFetch('/dashboard/api/bootstrap', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['bootstrap-status'] })
    },
  })
}

export function useBrandConfig(): UseQueryResult<BrandConfig> {
  return useQuery({
    queryKey: ['brand-config'],
    queryFn: () => apiFetch<BrandConfig>('/dashboard/api/config'),
    staleTime: 30000,
  })
}


export interface DataBrowserColumn {
  name: string
  type: string
  allowed_values?: string[]
}

export interface DataBrowserTable {
  name: string
  columns: DataBrowserColumn[]
  count: number
}

export interface DataBrowserApp {
  name: string
  tables: DataBrowserTable[]
}

export interface QueryResult {
  data: Record<string, unknown>[]
  count: number
  limit: number
  offset: number
}

export function useDataBrowserApps(): UseQueryResult<DataBrowserApp[]> {
  return useQuery({
    queryKey: ['data-browser-apps'],
    queryFn: () => apiFetch<DataBrowserApp[]>('/dashboard/api/data-browser/apps'),
  })
}

export function useDataBrowserQuery(
  app: string,
  table: string,
  limit: number,
  offset: number,
  order?: string,
  filters?: Record<string, string>,
): UseQueryResult<QueryResult> {
  return useQuery({
    queryKey: ['data-browser-query', app, table, limit, offset, order, filters],
    queryFn: () => {
      const params = new URLSearchParams()
      params.set('app', app)
      params.set('table', table)
      params.set('limit', String(limit))
      params.set('offset', String(offset))
      if (order) params.set('order', order)
      if (filters) {
        for (const [col, val] of Object.entries(filters)) {
          if (val) params.set(col, val)
        }
      }
      return apiFetch<QueryResult>(`/dashboard/api/data-browser/query?${params}`)
    },
    enabled: Boolean(app) && Boolean(table),
  })
}

export async function exportDataBrowserCSV(
  app: string,
  table: string,
  filters?: Record<string, string>,
): Promise<void> {
  const params = new URLSearchParams()
  params.set('app', app)
  params.set('table', table)
  if (filters) {
    for (const [col, val] of Object.entries(filters)) {
      if (val) params.set(col, val)
    }
  }
  const res = await authFetch(`/dashboard/api/data-browser/export?${params}`, {
    credentials: 'include',
  })
  if (!res.ok) throw new Error('Export failed')
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${app}_${table}.csv`
  a.click()
  URL.revokeObjectURL(url)
}

export interface MutationRowInput {
  app: string
  table: string
  data: Record<string, unknown>
}

export interface UpdateRowInput extends MutationRowInput {
  id: string
}

export interface RowResponse {
  data: Record<string, unknown>
}

export function useCreateDataBrowserRow(): UseMutationResult<RowResponse, Error, MutationRowInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: MutationRowInput) =>
      apiFetch<RowResponse>('/dashboard/api/data-browser/row', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: (_data, variables) => {
      qc.invalidateQueries({ queryKey: ['data-browser-query', variables.app, variables.table] })
    },
  })
}

export function useUpdateDataBrowserRow(): UseMutationResult<RowResponse, Error, UpdateRowInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: UpdateRowInput) =>
      apiFetch<RowResponse>('/dashboard/api/data-browser/row', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: (_data, variables) => {
      qc.invalidateQueries({ queryKey: ['data-browser-query', variables.app, variables.table] })
    },
  })
}

export function useDeleteDataBrowserRow(): UseMutationResult<void, Error, { app: string; table: string; id: string }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ app, table, id }) =>
      apiFetch<void>(`/dashboard/api/data-browser/row?app=${encodeURIComponent(app)}&table=${encodeURIComponent(table)}&id=${encodeURIComponent(id)}`, {
        method: 'DELETE',
      }),
    onSuccess: (_data, variables) => {
      qc.invalidateQueries({ queryKey: ['data-browser-query', variables.app, variables.table] })
    },
  })
}


export interface LogEntry {
  timestamp: string
  app: string
  method: string
  path: string
  query?: string
  status: number
  latency_ms: number
  user_agent?: string
  remote_addr?: string
  req_body?: string
  res_body?: string
  content_type?: string
}

export interface LogMetrics {
  total_requests: number
  requests_per_app: Record<string, number>
  avg_latency_ms: number
  errors_4xx: number
  errors_5xx: number
  method_breakdown: Record<string, number>
}

export function useLogs(appFilter?: string, autoRefresh = true): UseQueryResult<LogEntry[]> {
  return useQuery({
    queryKey: ['logs', appFilter],
    queryFn: () => {
      const params = new URLSearchParams()
      params.set('limit', '200')
      if (appFilter) params.set('app', appFilter)
      return apiFetch<LogEntry[]>(`/dashboard/api/logs?${params}`)
    },
    refetchInterval: autoRefresh ? 10000 : false,
  })
}

export function useLogMetrics(autoRefresh = true): UseQueryResult<LogMetrics> {
  return useQuery({
    queryKey: ['logs-metrics'],
    queryFn: () => apiFetch<LogMetrics>('/dashboard/api/logs/metrics'),
    refetchInterval: autoRefresh ? 10000 : false,
  })
}


export interface ChangeMyPasswordInput {
  current_password: string
  new_password: string
  confirm_password: string
}

export interface ChangeUserPasswordInput {
  new_password: string
  confirm_password: string
}

export interface AppToken {
  id: string
  app_id: string
  name: string
  jti: string
  expires_at: string | null
  revoked_at: string | null
  last_used_at: string | null
  created_at: string
}

export interface CreateAppTokenInput {
  name: string
  expiration: '7d' | '30d' | '365d' | 'never'
}

export interface CreateAppTokenResponse {
  token: string
  row: AppToken
}

export function useAppTokens(appId: string): UseQueryResult<AppToken[]> {
  return useQuery({
    queryKey: ['app-tokens', appId],
    queryFn: () => apiFetch<AppToken[]>(`/dashboard/api/apps/${appId}/tokens`),
    enabled: Boolean(appId),
  })
}

export function useCreateAppToken(appId: string): UseMutationResult<CreateAppTokenResponse, Error, CreateAppTokenInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input) =>
      apiFetch<CreateAppTokenResponse>(`/dashboard/api/apps/${appId}/tokens`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['app-tokens', appId] })
    },
  })
}

export function useRevokeAppToken(appId: string): UseMutationResult<{ message: string }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (tokenId) =>
      apiFetch(`/dashboard/api/apps/${appId}/tokens/${tokenId}/revoke`, { method: 'POST' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['app-tokens', appId] })
    },
  })
}

export function useRegenerateAppSecret(appId: string): UseMutationResult<{ jwt_secret: string }, Error, void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () =>
      apiFetch<{ jwt_secret: string }>(`/dashboard/api/apps/${appId}/regenerate-secret`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ confirm: true }),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
      qc.invalidateQueries({ queryKey: ['app-tokens', appId] })
    },
  })
}

export function useAppSecret(appId: string): UseQueryResult<{ jwt_secret: string }> {
  return useQuery({
    queryKey: ['app-secret', appId],
    queryFn: () => apiFetch<{ jwt_secret: string }>(`/dashboard/api/apps/${appId}/secret`),
    enabled: Boolean(appId),
  })
}

export function useChangeMyPassword(): UseMutationResult<
  { message: string },
  Error,
  ChangeMyPasswordInput
> {
  return useMutation({
    mutationFn: (input) =>
      apiFetch('/dashboard/api/me/password', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
  })
}

export function useChangeUserPassword(): UseMutationResult<
  { message: string },
  Error,
  { userId: string } & ChangeUserPasswordInput
> {
  return useMutation({
    mutationFn: ({ userId, ...input }) =>
      apiFetch(`/dashboard/api/users/${userId}/password`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
  })
}

// PersonalAccessToken mirrors internal/dashboard/pat_store.go's PATRow —
// token_hash is intentionally never a field here (mcp-server spec P1 AC1).
export interface PersonalAccessToken {
  id: string
  user_id: string
  name: string
  kind: 'manual' | 'ephemeral' | 'oauth'
  oauth_client_id?: string
  expires_at?: string
  revoked_at?: string
  last_used_at?: string
  created_at: string
}

// CreatePATResult is PersonalAccessToken plus the plaintext token, present
// only on the create response (shown once, never retrievable again).
export interface CreatePATResult extends PersonalAccessToken {
  token: string
}

export function usePATs(): UseQueryResult<PersonalAccessToken[]> {
  return useQuery({
    queryKey: ['pats'],
    queryFn: () => apiFetch<PersonalAccessToken[]>('/dashboard/api/me/pats'),
  })
}

export function useCreatePAT(): UseMutationResult<CreatePATResult, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (name: string) =>
      apiFetch<CreatePATResult>('/dashboard/api/me/pats', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name }),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['pats'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useRevokePAT(): UseMutationResult<{ message: string }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (patId: string) =>
      apiFetch<{ message: string }>(`/dashboard/api/me/pats/${patId}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['pats'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// RegisteredOAuthClient mirrors internal/dashboard/oauth_client_store.go's
// OAuthClient — a dynamically self-registered MCP client (RFC 7591).
export interface RegisteredOAuthClient {
  id: string
  name: string
  redirect_uris: string[]
  created_at: string
}

export function useOAuthClients(): UseQueryResult<RegisteredOAuthClient[]> {
  return useQuery({
    queryKey: ['oauth-clients'],
    queryFn: () => apiFetch<RegisteredOAuthClient[]>('/dashboard/api/oauth-clients'),
  })
}

export function useDeleteOAuthClient(): UseMutationResult<{ message: string }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (clientId: string) =>
      apiFetch<{ message: string }>(`/dashboard/api/oauth-clients/${clientId}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['oauth-clients'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export interface AuditEntry {
  id: string
  user_id: string
  user_email: string
  action: string
  resource_type: string
  resource_id?: string
  resource_name?: string
  metadata?: Record<string, unknown>
  ip_address?: string
  created_at: string
}

export interface AuditLogResponse {
  data: AuditEntry[]
  total: number
  limit: number
  offset: number
}

export function useAuditLog(
  limit = 50,
  offset = 0,
  action?: string,
  category?: string,
  userEmail?: string,
): UseQueryResult<AuditLogResponse> {
  return useQuery({
    queryKey: ['audit-log', limit, offset, action, category, userEmail],
    queryFn: () => {
      const params = new URLSearchParams()
      params.set('limit', String(limit))
      params.set('offset', String(offset))
      if (action) params.set('action', action)
      if (category) params.set('category', category)
      if (userEmail) params.set('user_email', userEmail)
      return apiFetch<AuditLogResponse>(`/dashboard/api/audit-log?${params}`)
    },
  })
}

export function useUpdateBrandConfig(): UseMutationResult<
  BrandConfig,
  Error,
  { theme?: string; company_name?: string; logo_url?: string }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input) =>
      apiFetch<BrandConfig>('/dashboard/api/config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: (data) => {
      qc.setQueryData(['brand-config'], data)
    },
  })
}


// ---- App members (rbac-per-app T-06 + T-09) ----

export type AppRole = 'admin' | 'editor' | 'viewer'

export interface AppMember {
  id: string
  user_id: string
  role: AppRole
  created_at: string
  /** Name and email of the member, filled by the list endpoint (empty on add/update responses). */
  user_name?: string
  user_email?: string
}

export interface AppMemberListResponse {
  members: AppMember[]
}

export type AppAxis = 'backend' | 'frontend'

function appMembersPath(axis: AppAxis, appId: string): string {
  const base = axis === 'backend' ? 'apps' : 'frontend-apps'
  return `/dashboard/api/${base}/${appId}/members`
}

function appMemberCandidatesPath(axis: AppAxis, appId: string): string {
  const base = axis === 'backend' ? 'apps' : 'frontend-apps'
  return `/dashboard/api/${base}/${appId}/member-candidates`
}

/**
 * Returns the membership list for an app. Per T-06 AC-6, the backend
 * returns 403 for editor/viewer/non-member on every /members endpoint
 * (including GET), so a non-admin caller will see `error` set rather
 * than an empty list — the component should render a "no access" state.
 */
export function useAppMembers(
  appId: string,
  axis: AppAxis,
): UseQueryResult<AppMemberListResponse> {
  return useQuery({
    queryKey: ['app-members', axis, appId],
    queryFn: () => apiFetch<AppMemberListResponse>(appMembersPath(axis, appId)),
    enabled: Boolean(appId),
  })
}

/** A user an app manager can still add: only what the picker needs. */
export interface AppMemberCandidate {
  id: string
  name?: string
  email: string
}

/**
 * Users that are not members of the app yet, for the "Add member" picker. Unlike GET /users
 * (superadmin-only) it works for any manager of the app, and returns only id, name and email.
 * Fetched only while the picker is open.
 */
export function useAppMemberCandidates(
  appId: string,
  axis: AppAxis,
  enabled: boolean,
): UseQueryResult<{ candidates: AppMemberCandidate[] }> {
  return useQuery({
    queryKey: ['app-member-candidates', axis, appId],
    queryFn: () => apiFetch<{ candidates: AppMemberCandidate[] }>(appMemberCandidatesPath(axis, appId)),
    enabled: Boolean(appId) && enabled,
  })
}

export interface AddAppMemberInput {
  user_id: string
  role: AppRole
}

export function useAddAppMember(
  appId: string,
  axis: AppAxis,
): UseMutationResult<AppMember, Error, AddAppMemberInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input) =>
      apiFetch<AppMember>(appMembersPath(axis, appId), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['app-members', axis, appId] })
      qc.invalidateQueries({ queryKey: ['app-member-candidates', axis, appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export interface UpdateAppMemberInput {
  user_id: string
  role: AppRole
}

export function useUpdateAppMember(
  appId: string,
  axis: AppAxis,
): UseMutationResult<AppMember, Error, UpdateAppMemberInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ user_id, role }) =>
      apiFetch<AppMember>(`${appMembersPath(axis, appId)}/${user_id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ role }),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['app-members', axis, appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useRemoveAppMember(
  appId: string,
  axis: AppAxis,
): UseMutationResult<void, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (user_id: string) =>
      apiFetch<void>(`${appMembersPath(axis, appId)}/${user_id}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['app-members', axis, appId] })
      qc.invalidateQueries({ queryKey: ['app-member-candidates', axis, appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}


// ----------------------------------------------------------------------------
// Inbound webhooks (T13) — types + hooks match the dashboard handler
// responses from T9-T11 (internal/dashboard/webhooks_handler.go) exactly.
// ----------------------------------------------------------------------------

export interface WebhookSubscription {
  id: string
  app_id: string
  name: string
  method: 'GET' | 'POST' | 'PUT' | 'PATCH'
  /**
   * Plaintext token, decrypted server-side on every response (the secret is
   * stored encrypted, not hashed, precisely so the dashboard can always
   * render the full callback URL). Empty for a webhook created before the
   * hash -> encryption migration — rotate it once to get a working token.
   */
  token: string
  event_type_path: string
  event_id_path: string | null
  status: 'capture' | 'active'
  captured_sample: Record<string, unknown> | null
  deleted_at: string | null
  created_by: string
  created_at: string
  updated_at: string
}

export interface CreateWebhookInput {
  name: string
  method: 'GET' | 'POST' | 'PUT' | 'PATCH'
  event_type_path: string
  event_id_path?: string
}

export interface UpdateWebhookInput {
  name: string
  method: 'GET' | 'POST' | 'PUT' | 'PATCH'
  event_type_path: string
  event_id_path?: string
}

export interface WebhookFieldMapping {
  source_path: string
  column: string
}

export interface WebhookEventMapping {
  id: string
  webhook_id: string
  event_type_value: string
  action: 'insert' | 'update' | 'delete'
  target_table: string
  match_key_column: string | null
  field_mappings: WebhookFieldMapping[]
  created_at: string
  updated_at: string
}

export interface SaveEventMappingInput {
  event_type_value: string
  action: 'insert' | 'update' | 'delete'
  target_table: string
  match_key_column?: string
  field_mappings: WebhookFieldMapping[]
}

export interface WebhookDelivery {
  id: string
  webhook_id: string
  received_at: string
  http_status: number
  outcome:
    | 'captured'
    | 'inserted'
    | 'updated'
    | 'deleted'
    | 'unmapped'
    | 'duplicate_skipped'
    | 'row_not_found'
    | 'invalid_token'
    | 'malformed'
    | 'write_error'
    | 'verification_challenge'
    | 'ambiguous_match'
  event_type_value: string | null
  event_id: string | null
  raw_payload: Record<string, unknown>
  target_row_id: string | null
  error_detail: string | null
}

export function useWebhooks(appId: string): UseQueryResult<WebhookSubscription[]> {
  return useQuery({
    queryKey: ['webhooks', appId],
    queryFn: () => apiFetch<WebhookSubscription[]>(`/dashboard/api/apps/${appId}/webhooks`),
    enabled: Boolean(appId),
    // Poll while any webhook is still waiting for its first sample — the
    // capture happens from an external provider's own call, outside any
    // mutation this dashboard tab knows about, so nothing else invalidates
    // this query when the sample actually arrives.
    refetchInterval: (query) => {
      const stillCapturing = query.state.data?.some(
        (wh) => wh.status === 'capture' && !wh.captured_sample,
      )
      return stillCapturing ? 3000 : false
    },
  })
}

export function useCreateWebhook(
  appId: string,
): UseMutationResult<WebhookSubscription, Error, CreateWebhookInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: CreateWebhookInput) =>
      apiFetch<WebhookSubscription>(`/dashboard/api/apps/${appId}/webhooks`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['webhooks', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useRotateWebhookToken(
  appId: string,
): UseMutationResult<WebhookSubscription, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (webhookId: string) =>
      apiFetch<WebhookSubscription>(
        `/dashboard/api/apps/${appId}/webhooks/${webhookId}/rotate-token`,
        { method: 'POST' },
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['webhooks', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useUpdateWebhook(
  appId: string,
): UseMutationResult<WebhookSubscription, Error, { webhookId: string } & UpdateWebhookInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ webhookId, ...input }) =>
      apiFetch<WebhookSubscription>(`/dashboard/api/apps/${appId}/webhooks/${webhookId}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['webhooks', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useDeleteWebhook(
  appId: string,
): UseMutationResult<{ message: string }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (webhookId: string) =>
      apiFetch<{ message: string }>(`/dashboard/api/apps/${appId}/webhooks/${webhookId}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['webhooks', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useEventMappings(
  appId: string,
  webhookId: string,
): UseQueryResult<WebhookEventMapping[]> {
  return useQuery({
    queryKey: ['webhook-mappings', appId, webhookId],
    queryFn: () =>
      apiFetch<WebhookEventMapping[]>(
        `/dashboard/api/apps/${appId}/webhooks/${webhookId}/mappings`,
      ),
    enabled: Boolean(appId) && Boolean(webhookId),
  })
}

export function useSaveEventMapping(
  appId: string,
  webhookId: string,
): UseMutationResult<WebhookEventMapping, Error, SaveEventMappingInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: SaveEventMappingInput) =>
      apiFetch<WebhookEventMapping>(
        `/dashboard/api/apps/${appId}/webhooks/${webhookId}/mappings`,
        {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(input),
        },
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['webhook-mappings', appId, webhookId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useDeleteEventMapping(
  appId: string,
  webhookId: string,
): UseMutationResult<{ message: string }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (mappingId: string) =>
      apiFetch<{ message: string }>(
        `/dashboard/api/apps/${appId}/webhooks/${webhookId}/mappings/${mappingId}`,
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['webhook-mappings', appId, webhookId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useActivateWebhook(
  appId: string,
): UseMutationResult<{ status: string }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (webhookId: string) =>
      apiFetch<{ status: string }>(
        `/dashboard/api/apps/${appId}/webhooks/${webhookId}/activate`,
        { method: 'POST' },
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['webhooks', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useWebhookDeliveries(
  appId: string,
  webhookId: string,
): UseQueryResult<WebhookDelivery[]> {
  return useQuery({
    queryKey: ['webhook-deliveries', appId, webhookId],
    queryFn: () =>
      apiFetch<WebhookDelivery[]>(
        `/dashboard/api/apps/${appId}/webhooks/${webhookId}/deliveries`,
      ),
    enabled: Boolean(appId) && Boolean(webhookId),
  })
}

// ----------------------------------------------------------------------------
// Build with AI (ai-build-chat T12) — chat-driven app creation. Types mirror
// internal/dashboard/ai_build_chat_handlers.go's response shapes and
// internal/dashboard/ai/client.go's AppPlan exactly.
// ----------------------------------------------------------------------------

// Provider kinds the backend persists today (ai_provider_handlers.go aiProviderImplemented).
// 'anthropic' is used by the AI Builder only. gemini/claude are accepted names but answer
// {available: false} on GET and 501 on PUT.
export type AIProviderKind = 'openai' | 'openai_compatible' | 'anthropic'

// Mirrors AIProviderResponse (ai_providers_store.go). base_url is "" for 'openai' and for an
// unconfigured provider; it is never a secret (credentials in the URL are rejected). The API
// key is never returned, only has_key.
export interface AIProviderStatus {
  provider?: string
  has_key?: boolean
  model?: string
  enabled?: boolean
  base_url?: string
  updated_at?: string
  available?: boolean
}

// Body of PUT /dashboard/api/ai-providers/{provider} (aiProviderUpsertInput). Merge-on-absent-key:
//  - api_key: omit (or "") keeps the stored key; the key can only be replaced, not cleared.
//  - base_url: only for 'openai_compatible', where it is required. Omit keeps the stored one;
//    an explicit "" is rejected with 400 (the provider cannot work without it). For 'openai' and
//    'anthropic' send nothing, or "" (a non-empty value is a 400).
//  - model is required (non-blank) and enabled is always sent.
export interface AIProviderUpsertInput {
  model: string
  enabled: boolean
  api_key?: string
  base_url?: string
}

export function useAIProviderStatus(provider = 'openai'): UseQueryResult<AIProviderStatus> {
  return useQuery({
    queryKey: ['ai-provider-status', provider],
    queryFn: () => apiFetch<AIProviderStatus>(`/dashboard/api/ai-providers/${provider}`),
    staleTime: 30000,
  })
}

export interface BuildChatPlanColumn {
  name: string
  type: string
  allowed_values?: string[]
}

export interface BuildChatPlanTable {
  name: string
  columns: BuildChatPlanColumn[]
}

export interface BuildChatPlan {
  name: string
  tables: BuildChatPlanTable[]
  auth: boolean
}

export interface BuildChatMessage {
  id: string
  session_id: string
  role: 'user' | 'assistant'
  content: string
  plan?: BuildChatPlan
  created_at: string
}

export interface BuildChatSession {
  id: string
  owner_user_id: string
  status: 'in_progress' | 'completed' | 'abandoned'
  created_app_id?: string
  created_at: string
  updated_at: string
}

export interface BuildChatSessionResponse {
  session: BuildChatSession
  messages: BuildChatMessage[]
}

// useBuildChatSession resumes the caller's in_progress session (or creates
// one) — `enabled` gates the fetch so the drawer only opens this request
// once mounted with `open: true`, not on every AppsPage render.
export function useBuildChatSession(enabled: boolean): UseQueryResult<BuildChatSessionResponse> {
  return useQuery({
    queryKey: ['build-chat-session'],
    queryFn: () => apiFetch<BuildChatSessionResponse>('/dashboard/api/ai/build-chat/session'),
    enabled,
    refetchOnWindowFocus: false,
  })
}

export interface BuildChatTurnResponse {
  type: 'message' | 'plan'
  content?: string
  plan?: BuildChatPlan
}

export function useSendBuildChatMessage(): UseMutationResult<BuildChatTurnResponse, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (content: string) =>
      apiFetch<BuildChatTurnResponse>('/dashboard/api/ai/build-chat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content }),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['build-chat-session'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export interface BuildChatConfirmResponse {
  app: AppDef
}

// useConfirmBuildChatPlan never sends a plan in the request body — the
// server always executes the plan it already persisted on the session
// (AIBC-24) — sessionId in the URL is the only input.
export function useConfirmBuildChatPlan(): UseMutationResult<BuildChatConfirmResponse, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (sessionId: string) =>
      apiFetch<BuildChatConfirmResponse>(`/dashboard/api/ai/build-chat/${sessionId}/confirm`, {
        method: 'POST',
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
      qc.invalidateQueries({ queryKey: ['build-chat-session'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useRestartBuildChatSession(): UseMutationResult<BuildChatSessionResponse, Error, void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () =>
      apiFetch<BuildChatSessionResponse>('/dashboard/api/ai/build-chat/restart', {
        method: 'POST',
      }),
    onSuccess: (data) => {
      qc.setQueryData(['build-chat-session'], data)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// ---- Edit with AI chat (ai-edit-chat T11) ----
// Mirrors the build-chat types/hooks above, scoped to one existing app
// instead of a global session: one EditOperation proposed/confirmed at a
// time (never a batched plan), reusing the exact *ForUser response shapes
// (TableDef/AppDef) the manual dashboard form already returns.

export interface EditChatPlanTable {
  name: string
  columns: BuildChatPlanColumn[]
}

export interface EditChatColumnOp {
  table: string
  column: BuildChatPlanColumn
}

export interface EditChatIndexOp {
  table: string
  name: string
  columns: string[]
  unique: boolean
}

export interface EditChatReferenceOp {
  table: string
  column: BuildChatPlanColumn
  ref_table: string
  ref_column: string
  on_delete?: string
}

export interface EditChatRLSOp {
  table: string
  mode: string
}

export interface EditChatAuthOp {
  email_enabled: boolean
}

export interface EditChatForeignKeyOp {
  table: string
  column: string
  ref_table: string
  ref_column: string
  on_delete?: string
}

export interface EditChatRemoveForeignKeyOp {
  table: string
  column: string
}

// EditOperation mirrors internal/dashboard/ai/client.go's Go type of the
// same name — exactly one of the optional fields is populated, matching
// `kind`.
export interface EditOperation {
  kind:
    | 'add_table'
    | 'add_column'
    | 'add_index'
    | 'add_reference'
    | 'add_foreign_key'
    | 'remove_foreign_key'
    | 'set_rls_mode'
    | 'toggle_auth'
  add_table?: EditChatPlanTable
  add_column?: EditChatColumnOp
  add_index?: EditChatIndexOp
  add_reference?: EditChatReferenceOp
  add_foreign_key?: EditChatForeignKeyOp
  remove_foreign_key?: EditChatRemoveForeignKeyOp
  set_rls_mode?: EditChatRLSOp
  toggle_auth?: EditChatAuthOp
}

export interface EditChatMessage {
  id: string
  session_id: string
  role: 'user' | 'assistant'
  content: string
  plan?: EditOperation
  created_at: string
}

export interface EditChatSession {
  id: string
  owner_user_id: string
  status: 'in_progress' | 'completed' | 'abandoned'
  mode: string
  target_app_id?: string
  created_at: string
  updated_at: string
}

export interface EditChatSessionResponse {
  session: EditChatSession
  messages: EditChatMessage[]
}

// useEditChatSession resumes appId's in_progress edit session for the
// caller (or creates one) — `enabled` gates the fetch so the drawer only
// requests this once mounted with `open: true`.
export function useEditChatSession(appId: string, enabled: boolean): UseQueryResult<EditChatSessionResponse> {
  return useQuery({
    queryKey: ['edit-chat-session', appId],
    queryFn: () => apiFetch<EditChatSessionResponse>(`/dashboard/api/apps/${appId}/ai/edit-chat`),
    enabled: enabled && Boolean(appId),
    refetchOnWindowFocus: false,
  })
}

export interface EditChatTurnResponse {
  type: 'message' | 'edit_op'
  content?: string
  edit_op?: EditOperation
}

export function useSendEditChatMessage(appId: string): UseMutationResult<EditChatTurnResponse, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (content: string) =>
      apiFetch<EditChatTurnResponse>(`/dashboard/api/apps/${appId}/ai/edit-chat`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content }),
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['edit-chat-session', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export interface EditChatConfirmResponse {
  applied: boolean
  kind?: string
  table?: TableDef
  app?: AppDef
}

// useConfirmEditChatOperation never sends the operation in the request
// body — the server always re-derives and applies the session's last
// persisted EditOperation (AIEC-16's double-confirm guard) — sessionId in
// the URL is the only input.
export function useConfirmEditChatOperation(appId: string): UseMutationResult<EditChatConfirmResponse, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (sessionId: string) =>
      apiFetch<EditChatConfirmResponse>(`/dashboard/api/apps/${appId}/ai/edit-chat/${sessionId}/confirm`, {
        method: 'POST',
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
      qc.invalidateQueries({ queryKey: ['apps', appId] })
      qc.invalidateQueries({ queryKey: ['edit-chat-session', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useRestartEditChatSession(appId: string): UseMutationResult<EditChatSessionResponse, Error, void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () =>
      apiFetch<EditChatSessionResponse>(`/dashboard/api/apps/${appId}/ai/edit-chat/restart`, {
        method: 'POST',
      }),
    onSuccess: (data) => {
      qc.setQueryData(['edit-chat-session', appId], data)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// ---- AI Frontend Builder (ai-frontend-builder T33) ----
// Types mirror internal/dashboard/builder_*.go, builder_settings_store.go and
// builder_templates.go exactly (JSON tags, nullability). Routes live under
// /dashboard/api/builder/*, plus PATCH /dashboard/api/github/templates/{id}/builder.
// No user-facing strings here: callers localize from the codes below.

/** A registered GitHub template (github_templates_store.go GitHubTemplate). */
export interface GitHubTemplate {
  id: string
  name: string
  description: string
  github_owner: string
  github_repo: string
  framework: string
  active: boolean
  created_by: string
  created_at: string
  render_service_type: string
  build_command: string
  publish_path: string
  start_command: string
  /** Marks the template as a base template of the AI Frontend Builder. Independent of `active`. */
  builder_enabled: boolean
}

/** A published frontend app (frontend_apps_store.go FrontendApp). */
export interface FrontendApp {
  id: string
  name: string
  slug: string
  template_id: string
  template_name: string
  github_repo_url: string
  status: string
  error_message?: string
  created_by: string
  created_at: string
  archived_at?: string
  backend_app_id?: string
  deploy_service_id?: string
  deploy_url?: string
  deploy_status?: string
  deploy_error_message?: string
  custom_domain?: string
  owner_id: string
  owner_email?: string
  owner_name?: string
}

// -- Status --

/** Why GET /builder/status says available=false ('' when available). */
export type BuilderUnavailableReason =
  | ''
  | 'not_configured' // BUILDER_URL unset: no builder deployed
  | 'disabled' // superadmin switched it off (settings.enabled)
  | 'provider_not_configured' // the settings' LLM provider is unusable
  | 'model_not_in_catalog' // the openai/anthropic row holds a model the catalog cannot price
  | 'budget_not_configured' // a token cap is 0 (unset): every turn would end budget_exceeded
  | 'builder_unreachable' // builder health probe failed
  | 'network_isolation_unverified' // BUILDER_REQUIRE_NETWORK_ISOLATION is on and the self-test could not prove isolation
  | 'network_isolation_failed' // BUILDER_REQUIRE_NETWORK_ISOLATION is on and the builder reached something it must not

/** The builder's network self-test state. Superadmin only; absent for anyone else. */
export type BuilderNetworkIsolation = 'verified' | 'unverified' | 'failed'

/**
 * builder_settings.planning_mode: 'required' starts new sessions with questions and a plan,
 * 'suggested' lets the agent decide, 'off' never offers planning.
 */
export type BuilderPlanningMode = 'required' | 'suggested' | 'off'

export interface BuilderStatus {
  available: boolean
  provider_configured: boolean
  reason: BuilderUnavailableReason
  /** The planning setting, readable by any user. Empty when the builder is not wired. */
  planning_mode: BuilderPlanningMode | ''
  /**
   * The builder's network self-test state. Only a superadmin gets it, and only when the builder
   * answered its health check; any other caller sees just `available` and `reason`.
   */
  network_isolation?: BuilderNetworkIsolation
}

// -- Sessions / turns --

export type BuilderSessionStatus =
  | 'idle'
  | 'running'
  | 'queued'
  | 'awaiting_confirmation'
  | 'failed'
  | 'archived'

export type BuilderTurnStatus =
  | 'pending'
  | 'queued'
  | 'running'
  | 'awaiting_confirmation'
  | 'completed'
  | 'failed'
  | 'limit_reached'
  | 'budget_exceeded'

export type BuilderTurnKind = 'chat' | 'revert' | 'attach_backend'

/** 'plan' turns only read and plan (ask_user, propose_build_plan); 'build' turns write code. */
export type BuilderTurnMode = 'plan' | 'build'

/** 'briefing' until a build plan is approved, 'building' afterward. */
export type BuilderSessionPhase = 'briefing' | 'building'

/** Generic turn error codes (agent/limits.go, agent/revert.go). Open set: treat unknown as generic. */
export type BuilderTurnErrorCode =
  | 'provider_unavailable'
  | 'context_too_long'
  | 'workspace_lost'
  | 'tool_failed'
  | 'commit_failed'
  | 'internal_error'
  | 'unsupported_turn_kind'
  | 'revert_failed'
  // attach_backend turns (agent/attach.go)
  | 'attach_failed'
  | 'overlay_conflict'
  | 'attach_unavailable'

/** `limit` of a limit_reached event: which cap ended the turn. */
export type BuilderLimitKind = 'max_steps' | 'max_fix_iterations' | 'max_turn_duration'

/**
 * The model's propose_backend_change arguments: {"operation": {"kind": ..., "<kind>": {...}}}.
 * Schema names only, never row data. The shape under each kind is not fixed here.
 */
export interface BuilderProposalOperation {
  operation?: { kind?: string; [key: string]: unknown }
  [key: string]: unknown
}

export interface BuilderProposal {
  tool_call_id: string
  name: string
  operation: BuilderProposalOperation
}

export interface BuilderTurn {
  id: string
  seq: number
  kind: BuilderTurnKind
  status: BuilderTurnStatus
  commit_sha: string
  error_code: BuilderTurnErrorCode | string | null
  /** The user's message that opened the turn; absent for revert turns. */
  user_message?: string
  /** Present only while status === 'awaiting_confirmation'. */
  pending_proposal?: BuilderProposal
  created_at: string
  finished_at: string | null
  mode: BuilderTurnMode | string
  /** Set on a turn that builds a milestone of a brief: the brief version and the milestone (1-based). */
  brief_version: number | null
  milestone: number | null
}

/** Mirror state of a project's repository (builder_repos.state). */
export type BuilderRepoState = 'pending' | 'synced' | 'failed' | 'diverged' | 'off'

/**
 * Repository block of a session (BuilderRepoView). `reason` is a fixed code ('' when none):
 * github_unavailable, rate_limited, permission, repo_not_found, tree_too_large, remote_moved,
 * repo_name_taken. The UI localizes by code, never by the server text.
 */
export interface BuilderRepo {
  owner: string
  name: string
  /** Empty while no repository exists on GitHub (a failed creation). */
  html_url: string
  state: BuilderRepoState
  reason: string
  /** When the last turn was mirrored; null before the first push. */
  synced_at: string | null
  /** turn_seq of the last mirrored turn; null when none was mirrored yet. */
  synced_turn_seq: number | null
  /**
   * The GitHub commit that mirrors the session's current head; '' while the mirror is behind.
   * published_sha is a GitHub sha too, so "up to date" compares it with this, never with the
   * local head_sha.
   */
  head_remote_sha: string
  /**
   * The commit Orbit last left orbit/work at, only while the repository is diverged. '' otherwise,
   * and '' when the divergence was found on the very first push: there is nothing to compare with,
   * so the sync cannot resume and the project can only get a new repository.
   */
  remote_sha: string
}

export interface BuilderSession {
  id: string
  /** null for a project with no backend (backend_origin 'none'). */
  backend_app_id: string | null
  /** 'builder' when the AI builder created the backend app together with the session; 'none' when there is no backend. */
  backend_origin: 'existing' | 'builder' | 'none'
  title: string
  template_kind: 'default' | 'github'
  template_id: string | null
  template_version: string
  prompt_version_id: string | null
  locale: string
  status: BuilderSessionStatus
  phase: BuilderSessionPhase | string
  head_sha: string
  head_turn_seq: number
  frontend_app_id: string | null
  published_sha: string
  tokens_in: number
  tokens_out: number
  /** The GitHub repository of the project; null when it has none (ai-builder-github-sync). */
  repo: BuilderRepo | null
  /** Absent while the session has no recorded model call. */
  usage?: BuilderSessionUsage
  /** Brief progress, set by the list route (zeros when the session has no brief). */
  brief_version?: number
  milestones_total?: number
  milestones_done?: number
  created_at: string
  updated_at: string
}

/** One milestone of the session's brief (index is 1-based). */
export interface BuilderMilestoneRef {
  index: number
  title: string
}

export interface BuilderSessionDetail extends BuilderSession {
  turns: BuilderTurn[]
  /** Current brief version; 0 when the session has no brief. */
  brief_version: number
  milestones_total: number
  milestones_done: number
  /** The first milestone not done yet; null with no brief or when every milestone is done. */
  next_milestone: BuilderMilestoneRef | null
}

// -- Usage and cost (ai-builder-costs C08) --

export type BuilderCapKind = 'session_tokens' | 'month_tokens' | 'session_cost' | 'month_cost'

/** How much of one cap is used: tokens for the token caps, micros for the cost caps. */
export interface BuilderCapUsage {
  cap: BuilderCapKind | string
  used: number
  limit: number
}

/**
 * Usage of a set of model calls. `cost_micros` is the sum of the calls that have a price (null
 * when none has) and `unpriced_calls` says how many calls are missing from it, so a partial sum
 * is never the full cost. The server computes every figure; the UI only formats them.
 */
export interface BuilderUsageTotals {
  calls: number
  input_tokens: number
  cached_input_tokens: number
  cache_write_tokens: number
  output_tokens: number
  total_tokens: number
  cost_micros: number | null
  unpriced_calls: number
  /** Calls whose provider sent no usage: their tokens are missing from the counts. */
  unreported_calls: number
  compaction_calls: number
  compaction_tokens: number
  compaction_cost_micros: number | null
}

export interface BuilderUsageModel {
  provider: BuilderProviderKind | string
  model: string
}

/** The receipt of one turn. */
export interface BuilderTurnUsage extends BuilderUsageTotals {
  turn_id: string
  seq: number
  kind: BuilderTurnKind | string
  status: BuilderTurnStatus | string
  models: BuilderUsageModel[]
  files_changed: number
  builds_run: number
  builds_failed: number
  /** Time the agent worked, without the wait for a proposal answer. Null while the turn runs. */
  duration_ms: number | null
  created_at: string
  finished_at: string | null
}

/** Body of GET /builder/sessions/{id}/usage (owner only). */
export interface BuilderSessionUsageDetail {
  currency: string
  totals: BuilderUsageTotals
  /** Only the caps that are set. */
  caps: BuilderCapUsage[]
  turns: BuilderTurnUsage[]
  /** Calls that belong to no turn of the session. totals = sum of turns + unattributed. */
  unattributed?: BuilderUsageTotals
}

/** The usage summary carried by the session views. */
export interface BuilderSessionUsage {
  currency: string
  calls: number
  cost_micros: number | null
  unpriced_calls: number
  caps?: BuilderCapUsage[]
}

export type BuilderUsageGroupBy = 'day' | 'user' | 'model' | 'purpose' | 'session'

/** One group of the usage report. */
export interface BuilderUsageReportRow extends BuilderUsageTotals {
  /** A UTC day (YYYY-MM-DD), a user id, "provider/model" or a session id ('' = outside a session). */
  key: string
  /** The user's email, or the session title when the caller owns the session. */
  label: string | null
  provider?: string
  model?: string
  /** The user or session no longer exists (or the session was archived); its usage still counts. */
  deleted?: boolean
}

/** Response of GET /builder/usage. */
export interface BuilderUsageReport {
  from: string
  to: string
  timezone: string
  group_by: BuilderUsageGroupBy
  currency: string
  /** When the installation currency last changed; amounts recorded before it are not converted. */
  currency_changed_at: string | null
  /** Covers the whole range, also when `rows` is truncated. */
  totals: BuilderUsageTotals
  rows: BuilderUsageReportRow[]
  truncated: boolean
}

/** Range (UTC days, both inclusive) and scope of a usage report or export. */
export interface BuilderUsageRange {
  from: string
  to: string
  /** Superadmin only: limit to one user. Other users always read their own usage. */
  userId?: string
}

/** Limits enforced by the server (internal/dashboard/builder_usage.go). */
export const BUILDER_USAGE_LIMITS = { maxRangeDays: 366, defaultRangeDays: 30 } as const

/** Body of POST /builder/sessions. Empty/absent template_id selects the built-in default template. */
export type BuilderBackendChoice = { mode: 'new' } | { mode: 'existing'; app_id: string } | { mode: 'none' }

export interface CreateBuilderSessionInput {
  /** 'new' makes the builder create an empty backend app with the session; 'none' makes a project with no backend (a site). */
  backend?: BuilderBackendChoice
  /** Legacy form of `backend: { mode: 'existing' }`; do not combine with `backend`. */
  backend_app_id?: string
  template_id?: string
  /** Defaults to the backend app's name ('Untitled app' for a new backend); max 120 characters. */
  title?: string
  /** BCP-47-ish tag ('pt-BR'); defaults to Accept-Language, then 'en'. The agent replies in it. */
  locale?: string
  /** Name of the GitHub repository created with the project; absent = the suggestion. Ignored when GitHub sync is not eligible. */
  github_repo_name?: string
}

// -- Events --

export interface BuilderEventPayloads {
  turn_started: { seq?: number; resumed?: boolean; kind?: string }
  queued: Record<string, never>
  assistant_message: { content?: string }
  tool_call: { name?: string; summary?: string }
  file_changed: { path?: string; op?: string }
  build_started: { step?: string }
  build_succeeded: { step?: string }
  build_failed: { step?: string; tail?: string }
  proposal: { tool_call_id?: string; name?: string; operation?: BuilderProposalOperation }
  limit_reached: { limit?: BuilderLimitKind | string }
  budget_exceeded: { reason?: BuilderCapKind | 'not_configured' | string }
  /** Appended once per session and cap, when usage crosses 80% of it. */
  budget_warning: { cap?: BuilderCapKind | string; used?: number; limit?: number }
  error: { code?: BuilderTurnErrorCode | string }
  revert: {
    to_turn_seq?: number
    sha?: string
    changed?: boolean
    build?: 'succeeded' | 'failed' | 'unavailable' | string
  }
  /** A backend attached to a project that had none (NB-08). */
  backend_attached: { mode?: 'new' | 'existing' | string; app_id?: string; build?: 'succeeded' | 'failed' | 'unavailable' | string }
  /** The pending plan or question card was ended because a backend was added instead. */
  plan_dismissed: { reason?: string }
  turn_finished: { status?: BuilderTurnStatus | string; sha?: string }
  // Written by the proposal and publish handlers; only short scalar fields are served.
  proposal_confirmed: {
    tool_call_id?: string
    applied?: boolean
    kind?: string
    // Plans only: how many operations were applied, out of how many, and where it stopped.
    applied_count?: number
    total?: number
    failed_index?: number
  }
  proposal_rejected: { tool_call_id?: string }
  // Planning (ai-builder-planning). `answers` maps a question id to the answer, capped at 200
  // characters; '' means "decide for me".
  questions_answered: { tool_call_id?: string; skipped?: boolean; answers?: Record<string, string> }
  plan_approved: { tool_call_id?: string; version?: number; milestones?: number; milestone?: number }
  plan_revision_requested: { tool_call_id?: string; more_questions?: boolean }
  skill_loaded: { name?: string; source?: string; version?: number }
  publish_started: { republish?: boolean }
  publish_succeeded: { republish?: boolean; sha?: string }
  publish_failed: { code?: BuilderPublishConflictReason | 'github_failed' | string }
}

export type BuilderEventType = keyof BuilderEventPayloads

/**
 * One entry of the event log (BuilderEventView). Payload keys are whitelisted server side and
 * every key is optional. The set of types can grow: ignore a `type` you do not know.
 */
export type BuilderEvent = {
  [K in BuilderEventType]: {
    id: number
    turn_id: string | null
    type: K
    payload: BuilderEventPayloads[K]
    created_at: string
  }
}[BuilderEventType]

/** Wire shape of GET /builder/sessions/{id}/events. */
export interface BuilderEventsPage {
  events: BuilderEvent[]
  /** Equals the request's `after` when nothing is new. */
  next_cursor: number
}

// -- Messages / revert / proposals --

/** Body of POST /builder/sessions/{id}/revert. turn_seq 0 is the initial template; always send it. */
export interface RevertBuilderSessionInput {
  turn_seq: number
}

/** Body of the confirm and reject routes (builderProposalResult). */
export interface BuilderProposalResult {
  applied: boolean
  rejected?: boolean
  kind?: string
  /** A repeated request that did nothing. */
  already_resolved?: boolean
  turn?: BuilderTurn
}

// -- Planning (ai-builder-planning) --

/** The tool names of the planning proposals (internal/agent/planning). */
export const BUILDER_ASK_USER = 'ask_user'
export const BUILDER_PROPOSE_BUILD_PLAN = 'propose_build_plan'

/** Limits of internal/agent/planning/planning.go. */
export const BUILDER_ANSWER_MAX_CHARS = 500

/** One option of an ask_user question. "Type your own answer" and "Decide for me" are added by the card. */
export interface BuilderQuestionOption {
  label: string
  description?: string
}

/** One question of an ask_user round (planning.Question). */
export interface BuilderQuestion {
  id: string
  title: string
  question: string
  options: BuilderQuestionOption[]
  multiple?: boolean
}

/** The answer to one question (planning.Answer). An answer with no choice and no text counts as `decide`. */
export interface BuilderAnswer {
  id: string
  choices: string[]
  text: string
  decide: boolean
}

/** Body of POST .../turns/{turn}/answers. */
export interface AnswerBuilderQuestionsInput {
  /** pending_proposal.tool_call_id of the card the user answered. */
  tool_call_id: string
  answers: BuilderAnswer[]
  /** "Start building now": no more questions in this turn. Answers sent with it are kept. */
  skip: boolean
}

/** Body of the planning routes (builderPlanningResult). */
export interface BuilderPlanningResult {
  already_resolved?: boolean
  brief_version?: number
  milestone?: number
  turn?: BuilderTurn
}

/** planning.MaxFeedbackChars: the text sent with "Ask for changes". */
export const BUILDER_FEEDBACK_MAX_CHARS = 2000

/** How a table of a build plan is reached (planning.DataEntry.Access). */
export type BuilderPlanAccess = 'public' | 'signed_in' | 'owner' | 'role'

/** The propose_build_plan arguments (planning.Plan). Words only: tables are created later, by a backend plan. */
export interface BuilderPlan {
  /** The project's short name; absent on plans approved before titles existed. */
  title?: string
  summary: string
  screens: { name: string; purpose: string }[]
  data: { table: string; holds: string; access: BuilderPlanAccess | string; access_note?: string }[]
  /** direction, type, density and motion are the visual direction the planner chooses; absent on plans approved before it existed. */
  look: {
    direction?: string
    type?: string
    density?: string
    motion?: string
    style?: string
    colors?: string
    ui_language?: string
    reference?: string
  }
  assumptions: string[]
  out_of_scope: string[]
  /** `done` only on a revision of an approved plan: what is already built. */
  milestones: { title: string; deliverable: string; done?: boolean }[]
}

/** Body of POST .../turns/{turn}/plan/approve. */
export interface ApproveBuilderPlanInput {
  /** pending_proposal.tool_call_id of the plan the user approved. */
  tool_call_id: string
}

/** Body of POST .../turns/{turn}/plan/revise. `feedback` is required unless `more_questions`. */
export interface ReviseBuilderPlanInput {
  tool_call_id: string
  feedback: string
  /** "Back to questions": one more round of questions, then a new plan. */
  more_questions: boolean
}

/** A token range and, when the sample is priced, a cost range in micros of `currency`. */
export interface BuilderEstimateRange {
  tokens_low: number
  tokens_high: number
  cost_micros_low: number | null
  cost_micros_high: number | null
}

/**
 * GET .../turns/{turn}/plan/estimate: percentiles of past build turns of the installation. The
 * page formats it and computes nothing. `milestone` and `plan` are null when `available` is false.
 */
export interface BuilderPlanEstimate {
  available: boolean
  sample_turns: number
  currency: string
  /** Milestones of the plan not marked done: the factor of the whole-plan range. */
  milestones: number
  milestone: BuilderEstimateRange | null
  plan: BuilderEstimateRange | null
}

/**
 * GET /sessions/{id}/brief: the current brief (the newest approved plan), its milestone progress
 * and the versions, newest first. `version` is 0 and `plan` null when there is none. `plan` is the
 * stored propose_build_plan arguments: read it with parsePlan, never trust its shape.
 */
export interface BuilderBrief {
  version: number
  plan: unknown
  created_at: string | null
  milestones: (BuilderMilestoneRef & { done: boolean })[]
  versions: { version: number; created_at: string }[]
}

/** GET /sessions/{id}/brief/versions/{v}: one stored version. */
export interface BuilderBriefVersion {
  version: number
  plan: unknown
  created_at: string
}

/** Body of POST /sessions/{id}/messages. */
export interface SendBuilderMessageInput {
  content: string
  /** "Plan first": a plan-mode turn in a session that is already building. Refused when planning is off. */
  plan_first?: boolean
  /** "Continue": the next pending milestone of the brief (1-based); 400 when it is not. */
  milestone?: number
}

// -- Preview / publish --

/** Body of POST /builder/sessions/{id}/preview-token. Keep `token` out of logs and visible URLs. */
export interface BuilderPreviewToken {
  token: string
  expires_at: string
  /** The iframe src: same-origin path ending in /p/<token>/ (the token is in the path, not a cookie). Mint a new one before expires_at (10 minutes). */
  url: string
  /**
   * False when the builder has no preview for the session (its workspace was lost): ask for a
   * rebuild instead of loading the iframe. Absent on an older server, which means available.
   */
  available?: boolean
}

/** Body of POST /builder/sessions/{id}/publish. Optional; lowercase DNS label. */
export interface PublishBuilderSessionInput {
  subdomain?: string
}

export interface BuilderPublishResult {
  frontend_app: FrontendApp
  published_sha: string
  /** True when an existing frontend app was updated. */
  republish: boolean
}

/** `reason` of a 409 from the publish route (ApiError.reason). */
export type BuilderPublishConflictReason =
  | 'github_not_configured'
  | 'deploy_not_configured'
  | 'template_not_deployable'
  | 'template_unavailable'
  | 'nothing_to_publish'
  | 'turn_in_progress'
  | 'publish_in_progress'
  | 'remote_moved'
  | 'no_repository' // github_sync is auto, GitHub is ready and the project has no repository yet
  | 'sync_off' // the project has a repository but github_sync is off
  | 'sync_failed'
  | 'sync_diverged'
  | 'sync_pending'

// -- GitHub sync (ai-builder-github-sync) --

/** Why GET /builder/github/status says eligible=false ('ok' when eligible). */
export type BuilderGitHubReason = 'ok' | 'github_not_configured' | 'not_organization' | 'sync_off'

/** Body of GET /builder/github/status. Any authenticated user; reads only the database. */
export interface BuilderGitHubStatus {
  /** New projects get a repository in `org`. */
  eligible: boolean
  reason: BuilderGitHubReason
  /** The organization the repositories are created in ('' when none). */
  org: string
  /** A deploy provider is configured (Publish needs it). */
  deploy_configured: boolean
  /** The caller may fix the configuration (superadmin): show the link instead of "ask an administrator". */
  can_configure: boolean
}

/** `reason` of a ?name= check (valid=false, or name_taken with valid=true). */
export type BuilderRepoNameReason =
  | 'empty'
  | 'too_long'
  | 'invalid_characters'
  | 'leading_dot'
  | 'reserved_name'
  | 'name_taken'

/** Body of GET /builder/github/repo-name?title= (suggestion) or ?name= (check). */
export interface BuilderRepoNameResult {
  suggestion?: string
  valid?: boolean
  /** Omitted for a suggestion when GitHub could not be asked. */
  available?: boolean
  reason?: BuilderRepoNameReason | ''
}

// -- Templates --

export interface BuilderTemplate {
  /** 'default' has an empty id; pass a 'github' template's id as template_id when creating a session. */
  kind: 'default' | 'github'
  id: string
  name: string
  description: string
  framework: string
  render_service_type: string
  build_command: string
  publish_path: string
}

// -- Settings (superadmin) --

export type BuilderProviderKind = 'openai' | 'openai_compatible' | 'anthropic'

export type BuilderGitHubSync = 'auto' | 'off'

export interface BuilderSettings {
  enabled: boolean
  provider: BuilderProviderKind | string
  context_window_tokens: number
  /** Tokens (in + out). 0 = unset; sessions stay blocked until both caps are positive. */
  session_token_cap: number
  user_monthly_token_cap: number
  max_steps_per_turn: number
  max_fix_iterations: number
  max_turn_seconds: number
  /** Currency of prices and stored costs: always 'USD' (the model catalog's currency). */
  cost_currency: string
  cost_currency_changed_at: string | null
  /** Set when the installation was moved to USD from another currency; saving a money cap clears it. */
  cost_caps_review_pending: boolean
  /** Money caps in micros (1 unit = 1,000,000). 0 = no money cap. */
  session_cost_cap_micros: number
  user_monthly_cost_cap_micros: number
  planning_mode: BuilderPlanningMode
  /** Model of `provider` that answers plan-mode turns; '' = the provider's own model. */
  planning_model: string
  /** 'auto' creates a private repository per project and mirrors every turn; 'off' does neither. */
  github_sync: BuilderGitHubSync
  updated_by: string | null
  updated_at: string | null
  /** false until the first save (defaults shown). */
  configured: boolean
}

/**
 * Body of PUT /builder/settings (BuilderSettingsInput): merge-on-absent-key. A key that is
 * absent (or undefined, which JSON drops) keeps the stored value; at least one key is required.
 * To "clear" a cap send 0 explicitly. enabled/provider/limits have no empty value: send the
 * new value. Never send NaN/null (JSON turns NaN into null, which the server reads as absent).
 */
export interface BuilderSettingsUpdate {
  enabled?: boolean
  provider?: BuilderProviderKind
  context_window_tokens?: number
  session_token_cap?: number
  user_monthly_token_cap?: number
  max_steps_per_turn?: number
  max_fix_iterations?: number
  max_turn_seconds?: number
  session_cost_cap_micros?: number
  user_monthly_cost_cap_micros?: number
  planning_mode?: BuilderPlanningMode
  /** '' clears it (same as the provider's model): send the key explicitly, absent = keep. */
  planning_model?: string
  github_sync?: BuilderGitHubSync
}

/** Largest money cap the server accepts, in micros (builderMaxCostCapMicros). */
export const BUILDER_MAX_COST_CAP_MICROS = 1_000_000_000_000_000

/** Server-side bounds of the numeric settings (builder_settings.go), for form validation. */
export const BUILDER_SETTINGS_LIMITS = {
  context_window_tokens: { min: 4096, max: 2_000_000 },
  session_token_cap: { min: 0, max: 1_000_000_000_000 },
  user_monthly_token_cap: { min: 0, max: 1_000_000_000_000 },
  max_steps_per_turn: { min: 1, max: 200 },
  max_fix_iterations: { min: 1, max: 20 },
  max_turn_seconds: { min: 10, max: 3600 },
} as const

// -- Model catalog --

/** The provider kinds whose models and prices come from the catalog shipped with Orbit. */
export type BuilderCatalogProviderKind = 'openai' | 'anthropic'

/**
 * One price tier of a catalog model (builder_catalog.go). Prices are decimal strings per million
 * tokens, in the catalog currency. max_prompt_tokens is the largest prompt (input + cached input +
 * cache write of a call) billed at the tier; 0 means no limit. A null optional price is billed at
 * the input price.
 */
export interface BuilderCatalogTier {
  max_prompt_tokens: number
  input_per_mtok: string
  cached_input_per_mtok: string | null
  cache_write_per_mtok: string | null
  output_per_mtok: string
}

export interface BuilderCatalogPrice {
  effective_from: string
  tiers: BuilderCatalogTier[]
}

export interface BuilderCatalogModel {
  id: string
  /** Not offered for a new choice; a provider row that already uses it keeps working. */
  deprecated: boolean
  /** Ascending effective_from: the last one not after now is in force, later ones are upcoming. */
  prices: BuilderCatalogPrice[]
}

export interface BuilderCatalog {
  currency: string
  reviewed_at: string
  providers: { provider: BuilderCatalogProviderKind; models: BuilderCatalogModel[] }[]
}

export function isCatalogProvider(provider: string): provider is BuilderCatalogProviderKind {
  return provider === 'openai' || provider === 'anthropic'
}

/** The catalog models of a provider ([] for a provider outside the catalog or while loading). */
export function catalogModelsOf(catalog: BuilderCatalog | undefined, provider: string): BuilderCatalogModel[] {
  return catalog?.providers.find((p) => p.provider === provider)?.models ?? []
}

// -- Model prices (superadmin) --

/**
 * One price row (builder_prices.go). Prices are decimal strings per million tokens, in the
 * installation currency. A null cached-input or cache-write price bills that class at the
 * input price.
 */
export interface BuilderModelPrice {
  provider: BuilderProviderKind | string
  model: string
  input_per_mtok: string
  cached_input_per_mtok: string | null
  cache_write_per_mtok: string | null
  output_per_mtok: string
  updated_by: string | null
  updated_at: string
}

/** A model used in the last 30 days that has no price row. */
export interface BuilderUnpricedModel {
  provider: string
  model: string
  calls: number
}

export interface BuilderPrices {
  currency: string
  prices: BuilderModelPrice[]
  unpriced_models: BuilderUnpricedModel[]
}

/**
 * Body of PUT /builder/prices. All four price keys are always sent: null clears an optional
 * price (an omitted key would read as "keep" in other partial-update routes, so this one takes
 * the whole row).
 */
export interface BuilderPriceInput {
  provider: BuilderProviderKind
  model: string
  input_per_mtok: string
  cached_input_per_mtok: string | null
  cache_write_per_mtok: string | null
  output_per_mtok: string
}

// -- Persona + rules (superadmin) --

export interface BuilderPrompt {
  /** '' until the first save. */
  id: string
  persona: string
  rules: string
  created_by: string
  created_by_email: string
  created_at: string | null
  /** Size of the company layer (persona + rules) and its save-time cap. */
  chars: number
  max_chars: number
  /** Set by PUT only: false when the save matched the active version (no new version). */
  changed?: boolean
}

/**
 * Body of PUT /builder/prompt (BuilderPromptInput): merge-on-absent-key against the active
 * version. Absent = keep; "" = clear. At least one key is required, and a form that lets the
 * user empty a field MUST send that key as "" (never omit it, omission silently no-ops).
 */
export interface BuilderPromptUpdate {
  persona?: string
  rules?: string
}

export interface BuilderPromptVersion {
  id: string
  persona: string
  rules: string
  created_by: string
  created_by_email: string
  created_at: string
}

export interface BuilderPromptVersionsPage {
  versions: BuilderPromptVersion[]
  total: number
}

// -- Skills (superadmin; ai-builder-skills) --
// Types mirror internal/dashboard/builder_skills*.go (JSON tags, nullability).

/** Where a skill comes from. Built-ins are embedded in the binary and locked. */
export type BuilderSkillSource = 'built-in' | 'custom'

export interface BuilderSkill {
  name: string
  /** One line, already sanitized by the server. */
  description: string
  source: BuilderSkillSource
  enabled: boolean
  /** True for built-ins: no edit, no delete, only the enabled switch. */
  locked: boolean
  version: number
  license: string
  /** Built-ins only: where the text comes from. */
  provenance?: string
  /** False when the skill is enabled but did not fit the agent's skills index. */
  in_agent_view: boolean
  /** What the skill adds to the index while enabled. */
  chars: number
  updated_at: string | null
  updated_by_email: string | null
}

/** The skills index against its budget. `dropped` lists enabled skills the agent cannot see. */
export interface BuilderSkillsIndex {
  chars: number
  max: number
  dropped: string[]
}

export interface BuilderSkillsList {
  skills: BuilderSkill[]
  index: BuilderSkillsIndex
}

export interface BuilderSkillVersion {
  version: number
  created_at: string
  created_by_email: string
  content_sha256: string
}

/** GET /builder/skills/{name}: the body is read-only for built-ins; `versions` is custom only. */
export interface BuilderSkillDetail extends BuilderSkill {
  body: string
  versions?: BuilderSkillVersion[]
}

/** A frontmatter key the server parsed but does not use (`allowed-tools`, `hooks`, ...). */
export interface BuilderSkillWarning {
  code: 'ignored_key'
  key?: string
}

/** Stable codes of a validation failure, one per field (see the locale keys). */
export type BuilderSkillFieldCode =
  | 'name_invalid'
  | 'name_too_long'
  | 'description_required'
  | 'description_too_long'
  | 'body_empty'
  | 'body_too_large'
  | 'frontmatter_missing'
  | 'frontmatter_invalid'
  | 'frontmatter_duplicate_key'
  | 'frontmatter_too_large'
  | 'content_not_utf8'
  | 'content_too_large'
  | 'credentials_detected'
  | 'skill_name_reserved'

export interface BuilderSkillFieldError {
  field: string
  code: BuilderSkillFieldCode | (string & {})
}

/** `ApiError.reason` of the skills routes. */
export type BuilderSkillErrorReason =
  | 'skill_invalid' // 400, with `fields`
  | 'skill_name_reserved' // 400
  | 'skill_builtin_readonly' // 409
  | 'skills_index_budget_exceeded' // 409, with `index`
  | 'skill_not_found' // 404
  | 'skill_update_invalid' // 400

/** Response of POST /builder/skills (201 for a new skill, 200 for a new version or a no-op). */
export interface BuilderSkillSaveResult {
  skill: BuilderSkill | null
  /** False when the content equals the active version (nothing was written). */
  created: boolean
  version: number
  warnings: BuilderSkillWarning[]
  index: BuilderSkillsIndex
}

/** Response of PATCH /builder/skills/{name}. */
export interface BuilderSkillToggleResult {
  skill: BuilderSkill | null
  changed: boolean
  index: BuilderSkillsIndex
}

/** What an ApiError of the skills routes carries, extracted for the UI. */
export interface BuilderSkillErrorInfo {
  reason: BuilderSkillErrorReason | undefined
  fields: BuilderSkillFieldError[]
  index: { chars: number; max: number } | undefined
}

export function builderSkillErrorInfo(error: unknown): BuilderSkillErrorInfo {
  if (!(error instanceof ApiError)) return { reason: undefined, fields: [], index: undefined }
  const details = error.details ?? {}
  const rawFields = Array.isArray(details.fields) ? details.fields : []
  const fields = rawFields.filter(
    (f): f is BuilderSkillFieldError =>
      !!f && typeof f === 'object' && typeof (f as BuilderSkillFieldError).field === 'string' && typeof (f as BuilderSkillFieldError).code === 'string',
  )
  const idx = details.index as { chars?: unknown; max?: unknown } | undefined
  const index =
    idx && typeof idx.chars === 'number' && typeof idx.max === 'number'
      ? { chars: idx.chars, max: idx.max }
      : undefined
  return { reason: error.reason as BuilderSkillErrorReason | undefined, fields, index }
}

/** Limits enforced by the server (internal/agent/skills), for form hints. */
export const BUILDER_SKILL_LIMITS = {
  nameMaxChars: 64,
  descriptionMaxChars: 1024,
  bodyMaxBytes: 24 * 1024,
  fileMaxBytes: 64 * 1024,
  reservedPrefix: 'orbit-',
} as const

// -- Helpers --

/** Poll period of the session detail and events while a turn is in flight. */
export const BUILDER_POLL_INTERVAL_MS = 1500

/**
 * True while the builder is working on the session: the session is running/queued, or a turn is
 * still pending/queued/running. The turn check matters: right after a message the turn is
 * 'pending' while the session status is still 'idle'. 'awaiting_confirmation' is NOT active
 * (nothing happens until the user confirms or rejects).
 */
export function isBuilderSessionActive(session: BuilderSessionDetail | undefined): boolean {
  if (!session) return false
  if (session.status === 'running' || session.status === 'queued') return true
  return session.turns.some(
    (t) => t.status === 'pending' || t.status === 'queued' || t.status === 'running',
  )
}

export type BuilderApiErrorKind =
  | 'not_configured' // 503 "builder not configured": no builder deployed
  | 'unavailable' // 503 "builder unavailable": disabled, provider missing or builder down
  | 'turn_active' // 409 on message/revert: a turn is already in progress
  | 'publish_conflict' // 409 with a `reason` (see BuilderPublishConflictReason)
  | 'conflict' // any other 409
  | 'not_found'
  | 'forbidden'
  | 'other'

/**
 * Classifies a builder API failure so the UI can pick a state without parsing text. Returns
 * 'other' for anything that is not an ApiError. Budget and limit outcomes are not HTTP errors:
 * read them from BuilderTurn.status ('budget_exceeded' | 'limit_reached') and the events.
 */
export function classifyBuilderError(error: unknown): {
  kind: BuilderApiErrorKind
  reason?: BuilderPublishConflictReason | string
} {
  if (!(error instanceof ApiError)) return { kind: 'other' }
  switch (error.status) {
    case 503:
      return { kind: error.message === 'builder not configured' ? 'not_configured' : 'unavailable' }
    case 409:
      if (error.reason) return { kind: 'publish_conflict', reason: error.reason }
      if (error.message === 'a turn is already in progress') return { kind: 'turn_active' }
      return { kind: 'conflict' }
    case 404:
      return { kind: 'not_found' }
    case 403:
      return { kind: 'forbidden' }
    default:
      return { kind: 'other' }
  }
}

const BUILDER_BASE = '/dashboard/api/builder'

export const builderKeys = {
  all: ['builder'] as const,
  status: () => ['builder', 'status'] as const,
  sessions: () => ['builder', 'sessions'] as const,
  session: (id: string) => ['builder', 'session', id] as const,
  events: (id: string) => ['builder', 'events', id] as const,
  sessionUsage: (id: string) => ['builder', 'session-usage', id] as const,
  planEstimate: (id: string, turn: string, toolCallId: string) =>
    ['builder', 'plan-estimate', id, turn, toolCallId] as const,
  brief: (id: string) => ['builder', 'brief', id] as const,
  briefVersion: (id: string, version: number) => ['builder', 'brief', id, 'version', version] as const,
  usageReport: (range: BuilderUsageRange, groupBy: BuilderUsageGroupBy) =>
    ['builder', 'usage-report', range.from, range.to, range.userId ?? null, groupBy] as const,
  templates: () => ['builder', 'templates'] as const,
  githubStatus: () => ['builder', 'github-status'] as const,
  repoName: (kind: 'title' | 'name', value: string) => ['builder', 'repo-name', kind, value] as const,
  settings: () => ['builder', 'settings'] as const,
  prices: () => ['builder', 'prices'] as const,
  catalog: () => ['builder', 'catalog'] as const,
  prompt: () => ['builder', 'prompt'] as const,
  skills: () => ['builder', 'skills'] as const,
  skill: (name: string, version?: number) => ['builder', 'skill', name, version ?? null] as const,
  promptVersions: (limit?: number, offset?: number) =>
    ['builder', 'prompt-versions', limit ?? null, offset ?? null] as const,
}

function builderSessionPath(sessionId: string): string {
  return `${BUILDER_BASE}/sessions/${encodeURIComponent(sessionId)}`
}

function jsonRequest(method: string, body?: unknown): RequestInit {
  return body === undefined
    ? { method }
    : { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }
}

/** URL of the ZIP download of a session's project. Use it as an <a href> (same-origin, cookie auth). */
export function builderDownloadUrl(sessionId: string): string {
  return `${builderSessionPath(sessionId)}/download.zip`
}

// -- Queries --

/** Any authenticated user. Answers 200 even when no builder is deployed (reason 'not_configured'). */
export function useBuilderStatus(): UseQueryResult<BuilderStatus> {
  return useQuery({
    queryKey: builderKeys.status(),
    queryFn: () => apiFetch<BuilderStatus>(`${BUILDER_BASE}/status`),
    staleTime: 15000,
  })
}

/** The caller's own non-archived sessions, most recently updated first. */
export function useBuilderSessions(enabled = true): UseQueryResult<BuilderSession[]> {
  return useQuery({
    queryKey: builderKeys.sessions(),
    queryFn: () => apiFetch<BuilderSession[]>(`${BUILDER_BASE}/sessions`),
    enabled,
  })
}

/** Session + turns (owner only). Polls while a turn is in flight (see isBuilderSessionActive). */
export function useBuilderSession(sessionId: string): UseQueryResult<BuilderSessionDetail> {
  return useQuery({
    queryKey: builderKeys.session(sessionId),
    queryFn: () => apiFetch<BuilderSessionDetail>(builderSessionPath(sessionId)),
    enabled: Boolean(sessionId),
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
    refetchInterval: (query) =>
      query.state.status !== 'error' && isBuilderSessionActive(query.state.data)
        ? BUILDER_POLL_INTERVAL_MS
        : false,
  })
}

const BUILDER_USAGE_POLL_INTERVAL_MS = 5000

/**
 * Usage and cost of a session: totals, cap usage and one receipt per turn (owner only). Polls
 * slowly while the session is active and refetches once when it goes inactive, so the figures
 * of the turn that just ended are final. It reads the session through useBuilderSession (same
 * cache entry, no extra request).
 */
export function useBuilderSessionUsage(sessionId: string): UseQueryResult<BuilderSessionUsageDetail> {
  const qc = useQueryClient()
  const session = useBuilderSession(sessionId)
  const active = isBuilderSessionActive(session.data)

  const wasActive = useRef(false)
  useEffect(() => {
    if (wasActive.current && !active && sessionId) {
      void qc.invalidateQueries({ queryKey: builderKeys.sessionUsage(sessionId) })
    }
    wasActive.current = active
  }, [active, sessionId, qc])

  return useQuery({
    queryKey: builderKeys.sessionUsage(sessionId),
    queryFn: () => apiFetch<BuilderSessionUsageDetail>(`${builderSessionPath(sessionId)}/usage`),
    enabled: Boolean(sessionId),
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
    refetchInterval: (query) =>
      active && query.state.status !== 'error' ? BUILDER_USAGE_POLL_INTERVAL_MS : false,
  })
}

function builderUsageQuery(range: BuilderUsageRange): URLSearchParams {
  const params = new URLSearchParams({ from: range.from, to: range.to })
  if (range.userId) params.set('user_id', range.userId)
  return params
}

/**
 * Usage and cost of a date range, grouped. A superadmin reads everyone's usage; anyone else
 * reads their own and gets a 403 for the 'user' grouping. The previous report stays on screen
 * while the next one loads.
 */
export function useBuilderUsageReport(
  range: BuilderUsageRange,
  groupBy: BuilderUsageGroupBy,
  enabled = true,
): UseQueryResult<BuilderUsageReport> {
  return useQuery({
    queryKey: builderKeys.usageReport(range, groupBy),
    queryFn: () => {
      const params = builderUsageQuery(range)
      params.set('group_by', groupBy)
      return apiFetch<BuilderUsageReport>(`${BUILDER_BASE}/usage?${params}`)
    },
    enabled,
    placeholderData: keepPreviousData,
  })
}

/**
 * Downloads the CSV export of a range: one line per recorded model call, with no prompt or
 * reply text. Throws ApiError (for example 400 when the range has too many rows).
 */
export async function downloadBuilderUsageCSV(range: BuilderUsageRange): Promise<void> {
  const res = await authFetch(`${BUILDER_BASE}/usage.csv?${builderUsageQuery(range)}`, {
    credentials: 'include',
  })
  if (!res.ok) {
    let message = `HTTP ${res.status}`
    try {
      const body = await res.json()
      message = body.error ?? message
    } catch {
    }
    throw new ApiError(message, res.status)
  }
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `ai-usage-${range.from}_${range.to}.csv`
  a.click()
  URL.revokeObjectURL(url)
}

/** What useBuilderEvents returns: every event fetched so far (oldest first) and the cursor. */
export interface BuilderEventsState {
  events: BuilderEvent[]
  next_cursor: number
}

const BUILDER_EVENTS_PAGE_LIMIT = 500 // store.MaxEventsLimit
const BUILDER_EVENTS_MAX_PAGES = 20 // per fetch; the next poll continues from the cursor

/**
 * The session's event log, accumulated: each fetch asks only for events after the cursor kept in
 * the cache and appends them, so callers never manage the cursor. Polls every
 * BUILDER_POLL_INTERVAL_MS only while the session is active (see isBuilderSessionActive) and
 * does one last fetch when it goes inactive, so the closing events are never missed. It reads
 * the session through useBuilderSession (same cache entry, no extra request).
 */
export function useBuilderEvents(sessionId: string): UseQueryResult<BuilderEventsState> {
  const qc = useQueryClient()
  const session = useBuilderSession(sessionId)
  const active = isBuilderSessionActive(session.data)

  const wasActive = useRef(false)
  useEffect(() => {
    if (wasActive.current && !active && sessionId) {
      void qc.invalidateQueries({ queryKey: builderKeys.events(sessionId) })
    }
    wasActive.current = active
  }, [active, sessionId, qc])

  return useQuery({
    queryKey: builderKeys.events(sessionId),
    enabled: Boolean(sessionId),
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
    refetchInterval: (query) =>
      active && query.state.status !== 'error' ? BUILDER_POLL_INTERVAL_MS : false,
    queryFn: async (): Promise<BuilderEventsState> => {
      const prev = qc.getQueryData<BuilderEventsState>(builderKeys.events(sessionId))
      let cursor = prev?.next_cursor ?? 0
      const events = prev ? [...prev.events] : []
      let added = 0
      for (let i = 0; i < BUILDER_EVENTS_MAX_PAGES; i++) {
        const page = await apiFetch<BuilderEventsPage>(
          `${builderSessionPath(sessionId)}/events?after=${cursor}&limit=${BUILDER_EVENTS_PAGE_LIMIT}`,
        )
        if (page.events.length === 0) break
        events.push(...page.events)
        added += page.events.length
        cursor = page.next_cursor
        if (page.events.length < BUILDER_EVENTS_PAGE_LIMIT) break
      }
      // Nothing new: keep the same object so subscribers do not re-render every poll.
      return prev && added === 0 ? prev : { events, next_cursor: cursor }
    },
  })
}

/** Default template first, then the builder-enabled company templates. Any authenticated user. */
export function useBuilderTemplates(): UseQueryResult<BuilderTemplate[]> {
  return useQuery({
    queryKey: builderKeys.templates(),
    queryFn: () => apiFetch<BuilderTemplate[]>(`${BUILDER_BASE}/templates`),
    staleTime: 30000,
  })
}

/**
 * Whether new projects get a GitHub repository, and whether Publish can work. The ONE source
 * for the new-project dialog, the Publish gating and the repository notice (AGENTS.md section 5:
 * no ad hoc fetch per component). Short staleTime so connecting GitHub or a deploy provider is
 * picked up on the next refresh without a reload.
 */
export function useBuilderGitHubStatus(enabled = true): UseQueryResult<BuilderGitHubStatus> {
  return useQuery({
    queryKey: builderKeys.githubStatus(),
    queryFn: () => apiFetch<BuilderGitHubStatus>(`${BUILDER_BASE}/github/status`),
    enabled,
    staleTime: 15000,
    refetchOnWindowFocus: true,
  })
}

/**
 * Repository name for a project title (kind 'title': the deterministic suggestion) or the
 * validity and availability of a typed name (kind 'name'). Rate limited per user server side,
 * so callers debounce `value` before passing it. 409 (github_not_configured, not_organization)
 * and 502 (github_unavailable, github_rate_limited) arrive as ApiError.reason.
 */
export function useBuilderRepoName(
  kind: 'title' | 'name',
  value: string,
  enabled = true,
): UseQueryResult<BuilderRepoNameResult> {
  return useQuery({
    queryKey: builderKeys.repoName(kind, value),
    queryFn: () =>
      apiFetch<BuilderRepoNameResult>(
        `${BUILDER_BASE}/github/repo-name?${kind}=${encodeURIComponent(value)}`,
      ),
    enabled,
    staleTime: 30000,
    retry: false,
  })
}

/**
 * `reason` of a refusal from the repository actions (ApiError.reason): the 409s of
 * POST /builder/sessions/{id}/repo and .../repo/sync, and the 502 of a GitHub failure, which
 * carries the repository's own reason codes (github_unavailable, rate_limited, permission, ...).
 */
export type BuilderRepoActionReason =
  | 'repo_exists'
  | 'already_published'
  | 'sync_off'
  | 'github_not_configured'
  | 'not_organization'
  | 'sync_in_progress'
  | 'repo_name_taken'
  | 'no_repository'
  | 'repo_not_created'
  | 'diverged'
  | 'github_unavailable'
  | 'rate_limited'
  | 'permission'
  | 'repo_not_found'
  | 'tree_too_large'
  | 'remote_moved'
  | 'internal_error'

/**
 * Creates the GitHub repository of a project that has none, replaces a failed creation, or gives a
 * new repository to a project whose first copy was found diverged. `name` is the repository name
 * the user confirmed; without it the server uses the name recorded by a failed creation, or the
 * suggestion from the title (numbered when taken). 201 with the repository view; 409/502 arrive as
 * ApiError.reason (BuilderRepoActionReason). The session is refreshed on error too: a 409 means
 * another tab or the runner already changed the repository.
 */
export function useCreateBuilderRepo(
  sessionId: string,
): UseMutationResult<BuilderRepo, Error, { name?: string } | void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input) =>
      apiFetch<BuilderRepo>(
        `${builderSessionPath(sessionId)}/repo`,
        jsonRequest('POST', input && input.name ? { name: input.name } : undefined),
      ),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: builderKeys.session(sessionId) })
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * Asks for a sync of a project whose last sync failed, or resumes a diverged one. 202 with the
 * repository view: the work is done by the runner, so the state is refreshed rather than waited
 * on. For a diverged repository the server only reads GitHub: it answers 202 (back to pending)
 * when orbit/work is where Orbit left it, 409 'diverged' (nothing written) when it is not, and
 * 502 with the repository's own reason when GitHub could not be read.
 */
export function useRetryBuilderRepoSync(sessionId: string): UseMutationResult<BuilderRepo, Error, void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => apiFetch<BuilderRepo>(`${builderSessionPath(sessionId)}/repo/sync`, jsonRequest('POST')),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: builderKeys.session(sessionId) })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// Superadmin-only routes (403 for anyone else): pass { enabled: false } to skip the request.
export interface BuilderAdminQueryOptions {
  enabled?: boolean
}

export function useBuilderSettings(
  options: BuilderAdminQueryOptions = {},
): UseQueryResult<BuilderSettings> {
  return useQuery({
    queryKey: builderKeys.settings(),
    queryFn: () => apiFetch<BuilderSettings>(`${BUILDER_BASE}/settings`),
    enabled: options.enabled ?? true,
  })
}

/** The model catalog. It only changes with an Orbit release, so it is fetched once per page load. */
export function useBuilderCatalog(): UseQueryResult<BuilderCatalog> {
  return useQuery({
    queryKey: builderKeys.catalog(),
    queryFn: () => apiFetch<BuilderCatalog>(`${BUILDER_BASE}/catalog`),
    staleTime: Infinity,
  })
}

/** Price table, installation currency and the models that are used but have no price. */
export function useBuilderPrices(options: BuilderAdminQueryOptions = {}): UseQueryResult<BuilderPrices> {
  return useQuery({
    queryKey: builderKeys.prices(),
    queryFn: () => apiFetch<BuilderPrices>(`${BUILDER_BASE}/prices`),
    enabled: options.enabled ?? true,
  })
}

/** The active persona + rules (the newest version; empty fields and id '' before the first save). */
export function useBuilderPrompt(
  options: BuilderAdminQueryOptions = {},
): UseQueryResult<BuilderPrompt> {
  return useQuery({
    queryKey: builderKeys.prompt(),
    queryFn: () => apiFetch<BuilderPrompt>(`${BUILDER_BASE}/prompt`),
    enabled: options.enabled ?? true,
  })
}

/** Full prompt history, newest first. limit defaults to 20 (max 100) server side. */
export function useBuilderPromptVersions(
  params: { limit?: number; offset?: number } = {},
  options: BuilderAdminQueryOptions = {},
): UseQueryResult<BuilderPromptVersionsPage> {
  const search = new URLSearchParams()
  if (params.limit !== undefined) search.set('limit', String(params.limit))
  if (params.offset !== undefined) search.set('offset', String(params.offset))
  const qs = search.toString()
  return useQuery({
    queryKey: builderKeys.promptVersions(params.limit, params.offset),
    queryFn: () =>
      apiFetch<BuilderPromptVersionsPage>(`${BUILDER_BASE}/prompt/versions${qs ? `?${qs}` : ''}`),
    enabled: options.enabled ?? true,
  })
}

// -- Mutations --

export function useUpdateBuilderSettings(): UseMutationResult<
  BuilderSettings,
  Error,
  BuilderSettingsUpdate
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: BuilderSettingsUpdate) =>
      apiFetch<BuilderSettings>(`${BUILDER_BASE}/settings`, jsonRequest('PUT', input)),
    onSuccess: (data) => {
      qc.setQueryData(builderKeys.settings(), data)
      // enabled/provider decide the availability the status endpoint reports.
      qc.invalidateQueries({ queryKey: builderKeys.status() })
      // github_sync decides whether new projects get a repository.
      qc.invalidateQueries({ queryKey: builderKeys.githubStatus() })
      // The price table response carries the currency.
      qc.invalidateQueries({ queryKey: builderKeys.prices() })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/** Creates or replaces one price row. Costs already recorded keep the price they were computed with. */
export function useUpsertBuilderPrice(): UseMutationResult<BuilderModelPrice, Error, BuilderPriceInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: BuilderPriceInput) =>
      apiFetch<BuilderModelPrice>(`${BUILDER_BASE}/prices`, jsonRequest('PUT', input)),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: builderKeys.prices() })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useDeleteBuilderPrice(): UseMutationResult<void, Error, { provider: string; model: string }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ provider, model }: { provider: string; model: string }) => {
      const qs = new URLSearchParams({ provider, model }).toString()
      return apiFetch<void>(`${BUILDER_BASE}/prices?${qs}`, { method: 'DELETE' })
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: builderKeys.prices() })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useUpdateBuilderPrompt(): UseMutationResult<
  BuilderPrompt,
  Error,
  BuilderPromptUpdate
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: BuilderPromptUpdate) =>
      apiFetch<BuilderPrompt>(`${BUILDER_BASE}/prompt`, jsonRequest('PUT', input)),
    onSuccess: (data) => {
      qc.setQueryData(builderKeys.prompt(), data)
      if (data.changed) {
        qc.invalidateQueries({ queryKey: ['builder', 'prompt-versions'] })
      }
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// -- Skills hooks (superadmin) --

export function useBuilderSkills(
  options: BuilderAdminQueryOptions = {},
): UseQueryResult<BuilderSkillsList> {
  return useQuery({
    queryKey: builderKeys.skills(),
    queryFn: () => apiFetch<BuilderSkillsList>(`${BUILDER_BASE}/skills`),
    enabled: options.enabled ?? true,
  })
}

/** One skill with its body. `version` omitted = the latest. */
export function useBuilderSkill(
  name: string | null,
  version?: number,
  options: BuilderAdminQueryOptions = {},
): UseQueryResult<BuilderSkillDetail> {
  return useQuery({
    queryKey: builderKeys.skill(name ?? '', version),
    queryFn: () =>
      apiFetch<BuilderSkillDetail>(
        `${BUILDER_BASE}/skills/${encodeURIComponent(name ?? '')}${version ? `?version=${version}` : ''}`,
      ),
    enabled: (options.enabled ?? true) && !!name,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  })
}

const INLINE_SKILL_REASONS = new Set<string>([
  'skill_invalid',
  'skill_name_reserved',
  'skill_builtin_readonly',
  'skills_index_budget_exceeded',
])

/**
 * POST /builder/skills with the text of a SKILL.md file. The failures a user fixes in the form
 * (validation, reserved or built-in name, full index) are shown next to it, so they are not toasted.
 */
export function useUploadBuilderSkill(): UseMutationResult<BuilderSkillSaveResult, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (content: string) =>
      apiFetch<BuilderSkillSaveResult>(`${BUILDER_BASE}/skills`, jsonRequest('POST', { content })),
    onSuccess: (data) => {
      qc.invalidateQueries({ queryKey: builderKeys.skills() })
      if (data.skill) qc.invalidateQueries({ queryKey: ['builder', 'skill', data.skill.name] })
    },
    onError: (error) => {
      // The upload dialog shows these next to the form, localized.
      if (error instanceof ApiError && error.reason && INLINE_SKILL_REASONS.has(error.reason)) return
      toast.error(error.message)
    },
  })
}

/** PATCH /builder/skills/{name}: the only change allowed on a built-in. */
export function useSetBuilderSkillEnabled(): UseMutationResult<
  BuilderSkillToggleResult,
  Error,
  { name: string; enabled: boolean }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ name, enabled }) =>
      apiFetch<BuilderSkillToggleResult>(
        `${BUILDER_BASE}/skills/${encodeURIComponent(name)}`,
        jsonRequest('PATCH', { enabled }),
      ),
    onSuccess: (_data, { name }) => {
      qc.invalidateQueries({ queryKey: builderKeys.skills() })
      qc.invalidateQueries({ queryKey: ['builder', 'skill', name] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/** DELETE /builder/skills/{name}: custom skills only (a built-in answers 409). */
export function useDeleteBuilderSkill(): UseMutationResult<{ deleted: boolean }, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (name: string) =>
      apiFetch<{ deleted: boolean }>(`${BUILDER_BASE}/skills/${encodeURIComponent(name)}`, {
        method: 'DELETE',
      }),
    onSuccess: (_data, name) => {
      qc.invalidateQueries({ queryKey: builderKeys.skills() })
      qc.removeQueries({ queryKey: ['builder', 'skill', name] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/** PATCH /github/templates/{id}/builder (superadmin): returns the updated template. */
export function useSetBuilderTemplateEnabled(): UseMutationResult<
  GitHubTemplate,
  Error,
  { id: string; builder_enabled: boolean }
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, builder_enabled }) =>
      apiFetch<GitHubTemplate>(
        `/dashboard/api/github/templates/${encodeURIComponent(id)}/builder`,
        jsonRequest('PATCH', { builder_enabled }),
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: builderKeys.templates() })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useCreateBuilderSession(): UseMutationResult<
  BuilderSession,
  Error,
  CreateBuilderSessionInput
> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: CreateBuilderSessionInput) =>
      apiFetch<BuilderSession>(`${BUILDER_BASE}/sessions`, jsonRequest('POST', input)),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
      // A new-backend session also created an app.
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/** Archives the session and destroys its workspace (204). Published frontend apps are untouched. */
export function useDeleteBuilderSession(): UseMutationResult<void, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (sessionId: string) =>
      apiFetch<void>(builderSessionPath(sessionId), { method: 'DELETE' }),
    onSuccess: (_data, sessionId) => {
      qc.removeQueries({ queryKey: builderKeys.session(sessionId) })
      qc.removeQueries({ queryKey: builderKeys.events(sessionId) })
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/** Input of the chat home: the first prompt and where the data will live. */
export interface StartBuilderProjectInput {
  prompt: string
  backend: BuilderBackendChoice
  locale: string
  /** Optional project name. Sent only when not blank: the server then keeps it (a plan never replaces it) and names the GitHub repository after it; absent, the server names the project. */
  title?: string
}

/** What the chat home flow returns: the session, and whether a rename left its repository with the old name. */
export type StartedBuilderProject = BuilderSession & { repoKeepsName?: boolean }

/**
 * Chat home flow: creates a session (the server names the project from the prompt) and posts the prompt as its
 * first message. If the message is refused (429, 4xx, a network error) the session just
 * created is kept and reused by the next attempt with the same backend choice, so a retry
 * never creates a second session or a second backend. Deleting it would archive the session
 * but leave the backend it created behind (DELETE /builder/sessions/{id} does not remove
 * apps). A different backend choice on the retry starts a new session; the empty one stays
 * in the list and can be deleted there.
 */
export function useStartBuilderProject(): UseMutationResult<
  StartedBuilderProject,
  Error,
  StartBuilderProjectInput
> {
  const qc = useQueryClient()
  const pending = useRef<{ session: BuilderSession; backendKey: string } | null>(null)
  return useMutation({
    mutationFn: async ({ prompt, backend, locale, title }: StartBuilderProjectInput) => {
      const content = prompt.trim()
      const name = title?.trim() ?? ''
      const backendKey = backend.mode === 'existing' ? `existing:${backend.app_id}` : backend.mode

      let session: BuilderSession
      let repoKeepsName = false
      if (pending.current && pending.current.backendKey === backendKey) {
        session = pending.current.session
        // A retry reuses the session (never a second backend), so a name changed since the first
        // attempt is applied to it. A repository named after the old title keeps that name.
        if (name && name !== session.title) {
          repoKeepsName = Boolean(session.repo)
          session = await apiFetch<BuilderSession>(
            builderSessionPath(session.id),
            jsonRequest('PATCH', { title: name }),
          )
          pending.current = { session, backendKey }
        }
      } else {
        session = await apiFetch<BuilderSession>(
          `${BUILDER_BASE}/sessions`,
          jsonRequest('POST', { backend, locale, prompt: content, ...(name ? { title: name } : {}) }),
        )
        pending.current = { session, backendKey }
      }

      await apiFetch<BuilderTurn>(
        `${builderSessionPath(session.id)}/messages`,
        jsonRequest('POST', { content }),
      )
      pending.current = null
      return repoKeepsName ? { ...session, repoKeepsName } : session
    },
    onSettled: () => {
      // A session (and, for a new backend, an app) may exist even when the message failed.
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

// After any mutation that creates or resolves a turn the session detail (status, turns) and
// the event log are stale; refetching them also (re)starts the polling.
function invalidateBuilderSession(qc: ReturnType<typeof useQueryClient>, sessionId: string): void {
  qc.invalidateQueries({ queryKey: builderKeys.session(sessionId) })
  qc.invalidateQueries({ queryKey: builderKeys.events(sessionId) })
  // An approval adds a brief version and a finished milestone turn moves the progress.
  qc.invalidateQueries({ queryKey: builderKeys.brief(sessionId) })
}

/**
 * Enqueues a chat turn (202 with the new pending turn). 409 when a turn is already in progress;
 * 400 when `milestone` is not the next pending one (the brief changed: the session is refetched).
 */
export function useSendBuilderMessage(
  sessionId: string,
): UseMutationResult<BuilderTurn, Error, SendBuilderMessageInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: SendBuilderMessageInput) =>
      apiFetch<BuilderTurn>(
        `${builderSessionPath(sessionId)}/messages`,
        jsonRequest('POST', input),
      ),
    onSuccess: () => {
      invalidateBuilderSession(qc, sessionId)
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
    },
    onError: (error, input) => {
      // BuilderPage shows a localized inline notice for a concurrent turn (409).
      if (classifyBuilderError(error).kind === 'turn_active') return
      if (input.milestone) invalidateBuilderSession(qc, sessionId)
      toast.error(error.message)
    },
  })
}

/** Body of POST /builder/sessions/{id}/backend: a new backend app, or one of the user's own. */
export type AttachBuilderBackendInput = { mode: 'new' } | { mode: 'existing'; app_id: string }

/**
 * Adds a backend to a project that has none (202 with the new attach_backend turn). The worker
 * adds the SDK files, creates the app (mode new) and rebuilds. It also ends a pending plan or
 * question card. 409: the project already has a backend or a turn is running, so the session is
 * refreshed on error; 404: the app is not visible to the user.
 */
export function useAttachBuilderBackend(
  sessionId: string,
): UseMutationResult<BuilderTurn, Error, AttachBuilderBackendInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: AttachBuilderBackendInput) =>
      apiFetch<BuilderTurn>(`${builderSessionPath(sessionId)}/backend`, jsonRequest('POST', input)),
    onSuccess: () => {
      invalidateBuilderSession(qc, sessionId)
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
    },
    onError: (error) => {
      if (classifyBuilderError(error).kind === 'conflict' || classifyBuilderError(error).kind === 'turn_active') {
        invalidateBuilderSession(qc, sessionId)
      }
      toast.error(error.message)
    },
  })
}

/** Restores the state a previous turn left (as a new revert turn). Variable: the target turn_seq (0 = template). */
export function useRevertBuilderSession(
  sessionId: string,
): UseMutationResult<BuilderTurn, Error, number> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (turnSeq: number) =>
      apiFetch<BuilderTurn>(
        `${builderSessionPath(sessionId)}/revert`,
        jsonRequest('POST', { turn_seq: turnSeq } satisfies RevertBuilderSessionInput),
      ),
    onSuccess: () => {
      invalidateBuilderSession(qc, sessionId)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * Queues a turn that rebuilds the preview (restores the workspace if the builder lost it, then
 * installs and builds, with no model call). 409 when a turn is already in progress. No toast: the
 * preview panel shows the state itself.
 */
export function useRebuildBuilderPreview(sessionId: string): UseMutationResult<BuilderTurn, Error, void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () =>
      apiFetch<BuilderTurn>(`${builderSessionPath(sessionId)}/preview/rebuild`, { method: 'POST' }),
    onSuccess: () => {
      invalidateBuilderSession(qc, sessionId)
    },
  })
}

function builderTurnPath(
  sessionId: string,
  turn: string | number,
  action: 'confirm' | 'reject' | 'answers' | 'plan/approve' | 'plan/revise' | 'plan/estimate',
): string {
  return `${builderSessionPath(sessionId)}/turns/${encodeURIComponent(String(turn))}/${action}`
}

/**
 * Confirms the paused proposal of a turn (variable: turn id or seq). Applies a schema change to
 * the BACKEND app, so it needs write access there (403/404 otherwise, the turn stays paused).
 * A change the app refuses answers 400 with a safe message AND resumes the turn, so the session
 * is refreshed on error as well (onSettled).
 */
export function useConfirmBuilderTurn(
  sessionId: string,
): UseMutationResult<BuilderProposalResult, Error, string | number> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (turn: string | number) =>
      apiFetch<BuilderProposalResult>(builderTurnPath(sessionId, turn, 'confirm'), {
        method: 'POST',
      }),
    onSuccess: () => {
      // The backend app's schema changed.
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
    onSettled: () => {
      invalidateBuilderSession(qc, sessionId)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/** Rejects the paused proposal of a turn (variable: turn id or seq). Applies nothing. */
export function useRejectBuilderTurn(
  sessionId: string,
): UseMutationResult<BuilderProposalResult, Error, string | number> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (turn: string | number) =>
      apiFetch<BuilderProposalResult>(builderTurnPath(sessionId, turn, 'reject'), {
        method: 'POST',
      }),
    onSettled: () => {
      invalidateBuilderSession(qc, sessionId)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * Answers the ask_user round a turn is paused on, or ends the questions ("Start building now",
 * `skip`). The turn resumes on success. A 409 means the card was replaced or already answered,
 * so the session is refreshed on error as well (onSettled); the card keeps what the user typed.
 */
export function useAnswerBuilderQuestions(
  sessionId: string,
): UseMutationResult<BuilderPlanningResult, Error, { turn: string | number; input: AnswerBuilderQuestionsInput }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ turn, input }) =>
      apiFetch<BuilderPlanningResult>(builderTurnPath(sessionId, turn, 'answers'), jsonRequest('POST', input)),
    onSettled: () => {
      invalidateBuilderSession(qc, sessionId)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * Renames the project (PATCH). The server then keeps the name: a plan's proposed title never
 * replaces it. The backend app keeps its technical name, which cannot change.
 */
export function useRenameBuilderSession(sessionId: string): UseMutationResult<BuilderSession, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (title: string) =>
      apiFetch<BuilderSession>(builderSessionPath(sessionId), jsonRequest('PATCH', { title })),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: builderKeys.session(sessionId) })
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * Approves the build plan a turn is paused on. The plan becomes the next brief version and the
 * same turn resumes in build mode on its first milestone: no other message is needed. A 409
 * means the plan was replaced or already resolved, so the session is refreshed on error too.
 */
export function useApproveBuilderPlan(
  sessionId: string,
): UseMutationResult<BuilderPlanningResult, Error, { turn: string | number; input: ApproveBuilderPlanInput }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ turn, input }) =>
      apiFetch<BuilderPlanningResult>(builderTurnPath(sessionId, turn, 'plan/approve'), jsonRequest('POST', input)),
    onSettled: () => {
      invalidateBuilderSession(qc, sessionId)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * Sends the plan back: with the user's words ("Ask for changes") or for one more round of
 * questions (`more_questions`). The turn resumes and the agent proposes again.
 */
export function useReviseBuilderPlan(
  sessionId: string,
): UseMutationResult<BuilderPlanningResult, Error, { turn: string | number; input: ReviseBuilderPlanInput }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ turn, input }) =>
      apiFetch<BuilderPlanningResult>(builderTurnPath(sessionId, turn, 'plan/revise'), jsonRequest('POST', input)),
    onSettled: () => {
      invalidateBuilderSession(qc, sessionId)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * The estimate of the build plan a turn is paused on. Keyed by the tool call, so a revised plan
 * (other milestones) gets its own figures. The card shows "no estimate" on error: no toast.
 */
export function useBuilderPlanEstimate(
  sessionId: string,
  turnId: string,
  toolCallId: string,
): UseQueryResult<BuilderPlanEstimate> {
  return useQuery({
    queryKey: builderKeys.planEstimate(sessionId, turnId, toolCallId),
    queryFn: () => apiFetch<BuilderPlanEstimate>(builderTurnPath(sessionId, turnId, 'plan/estimate')),
    enabled: Boolean(sessionId && turnId && toolCallId),
    staleTime: 5 * 60 * 1000,
    retry: false,
  })
}

/** The session's brief, its milestone progress and its versions (owner only). Fetched while `enabled`. */
export function useBuilderBrief(sessionId: string, enabled = true): UseQueryResult<BuilderBrief> {
  return useQuery({
    queryKey: builderKeys.brief(sessionId),
    queryFn: () => apiFetch<BuilderBrief>(`${builderSessionPath(sessionId)}/brief`),
    enabled: Boolean(sessionId) && enabled,
  })
}

/** One stored brief version, read-only. A stored version never changes, so it is never stale. */
export function useBuilderBriefVersion(
  sessionId: string,
  version: number | null,
): UseQueryResult<BuilderBriefVersion> {
  return useQuery({
    queryKey: builderKeys.briefVersion(sessionId, version ?? 0),
    queryFn: () =>
      apiFetch<BuilderBriefVersion>(`${builderSessionPath(sessionId)}/brief/versions/${version ?? 0}`),
    enabled: Boolean(sessionId) && version !== null && version > 0,
    staleTime: Infinity,
  })
}

/**
 * Mints a preview token (POST; the answer is an iframe src that expires, so this is a mutation,
 * not a cached query). Re-mint before `expires_at`. The iframe must be sandboxed WITHOUT
 * allow-same-origin (design section 10).
 */
export function useBuilderPreviewToken(
  sessionId: string,
): UseMutationResult<BuilderPreviewToken, Error, void> {
  return useMutation({
    mutationFn: () =>
      apiFetch<BuilderPreviewToken>(`${builderSessionPath(sessionId)}/preview-token`, {
        method: 'POST',
      }),
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

/**
 * Publishes (first time) or republishes the session as a frontend app. Precondition failures
 * are 409 with an ApiError.reason (BuilderPublishConflictReason); use classifyBuilderError.
 * The variable is optional: call .mutate() or .mutate({ subdomain }).
 */
export function usePublishBuilderSession(
  sessionId: string,
): UseMutationResult<BuilderPublishResult, Error, PublishBuilderSessionInput | void> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input?: PublishBuilderSessionInput | void) =>
      apiFetch<BuilderPublishResult>(
        `${builderSessionPath(sessionId)}/publish`,
        jsonRequest('POST', input ?? {}),
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['frontend-apps'] })
      qc.invalidateQueries({ queryKey: builderKeys.sessions() })
    },
    // A failed publish can still have recorded publish_* events or changed the session.
    onSettled: () => {
      invalidateBuilderSession(qc, sessionId)
    },
    onError: (error) => {
      // BuilderPage shows a localized inline message for the publish preconditions (409).
      if (classifyBuilderError(error).kind === 'publish_conflict') return
      toast.error(error.message)
    },
  })
}

// --- Realtime ---------------------------------------------------------------

export const REALTIME_QUOTA_KEYS = [
  'connections',
  'messages_per_second',
  'connection_messages_per_second',
  'channels_per_connection',
  'presence_bytes',
  'message_bytes',
] as const

export type RealtimeQuotaKey = (typeof REALTIME_QUOTA_KEYS)[number]
export type RealtimeQuotas = Partial<Record<RealtimeQuotaKey, number>>

export interface RealtimeSettings {
  enabled: boolean
  allowed_origins: string[]
  quotas: RealtimeQuotas
  installation: {
    enabled: boolean
    available: boolean
    limits: Record<RealtimeQuotaKey, number>
  }
}

// Every key is sent: the server replaces what is present, so an empty list or
// object is how a value gets cleared.
// An omitted key keeps what is stored.
export type RealtimeSettingsInput = Pick<RealtimeSettings, 'enabled' | 'allowed_origins'> &
  Partial<Pick<RealtimeSettings, 'quotas'>>

export type RealtimeAction = 'join' | 'publish' | 'subscribe'
export type RealtimePrincipal = 'user' | 'service'

export interface RealtimeRuleInput {
  pattern: string
  actions: RealtimeAction[]
  principals?: RealtimePrincipal[]
  roles?: string[]
  public?: boolean
}

export interface RealtimeRule extends Required<RealtimeRuleInput> {
  id: string
}

export interface RealtimeTemplate {
  id: string
  rules: RealtimeRuleInput[]
}

const realtimePath = (appId: string) => `/dashboard/api/apps/${appId}/realtime`

export function useRealtime(appId: string): UseQueryResult<RealtimeSettings> {
  return useQuery({
    queryKey: ['realtime', appId],
    queryFn: () => apiFetch<RealtimeSettings>(realtimePath(appId)),
    retry: false,
  })
}

export function useUpdateRealtime(
  appId: string,
): UseMutationResult<RealtimeSettings, Error, RealtimeSettingsInput> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input) =>
      apiFetch<RealtimeSettings>(realtimePath(appId), {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: (data) => {
      qc.setQueryData(['realtime', appId], data)
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useRealtimeRules(appId: string): UseQueryResult<RealtimeRule[]> {
  return useQuery({
    queryKey: ['realtime-rules', appId],
    queryFn: async () => (await apiFetch<{ rules: RealtimeRule[] }>(`${realtimePath(appId)}/rules`)).rules,
    retry: false,
  })
}

export function useRealtimeTemplates(appId: string): UseQueryResult<RealtimeTemplate[]> {
  return useQuery({
    queryKey: ['realtime-templates', appId],
    queryFn: async () =>
      (await apiFetch<{ templates: RealtimeTemplate[] }>(`${realtimePath(appId)}/templates`)).templates,
    retry: false,
  })
}

export function useSaveRealtimeRule(
  appId: string,
): UseMutationResult<RealtimeRule, Error, RealtimeRuleInput & { ruleId?: string }> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ ruleId, ...rule }) =>
      apiFetch<RealtimeRule>(`${realtimePath(appId)}/rules${ruleId ? `/${ruleId}` : ''}`, {
        method: ruleId ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(rule),
      }),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ['realtime-rules', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export function useDeleteRealtimeRule(appId: string): UseMutationResult<void, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (ruleId) => apiFetch<void>(`${realtimePath(appId)}/rules/${ruleId}`, { method: 'DELETE' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['realtime-rules', appId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}

export interface AppUserSession {
  id: string
  name: string
  created_at: string
  last_used_at: string
  expires_at: string
}

const userSessionsPath = (appId: string, userId: string) =>
  `/dashboard/api/apps/${appId}/users/${userId}/sessions`

export function useAppUserSessions(appId: string, userId: string): UseQueryResult<AppUserSession[]> {
  return useQuery({
    queryKey: ['app-user-sessions', appId, userId],
    queryFn: async () =>
      (await apiFetch<{ sessions: AppUserSession[] }>(userSessionsPath(appId, userId))).sessions,
  })
}

export function useRevokeAppUserSession(appId: string, userId: string): UseMutationResult<void, Error, string> {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (sessionId) =>
      apiFetch<void>(`${userSessionsPath(appId, userId)}/${sessionId}`, { method: 'DELETE' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['app-user-sessions', appId, userId] })
    },
    onError: (error) => {
      toast.error(error.message)
    },
  })
}
