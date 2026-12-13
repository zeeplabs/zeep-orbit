import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  ApiError,
  ColumnDef,
  PolicyClause,
  RetentionOutcome,
  TableRetention,
  TableRetentionInput,
  useDeleteTableRetention,
  usePreviewTableRetention,
  useSetTableRetention,
  useTableRetention,
  useTableRetentionRuns,
} from "../lib/api";
import { formatDateTime } from "../lib/format";
import { Icon } from "@/components/ui/icon";
import { ConfirmDialog, EmptyState, ErrorState, StatusPill } from "@/components/patterns";
import type { StatusTone } from "@/components/patterns/StatusPill";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

// System columns every Orbit table has; they are not part of the table's
// `columns` prop. Mirrors the backend's accepted reference columns.
const SYSTEM_TIMESTAMP_COLUMNS = ["created_at", "updated_at", "deleted_at"];
// Same operator allowlist as policies (internal/provisioner/policy.go), but
// retention clauses take literal values only — there is no claim at run time.
const OPERATORS = ["=", "!=", "IN", "NOT IN", ">", "<", ">=", "<=", "IS NULL", "IS NOT NULL"];
const UNARY_OPERATORS = new Set(["IS NULL", "IS NOT NULL"]);
const LOGIC_VALUES = ["AND", "OR"];
const MIN_DAYS = 1;
const MAX_DAYS = 36500;
const RUNS_PAGE_SIZE = 20;

const OUTCOME_TONE: Record<RetentionOutcome, StatusTone> = {
  ok: "success",
  partial: "warning",
  error: "danger",
};

interface ClauseDraft {
  column: string;
  operator: string;
  value: string;
  logic: string;
}

interface TableRetentionTabProps {
  appId: string;
  tableName: string;
  columns: ColumnDef[];
}

const uniq = (values: string[]) => Array.from(new Set(values));

/** Reference columns: system timestamps plus any timestamptz column of the table. */
export function referenceColumns(columns: ColumnDef[]): string[] {
  return uniq([
    ...SYSTEM_TIMESTAMP_COLUMNS,
    ...columns.filter((c) => c.type === "timestamptz").map((c) => c.name),
  ]);
}

export default function TableRetentionTab({ appId, tableName, columns }: TableRetentionTabProps) {
  const { t } = useTranslation();
  const { data: retention, isLoading, error, refetch } = useTableRetention(appId, tableName);
  if (isLoading) return null;
  // Every retention endpoint is admin-only (the GET too). Without this, an
  // editor's 403 left `retention` undefined and the tab showed a blank,
  // editable form that could never save.
  if (error instanceof ApiError && error.status === 403) {
    return (
      <EmptyState
        icon="lock"
        className="py-8"
        title={t("tableRetention.noAccessTitle")}
        description={t("tableRetention.noAccessDesc")}
      />
    );
  }
  if (error) {
    return (
      <ErrorState
        className="py-8"
        title={t("tableRetention.loadErrorTitle")}
        description={t("tableRetention.loadErrorDesc")}
        action={{ label: t("tableRetention.retry"), onClick: () => void refetch() }}
      />
    );
  }
  // Remount the form whenever the saved config changes so its draft starts
  // from what the server holds.
  return (
    <RetentionForm
      key={retention ? retention.updated_at : "unset"}
      appId={appId}
      tableName={tableName}
      columns={columns}
      retention={retention ?? null}
    />
  );
}

interface RetentionFormProps extends TableRetentionTabProps {
  retention: TableRetention | null;
}

