/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Bell, Shield, ShieldCheck } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Card, CardContent } from '@/components/ui/card'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { cn } from '@/lib/utils'

import { probeHttpStatus, saveLiveSettings, settingsQueryKey } from '../api'
import {
  applyLivePreset,
  defaultLiveSettings,
  equalLiveSettings,
  livePresets,
  matchingLivePreset,
  settingLimits,
  validNumericSetting,
  type LivePreset,
  type NumericSetting,
} from '../live-probe'
import type { LiveModelProbeSettings, ProbeChannel } from '../types'
import { ChannelPolicies } from './ChannelPolicies'
import { MonitorLimitsForm } from './MonitorLimitsForm'
import { PanelNotice, ProbeBadge } from './ProbePresentation'
import { ProbePreview } from './ProbePreview'

const presetCopy = {
  observe: {
    title: 'modelProbe.settings.observe',
    note: 'modelProbe.settings.observeNote',
    tag: 'modelProbe.settings.observeTag',
    icon: Bell,
  },
  standard: {
    title: 'modelProbe.settings.standard',
    note: 'modelProbe.settings.standardNote',
    tag: 'modelProbe.settings.standardTag',
    icon: ShieldCheck,
  },
  strict: {
    title: 'modelProbe.settings.strict',
    note: 'modelProbe.settings.strictNote',
    tag: undefined,
    icon: Shield,
  },
} as const

