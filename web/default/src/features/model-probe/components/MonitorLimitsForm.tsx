/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { Settings2 } from 'lucide-react'
import { useId, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
} from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'

import {
  settingLimits,
  validNumericSetting,
  type NumericSetting,
} from '../live-probe'
import type { LiveModelProbeSettings } from '../types'
import { PanelNotice, ProbeBadge } from './ProbePresentation'

const fieldLabels: Record<NumericSetting, string> = {
  threshold_percent: 'modelProbe.settings.threshold',
  min_delta_tokens: 'modelProbe.settings.minimum',
  notify_cooldown_minutes: 'modelProbe.settings.cooldown',
}

function NumericField(props: {
  field: NumericSetting
  value: number
  disabled: boolean
  onChange: (value: number) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const { field, value } = props
  const range = settingLimits[field]
  const valid = validNumericSetting(field, value)
  const description = field === 'notify_cooldown_minutes'
  return (
    <div className='min-w-0 space-y-1.5'>
      <Label htmlFor={id}>{t(fieldLabels[field])}</Label>
      <Input
        id={id}
        type='number'
        inputMode='numeric'
        min={range.min}
        max={range.max}
        step={1}
        required
        className='tabular-nums'
        disabled={props.disabled}
        value={Number.isFinite(value) ? value : ''}
        aria-invalid={!valid}
        aria-describedby={!valid || description ? `${id}-hint` : undefined}
        onChange={(event) => props.onChange(event.target.valueAsNumber)}
      />
      {(!valid || description) && (
        <p
          id={`${id}-hint`}
          className={
            valid ? 'text-muted-foreground text-xs' : 'text-destructive text-xs'
          }
        >
          {valid
            ? t('modelProbe.settings.cooldownNote')
            : t('modelProbe.settings.integerRange', range)}
        </p>
      )}
    </div>
  )
}

type MonitorLimitsFormProps = {
  id: string
  settings: LiveModelProbeSettings
  disabled: boolean
  previewOnly: boolean
  dirty: boolean
  saving: boolean
  canSave: boolean
  saveError?: string
  onChange: (patch: Partial<LiveModelProbeSettings>) => void
  onDiscard: () => void
  onSubmit: (event: FormEvent<HTMLFormElement>) => void
}

export function MonitorLimitsForm(props: MonitorLimitsFormProps) {
  const { t } = useTranslation()
  const scopeId = useId()
  const defaultAlertId = useId()
  const defaultEnforceId = useId()
  const mediaId = useId()
  const all = props.settings.scope === 'all_channels'
  return (
    <Card className='@container/limits min-w-0 gap-0 pb-0'>
      <CardHeader>
        <h3 className='flex items-center gap-2 text-base font-semibold'>
          <Settings2 aria-hidden className='text-muted-foreground size-4' />
          {t('modelProbe.settings.limits')}
        </h3>
        <CardDescription>{t('modelProbe.settings.limitsNote')}</CardDescription>
      </CardHeader>
      <form
        id={props.id}
        onSubmit={props.onSubmit}
        className='mt-4 flex flex-1 flex-col'
      >
        <CardContent className='flex-1 space-y-4 pb-4'>
          <div className='space-y-1.5'>
            <Label htmlFor={scopeId}>{t('modelProbe.settings.scope')}</Label>
            <NativeSelect
              id={scopeId}
              className='w-full'
              value={props.settings.scope}
              disabled={props.disabled}
              aria-describedby={`${scopeId}-hint`}
              onChange={(event) =>
                props.onChange({
                  scope:
                    event.target.value === 'all_channels'
                      ? 'all_channels'
                      : 'selected_channels',
                })
              }
            >
              <NativeSelectOption value='selected_channels'>
                {t('modelProbe.settings.selectedScope')}
              </NativeSelectOption>
              <NativeSelectOption value='all_channels'>
                {t('modelProbe.settings.allScope')}
              </NativeSelectOption>
            </NativeSelect>
            <p id={`${scopeId}-hint`} className='text-muted-foreground text-xs'>
              {t(
                all
                  ? 'modelProbe.settings.allNote'
                  : 'modelProbe.settings.selectedNote'
              )}
            </p>
            {all && (
              <div className='bg-muted/30 flex flex-wrap gap-x-5 gap-y-3 rounded-lg border px-3 py-2.5'>
                <div className='flex items-center gap-3'>
                  <Switch
                    id={defaultAlertId}
                    checked={props.settings.default_alert_enabled}
                    disabled={props.disabled}
                    onCheckedChange={(checked) =>
                      props.onChange({ default_alert_enabled: checked })
                    }
                  />
                  <Label htmlFor={defaultAlertId}>
                    {t('modelProbe.settings.defaultAlert')}
                  </Label>
                </div>
                <div className='flex items-center gap-3'>
                  <Switch
                    id={defaultEnforceId}
                    checked={props.settings.default_enforce_enabled}
                    disabled={props.disabled}
                    onCheckedChange={(checked) =>
                      props.onChange({ default_enforce_enabled: checked })
                    }
                  />
                  <Label htmlFor={defaultEnforceId}>
                    {t('modelProbe.settings.defaultEnforce')}
                  </Label>
                </div>
              </div>
            )}
          </div>
          <div className='grid gap-3 @min-[27rem]/limits:grid-cols-3'>
            {(Object.keys(fieldLabels) as NumericSetting[]).map((field) => (
              <NumericField
                key={field}
                field={field}
                value={props.settings[field]}
                disabled={props.disabled}
                onChange={(value) => props.onChange({ [field]: value })}
              />
            ))}
          </div>
          <div className='flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5'>
            <div className='space-y-1'>
              <Label htmlFor={mediaId}>{t('modelProbe.settings.media')}</Label>
              <p
                id={`${mediaId}-hint`}
                className='text-muted-foreground text-xs leading-relaxed'
              >
                {t('modelProbe.settings.mediaNote')}
              </p>
            </div>
            <Switch
              id={mediaId}
              aria-describedby={`${mediaId}-hint`}
              checked={props.settings.skip_enforce_on_media}
              disabled={props.disabled}
              onCheckedChange={(checked) =>
                props.onChange({ skip_enforce_on_media: checked })
              }
            />
          </div>
          {props.saveError && (
            <PanelNotice tone='danger'>{props.saveError}</PanelNotice>
          )}
        </CardContent>
        <div className='bg-muted/25 flex flex-wrap items-center justify-between gap-2 border-t px-4 py-3'>
          <span role='status'>
            {props.previewOnly && (
              <ProbeBadge>{t('modelProbe.settings.previewOnly')}</ProbeBadge>
            )}
            {!props.previewOnly && props.dirty && (
              <ProbeBadge tone='warning'>
                {t('modelProbe.settings.unsaved')}
              </ProbeBadge>
            )}
          </span>
          <div className='ms-auto flex flex-wrap gap-2'>
            {props.dirty && (
              <Button
                type='button'
                size='sm'
                variant='ghost'
                disabled={props.saving}
                onClick={props.onDiscard}
              >
                {t('modelProbe.settings.discard')}
              </Button>
            )}
            <Button type='submit' size='sm' disabled={!props.canSave}>
              {t(
                props.saving
                  ? 'modelProbe.settings.saving'
                  : 'modelProbe.settings.save'
              )}
            </Button>
          </div>
        </div>
      </form>
    </Card>
  )
}