function RetentionForm({ appId, tableName, columns, retention }: RetentionFormProps) {
  const { t } = useTranslation();
  const setRetention = useSetTableRetention(appId, tableName);
  const deleteRetention = useDeleteTableRetention(appId, tableName);
  const preview = usePreviewTableRetention(appId, tableName);

  const refColumns = referenceColumns(columns);
  const conditionColumns = uniq([...columns.map((c) => c.name), ...SYSTEM_TIMESTAMP_COLUMNS]);

  const [column, setColumn] = useState(retention?.column ?? "created_at");
  const [days, setDays] = useState(retention ? String(retention.days) : "90");
  const [enabled, setEnabled] = useState(retention?.enabled ?? true);
  const [clauses, setClauses] = useState<ClauseDraft[]>(
    (retention?.clauses ?? []).map((c, i) => ({
      column: c.column,
      operator: c.operator,
      value: c.value ?? "",
      logic: i > 0 ? c.logic ?? "AND" : "AND",
    })),
  );
  const [formError, setFormError] = useState<string | null>(null);
  const [confirmSave, setConfirmSave] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);

  // Any edit invalidates a previous preview count: it no longer describes the draft.
  const touch = () => {
    setFormError(null);
    if (preview.data || preview.isError) preview.reset();
  };

  const addClause = () => {
    touch();
    setClauses((prev) => [...prev, { column: conditionColumns[0] ?? "", operator: "=", value: "", logic: "AND" }]);
  };
  const removeClause = (ci: number) => {
    touch();
    setClauses((prev) => prev.filter((_, i) => i !== ci));
  };
  const updateClause = (ci: number, patch: Partial<ClauseDraft>) => {
    touch();
    setClauses((prev) => prev.map((c, i) => (i === ci ? { ...c, ...patch } : c)));
  };

  // Validates the draft and builds the request body, or sets formError and returns null.
  const buildInput = (): TableRetentionInput | null => {
    const n = Number(days);
    if (!Number.isInteger(n) || n < MIN_DAYS || n > MAX_DAYS) {
      setFormError(t("tableRetention.daysInvalid", { min: MIN_DAYS, max: MAX_DAYS }));
      return null;
    }
    if (clauses.some((c) => !UNARY_OPERATORS.has(c.operator) && !c.value.trim())) {
      setFormError(t("tableRetention.valueRequired"));
      return null;
    }
    const payloadClauses: PolicyClause[] = clauses.map((c, i) => {
      const base: PolicyClause = {
        column: c.column,
        operator: c.operator,
        ...(UNARY_OPERATORS.has(c.operator) ? {} : { value_source: "literal", value: c.value.trim() }),
      };
      if (i > 0) base.logic = c.logic;
      return base;
    });
    // `clauses` always goes out explicitly: the PUT is a full replace and an
    // empty array is how a user clears the conditions.
    return { column, days: n, clauses: payloadClauses, enabled };
  };

  const runPreview = () => {
    setFormError(null);
    const input = buildInput();
    if (input) preview.mutate(input);
  };

  const doSave = async (input: TableRetentionInput) => {
    try {
      await setRetention.mutateAsync(input);
      toast.success(t("tableRetention.saveSuccess"));
      setConfirmSave(false);
    } catch {
      // useSetTableRetention's onError already shows toast.error(error.message)
    }
  };

  const save = () => {
    setFormError(null);
    const input = buildInput();
    if (!input) return;
    if (!input.enabled) {
      void doSave(input);
      return;
    }
    // Saving an enabled config arms deletion: confirm first, and fetch a fresh
    // count so the dialog can show how many rows would go right now.
    setConfirmSave(true);
    if (!preview.data && !preview.isPending) preview.mutate(input);
  };

  const confirmAndSave = () => {
    const input = buildInput();
    if (input) void doSave(input);
  };

  const remove = async () => {
    try {
      await deleteRetention.mutateAsync();
      toast.success(t("tableRetention.removeSuccess"));
    } catch {
      // useDeleteTableRetention's onError already shows toast.error(error.message)
    }
    setConfirmRemove(false);
  };

  const confirmMessage = preview.data
    ? t("tableRetention.confirmMessageCount", { count: preview.data.count })
    : t("tableRetention.confirmMessage");

  const selectClass =
    "h-8 shrink-0 text-[12px] bg-[var(--surface)] border-[var(--border)] rounded-md px-2 brand-focus";

  return (
    <div className="flex flex-col gap-4">
      <p className="text-[12px] text-[var(--text-secondary)]">{t("tableRetention.explainer")}</p>

      <div className="flex flex-col gap-3 rounded-[10px] border border-[var(--border)] bg-[var(--sunken)] p-3">
        <div className="flex flex-wrap items-center gap-2 text-[12px] text-[var(--text-secondary)]">
          <span>{t("tableRetention.deleteRowsWhere")}</span>
          <Select
            value={column}
            onValueChange={(val) => {
              touch();
              setColumn(val);
            }}
          >
            <SelectTrigger aria-label={t("tableRetention.columnLabel")} className={`${selectClass} w-[150px]`}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {refColumns.map((c) => (
                <SelectItem key={c} value={c} className="text-[12px]">
                  {c}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <span>{t("tableRetention.isOlderThan")}</span>
          <Input
            type="number"
            inputMode="numeric"
            min={MIN_DAYS}
            max={MAX_DAYS}
            value={days}
            aria-label={t("tableRetention.daysLabel")}
            onChange={(e) => {
              touch();
              setDays(e.target.value);
            }}
            className="h-8 w-[90px] px-2.5 text-[13px] bg-[var(--surface)] border-[var(--border)] rounded-md brand-focus"
          />
          <span>{t("tableRetention.days")}</span>
        </div>
        <p className="text-[12px] text-[var(--text-tertiary)]">{t("tableRetention.columnHint")}</p>

        <div className="flex flex-col gap-2">
          <span className="text-[12px] font-medium text-[var(--text-secondary)]">
            {t("tableRetention.conditionsLabel")}
          </span>
          {clauses.length === 0 && (
            <p className="text-[12px] text-[var(--text-tertiary)]">{t("tableRetention.noConditions")}</p>
          )}
          {clauses.map((clause, ci) => (
            <div key={ci} className="flex flex-wrap items-center gap-2">
              {ci > 0 && (
                <Select value={clause.logic} onValueChange={(val) => updateClause(ci, { logic: val })}>
                  <SelectTrigger aria-label={t("tableRetention.logicLabel")} className={`${selectClass} w-[70px]`}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {LOGIC_VALUES.map((l) => (
                      <SelectItem key={l} value={l} className="text-[12px]">
                        {l}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
              <Select value={clause.column} onValueChange={(val) => updateClause(ci, { column: val })}>
                <SelectTrigger
                  aria-label={t("tableRetention.conditionColumnLabel")}
                  className={`${selectClass} w-[140px]`}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {conditionColumns.map((c) => (
                    <SelectItem key={c} value={c} className="text-[12px]">
                      {c}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select
                value={clause.operator}
                onValueChange={(val) =>
                  updateClause(ci, { operator: val, ...(UNARY_OPERATORS.has(val) ? { value: "" } : {}) })
                }
              >
                <SelectTrigger aria-label={t("tableRetention.operatorLabel")} className={`${selectClass} w-[110px]`}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {OPERATORS.map((op) => (
                    <SelectItem key={op} value={op} className="text-[12px]">
                      {op}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {!UNARY_OPERATORS.has(clause.operator) && (
                <Input
                  value={clause.value}
                  aria-label={t("tableRetention.valueLabel")}
                  onChange={(e) => updateClause(ci, { value: e.target.value })}
                  placeholder={t("tableRetention.valuePlaceholder")}
                  className="h-8 w-[140px] shrink-0 px-2.5 text-[13px] bg-[var(--surface)] border-[var(--border)] rounded-md brand-focus"
                />
              )}
              <button
                type="button"
                title={t("tableRetention.removeCondition")}
                aria-label={t("tableRetention.removeCondition")}
                onClick={() => removeClause(ci)}
                className="w-7 h-7 flex items-center justify-center rounded-md border border-[var(--danger)]/20 bg-[var(--danger-tint)] text-[var(--danger)] cursor-pointer hover:bg-[var(--danger-tint)] transition-colors shrink-0"
              >
                <Icon name="delete" size={12} />
              </button>
            </div>
          ))}
          <button
            type="button"
            onClick={addClause}
            className="flex items-center gap-1.5 text-[12px] font-semibold bg-transparent border border-[var(--border)] rounded-full px-3 py-1.5 cursor-pointer hover:bg-[var(--hover-surface)] transition-colors self-start"
            style={{ color: "var(--primary)" }}
          >
            <Icon name="add" size={11} />
            {t("tableRetention.addCondition")}
          </button>
        </div>

        <div className="flex items-center gap-2">
          <Switch
            id={`retention-enabled-${tableName}`}
            checked={enabled}
            onCheckedChange={(checked) => {
              touch();
              setEnabled(checked);
            }}
            className="h-5 w-9"
          />
          <label
            htmlFor={`retention-enabled-${tableName}`}
            className="text-[12px] font-medium text-[var(--text-secondary)]"
          >
            {t("tableRetention.enabledLabel")}
          </label>
        </div>

        {preview.data && (
          <p className="text-[12px] font-medium text-[var(--text-primary)]" role="status">
            {t("tableRetention.previewResult", { count: preview.data.count })}
          </p>
        )}
        {formError && <p className="text-xs text-[var(--danger)]">{formError}</p>}

        <div className="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border)] pt-3">
          {retention && (
            <Button
              variant="outline"
              size="sm"
              className="mr-auto text-[var(--danger)]"
              onClick={() => setConfirmRemove(true)}
              disabled={deleteRetention.isPending}
            >
              {t("tableRetention.remove")}
            </Button>
          )}
          <Button variant="outline" size="sm" onClick={runPreview} disabled={preview.isPending}>
            {preview.isPending ? t("tableRetention.previewing") : t("tableRetention.preview")}
          </Button>
          <Button size="sm" onClick={save} disabled={setRetention.isPending}>
            {setRetention.isPending ? t("tableRetention.saving") : t("tableRetention.save")}
          </Button>
        </div>
      </div>

      {retention && <LastRun retention={retention} />}
      {retention && <RunHistory appId={appId} tableName={tableName} />}

      <ConfirmDialog
        open={confirmSave}
        title={t("tableRetention.confirmTitle")}
        message={confirmMessage}
        confirmLabel={t("tableRetention.confirmSave")}
        cancelLabel={t("tableRetention.cancel")}
        destructive
        icon="warning"
        loading={setRetention.isPending}
        onConfirm={confirmAndSave}
        onCancel={() => setConfirmSave(false)}
      />
      <ConfirmDialog
        open={confirmRemove}
        title={t("tableRetention.removeTitle")}
        message={t("tableRetention.removeConfirm", { table: tableName })}
        confirmLabel={t("tableRetention.remove")}
        cancelLabel={t("tableRetention.cancel")}
        destructive
        icon="delete"
        loading={deleteRetention.isPending}
        onConfirm={remove}
        onCancel={() => setConfirmRemove(false)}
      />
    </div>
  );
}

function OutcomePill({ outcome }: { outcome: RetentionOutcome }) {
  const { t } = useTranslation();
  return <StatusPill label={t(`tableRetention.outcome.${outcome}`)} tone={OUTCOME_TONE[outcome]} />;
}

function LastRun({ retention }: { retention: TableRetention }) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col gap-1.5">
      <h4 className="text-[12px] font-semibold text-[var(--text-primary)]">{t("tableRetention.lastRunTitle")}</h4>
      {retention.last_run_at ? (
        <div className="flex flex-wrap items-center gap-2 text-[12px] text-[var(--text-secondary)]">
          <span>{formatDateTime(retention.last_run_at)}</span>
          <span>{t("tableRetention.rowsDeleted", { count: retention.last_deleted ?? 0 })}</span>
          {retention.last_outcome && <OutcomePill outcome={retention.last_outcome} />}
        </div>
      ) : (
        <p className="text-[12px] text-[var(--text-tertiary)]">{t("tableRetention.neverRun")}</p>
      )}
    </div>
  );
}

function RunHistory({ appId, tableName }: { appId: string; tableName: string }) {
  const { t } = useTranslation();
  const [offset, setOffset] = useState(0);
  const { data: runs, isLoading } = useTableRetentionRuns(appId, tableName, RUNS_PAGE_SIZE, offset);
  const list = runs ?? [];

  return (
    <div className="flex flex-col gap-1.5">
      <h4 className="text-[12px] font-semibold text-[var(--text-primary)]">{t("tableRetention.historyTitle")}</h4>
      {!isLoading && list.length === 0 && offset === 0 && (
        <p className="text-[12px] text-[var(--text-tertiary)]">{t("tableRetention.historyEmpty")}</p>
      )}
      <div className="flex flex-col divide-y divide-[var(--border)] rounded-[10px] border border-[var(--border)] empty:hidden">
        {list.map((run) => (
          <div key={run.id} className="flex flex-wrap items-center gap-2 px-3 py-2 text-[12px] text-[var(--text-secondary)]">
            <span className="min-w-[140px]">{formatDateTime(run.started_at)}</span>
            <span>{t("tableRetention.rowsDeleted", { count: run.rows_deleted })}</span>
            <span className="ml-auto flex items-center gap-2">
              {run.error_code && (
                <span className="text-[var(--danger)]">{t(`tableRetention.errorCode.${run.error_code}`)}</span>
              )}
              <OutcomePill outcome={run.status} />
            </span>
          </div>
        ))}
      </div>
      {(offset > 0 || list.length === RUNS_PAGE_SIZE) && (
        <div className="flex items-center justify-end gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={offset === 0}
            onClick={() => setOffset((o) => Math.max(0, o - RUNS_PAGE_SIZE))}
          >
            {t("tableRetention.previousPage")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={list.length < RUNS_PAGE_SIZE}
            onClick={() => setOffset((o) => o + RUNS_PAGE_SIZE)}
          >
            {t("tableRetention.nextPage")}
          </Button>
        </div>
      )}
    </div>
  );
}