function PresetChooser(props: {
  settings: LiveModelProbeSettings
  disabled: boolean
  onToggle: (value: boolean) => void
  onSelect: (mode: LivePreset) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const current = matchingLivePreset(props.settings)
  return (
    <Card className='min-w-0 gap-0 py-0'>
      <div className='bg-muted/25 flex flex-wrap items-center justify-between gap-3 border-b px-4 py-3.5'>
        <div className='space-y-1'>
          <Label htmlFor={id} className='font-semibold'>
            {t('modelProbe.settings.master')}
          </Label>
          <p id={`${id}-note`} className='text-muted-foreground text-sm'>
            {t('modelProbe.settings.masterNote')}
          </p>
        </div>
        <div className='flex items-center gap-3'>
          <ProbeBadge tone={props.settings.enabled ? 'positive' : 'neutral'}>
            {t(props.settings.enabled ? 'modelProbe.on' : 'modelProbe.off')}
          </ProbeBadge>
          <Switch
            id={id}
            aria-describedby={`${id}-note`}
            checked={props.settings.enabled}
            disabled={props.disabled}
            onCheckedChange={props.onToggle}
          />
        </div>
      </div>
      <CardContent className='space-y-3 py-4'>
        <div className='space-y-1'>
          <div className='flex flex-wrap items-center gap-2'>
            <h3 className='text-sm font-semibold'>
              {t('modelProbe.settings.presets')}
            </h3>
            {props.settings.enabled && !current && (
              <ProbeBadge>{t('modelProbe.settings.customPreset')}</ProbeBadge>
            )}
          </div>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {t('modelProbe.settings.presetNote')}
          </p>
        </div>
        <div className='grid gap-2.5 @min-[48rem]/probe:grid-cols-3'>
          {(Object.keys(presetCopy) as LivePreset[]).map((mode) => {
            const { title, note, tag, icon: Icon } = presetCopy[mode]
            const active = current === mode
            const preset = livePresets[mode]
            return (
              <button
                key={mode}
                type='button'
                aria-pressed={active}
                disabled={props.disabled}
                onClick={() => props.onSelect(mode)}
                className={cn(
                  'focus-visible:ring-ring/50 grid min-w-0 content-start gap-2 rounded-lg border px-3 py-3 text-start transition-colors outline-none not-disabled:cursor-pointer focus-visible:ring-3 disabled:opacity-50',
                  active
                    ? 'border-primary/50 bg-primary/5'
                    : 'bg-background hover:bg-muted/50'
                )}
              >
                <span className='flex flex-wrap items-center gap-1.5'>
                  <Icon
                    aria-hidden
                    className='text-muted-foreground size-4 shrink-0'
                  />
                  <span className='text-sm font-semibold'>{t(title)}</span>
                  {tag && <ProbeBadge>{t(tag)}</ProbeBadge>}
                  {active && (
                    <ProbeBadge tone='strong'>
                      {t('modelProbe.settings.currentPreset')}
                    </ProbeBadge>
                  )}
                </span>
                <span className='text-xs font-medium tabular-nums'>
                  {t('modelProbe.settings.presetThreshold', {
                    percent: preset.threshold_percent,
                    tokens: preset.min_delta_tokens,
                  })}
                </span>
                <span className='text-muted-foreground text-xs leading-relaxed'>
                  {t(note)}
                </span>
              </button>
            )
          })}
        </div>
      </CardContent>
    </Card>
  )
}

type MonitorSettingsProps = {
  persisted?: LiveModelProbeSettings | null
  checking: boolean
  loading: boolean
  hasError: boolean
  onRetrySettings: () => void
  channels: ProbeChannel[]
  channelsLoading: boolean
  channelsError: boolean
  onRetryChannels: () => void
}

export function MonitorSettings(props: MonitorSettingsProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const formId = useId()
  const [draft, setDraft] = useState<{
    base: LiveModelProbeSettings
    settings: LiveModelProbeSettings
  } | null>(null)
  const saved = props.persisted ?? defaultLiveSettings
  const current = draft?.settings ?? saved
  const dirty = !equalLiveSettings(current, saved)
  const conflict = draft && dirty && !equalLiveSettings(draft.base, saved)
  const previewOnly = !props.persisted || props.hasError
  const valid = (Object.keys(settingLimits) as NumericSetting[]).every(
    (field) => validNumericSetting(field, current[field])
  )
  const save = useMutation({
    mutationFn: saveLiveSettings,
    retry: false,
    onSuccess: async (stored) => {
      await queryClient.cancelQueries({ queryKey: settingsQueryKey })
      queryClient.setQueryData(settingsQueryKey, stored)
      setDraft(null)
      toast.success(t('modelProbe.settings.saved'))
    },
  })
  const disabled = props.loading || save.isPending
  const canSave =
    !previewOnly && !conflict && !props.checking && !disabled && dirty && valid
  const edit = (
    update: (settings: LiveModelProbeSettings) => LiveModelProbeSettings
  ) => {
    if (save.isError) save.reset()
    setDraft((old) => {
      const settings = update(old?.settings ?? saved)
      return equalLiveSettings(settings, saved)
        ? null
        : { base: old?.base ?? saved, settings }
    })
  }

  return (
    <section className='space-y-4' aria-labelledby='model-probe-settings'>
      <div className='space-y-1'>
        <h2 id='model-probe-settings' className='text-lg font-semibold'>
          {t('modelProbe.settings.title')}
        </h2>
        <p className='text-muted-foreground text-sm'>
          {t('modelProbe.settings.intro')}
        </p>
      </div>
      {props.hasError && (
        <PanelNotice onRetry={props.onRetrySettings}>
          {t('modelProbe.settings.loadError')}
        </PanelNotice>
      )}
      {!props.hasError && props.persisted === null && (
        <PanelNotice>{t('modelProbe.settings.offline')}</PanelNotice>
      )}
      {conflict && (
        <PanelNotice>{t('modelProbe.settings.conflict')}</PanelNotice>
      )}
      <PresetChooser
        settings={current}
        disabled={disabled}
        onToggle={(enabled) => edit((settings) => ({ ...settings, enabled }))}
        onSelect={(mode) => edit((settings) => applyLivePreset(settings, mode))}
      />
      <div className='grid min-w-0 items-stretch gap-4 @min-[51rem]/probe:grid-cols-2'>
        <MonitorLimitsForm
          id={formId}
          settings={current}
          disabled={disabled}
          previewOnly={previewOnly && !props.loading}
          dirty={dirty}
          saving={save.isPending}
          saveError={
            save.isError
              ? t(
                  probeHttpStatus(save.error) === 403
                    ? 'modelProbe.settings.forbidden'
                    : 'modelProbe.settings.saveError'
                )
              : undefined
          }
          canSave={canSave}
          onChange={(patch) => edit((settings) => ({ ...settings, ...patch }))}
          onDiscard={() => {
            setDraft(null)
            save.reset()
          }}
          onSubmit={(event) => {
            event.preventDefault()
            if (canSave) save.mutate(current)
          }}
        />
        <ProbePreview settings={current} channels={props.channels} />
      </div>
      <ChannelPolicies
        channels={props.channels}
        settings={current}
        saved={saved}
        isLoading={props.channelsLoading}
        hasError={props.channelsError}
        disabled={disabled}
        canSave={canSave}
        formId={formId}
        onRetry={props.onRetryChannels}
        onEdit={edit}
      />
    </section>
  )
}
