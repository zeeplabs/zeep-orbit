import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import {
  REALTIME_QUOTA_KEYS,
  useDeleteRealtimeRule,
  useRealtime,
  useRealtimeRules,
  useRealtimeTemplates,
  useSaveRealtimeRule,
  useUpdateRealtime,
  type RealtimeAction,
  type RealtimeQuotas,
  type RealtimeRule,
  type RealtimeRuleInput,
  type RealtimeSettings,
  type RealtimeTemplate,
} from '@/lib/api'
import { ConfirmDialog, EmptyState, ErrorState, FormDrawer, LoadingState } from '@/components/patterns'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { Icon } from '@/components/ui/icon'
import { useFormDirtyGuard } from '@/lib/useUnsavedChangesGuard'

const ACTIONS: RealtimeAction[] = ['join', 'publish', 'subscribe']

const panel = 'flex flex-col gap-4 rounded-[14px] border border-[var(--border)] bg-[var(--surface)] p-5'
const heading = 'text-[13px] font-semibold uppercase tracking-wider text-[var(--text-secondary)]'
const hint = 'text-[12.5px] text-[var(--text-secondary)]'

export default function RealtimeTab({ appId }: { appId: string }) {
  const { t } = useTranslation()
  const { data, isLoading, error, refetch } = useRealtime(appId)

  if (isLoading) return <LoadingState rows={4} />
  if (error || !data) {
    return (
      <ErrorState
        title={t('realtime.loadError')}
        description={error?.message}
        action={{ label: t('realtime.retry'), onClick: () => void refetch() }}
      />
    )
  }

  const warning = !data.installation.enabled
    ? t('realtime.installationOff')
    : !data.installation.available
      ? t('realtime.unavailable')
      : null

  return (
    <div className="flex flex-col gap-5">
      {warning && (
        <div role="status" className="flex items-start gap-2.5 rounded-[10px] border border-[var(--border)] bg-[var(--sunken)] p-3.5 text-[13px]">
          <Icon name="warning" size={18} />
          <span>{warning}</span>
        </div>
      )}
      {/* Remounted when the stored settings change, e.g. normalized origins. */}
      <SettingsForm
        key={JSON.stringify([data.enabled, data.allowed_origins, data.quotas])}
        appId={appId}
        settings={data}
      />
      <Rules appId={appId} />
    </div>
  )
}

function SettingsForm({ appId, settings }: { appId: string; settings: RealtimeSettings }) {
  const { t } = useTranslation()
  const update = useUpdateRealtime(appId)
  const initial = {
    enabled: settings.enabled,
    origins: settings.allowed_origins.join('\n'),
    quotas: Object.fromEntries(REALTIME_QUOTA_KEYS.map((k) => [k, String(settings.quotas[k] ?? '')])),
  }
  const [form, setForm] = useState(initial)
  const [confirmingOff, setConfirmingOff] = useState(false)
  const { markSaved } = useFormDirtyGuard(initial, form)

  const save = async () => {
    setConfirmingOff(false)
    const quotas: RealtimeQuotas = {}
    for (const key of REALTIME_QUOTA_KEYS) {
      if (form.quotas[key].trim() !== '') quotas[key] = Number(form.quotas[key])
    }
    try {
      await update.mutateAsync({
        enabled: form.enabled,
        allowed_origins: form.origins.split('\n').map((o) => o.trim()).filter(Boolean),
        // Sent only when edited: a stored value above a since-lowered limit
        // would otherwise be refused and block any other change.
        ...(REALTIME_QUOTA_KEYS.some((k) => form.quotas[k] !== initial.quotas[k]) && { quotas }),
      })
      markSaved()
      toast.success(t('realtime.saved'))
    } catch {
      // The mutation's onError already shows the message.
    }
  }

  return (
    <div className={panel}>
      <h3 className={heading}>{t('realtime.settings')}</h3>
      <div className="flex items-center gap-3">
        <Switch id="realtime-enabled" checked={form.enabled} onCheckedChange={(enabled) => setForm({ ...form, enabled })} />
        <Label htmlFor="realtime-enabled">{t('realtime.enable')}</Label>
      </div>

      <div className="flex flex-col gap-1.5">
        <Label htmlFor="realtime-origins">{t('realtime.origins')}</Label>
        <Textarea
          id="realtime-origins"
          aria-describedby="realtime-origins-hint"
          rows={3}
          value={form.origins}
          placeholder="https://app.example.com"
          onChange={(e) => setForm({ ...form, origins: e.target.value })}
        />
        <p id="realtime-origins-hint" className={hint}>{t('realtime.originsHint')}</p>
      </div>

      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 text-[13px] font-semibold">{t('realtime.quotas')}</legend>
        <p className={hint}>{t('realtime.quotasHint')}</p>
        <div className="grid gap-3 sm:grid-cols-2">
          {REALTIME_QUOTA_KEYS.map((key) => (
            <div key={key} className="flex flex-col gap-1.5">
              <Label htmlFor={`realtime-${key}`}>{t(`realtime.quota.${key}`)}</Label>
              <Input
                id={`realtime-${key}`}
                type="number"
                min={1}
                max={settings.installation.limits[key]}
                placeholder={String(settings.installation.limits[key])}
                value={form.quotas[key]}
                onChange={(e) => setForm({ ...form, quotas: { ...form.quotas, [key]: e.target.value } })}
              />
            </div>
          ))}
        </div>
      </fieldset>

      <div>
        <Button
          disabled={update.isPending}
          onClick={() => (settings.enabled && !form.enabled ? setConfirmingOff(true) : void save())}
        >
          {t('realtime.save')}
        </Button>
      </div>

      <ConfirmDialog
        open={confirmingOff}
        destructive
        title={t('realtime.turnOffTitle')}
        message={t('realtime.turnOffMessage')}
        confirmLabel={t('realtime.turnOff')}
        cancelLabel={t('realtime.cancel')}
        onConfirm={() => void save()}
        onCancel={() => setConfirmingOff(false)}
      />
    </div>
  )
}

