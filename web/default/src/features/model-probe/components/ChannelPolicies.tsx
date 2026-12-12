/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { Bell, Search, ShieldCheck } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
} from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { CHANNEL_STATUS } from '@/features/channels/constants'

import {
  channelPolicy,
  filterProbeChannels,
  resetChannelPolicy,
  samePolicy,
  turnOffAllChannelPolicies,
  updateChannelPolicies,
  type ChannelFilter,
} from '../live-probe'
import type { LiveModelProbeSettings, ProbeChannel } from '../types'
import { useProbeFormat } from '../use-probe-format'
import { PanelNotice, ProbeBadge } from './ProbePresentation'

const matrixGrid =
  'grid gap-3 px-4 @min-[49rem]/probe:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_6.25rem_12.75rem] @min-[49rem]/probe:gap-4'
const switchGrid =
  'flex flex-wrap gap-x-5 gap-y-2 @min-[49rem]/probe:col-span-2 @min-[49rem]/probe:grid @min-[49rem]/probe:grid-cols-[6.25rem_12.75rem] @min-[49rem]/probe:gap-4'
const channelsPerPage = 6

const channelStatus = {
  [CHANNEL_STATUS.ENABLED]: {
    label: 'modelProbe.channels.enabled',
    tone: 'positive',
  },
  [CHANNEL_STATUS.MANUAL_DISABLED]: {
    label: 'modelProbe.channels.disabled',
    tone: 'neutral',
  },
  [CHANNEL_STATUS.AUTO_DISABLED]: {
    label: 'modelProbe.channels.autoDisabled',
    tone: 'warning',
  },
} as const

type OnEdit = (
  update: (settings: LiveModelProbeSettings) => LiveModelProbeSettings
) => void

type ChannelRowProps = {
  channel: ProbeChannel
  settings: LiveModelProbeSettings
  saved: LiveModelProbeSettings
  disabled: boolean
  onEdit: OnEdit
}

function ChannelRow(props: ChannelRowProps) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  const { channel, settings, saved } = props
  const policy = channelPolicy(settings, channel.id)
  const stored = channelPolicy(saved, channel.id)
  const explicit = settings.channel_policies[channel.id]
  const dirty =
    !samePolicy(explicit, saved.channel_policies[channel.id]) ||
    !samePolicy(policy, stored)
  const status = channelStatus[channel.status as keyof typeof channelStatus]
  const sample = channel.models.slice(0, 3).join(' · ')
  const channelLabel = `#${channel.id} ${channel.name}`
  return (
    <li className={`${matrixGrid} py-3 @min-[49rem]/probe:items-center`}>
      <div className='min-w-0'>
        <div className='flex items-center gap-2'>
          <span className='text-muted-foreground shrink-0 font-mono text-xs'>
            #{channel.id}
          </span>
          <span className='min-w-0 truncate font-medium' title={channel.name}>
            {channel.name}
          </span>
        </div>
        <div className='mt-1 flex flex-wrap items-center gap-x-2 gap-y-1'>
          <ProbeBadge tone={status?.tone}>
            {t(status?.label ?? 'modelProbe.channels.unknownStatus')}
          </ProbeBadge>
          {dirty && (
            <ProbeBadge tone='warning'>
              {t('modelProbe.channels.pending')}
            </ProbeBadge>
          )}
          {explicit ? (
            <Button
              type='button'
              variant='ghost'
              size='xs'
              className='text-muted-foreground -my-1 h-6 px-1.5'
              disabled={props.disabled}
              aria-label={t('modelProbe.channels.resetFor', {
                channel: channelLabel,
              })}
              onClick={() =>
                props.onEdit((current) =>
                  resetChannelPolicy(current, channel.id)
                )
              }
            >
              {t('modelProbe.channels.reset')}
            </Button>
          ) : (
            settings.scope === 'all_channels' && (
              <span className='text-muted-foreground text-xs'>
                {t('modelProbe.channels.inherited')}
              </span>
            )
          )}
        </div>
      </div>
      <div className='min-w-0'>
        <p className='text-sm tabular-nums'>
          {t('modelProbe.channels.allModels', {
            models: format.number(channel.models.length),
          })}
        </p>
        {sample && (
          <p
            className='text-muted-foreground mt-0.5 truncate font-mono text-xs'
            title={sample}
          >
            {sample}
          </p>
        )}
      </div>
      <div className={switchGrid}>
        <div className='flex min-h-6 items-center gap-2.5'>
          <Switch
            aria-label={t('modelProbe.channels.alertFor', {
              channel: channelLabel,
            })}
            checked={policy.alert_enabled}
            disabled={props.disabled}
            onCheckedChange={(checked) =>
              props.onEdit((current) =>
                updateChannelPolicies(current, [channel.id], {
                  alert_enabled: checked,
                })
              )
            }
          />
          <span aria-hidden className='text-xs @min-[49rem]/probe:hidden'>
            {t('modelProbe.channels.alert')}
          </span>
        </div>
        <div className='flex min-h-6 items-center gap-2.5'>
          <Switch
            aria-label={t('modelProbe.channels.enforceFor', {
              channel: channelLabel,
            })}
            checked={policy.enforce_enabled}
            disabled={props.disabled}
            onCheckedChange={(checked) =>
              props.onEdit((current) =>
                updateChannelPolicies(current, [channel.id], {
                  enforce_enabled: checked,
                })
              )
            }
          />
          <span aria-hidden className='text-xs @min-[49rem]/probe:hidden'>
            {t('modelProbe.channels.enforce')}
          </span>
        </div>
      </div>
    </li>
  )
}

