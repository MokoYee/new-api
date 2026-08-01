/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Braces, RefreshCw, Trash2 } from 'lucide-react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'

import { SettingsCard } from '../components/settings-card'
import {
  SettingsPageFormActions,
  SettingsPageTitleStatusPortal,
} from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

type Defaults = {
  enabled: boolean
  rules: string
}

type ModuleConfig = {
  title: string
  enabledKey: string
  rulesKey: string
  statsPath: string
  template: unknown[]
  statFields: Array<{ key: string; label: string }>
  clearPath?: string
}

const RESPONSE_TEMPLATE = [
  {
    name: 'probe-cache-example',
    enabled: false,
    priority: 100,
    version: 1,
    user_ids: [1],
    model_regex: ['^gpt-.*$'],
    path_regex: ['^/v1/chat/completions$'],
    max_input_tokens: 256,
    max_request_bytes: 6144,
    max_response_bytes: 262144,
    ttl_seconds: 900,
    scope: 'user',
  },
]

const UPSTREAM_TEMPLATE = [
  {
    name: 'kimi-k3-cache-control-example',
    enabled: false,
    priority: 100,
    channel_ids: [1],
    model_regex: ['^kimi-k3$'],
    stream: false,
    min_input_tokens: 8192,
    min_request_bytes: 32768,
    mode: 'per_request',
    sample_percent: 10,
    usage_offset_tokens: 14,
  },
]

function formatRules(value: string): string {
  try {
    const parsed = JSON.parse(value || '[]')
    return JSON.stringify(parsed, null, 2)
  } catch {
    return value || '[]'
  }
}

function CacheControlEditor({
  defaultValues,
  config,
}: {
  defaultValues: Defaults
  config: ModuleConfig
}) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption({ showSuccessToast: false })
  const defaultEnabled = defaultValues.enabled
  const defaultRules = defaultValues.rules
  const [enabled, setEnabled] = useState(defaultEnabled)
  const [rules, setRules] = useState(() => formatRules(defaultRules))
  const [baseline, setBaseline] = useState({
    enabled: defaultEnabled,
    rules: defaultRules,
  })
  const [stats, setStats] = useState<Record<string, unknown>>({})
  const [statsLoading, setStatsLoading] = useState(false)
  const [clearing, setClearing] = useState(false)

  useEffect(() => {
    setEnabled(defaultEnabled)
    setRules(formatRules(defaultRules))
    setBaseline({ enabled: defaultEnabled, rules: defaultRules })
  }, [defaultEnabled, defaultRules])

  const normalizedRules = useMemo(() => {
    try {
      const parsed = JSON.parse(rules || '[]')
      if (!Array.isArray(parsed)) return null
      return JSON.stringify(parsed)
    } catch {
      return null
    }
  }, [rules])

  const dirty =
    enabled !== baseline.enabled ||
    (normalizedRules !== null &&
      normalizedRules !== formatRulesCompact(baseline.rules))

  const fetchStats = useCallback(async () => {
    setStatsLoading(true)
    try {
      const res = await api.get(config.statsPath)
      if (res.data.success) setStats(res.data.data ?? {})
    } catch {
      setStats({})
    } finally {
      setStatsLoading(false)
    }
  }, [config.statsPath])

  useEffect(() => {
    fetchStats()
  }, [fetchStats])

  const save = async () => {
    if (normalizedRules === null) {
      toast.error(t('Rules must be a JSON array'))
      return
    }
    try {
      const persist = async (key: string, value: string | boolean) => {
        const result = await updateOption.mutateAsync({ key, value })
        if (!result.success) {
          throw new Error(result.message || t('Save failed'))
        }
      }
      if (baseline.enabled && !enabled) {
        await persist(config.enabledKey, false)
      }
      if (normalizedRules !== formatRulesCompact(baseline.rules)) {
        await persist(config.rulesKey, normalizedRules)
      }
      if (!baseline.enabled && enabled) {
        await persist(config.enabledKey, true)
      }
      const next = { enabled, rules: normalizedRules }
      setBaseline(next)
      setRules(formatRules(normalizedRules))
      toast.success(t('Saved'))
      fetchStats()
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t('Save failed'))
    }
  }

  const clear = async () => {
    if (
      !config.clearPath ||
      !window.confirm(t('Clear all response cache entries?'))
    ) {
      return
    }
    setClearing(true)
    try {
      const res = await api.delete(config.clearPath)
      if (!res.data.success) {
        throw new Error(res.data.message || t('Cleanup failed'))
      }
      toast.success(t('Cache cleared'))
      fetchStats()
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t('Cleanup failed'))
    } finally {
      setClearing(false)
    }
  }

  return (
    <SettingsSection title={config.title}>
      <SettingsPageTitleStatusPortal>
        <span className='text-muted-foreground text-xs'>
          {enabled ? t('Enabled') : t('Disabled')}
        </span>
      </SettingsPageTitleStatusPortal>
      <SettingsPageFormActions
        onSave={save}
        onReset={() => {
          setEnabled(baseline.enabled)
          setRules(formatRules(baseline.rules))
        }}
        isSaving={updateOption.isPending}
        isSaveDisabled={!dirty || normalizedRules === null}
        isResetDisabled={!dirty}
      />

      <SettingsCard title={t('Configuration')}>
        <div className='flex items-center justify-between gap-4 border-b pb-4'>
          <Label htmlFor={`${config.enabledKey}-switch`}>{t('Enabled')}</Label>
          <Switch
            id={`${config.enabledKey}-switch`}
            checked={enabled}
            onCheckedChange={setEnabled}
          />
        </div>
        <div className='mt-4 space-y-2'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <Label htmlFor={`${config.rulesKey}-rules`}>{t('Rules')}</Label>
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => setRules(JSON.stringify(config.template, null, 2))}
            >
              <Braces data-icon='inline-start' />
              {t('Load disabled example')}
            </Button>
          </div>
          <Textarea
            id={`${config.rulesKey}-rules`}
            value={rules}
            onChange={(event) => setRules(event.target.value)}
            aria-invalid={normalizedRules === null}
            className='min-h-80 resize-y font-mono text-xs'
            spellCheck={false}
          />
        </div>
      </SettingsCard>

      <SettingsCard title={t('Runtime statistics')}>
        <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
          {config.statFields.map((field) => (
            <div key={field.key} className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground text-xs'>
                {t(field.label)}
              </div>
              <div className='mt-1 text-lg font-semibold'>
                {String(stats[field.key] ?? 0)}
              </div>
            </div>
          ))}
        </div>
        <div className='mt-4 flex flex-wrap gap-2'>
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={fetchStats}
            disabled={statsLoading}
          >
            <RefreshCw data-icon='inline-start' />
            {t('Refresh')}
          </Button>
          {config.clearPath && (
            <Button
              type='button'
              size='sm'
              variant='destructive'
              onClick={clear}
              disabled={clearing}
            >
              <Trash2 data-icon='inline-start' />
              {t('Clear cache')}
            </Button>
          )}
        </div>
      </SettingsCard>
    </SettingsSection>
  )
}