function ruleScope(rule: RealtimeRuleInput): 'public' | 'roles' | 'owner' {
  if (rule.public) return 'public'
  return rule.roles?.length ? 'roles' : 'owner'
}

function Rules({ appId }: { appId: string }) {
  const { t } = useTranslation()
  const { data: rules, isLoading, error, refetch } = useRealtimeRules(appId)
  const { data: templates } = useRealtimeTemplates(appId)
  const saveRule = useSaveRealtimeRule(appId)
  const deleteRule = useDeleteRealtimeRule(appId)
  // 'new' opens an empty form.
  const [editing, setEditing] = useState<RealtimeRule | 'new' | null>(null)
  const [deleting, setDeleting] = useState<RealtimeRule | null>(null)
  const [template, setTemplate] = useState<RealtimeTemplate | null>(null)

  const describe = (rule: RealtimeRuleInput) => {
    const scope = ruleScope(rule)
    return [
      rule.actions.map((a) => t(`realtime.action.${a}`)).join(', '),
      scope === 'roles' ? t('realtime.scopeRolesList', { roles: rule.roles?.join(', ') }) : t(`realtime.scope.${scope}`),
      (rule.principals ?? ['user']).map((p) => t(`realtime.principal.${p}`)).join(', '),
    ].join(' · ')
  }

  const applyTemplate = async () => {
    if (!template) return
    try {
      for (const rule of template.rules) await saveRule.mutateAsync(rule)
      toast.success(t('realtime.ruleSaved'))
    } catch {
      // The mutation's onError already shows the message.
    }
    setTemplate(null)
  }

  const remove = async () => {
    if (!deleting) return
    try {
      await deleteRule.mutateAsync(deleting.id)
    } catch {
      // The mutation's onError already shows the message.
    }
    setDeleting(null)
  }

  return (
    <div className={panel}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 className={heading}>{t('realtime.rules')}</h3>
        <Button onClick={() => setEditing('new')}>{t('realtime.addRule')}</Button>
      </div>
      <p className={hint}>{t('realtime.rulesHint')}</p>

      {!!templates?.length && (
        <div className="flex flex-wrap items-center gap-2">
          <span className={hint}>{t('realtime.templates')}</span>
          {templates.map((tpl) => (
            <Button key={tpl.id} variant="outline" onClick={() => setTemplate(tpl)}>
              {t(`realtime.template.${tpl.id}`)}
            </Button>
          ))}
        </div>
      )}

      {isLoading ? (
        <LoadingState rows={2} />
      ) : error ? (
        <ErrorState title={t('realtime.loadError')} description={error.message} action={{ label: t('realtime.retry'), onClick: () => void refetch() }} />
      ) : !rules?.length ? (
        <EmptyState icon="lock" title={t('realtime.noRules')} />
      ) : (
        <ul className="flex flex-col divide-y divide-[var(--border)]">
          {rules.map((rule) => (
            <li key={rule.id} className="flex items-center justify-between gap-3 py-2.5">
              <div className="min-w-0">
                <code className="text-[13px] font-bold [overflow-wrap:anywhere]">{rule.pattern}</code>
                <p className={hint}>{describe(rule)}</p>
              </div>
              <div className="flex shrink-0 gap-1">
                <Button variant="outline" size="icon" aria-label={t('realtime.editRule', { pattern: rule.pattern })} onClick={() => setEditing(rule)}>
                  <Icon name="edit" size={14} />
                </Button>
                <Button variant="outline" size="icon" aria-label={t('realtime.deleteRule', { pattern: rule.pattern })} onClick={() => setDeleting(rule)}>
                  <Icon name="delete" size={14} />
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}

      {editing && (
        <RuleDrawer appId={appId} rule={editing === 'new' ? null : editing} onClose={() => setEditing(null)} />
      )}

      <ConfirmDialog
        open={!!deleting}
        destructive
        title={t('realtime.deleteTitle')}
        message={t('realtime.deleteMessage', { pattern: deleting?.pattern })}
        confirmLabel={t('realtime.delete')}
        cancelLabel={t('realtime.cancel')}
        loading={deleteRule.isPending}
        onConfirm={() => void remove()}
        onCancel={() => setDeleting(null)}
      />
      <ConfirmDialog
        open={!!template}
        title={template ? t(`realtime.template.${template.id}`) : ''}
        message={
          <span className="flex flex-col gap-2">
            {template?.rules.map((rule) => (
              <span key={rule.pattern} className="flex flex-col">
                <code className="font-bold">{rule.pattern}</code>
                <span>{describe(rule)}</span>
              </span>
            ))}
          </span>
        }
        confirmLabel={t('realtime.createRules')}
        cancelLabel={t('realtime.cancel')}
        loading={saveRule.isPending}
        onConfirm={() => void applyTemplate()}
        onCancel={() => setTemplate(null)}
      />
    </div>
  )
}

function Check({ type = 'checkbox', name, label, checked, onChange }: {
  type?: 'checkbox' | 'radio'
  name?: string
  label: string
  checked: boolean
  onChange: (checked: boolean) => void
}) {
  return (
    <label className="flex cursor-pointer items-center gap-2 text-[13px]">
      <input type={type} name={name} checked={checked} onChange={(e) => onChange(e.target.checked)} />
      {label}
    </label>
  )
}

function RuleDrawer({ appId, rule, onClose }: { appId: string; rule: RealtimeRule | null; onClose: () => void }) {
  const { t } = useTranslation()
  const saveRule = useSaveRealtimeRule(appId)
  const [pattern, setPattern] = useState(rule?.pattern ?? '')
  const [actions, setActions] = useState<RealtimeAction[]>(rule?.actions ?? ['join'])
  const [scope, setScope] = useState(rule ? ruleScope(rule) : 'owner')
  const [roles, setRoles] = useState(rule?.roles.join(', ') ?? '')
  const [users, setUsers] = useState(rule ? rule.principals.includes('user') : true)
  const [service, setService] = useState(rule?.principals.includes('service') ?? false)

  const save = async () => {
    // Only public rules can admit app tokens, which have no user id or role.
    const principals = scope === 'public'
      ? [...(users ? ['user' as const] : []), ...(service ? ['service' as const] : [])]
      : ['user' as const]
    try {
      await saveRule.mutateAsync({
        ...(rule ? { ruleId: rule.id } : {}),
        pattern: pattern.trim(),
        actions: ACTIONS.filter((a) => actions.includes(a)),
        principals,
        roles: scope === 'roles' ? roles.split(',').map((r) => r.trim()).filter(Boolean) : [],
        public: scope === 'public',
      })
      toast.success(t('realtime.ruleSaved'))
      onClose()
    } catch {
      // The mutation's onError already shows the message.
    }
  }

  // The server reads an empty list of principals as "users", so the form must
  // not send one.
  const incomplete = !pattern.trim() || actions.length === 0 || (scope === 'public' && !users && !service)

  return (
    <FormDrawer
      open
      onOpenChange={(open) => { if (!open) onClose() }}
      title={rule ? t('realtime.editRuleTitle') : t('realtime.addRule')}
      footer={
        <>
          <Button variant="outline" onClick={onClose}>{t('realtime.cancel')}</Button>
          <Button onClick={() => void save()} disabled={incomplete || saveRule.isPending}>{t('realtime.saveRule')}</Button>
        </>
      }
    >
      <div className="flex flex-col gap-5">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="rule-pattern">{t('realtime.pattern')}</Label>
          <Input id="rule-pattern" aria-describedby="rule-pattern-hint" value={pattern} onChange={(e) => setPattern(e.target.value)} placeholder="room:*" />
          <p id="rule-pattern-hint" className={hint}>{t('realtime.patternHint')}</p>
        </div>
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-[13px] font-semibold">{t('realtime.actions')}</legend>
          {ACTIONS.map((a) => (
            <Check key={a} label={t(`realtime.action.${a}`)} checked={actions.includes(a)}
              onChange={(on) => setActions(on ? [...actions, a] : actions.filter((x) => x !== a))} />
          ))}
        </fieldset>
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-[13px] font-semibold">{t('realtime.who')}</legend>
          {(['owner', 'roles', 'public'] as const).map((s) => (
            <Check key={s} type="radio" name="rule-scope" label={t(`realtime.scope.${s}`)} checked={scope === s} onChange={() => setScope(s)} />
          ))}
        </fieldset>
        {scope === 'roles' && (
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="rule-roles">{t('realtime.roleNames')}</Label>
            <Input id="rule-roles" value={roles} onChange={(e) => setRoles(e.target.value)} placeholder="admin" />
          </div>
        )}
        {scope === 'public' && (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-[13px] font-semibold">{t('realtime.callers')}</legend>
            <Check label={t('realtime.principal.user')} checked={users} onChange={setUsers} />
            <Check label={t('realtime.principal.service')} checked={service} onChange={setService} />
          </fieldset>
        )}
      </div>
    </FormDrawer>
  )
}