type ChannelPoliciesProps = {
  channels: ProbeChannel[]
  settings: LiveModelProbeSettings
  saved: LiveModelProbeSettings
  isLoading: boolean
  hasError: boolean
  disabled: boolean
  canSave: boolean
  formId: string
  onRetry: () => void
  onEdit: OnEdit
}

export function ChannelPolicies(props: ChannelPoliciesProps) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  const [term, setTerm] = useState('')
  const [filter, setFilter] = useState<ChannelFilter>('all')
  const [requestedPage, setPage] = useState(1)
  const matches = useMemo(
    () => filterProbeChannels(props.channels, props.settings, term, filter),
    [props.channels, props.settings, term, filter]
  )
  const pageCount = Math.max(1, Math.ceil(matches.length / channelsPerPage))
  const page = Math.min(pageCount, requestedPage)
  const items = matches.slice(
    (page - 1) * channelsPerPage,
    page * channelsPerPage
  )
  const bulkDisabled = props.disabled || props.hasError || matches.length === 0
  const anyChannelOn =
    props.settings.default_alert_enabled ||
    props.settings.default_enforce_enabled ||
    Object.values(props.settings.channel_policies).some(
      (policy) => policy.alert_enabled || policy.enforce_enabled
    )

  return (
    <Card className='min-w-0 gap-0 py-0'>
      <CardHeader className='space-y-3 border-b py-4'>
        <div className='space-y-1'>
          <h3 className='text-base font-semibold'>
            {t('modelProbe.channels.title')}
          </h3>
          <CardDescription>{t('modelProbe.channels.note')}</CardDescription>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <div className='relative w-full min-w-0 sm:w-72'>
            <Search
              aria-hidden
              className='text-muted-foreground pointer-events-none absolute top-2 left-2.5 size-4'
            />
            <Input
              className='ps-8'
              type='search'
              aria-label={t('modelProbe.channels.search')}
              placeholder={t('modelProbe.channels.search')}
              value={term}
              onChange={(event) => {
                setTerm(event.target.value)
                setPage(1)
              }}
            />
          </div>
          <NativeSelect
            aria-label={t('modelProbe.channels.filter')}
            value={filter}
            onChange={(event) => {
              setFilter(event.target.value as ChannelFilter)
              setPage(1)
            }}
          >
            <NativeSelectOption value='all'>
              {t('modelProbe.channels.showAll')}
            </NativeSelectOption>
            <NativeSelectOption value='monitoring'>
              {t('modelProbe.channels.monitoring')}
            </NativeSelectOption>
            <NativeSelectOption value='enforcing'>
              {t('modelProbe.channels.enforcing')}
            </NativeSelectOption>
          </NativeSelect>
          <span className='text-muted-foreground text-xs tabular-nums'>
            {t('modelProbe.channels.count', {
              visible: format.number(matches.length),
              total: format.number(props.channels.length),
            })}
          </span>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={bulkDisabled}
            onClick={() =>
              props.onEdit((current) =>
                updateChannelPolicies(
                  current,
                  matches.map((channel) => channel.id),
                  { alert_enabled: true }
                )
              )
            }
          >
            <Bell aria-hidden />
            {t('modelProbe.channels.bulkAlert')}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={bulkDisabled}
            onClick={() =>
              props.onEdit((current) =>
                updateChannelPolicies(
                  current,
                  matches.map((channel) => channel.id),
                  { enforce_enabled: true }
                )
              )
            }
          >
            <ShieldCheck aria-hidden />
            {t('modelProbe.channels.bulkEnforce')}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='ghost'
            disabled={props.disabled || !anyChannelOn}
            onClick={() => props.onEdit(turnOffAllChannelPolicies)}
          >
            {t('modelProbe.channels.bulkOff')}
          </Button>
        </div>
        <p className='text-muted-foreground text-xs'>
          {t('modelProbe.channels.bulkNote')}
        </p>
      </CardHeader>
      {props.hasError && (
        <div className='p-4'>
          <PanelNotice onRetry={props.onRetry}>
            {t('modelProbe.channels.loadError')}
          </PanelNotice>
        </div>
      )}
      {items.length > 0 ? (
        <CardContent className='p-0'>
          <div
            aria-hidden
            className={`${matrixGrid} bg-muted/45 text-muted-foreground hidden border-b py-2 text-xs font-medium @min-[49rem]/probe:grid`}
          >
            <span>
              {t('modelProbe.channels.channel')} /{' '}
              {t('modelProbe.channels.status')}
            </span>
            <span>{t('modelProbe.channels.models')}</span>
            <span>{t('modelProbe.channels.alert')}</span>
            <span>{t('modelProbe.channels.enforce')}</span>
          </div>
          <ul className='divide-y'>
            {items.map((channel) => (
              <ChannelRow
                key={channel.id}
                channel={channel}
                settings={props.settings}
                saved={props.saved}
                disabled={props.disabled}
                onEdit={props.onEdit}
              />
            ))}
          </ul>
        </CardContent>
      ) : (
        !props.hasError && (
          <p
            role='status'
            className='text-muted-foreground px-4 py-8 text-center text-sm'
          >
            {t(
              props.isLoading
                ? 'modelProbe.loading'
                : 'modelProbe.channels.empty'
            )}
          </p>
        )
      )}
      <div className='bg-muted/25 flex flex-wrap items-center justify-between gap-2 border-t px-4 py-3'>
        {pageCount > 1 && (
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={page <= 1}
              onClick={() => setPage(page - 1)}
            >
              {t('modelProbe.channels.previous')}
            </Button>
            <span className='text-muted-foreground text-xs tabular-nums'>
              {t('modelProbe.channels.page', { page, pages: pageCount })}
            </span>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={page >= pageCount}
              onClick={() => setPage(page + 1)}
            >
              {t('modelProbe.channels.next')}
            </Button>
          </div>
        )}
        <Button
          className='ms-auto'
          type='submit'
          form={props.formId}
          size='sm'
          disabled={!props.canSave}
        >
          {t('modelProbe.settings.save')}
        </Button>
      </div>
    </Card>
  )
}