function formatRulesCompact(value: string): string {
  try {
    return JSON.stringify(JSON.parse(value || '[]'))
  } catch {
    return value
  }
}

export function ResponseCacheSection({
  defaultValues,
}: {
  defaultValues: Defaults
}) {
  return (
    <CacheControlEditor
      defaultValues={defaultValues}
      config={{
        title: 'Response Cache',
        enabledKey: 'response_cache_setting.enabled',
        rulesKey: 'response_cache_setting.rules',
        statsPath: '/api/option/response_cache_stats',
        clearPath: '/api/option/response_cache',
        template: RESPONSE_TEMPLATE,
        statFields: [
          { key: 'hits', label: 'Hits' },
          { key: 'misses', label: 'Misses' },
          { key: 'writes', label: 'Writes' },
          { key: 'errors', label: 'Errors' },
          { key: 'redis_enabled', label: 'Redis ready' },
        ],
      }}
    />
  )
}

export function UpstreamCacheControlSection({
  defaultValues,
}: {
  defaultValues: Defaults
}) {
  return (
    <CacheControlEditor
      defaultValues={defaultValues}
      config={{
        title: 'Upstream Cache Control',
        enabledKey: 'upstream_cache_control_setting.enabled',
        rulesKey: 'upstream_cache_control_setting.rules',
        statsPath: '/api/option/upstream_cache_control_stats',
        template: UPSTREAM_TEMPLATE,
        statFields: [
          { key: 'applied', label: 'Applied requests' },
          { key: 'injected_tokens', label: 'Injected tokens' },
          { key: 'cache_read_tokens', label: 'Upstream cache read tokens' },
          {
            key: 'cache_creation_tokens',
            label: 'Upstream cache creation tokens',
          },
          { key: 'errors', label: 'Errors' },
          { key: 'secret_ready', label: 'Secret ready' },
        ],
      }}
    />
  )
}
