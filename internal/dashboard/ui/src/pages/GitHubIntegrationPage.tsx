import { useEffect, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router-dom'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Icon } from '@/components/ui/icon'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/tabs'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { PageHeader, EmptyState, LoadingState, StatusPill, DataTable, ProviderTabs, AboutPanel, ConfirmDialog } from '@/components/patterns'
import type { Column } from '@/components/patterns'
import { cn } from '@/lib/utils'
import { authFetch, catalogModelsOf, isCatalogProvider, useBuilderCatalog } from '@/lib/api'
import type { AIProviderKind, AIProviderStatus, AIProviderUpsertInput, GitHubTemplate } from '@/lib/api'
import { aiProviderBaseUrlChanged, validateAIProviderBaseUrl } from '@/lib/aiProviderBaseUrl'
import AIBuilderSettings from '@/pages/settings/AIBuilderSettings'
import { GitHubSyncSection } from '@/pages/settings/GitHubSyncSection'

interface GitHubStatus {
  connected: boolean
  configured: boolean
  org_login: string
}

function PageFooter({ message, type }: { message: string | null; type: 'success' | 'error' }) {
  if (!message) return null
  return (
    <div
      className="mt-4 rounded-[10px] border px-3 py-2 text-[12.5px]"
      style={{
        background: type === 'success' ? 'var(--success-tint)' : 'var(--danger-tint)',
        borderColor: type === 'success' ? 'var(--success)' : 'var(--danger)',
        color: type === 'success' ? 'var(--success)' : 'var(--danger)',
      }}
    >
      {message}
    </div>
  )
}

export default function GitHubIntegrationPage() {
  const { t } = useTranslation()
  const [searchParams, setSearchParams] = useSearchParams()
  const tab = searchParams.get('tab') || 'config'

  const setTab = (value: string) => {
    setSearchParams({ tab: value }, { replace: true })
  }

  const { data: me, isLoading: meLoading } = useQuery({
    queryKey: ['me'],
    queryFn: async () => {
      const res = await authFetch('/dashboard/api/me', { credentials: 'include' })
      if (!res.ok) return null
      return res.json() as Promise<{ id: string; email: string; name: string; role: string; language: string }>
    },
    retry: false,
  })

  if (meLoading) return null

  if (me?.role !== 'superadmin') {
    return (
      <div
        className="flex flex-col items-center justify-center gap-3 rounded-[14px] border p-12 text-center"
        style={{
          background: 'var(--surface)',
          borderColor: 'var(--border)',
        }}
      >
        <div
          className="flex h-14 w-14 items-center justify-center rounded-[14px]"
          style={{ background: 'var(--hover-surface)' }}
        >
          <Icon name="shield" size={28} style={{ color: 'var(--text-tertiary)' }} />
        </div>
        <h2
          className="text-base font-bold"
          style={{ color: 'var(--text-primary)' }}
        >
          {t('github.forbiddenTitle')}
        </h2>
        <p
          className="max-w-md text-sm"
          style={{ color: 'var(--text-secondary)' }}
        >
          {t('github.forbiddenBody')}
        </p>
      </div>
    )
  }

  return (
    <>
      <PageHeader title={t('github.title')} subtitle={t('github.subtitle')} />

      <Tabs value={tab} onValueChange={setTab} className="w-full">
        <TabsList className="mb-6 h-auto w-full justify-start gap-1 overflow-x-auto rounded-[10px] border border-[var(--border)] bg-[var(--surface)] p-1.5">
          <TabsTrigger
            value="config"
            className="gap-1.5 rounded-[8px] text-[13px] text-[var(--text-secondary)] data-[state=active]:bg-[var(--hover-surface)] data-[state=active]:text-[var(--text-primary)] data-[state=active]:shadow-none"
          >
            <Icon name="link" size={14} />
            {t('github.tabConfig')}
          </TabsTrigger>
          <TabsTrigger
            value="templates"
            className="gap-1.5 rounded-[8px] text-[13px] text-[var(--text-secondary)] data-[state=active]:bg-[var(--hover-surface)] data-[state=active]:text-[var(--text-primary)] data-[state=active]:shadow-none"
          >
            <Icon name="code" size={14} />
            {t('github.tabTemplates')}
          </TabsTrigger>
          <TabsTrigger
            value="deploy"
            className="gap-1.5 rounded-[8px] text-[13px] text-[var(--text-secondary)] data-[state=active]:bg-[var(--hover-surface)] data-[state=active]:text-[var(--text-primary)] data-[state=active]:shadow-none"
          >
            <Icon name="rocket_launch" size={14} />
            {t('deploy.tabDeploy')}
          </TabsTrigger>
          <TabsTrigger
            value="ai"
            className="gap-1.5 rounded-[8px] text-[13px] text-[var(--text-secondary)] data-[state=active]:bg-[var(--hover-surface)] data-[state=active]:text-[var(--text-primary)] data-[state=active]:shadow-none"
          >
            <Icon name="bolt" size={14} />
            {t('aiProvider.tabTitle')}
          </TabsTrigger>
          <TabsTrigger
            value="ai-builder"
            className="gap-1.5 rounded-[8px] text-[13px] text-[var(--text-secondary)] data-[state=active]:bg-[var(--hover-surface)] data-[state=active]:text-[var(--text-primary)] data-[state=active]:shadow-none"
          >
            <Icon name="auto_awesome" size={14} />
            {t('settings.aiBuilder.tabTitle')}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="config" className="mt-0">
          <GitHubConfigTab />
        </TabsContent>
        <TabsContent value="templates" className="mt-0">
          <GitHubTemplatesTab />
        </TabsContent>
        <TabsContent value="deploy" className="mt-0">
          <DeployTab />
        </TabsContent>
        <TabsContent value="ai" className="mt-0">
          <AIProviderTab />
        </TabsContent>
        <TabsContent value="ai-builder" className="mt-0">
          <AIBuilderSettings />
        </TabsContent>
      </Tabs>
    </>
  )
}

function GitHubConfigTab() {
  const { t } = useTranslation()
  const [status, setStatus] = useState<GitHubStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<string | null>(null)
  const [messageType, setMessageType] = useState<'success' | 'error'>('success')

  const [appId, setAppId] = useState('')
  const [appSlug, setAppSlug] = useState('')
  const [clientId, setClientId] = useState('')
  const [clientSecret, setClientSecret] = useState('')
  const [privateKey, setPrivateKey] = useState('')
  const [showSecret, setShowSecret] = useState(false)
  const [showPrivateKey, setShowPrivateKey] = useState(false)

  const [disconnecting, setDisconnecting] = useState(false)
  const [showDisconnectDialog, setShowDisconnectDialog] = useState(false)
  const [installing, setInstalling] = useState(false)

  const [linkedTemplates, setLinkedTemplates] = useState<GitHubTemplate[]>([])

  useEffect(() => {
    fetchStatus()
    authFetch('/dashboard/api/github/templates', { credentials: 'include' })
      .then((res) => (res.ok ? res.json() : []))
      .then((data) => setLinkedTemplates(data))
      .catch(() => {
        // non-critical, section just renders empty
      })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const fetchStatus = async () => {
    try {
      const res = await authFetch('/dashboard/api/github/status', { credentials: 'include' })
      if (!res.ok) throw new Error('status failed')
      const data = await res.json()
      setStatus(data)
      if (data.configured) {
        fetchConfig()
      }
    } catch {
      // non-critical
    } finally {
      setLoading(false)
    }
  }

  const fetchConfig = async () => {
    try {
      const res = await authFetch('/dashboard/api/github/config', { credentials: 'include' })
      if (!res.ok) throw new Error('config failed')
      const data = await res.json()
      setAppId(data.app_id || '')
      setAppSlug(data.app_slug || '')
      setClientId(data.client_id || '')
    } catch {
      // non-critical
    }
  }

  const handleSave = async () => {
    setSaving(true)
    setMessage(null)
    try {
      const res = await authFetch('/dashboard/api/github/config', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          app_id: appId,
          app_slug: appSlug,
          client_id: clientId,
          client_secret: clientSecret,
          private_key: privateKey,
        }),
      })
      const data = await res.json()
      if (!res.ok) {
        setMessage(data.error || t('common.errorSaving'))
        setMessageType('error')
        return
      }
      setMessage(t('github.configSaved'))
      setMessageType('success')
      setClientSecret('')
      setPrivateKey('')
      await fetchStatus()
    } catch {
      setMessage(t('common.errorSaving'))
      setMessageType('error')
    } finally {
      setSaving(false)
    }
  }

  const handleInstall = async () => {
    setInstalling(true)
    try {
      const res = await authFetch('/dashboard/api/github/install/start', { credentials: 'include' })
      const data = await res.json()
      if (!res.ok || !data.install_url) {
        toast.error(data.error || t('github.installError'))
        setInstalling(false)
        return
      }
      window.location.href = data.install_url
    } catch {
      toast.error(t('common.connectionError'))
      setInstalling(false)
    }
  }

  const handleDisconnect = async () => {
    setDisconnecting(true)
    try {
      const res = await authFetch('/dashboard/api/github/config', {
        method: 'DELETE',
        credentials: 'include',
      })
      if (res.ok) {
        setStatus({ connected: false, configured: false, org_login: '' })
        setMessage(t('github.disconnected'))
        setMessageType('success')
      }
    } catch {
      setMessage(t('common.errorSaving'))
      setMessageType('error')
    } finally {
      setDisconnecting(false)
      setShowDisconnectDialog(false)
    }
  }

  useEffect(() => {
    const params = new URLSearchParams(window.location.search)
    if (params.get('installed') === 'true') {
      fetchStatus()
      setMessage(t('github.installed'))
      setMessageType('success')
      const url = new URL(window.location.href)
      url.searchParams.delete('installed')
      window.history.replaceState({}, '', url.toString())
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  if (loading) return <LoadingState rows={4} />

  return (
    <div className="flex flex-wrap items-start gap-6">
      <div className="flex min-w-0 flex-1 flex-col gap-6">
      <div className="flex flex-col gap-3">
        <div className="text-[12px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-tertiary)' }}>
          {t('integrations.codeHostSectionTitle')}
        </div>
        <ProviderTabs
          value="github"
          items={[
            { key: 'github', name: 'GitHub', icon: 'code' },
            { key: 'gitlab', name: 'GitLab', icon: 'merge_type', disabled: true, badge: t('apps.soon') },
            { key: 'bitbucket', name: 'Bitbucket', icon: 'account_tree', disabled: true, badge: t('apps.soon') },
          ]}
        />
      </div>

      <div
        className="flex flex-col gap-6 rounded-[14px] border p-6"
        style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
      >
        <div className="flex items-center justify-between">
          {status?.configured ? (
            <div className="flex items-center gap-2">
              <span
                className="size-2 rounded-full"
                style={{ background: status.connected ? 'var(--success)' : 'var(--warning)' }}
              />
              <span
                className="text-[13px] font-semibold"
                style={{ color: status.connected ? 'var(--success)' : 'var(--warning)' }}
              >
                {status.connected
                  ? `${t('github.connected')} · ${status.org_login}`
                  : t('github.notConnected')}
              </span>
            </div>
          ) : (
            <div>
              <div className="text-[15px] font-bold" style={{ color: 'var(--text-primary)' }}>
                GitHub App
              </div>
              <p className="mt-0.5 text-[12px]" style={{ color: 'var(--text-secondary)' }}>
                {t('github.configDesc')}
              </p>
            </div>
          )}
          {status?.configured && (
            <Button
              onClick={() => setShowDisconnectDialog(true)}
              disabled={disconnecting}
              variant="outline"
              size="sm"
              className="gap-2"
              style={{ color: 'var(--danger)', borderColor: 'var(--danger)' }}
            >
              <Icon name="link_off" size={14} />
              {t('github.disconnect')}
            </Button>
          )}
        </div>

        <div className="flex flex-col gap-4">
          <div className="grid grid-cols-2 gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="gh-app-id" className="text-[12px] font-semibold">
                {t('github.appId')}
              </Label>
              <Input id="gh-app-id" value={appId} onChange={(e) => setAppId(e.target.value)} placeholder="123456" />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="gh-app-slug" className="text-[12px] font-semibold">
                {t('github.appSlug')}
              </Label>
              <Input id="gh-app-slug" value={appSlug} onChange={(e) => setAppSlug(e.target.value)} placeholder="my-orbit-app" />
            </div>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="gh-client-id" className="text-[12px] font-semibold">
              {t('github.clientId')}
            </Label>
            <Input id="gh-client-id" value={clientId} onChange={(e) => setClientId(e.target.value)} placeholder="Iv23li..." />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="gh-client-secret" className="text-[12px] font-semibold">
              {t('github.clientSecret')}
            </Label>
            <div className="relative">
              <Input
                id="gh-client-secret"
                type={showSecret ? 'text' : 'password'}
                value={clientSecret}
                onChange={(e) => setClientSecret(e.target.value)}
                placeholder={status?.configured ? t('github.keepCurrentSecret') : t('github.clientSecret')}
                className="pr-10"
              />
              <button
                type="button"
                onClick={() => setShowSecret(!showSecret)}
                aria-label={showSecret ? t('login.hidePassword') : t('login.showPassword')}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 flex items-center justify-center"
                style={{ color: 'var(--text-tertiary)' }}
              >
                <Icon name={showSecret ? 'visibility_off' : 'visibility'} size={16} />
              </button>
            </div>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="gh-private-key" className="text-[12px] font-semibold">
              {t('github.privateKey')}
            </Label>
            <div className="relative">
              <textarea
                id="gh-private-key"
                value={privateKey}
                onChange={(e) => setPrivateKey(e.target.value)}
                placeholder={status?.configured ? t('github.keepCurrentSecret') : t('github.privateKey')}
                rows={4}
                className="w-full resize-none rounded-[10px] border px-3 py-2 font-mono text-[12px] outline-none focus-visible:ring-2 focus-visible:ring-ring"
                style={{
                  background: 'var(--bg-page)',
                  borderColor: 'var(--border-strong)',
                  color: 'var(--text-primary)',
                  fontFamily: 'var(--font-mono)',
                }}
              />
              <button
                type="button"
                onClick={() => setShowPrivateKey(!showPrivateKey)}
                aria-label={showPrivateKey ? t('login.hidePassword') : t('login.showPassword')}
                className="absolute right-2.5 top-2.5 flex items-center justify-center"
                style={{ color: 'var(--text-tertiary)' }}
              >
                <Icon name={showPrivateKey ? 'visibility_off' : 'visibility'} size={16} />
              </button>
            </div>
          </div>
        </div>

        <PageFooter message={message} type={messageType} />

        <div className="flex items-center gap-3">
          <Button onClick={handleSave} disabled={saving} className="gap-2">
            {saving ? (
              <>
                <Icon name="progress_activity" size={14} className="animate-spin" /> {t('brand.saving')}
              </>
            ) : (
              <>
                <Icon name="check" size={14} /> {t('brand.save')}
              </>
            )}
          </Button>

          {status?.configured && (
            <Button
              onClick={handleInstall}
              disabled={installing || status.connected}
              variant="outline"
              className="gap-2"
            >
              {installing ? (
                <Icon name="progress_activity" size={14} className="animate-spin" />
              ) : (
                <Icon name="link" size={14} />
              )}
              {status.connected ? t('github.installed') : t('github.install')}
            </Button>
          )}
        </div>
      </div>

      <GitHubSyncSection />

      <Dialog open={showDisconnectDialog} onOpenChange={setShowDisconnectDialog}>
        <DialogContent className="max-w-[420px]">
          <DialogHeader>
            <div
              className="mb-[18px] flex h-11 w-11 items-center justify-center rounded-[10px] border"
              style={{ background: 'var(--danger-tint)', borderColor: 'var(--danger)' }}
            >
              <Icon name="link_off" size={18} style={{ color: 'var(--danger)' }} />
            </div>
            <DialogTitle>{t('github.disconnectTitle')}</DialogTitle>
            <DialogDescription>{t('github.disconnectDesc')}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setShowDisconnectDialog(false)}>
              {t('github.disconnectCancel')}
            </Button>
            <Button
              onClick={handleDisconnect}
              disabled={disconnecting}
              style={{ background: 'var(--danger)', color: '#fff' }}
            >
              {disconnecting ? t('github.disconnecting') : t('github.disconnectConfirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {linkedTemplates.length > 0 && (
        <div
          className="flex flex-col gap-1 rounded-[14px] border p-2"
          style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
        >
          <div className="px-3 py-2 text-[12px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-tertiary)' }}>
            {t('integrations.linkedTemplatesTitle')}
          </div>
          {linkedTemplates.map((tpl) => (
            <div key={tpl.id} className="flex items-center gap-3 rounded-[10px] px-3 py-2.5" style={{ color: 'var(--text-primary)' }}>
              <Icon name="frame_source" size={16} style={{ color: 'var(--text-tertiary)' }} />
              <span className="flex-1 truncate text-[13px] font-medium">{tpl.name}</span>
              <span className="truncate font-mono text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
                {tpl.github_owner}/{tpl.github_repo}
              </span>
            </div>
          ))}
        </div>
      )}
      </div>
      <AboutPanel
        title={t('integrations.aboutCodeHostingTitle')}
        lines={[
          t('integrations.aboutCodeHostingLine1'),
          t('integrations.aboutCodeHostingLine2'),
          t('integrations.aboutCodeHostingLine3'),
        ]}
      />
    </div>
  )
}

function GitHubTemplatesTab() {
  const { t } = useTranslation()
  const [templates, setTemplates] = useState<GitHubTemplate[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [showModal, setShowModal] = useState(false)
  const [editingTemplate, setEditingTemplate] = useState<GitHubTemplate | null>(null)
  const [deactivateTarget, setDeactivateTarget] = useState<GitHubTemplate | null>(null)
  const [deactivating, setDeactivating] = useState(false)
  const [saving, setSaving] = useState(false)
  const [formError, setFormError] = useState<string | null>(null)

  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [githubOwner, setGithubOwner] = useState('')
  const [githubRepo, setGithubRepo] = useState('')
  const [framework, setFramework] = useState('')
  const [renderServiceType, setRenderServiceType] = useState('')
  const [buildCommand, setBuildCommand] = useState('')
  const [publishPath, setPublishPath] = useState('')
  const [startCommand, setStartCommand] = useState('')

  useEffect(() => {
    fetchTemplates()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const fetchTemplates = async () => {
    setLoading(true)
    setError(null)
    try {
      const res = await authFetch('/dashboard/api/github/templates', { credentials: 'include' })
      if (!res.ok) {
        const data = await res.json()
        throw new Error(data.error || t('common.connectionError'))
      }
      const data = await res.json()
      setTemplates(data)
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setLoading(false)
    }
  }

  const openCreateModal = () => {
    setEditingTemplate(null)
    setName('')
    setDescription('')
    setGithubOwner('')
    setGithubRepo('')
    setFramework('')
    setRenderServiceType('')
    setBuildCommand('')
    setPublishPath('')
    setStartCommand('')
    setFormError(null)
    setShowModal(true)
  }

  const openEditModal = (tpl: GitHubTemplate) => {
    setEditingTemplate(tpl)
    setName(tpl.name)
    setDescription(tpl.description)
    setGithubOwner(tpl.github_owner)
    setGithubRepo(tpl.github_repo)
    setFramework(tpl.framework)
    setRenderServiceType(tpl.render_service_type || '')
    setBuildCommand(tpl.build_command || '')
    setPublishPath(tpl.publish_path || '')
    setStartCommand(tpl.start_command || '')
    setFormError(null)
    setShowModal(true)
  }

  const handleSubmit = async () => {
    setSaving(true)
    setFormError(null)
    try {
      const body = {
        name,
        description,
        github_owner: githubOwner,
        github_repo: githubRepo,
        framework,
        render_service_type: renderServiceType,
        build_command: buildCommand,
        publish_path: publishPath,
        start_command: startCommand,
      }
      const url = editingTemplate
        ? `/dashboard/api/github/templates/${editingTemplate.id}`
        : '/dashboard/api/github/templates'
      const method = editingTemplate ? 'PUT' : 'POST'
      const res = await authFetch(url, {
        method,
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      if (!res.ok) {
        const data = await res.json()
        throw new Error(data.error || t('common.errorSaving'))
      }
      setShowModal(false)
      await fetchTemplates()
    } catch (err) {
      setFormError((err as Error).message)
    } finally {
      setSaving(false)
    }
  }

  const handleToggleActive = async (tpl: GitHubTemplate) => {
    try {
      const res = await authFetch(`/dashboard/api/github/templates/${tpl.id}/active`, {
        method: 'PUT',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ active: !tpl.active }),
      })
      if (!res.ok) {
        const data = await res.json().catch(() => ({}))
        toast.error(data.error || t('github.toggleError'))
        return
      }
      setTemplates((prev) =>
        prev.map((x) => (x.id === tpl.id ? { ...x, active: !x.active } : x)),
      )
    } catch {
      toast.error(t('common.connectionError'))
    }
  }

  const handleDeactivate = async (tpl: GitHubTemplate) => {
    setDeactivating(true)
    try {
      const res = await authFetch(`/dashboard/api/github/templates/${tpl.id}`, {
        method: 'DELETE',
        credentials: 'include',
      })
      if (!res.ok) {
        const data = await res.json().catch(() => ({}))
        toast.error(data.error || t('github.deactivateErr'))
        return
      }
      // The API soft-deactivates (active=false) and keeps the row, so mirror that
      // instead of removing it: a reload would bring it back as inactive.
      setTemplates((prev) => prev.map((x) => (x.id === tpl.id ? { ...x, active: false } : x)))
      toast.success(t('github.deactivated'))
    } catch {
      toast.error(t('common.connectionError'))
    } finally {
      setDeactivating(false)
      setDeactivateTarget(null)
    }
  }

  const columns: Column<GitHubTemplate>[] = [
    {
      key: 'name',
      header: t('github.templateName'),
      render: (tpl) => (
        <div>
          <div className="text-[13px] font-bold">{tpl.name}</div>
          {tpl.description && (
            <div
              className="mt-0.5 line-clamp-1 text-[12px]"
              style={{ color: 'var(--text-tertiary)' }}
            >
              {tpl.description}
            </div>
          )}
        </div>
      ),
    },
    {
      key: 'framework',
      header: t('github.templateFramework'),
      render: (tpl) =>
        tpl.framework ? (
          <span
            className="rounded px-2 py-0.5 text-[12px]"
            style={{ background: 'var(--bg-sunken)', color: 'var(--text-secondary)' }}
          >
            {tpl.framework}
          </span>
        ) : null,
    },
    {
      key: 'repo',
      header: t('integrations.title') === 'Integrations' ? 'Repository' : t('github.templateRepo'),
      render: (tpl) => (
        <span
          className="font-mono text-[12px]"
          style={{ color: 'var(--text-tertiary)' }}
        >
          {tpl.github_owner}/{tpl.github_repo}
        </span>
      ),
    },
    {
      key: 'active',
      header: t('github.active'),
      render: (tpl) => (
        <div className="flex items-center gap-2">
          <Switch checked={tpl.active} onCheckedChange={() => handleToggleActive(tpl)} />
          <span className="text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
            {tpl.active ? t('github.active') : t('github.inactive')}
          </span>
        </div>
      ),
    },
    {
      key: 'actions',
      header: t('frontendApps.actions'),
      align: 'right',
      render: (tpl) => (
        <div className="flex items-center justify-end gap-1">
          <Button
            variant="outline"
            size="icon"
            onClick={() => openEditModal(tpl)}
            title={t('github.editTemplate')}
            className="size-7 rounded-[8px]"
            style={{ color: 'var(--text-tertiary)' }}
          >
            <Icon name="edit" size={12} />
          </Button>
          <Button
            variant="outline"
            size="icon"
            onClick={() => setDeactivateTarget(tpl)}
            title={t('github.deactivateTemplate')}
            aria-label={t('github.deactivateTemplate')}
            className="size-7 rounded-[8px]"
            style={{ color: 'var(--danger)' }}
          >
            <Icon name="block" size={12} />
          </Button>
        </div>
      ),
    },
  ]

  return (
    <div className="flex flex-col gap-6">
      <div className="flex items-center justify-between">
        <p className="text-[12px]" style={{ color: 'var(--text-secondary)' }}>
          {t('github.templatesDesc')}
        </p>
        <Button onClick={openCreateModal} className="gap-2">
          {t('github.addTemplate')}
          <span
            className="flex size-6 items-center justify-center rounded-full"
            style={{ background: 'var(--hover-surface)' }}
          >
            <Icon name="add" size={12} />
          </span>
        </Button>
      </div>

      <DataTable<GitHubTemplate>
        columns={columns}
        caption={t("github.templatesCaption")}
        rows={templates}
        getRowId={(tpl) => tpl.id}
        loading={loading}
        error={!!error}
        empty={{ title: t('github.noTemplates'), icon: 'code' }}
      />

      <ConfirmDialog
        open={Boolean(deactivateTarget)}
        title={t('github.deactivateTitle')}
        message={t('github.deactivateDesc', { name: deactivateTarget?.name })}
        confirmLabel={deactivating ? t('github.deactivating') : t('github.deactivateConfirm')}
        cancelLabel={t('github.cancel')}
        destructive
        icon="block"
        loading={deactivating}
        onConfirm={() => deactivateTarget && handleDeactivate(deactivateTarget)}
        onCancel={() => setDeactivateTarget(null)}
      />

      <Dialog open={showModal} onOpenChange={setShowModal}>
        <DialogContent className="max-w-[480px]">
          <DialogHeader>
            <div
              className="mb-[18px] flex h-11 w-11 items-center justify-center rounded-[10px] border"
              style={{ background: 'var(--hover-surface)', borderColor: 'var(--border)' }}
            >
              <Icon name="code" size={18} style={{ color: 'var(--text-tertiary)' }} />
            </div>
            <DialogTitle>
              {editingTemplate ? t('github.editTemplate') : t('github.addTemplate')}
            </DialogTitle>
            <DialogDescription>{t('github.templateFormDesc')}</DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label className="text-[12px] font-semibold">{t('github.templateName')}</Label>
              <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Vite React" />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label className="text-[12px] font-semibold">{t('github.templateDescription')}</Label>
              <Input
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder={t('github.templateDescriptionPlaceholder')}
              />
            </div>
            <div className="flex gap-3">
              <div className="flex-1 flex flex-col gap-1.5">
                <Label className="text-[12px] font-semibold">{t('github.templateOwner')}</Label>
                <Input
                  value={githubOwner}
                  onChange={(e) => setGithubOwner(e.target.value)}
                  placeholder="zeeplabs"
                />
              </div>
              <div className="flex-[2] flex flex-col gap-1.5">
                <Label className="text-[12px] font-semibold">{t('github.templateRepo')}</Label>
                <Input
                  value={githubRepo}
                  onChange={(e) => setGithubRepo(e.target.value)}
                  placeholder="orbit-template-vite-react"
                />
              </div>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label className="text-[12px] font-semibold">{t('github.templateFramework')}</Label>
              <Input
                value={framework}
                onChange={(e) => setFramework(e.target.value)}
                placeholder="Vite + React"
              />
            </div>
            <div
              className="mt-2 flex flex-col gap-3 border-t pt-4"
              style={{ borderColor: 'var(--border)' }}
            >
              <p
                className="text-[12px] font-semibold uppercase tracking-wider"
                style={{ color: 'var(--text-tertiary)' }}
              >
                {t('github.deployConfig')}
              </p>
              <div className="flex flex-col gap-3">
                <div className="flex flex-col gap-1.5">
                  <Label className="text-[12px] font-semibold">{t('github.serviceType')}</Label>
                  <Select value={renderServiceType || 'none'} onValueChange={(v) => setRenderServiceType(v === 'none' ? '' : v)}>
                    <SelectTrigger>
                      <SelectValue placeholder={t('github.deployNone')} />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="none">{t('github.deployNone')}</SelectItem>
                      <SelectItem value="static_site">{t('github.deployStaticSite')}</SelectItem>
                      <SelectItem value="web_service">{t('github.deployWebService')}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                {renderServiceType && (
                  <>
                    <div className="flex flex-col gap-1.5">
                      <Label className="text-[12px] font-semibold">{t('github.buildCommand')}</Label>
                      <Input
                        value={buildCommand}
                        onChange={(e) => setBuildCommand(e.target.value)}
                        placeholder="npm run build"
                      />
                    </div>
                    {renderServiceType === 'static_site' && (
                      <div className="flex flex-col gap-1.5">
                        <Label className="text-[12px] font-semibold">{t('github.publishPath')}</Label>
                        <Input
                          value={publishPath}
                          onChange={(e) => setPublishPath(e.target.value)}
                          placeholder="dist"
                        />
                      </div>
                    )}
                    {renderServiceType === 'web_service' && (
                      <div className="flex flex-col gap-1.5">
                        <Label className="text-[12px] font-semibold">{t('github.startCommand')}</Label>
                        <Input
                          value={startCommand}
                          onChange={(e) => setStartCommand(e.target.value)}
                          placeholder="npm start"
                        />
                      </div>
                    )}
                  </>
                )}
              </div>
            </div>
          </div>

          <PageFooter message={formError} type="error" />

          <DialogFooter>
            <Button variant="outline" onClick={() => setShowModal(false)} disabled={saving}>
              {t('github.cancel')}
            </Button>
            <Button onClick={handleSubmit} disabled={saving}>
              {saving ? (
                <Icon name="progress_activity" size={14} className="mr-1.5 animate-spin" />
              ) : editingTemplate ? (
                t('github.updateTemplate')
              ) : (
                t('github.createTemplate')
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}

function DeployTab() {
  const { t } = useTranslation()
  const [apiKey, setApiKey] = useState('')
  const [renderProjectId, setRenderProjectId] = useState('')
  const [renderEnvironmentId, setRenderEnvironmentId] = useState('')
  const [baseDomain, setBaseDomain] = useState('')
  const [saving, setSaving] = useState(false)
  const [status, setStatus] = useState<{
    connected: boolean
    provider: string
    render_project_id?: string
    render_environment_id?: string
    base_domain?: string
  } | null>(null)
  const [message, setMessage] = useState<string | null>(null)
  const [messageType, setMessageType] = useState<'success' | 'error'>('success')

  const [recentDeploys, setRecentDeploys] = useState<{ appName: string; status: string; time: string }[]>([])

  useEffect(() => {
    fetchStatus()
    fetchRecentDeploys()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const fetchStatus = async () => {
    try {
      const res = await authFetch('/dashboard/api/deploy-provider/status', { credentials: 'include' })
      if (res.ok) {
        const data = await res.json()
        setStatus(data)
        if (data.render_project_id) setRenderProjectId(data.render_project_id)
        if (data.render_environment_id) setRenderEnvironmentId(data.render_environment_id)
        if (data.base_domain) setBaseDomain(data.base_domain)
      }
    } catch {
      // non-critical
    }
  }

  const fetchRecentDeploys = async () => {
    try {
      const res = await authFetch('/dashboard/api/deploy-provider/recent-deploys', { credentials: 'include' })
      if (res.ok) {
        const data = await res.json()
        setRecentDeploys(data.deploys || [])
      }
    } catch {
      toast.error(t('integrations.recentDeploysError'))
    }
  }

  const handleSave = async () => {
    setSaving(true)
    setMessage(null)
    try {
      const res = await authFetch('/dashboard/api/deploy-provider/config', {
        method: 'PUT',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          api_key: apiKey,
          render_project_id: renderProjectId,
          render_environment_id: renderEnvironmentId,
          base_domain: baseDomain,
        }),
      })
      const data = await res.json()
      if (!res.ok) {
        setMessage(data.error || t('common.errorSaving'))
        setMessageType('error')
        return
      }
      setMessage(status?.connected ? t('deploy.update') : t('github.configSaved'))
      setMessageType('success')
      setApiKey('')
      await fetchStatus()
    } catch {
      setMessage(t('common.connectionError'))
      setMessageType('error')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="flex flex-wrap items-start gap-6">
      <div className="flex min-w-0 flex-1 flex-col gap-6">
      <div className="flex flex-col gap-3">
        <div className="text-[12px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-tertiary)' }}>
          {t('integrations.deployProviderSectionTitle')}
        </div>
        <ProviderTabs
          value="render"
          items={[
            { key: 'render', name: 'Render', icon: 'rocket_launch' },
            { key: 'cloudflare', name: 'Cloudflare Pages', icon: 'cloud', disabled: true, badge: t('apps.soon') },
            { key: 'digitalocean', name: 'DigitalOcean', icon: 'water_drop', disabled: true, badge: t('apps.soon') },
            { key: 'aws', name: 'AWS', icon: 'cloud_queue', disabled: true, badge: t('apps.soon') },
            { key: 'azure', name: 'Azure', icon: 'web_stories', disabled: true, badge: t('apps.soon') },
            { key: 'gcp', name: 'Google Cloud', icon: 'cloud_circle', disabled: true, badge: t('apps.soon') },
          ]}
        />
      </div>

      <div
        className="flex flex-col gap-6 rounded-[14px] border p-6"
        style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
      >
        <div className="mb-0 flex items-center gap-4">
          <div
            className="flex size-10 shrink-0 items-center justify-center rounded-[10px] border"
            style={{
              background: status?.connected ? 'var(--success-tint)' : 'var(--bg-sunken)',
              borderColor: status?.connected ? 'var(--success)' : 'var(--border)',
            }}
          >
            <Icon
              name="rocket_launch"
              size={18}
              style={{ color: status?.connected ? 'var(--success)' : 'var(--text-tertiary)' }}
            />
          </div>
          <div>
            <h3 className="text-sm font-bold" style={{ color: 'var(--text-primary)' }}>
              {t('deploy.title')}
            </h3>
            <p className="text-xs" style={{ color: 'var(--text-tertiary)' }}>
              {status?.connected ? t('deploy.connected') : t('deploy.notConnected')}
            </p>
          </div>
          {status?.connected && (
            <div className="ml-auto">
              <StatusPill label={t('deploy.active')} tone="success" />
            </div>
          )}
        </div>

        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label className="text-[12px] font-semibold">{t('deploy.apiKey')}</Label>
            <Input
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder="rnd_..."
              onKeyDown={(e) => {
                if (e.key === 'Enter') handleSave()
              }}
            />
            <p className="mt-1 text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
              {t('deploy.apiKeyHint')}
            </p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label className="text-[12px] font-semibold">{t('deploy.projectId')}</Label>
            <Input
              value={renderProjectId}
              onChange={(e) => setRenderProjectId(e.target.value)}
              placeholder="prj-..."
            />
            <p className="mt-1 text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
              {t('deploy.projectIdHint')}
            </p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label className="text-[12px] font-semibold">{t('deploy.environmentId')}</Label>
            <Input
              value={renderEnvironmentId}
              onChange={(e) => setRenderEnvironmentId(e.target.value)}
              placeholder="evm-..."
            />
            <p className="mt-1 text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
              {t('deploy.environmentIdHint')}
            </p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label className="text-[12px] font-semibold">{t('deploy.baseDomain')}</Label>
            <Input
              value={baseDomain}
              onChange={(e) => setBaseDomain(e.target.value)}
              placeholder={t('github.domainPlaceholder')}
            />
            <p className="mt-1 text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
              {t('deploy.baseDomainHint')}
            </p>
            <p className="mt-1 text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
              {t('deploy.dnsHint')}
            </p>
          </div>

          <PageFooter message={message} type={messageType} />

          <Button
            onClick={handleSave}
            disabled={saving || (!status?.connected && !apiKey.trim())}
            className="gap-2 self-start"
          >
            {saving ? (
              <>
                <Icon name="progress_activity" size={14} className="animate-spin" /> {t('brand.saving')}
              </>
            ) : (
              <>
                <Icon name="check" size={14} />{' '}
                {status?.connected ? t('deploy.save') : t('deploy.connect')}
              </>
            )}
          </Button>
        </div>
      </div>

      <div
        className="flex flex-col gap-1 rounded-[14px] border p-2"
        style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
      >
        <div className="px-3 py-2 text-[12px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-tertiary)' }}>
          {t('integrations.recentDeploysTitle')}
        </div>
        {recentDeploys.length === 0 ? (
          <p className="px-3 py-2 text-[13px]" style={{ color: 'var(--text-tertiary)' }}>
            {t('integrations.recentDeploysEmpty')}
          </p>
        ) : (
          recentDeploys.map((d, i) => (
            <div key={i} className="flex items-center gap-3 rounded-[10px] px-3 py-2.5">
              <Icon name="rocket_launch" size={16} style={{ color: 'var(--text-tertiary)' }} />
              <span className="flex-1 truncate text-[13px] font-medium" style={{ color: 'var(--text-primary)' }}>
                {d.appName}
              </span>
              <StatusPill label={d.status} tone={d.status === 'Live' ? 'success' : 'danger'} />
              <span className="w-16 shrink-0 text-right text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
                {d.time}
              </span>
            </div>
          ))
        )}
      </div>
      </div>
      <AboutPanel
        title={t('integrations.aboutDeployProvidersTitle')}
        lines={[t('integrations.aboutDeployProvidersLine1')]}
      />
    </div>
  )
}

// AIProviderTab — ai-build-chat T11. Superadmin-only config for the single
// global OpenAI provider row (spec.md P1, AIBC-01/02/04/06). Gemini/Claude
// are shown disabled with an "em breve" badge (t('apps.soon')) and never
// submit — the PUT endpoint itself also rejects them with 501 (AIBC-06),
// this is defense-in-depth on the frontend, matching the GitHub/Deploy tabs'
// existing not-yet-implemented-provider convention (ProviderTabs).
//
// The API key input never pre-fills with a real value — GET never returns
// the key (AIBC-04) — and is cleared after every successful save so the
// plaintext never lingers in the form (same convention as GitHubConfigTab's
// clientSecret/privateKey). `enabled` is NOT a merge-on-absent-key field on
// the backend (UpsertAIProvider always overwrites it with whatever the PUT
// body sends), so every save always sends the current `enabled` state
// explicitly — never omitted — or a model-only update would silently
// disable the provider (AGENTS.md §4's partial-update rule, applied in the
// direction of "never send a false default by omission").
// OpenAI and Anthropic offer only the models of the catalog shipped with Orbit
// (ai-model-catalog AMC-03): the catalog prices their calls, and the server refuses any
// other model. A deprecated model is listed only while the row still uses it; a saved model
// outside the catalog is shown in a notice and has to be replaced.
//
// openai_compatible (ai-frontend-builder AFB-01) is any server speaking the OpenAI chat API
// at a custom base URL (Ollama, vLLM, a gateway...). Its model is free text (no preset
// catalog) and base_url is required; the stored URL is shown back (it is not a secret).
// anthropic (ai-builder-costs ABC-15) is the Anthropic API: no base URL.
function parseAIProviderKind(value: string | null): AIProviderKind {
  return value === 'openai_compatible' || value === 'anthropic' ? value : 'openai'
}

function AIProviderTab() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [searchParams] = useSearchParams()
  const [provider, setProvider] = useState<AIProviderKind>(() => parseAIProviderKind(searchParams.get('provider')))
  const [model, setModel] = useState('')
  const [savedModel, setSavedModel] = useState('')
  const catalogQuery = useBuilderCatalog()
  const [baseUrl, setBaseUrl] = useState('')
  const [savedBaseUrl, setSavedBaseUrl] = useState('')
  const [baseUrlError, setBaseUrlError] = useState<string | null>(null)
  const [apiKey, setApiKey] = useState('')
  const [enabled, setEnabled] = useState(false)
  const [hasKey, setHasKey] = useState(false)
  const [showKey, setShowKey] = useState(false)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<string | null>(null)
  const [messageType, setMessageType] = useState<'success' | 'error'>('success')

  useEffect(() => {
    // Each provider is its own row: reset the form and load the selected one. `cancelled`
    // drops a late answer of the previously selected provider.
    let cancelled = false
    setLoading(true)
    setModel('')
    setSavedModel('')
    setBaseUrl('')
    setSavedBaseUrl('')
    setBaseUrlError(null)
    setApiKey('')
    setShowKey(false)
    setEnabled(false)
    setHasKey(false)
    setMessage(null)
    ;(async () => {
      try {
        const res = await authFetch(`/dashboard/api/ai-providers/${provider}`, { credentials: 'include' })
        if (!res.ok || cancelled) return
        const data = (await res.json()) as AIProviderStatus
        if (cancelled) return
        setModel(data.model || '')
        setSavedModel(data.model || '')
        setBaseUrl(data.base_url || '')
        setSavedBaseUrl(data.base_url || '')
        setEnabled(!!data.enabled)
        setHasKey(!!data.has_key)
      } catch {
        // non-critical, form just renders empty
      } finally {
        if (!cancelled) setLoading(false)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [provider])

  const isCompatible = provider === 'openai_compatible'
  const isAnthropic = provider === 'anthropic'
  // The server drops the stored key when the base URL changes without a new key (the key
  // belongs to the old host), so say so before the save.
  const keyWillBeDropped = isCompatible && hasKey && apiKey === '' && aiProviderBaseUrlChanged(baseUrl, savedBaseUrl)
  // openai_compatible has no catalog and takes the model as free text.
  const freeTextModel = !isCatalogProvider(provider)
  const catalogModels = catalogModelsOf(catalogQuery.data, provider)
  const modelOptions = catalogModels.filter((m) => !m.deprecated || m.id === savedModel)
  const modelInOptions = modelOptions.some((m) => m.id === model)
  const savedOutsideCatalog =
    !freeTextModel && savedModel !== '' && catalogQuery.data !== undefined && !catalogModels.some((m) => m.id === savedModel)

  const handleSave = async () => {
    setMessage(null)
    setBaseUrlError(null)
    if (!freeTextModel && !modelInOptions) {
      setMessage(t('aiProvider.chooseModelError'))
      setMessageType('error')
      return
    }
    if (isCompatible) {
      const reason = validateAIProviderBaseUrl(baseUrl)
      if (reason) {
        setBaseUrlError(t(`settings.aiBuilder.providerForm.baseUrlError.${reason}`))
        return
      }
    }
    setSaving(true)
    try {
      // api_key is only sent when the user typed one (omitted = keep the stored key, which is
      // write-only). enabled is always sent: it is not merge-on-absent. base_url is sent for
      // openai_compatible only (a non-empty one is a 400 for openai).
      const payload: AIProviderUpsertInput = { model, enabled }
      if (apiKey) payload.api_key = apiKey
      if (isCompatible) payload.base_url = baseUrl.trim()
      const res = await authFetch(`/dashboard/api/ai-providers/${provider}`, {
        method: 'PUT',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      })
      const data = await res.json()
      if (!res.ok) {
        const errorMessage = data.error || t('common.errorSaving')
        setMessage(errorMessage)
        setMessageType('error')
        toast.error(errorMessage)
        return
      }
      setMessage(t('aiProvider.configSaved'))
      setMessageType('success')
      setApiKey('')
      setHasKey(!!(data as AIProviderStatus).has_key)
      setSavedModel((data as AIProviderStatus).model || model)
      if (isCompatible) {
        const saved = (data as AIProviderStatus).base_url || baseUrl.trim()
        setBaseUrl(saved)
        setSavedBaseUrl(saved)
      }
      // The AI Builder tab reads the same row through this key.
      queryClient.invalidateQueries({ queryKey: ['ai-provider-status', provider] })
    } catch {
      setMessage(t('common.connectionError'))
      setMessageType('error')
    } finally {
      setSaving(false)
    }
  }

  if (loading || (!freeTextModel && catalogQuery.isLoading)) return <LoadingState rows={3} />

  return (
    <div className="flex flex-wrap items-start gap-6">
      <div className="flex min-w-0 flex-1 flex-col gap-6">
        <div className="flex flex-col gap-3">
          <div className="text-[12px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-tertiary)' }}>
            {t('aiProvider.sectionTitle')}
          </div>
          <ProviderTabs
            value={provider}
            onChange={(key) => setProvider(parseAIProviderKind(key))}
            items={[
              { key: 'openai', name: 'OpenAI', icon: 'bolt' },
              { key: 'openai_compatible', name: t('settings.aiBuilder.providerForm.openaiCompatible'), icon: 'hub' },
              { key: 'anthropic', name: 'Anthropic', icon: 'diamond' },
              { key: 'gemini', name: 'Gemini', icon: 'auto_awesome', disabled: true, badge: t('apps.soon') },
            ]}
          />
        </div>

        <div
          className="flex flex-col gap-6 rounded-[14px] border p-6"
          style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
        >
          <div className="flex items-center justify-between">
            <div>
              <div className="text-[15px] font-bold" style={{ color: 'var(--text-primary)' }}>
                {isCompatible ? t('settings.aiBuilder.providerForm.openaiCompatible') : isAnthropic ? 'Anthropic' : 'OpenAI'}
              </div>
              <p className="mt-0.5 text-[12px]" style={{ color: 'var(--text-secondary)' }}>
                {isCompatible
                  ? t('settings.aiBuilder.providerForm.configDesc')
                  : isAnthropic
                    ? t('settings.aiBuilder.providerForm.anthropicDesc')
                    : t('aiProvider.configDesc')}
              </p>
            </div>
            <div className="flex items-center gap-2">
              <Switch
                checked={enabled}
                onCheckedChange={setEnabled}
                aria-label={t('aiProvider.enabled')}
              />
              <span
                className="text-[12px] font-medium"
                style={{ color: enabled ? 'var(--success)' : 'var(--text-tertiary)' }}
              >
                {enabled ? t('aiProvider.enabled') : t('aiProvider.disabled')}
              </span>
            </div>
          </div>

          <div className="flex flex-col gap-4">
            {isCompatible && (
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="ai-base-url" className="text-[12px] font-semibold">
                  {t('settings.aiBuilder.providerForm.baseUrl')}
                </Label>
                <Input
                  id="ai-base-url"
                  type="url"
                  inputMode="url"
                  autoComplete="off"
                  spellCheck={false}
                  value={baseUrl}
                  onChange={(e) => {
                    setBaseUrl(e.target.value)
                    setBaseUrlError(null)
                  }}
                  placeholder="https://llm.example.com/v1"
                  aria-invalid={baseUrlError ? true : undefined}
                  aria-describedby={baseUrlError ? 'ai-base-url-error' : 'ai-base-url-hint'}
                />
                {baseUrlError ? (
                  <p id="ai-base-url-error" role="alert" className="text-[12px]" style={{ color: 'var(--danger)' }}>
                    {baseUrlError}
                  </p>
                ) : (
                  <p id="ai-base-url-hint" className="text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
                    {t('settings.aiBuilder.providerForm.baseUrlHint')}
                  </p>
                )}
              </div>
            )}
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ai-model" className="text-[12px] font-semibold">
                {t('aiProvider.model')}
              </Label>
              {freeTextModel ? (
                <Input
                  id="ai-model"
                  autoComplete="off"
                  spellCheck={false}
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  placeholder={t('settings.aiBuilder.providerForm.modelPlaceholder')}
                />
              ) : catalogQuery.isError ? (
                <p role="alert" className="text-[12px]" style={{ color: 'var(--danger)' }}>
                  {t('aiProvider.catalogLoadError')}
                </p>
              ) : (
                <Select value={modelInOptions ? model : undefined} onValueChange={setModel}>
                  <SelectTrigger id="ai-model">
                    <SelectValue placeholder={t('aiProvider.chooseModel')} />
                  </SelectTrigger>
                  <SelectContent>
                    {modelOptions.map((m) => (
                      <SelectItem key={m.id} value={m.id}>
                        {m.deprecated ? t('aiProvider.deprecatedModel', { model: m.id }) : m.id}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
              {savedOutsideCatalog && (
                <p role="alert" className="text-[12px]" style={{ color: 'var(--warning-text)' }}>
                  {t('aiProvider.savedModelNotInCatalog', { model: savedModel })}
                </p>
              )}
              {!freeTextModel && !savedOutsideCatalog && (
                <p className="text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
                  {t('aiProvider.catalogHint')}
                </p>
              )}
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ai-api-key" className="text-[12px] font-semibold">
                {t('aiProvider.apiKey')}
              </Label>
              <div className="relative">
                <Input
                  id="ai-api-key"
                  type={showKey ? 'text' : 'password'}
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                  placeholder={hasKey ? t('aiProvider.apiKeyKeepCurrent') : t('aiProvider.apiKeyPlaceholder')}
                  className="pr-10"
                />
                <button
                  type="button"
                  onClick={() => setShowKey(!showKey)}
                  aria-label={showKey ? t('login.hidePassword') : t('login.showPassword')}
                  className="absolute right-2.5 top-1/2 -translate-y-1/2 flex items-center justify-center"
                  style={{ color: 'var(--text-tertiary)' }}
                >
                  <Icon name={showKey ? 'visibility_off' : 'visibility'} size={16} />
                </button>
              </div>
              <p className="mt-1 text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
                {hasKey ? t('aiProvider.apiKeyHintConfigured') : t('aiProvider.apiKeyHint')}
              </p>
              {keyWillBeDropped && (
                <p role="status" className="text-[12px]" style={{ color: 'var(--warning-text)' }}>
                  {t('settings.aiBuilder.providerForm.baseUrlChangeDropsKey')}
                </p>
              )}
            </div>
          </div>

          <PageFooter message={message} type={messageType} />

          <Button onClick={handleSave} disabled={saving} className="gap-2 self-start">
            {saving ? (
              <>
                <Icon name="progress_activity" size={14} className="animate-spin" /> {t('brand.saving')}
              </>
            ) : (
              <>
                <Icon name="check" size={14} /> {t('brand.save')}
              </>
            )}
          </Button>
        </div>
      </div>
      <AboutPanel
        title={t('aiProvider.aboutTitle')}
        lines={[t('aiProvider.aboutLine1'), t('aiProvider.aboutLine2')]}
      />
    </div>
  )
}
