/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { Calculator } from 'lucide-react'
import { useId, useState } from 'react'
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
import { cn } from '@/lib/utils'

import { estimateLiveProbe, previewActionKeys } from '../live-probe'
import type { LiveModelProbeSettings, ProbeChannel } from '../types'
import { useProbeFormat } from '../use-probe-format'
import { ProbeBadge } from './ProbePresentation'

type TokenControlProps = {
  label: string
  sliderLabel: string
  value: number
  min: number
  onChange: (value: number) => void
}

function TokenControl(props: TokenControlProps) {
  const id = useId()
  const value = Number.isFinite(props.value) ? props.value : ''
  return (
    <div className='grid grid-cols-[minmax(0,1fr)_6rem] items-center gap-x-3 gap-y-1.5'>
      <Label htmlFor={id}>{props.label}</Label>
      <Input
        className='text-end tabular-nums'
        id={id}
        type='number'
        inputMode='numeric'
        min={props.min}
        value={value}
        onChange={(event) => props.onChange(event.target.valueAsNumber)}
      />
      <input
        type='range'
        aria-label={props.sliderLabel}
        className='accent-primary focus-visible:outline-ring col-span-2 h-4 w-full cursor-pointer'
        min={props.min}
        max={Math.max(4000, value || 0)}
        value={value || props.min}
        onChange={(event) => props.onChange(event.target.valueAsNumber)}
      />
    </div>
  )
}

export function ProbePreview(props: {
  settings: LiveModelProbeSettings
  channels: ProbeChannel[]
}) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  const channelSelect = useId()
  const mediaSwitch = useId()
  const searchSwitch = useId()
  const [channel, setChannel] = useState('')
  const [expected, setExpected] = useState(1000)
  const [actual, setActual] = useState(2000)
  const [stream, setStream] = useState(false)
  const [media, setMedia] = useState(false)
  const [search, setSearch] = useState(false)
  const selected = props.channels.find(
    (candidate) => String(candidate.id) === channel
  )
  const result = estimateLiveProbe(props.settings, {
    expected,
    actual,
    stream,
    media,
    search,
    channelId: selected?.id,
  })
  const comparable = result.delta !== null
  const abnormal =
    comparable && result.action !== 'unmonitored' && result.action !== 'pass'
  const enforcement =
    result.action === 'retried' || result.action === 'stream_rewritten'
  const outcome = t(previewActionKeys[result.action], {
    tokens: format.number(result.rewrittenTokens),
  })
  return (
    <Card className='@container/preview min-w-0'>
      <CardHeader>
        <h3 className='flex items-center gap-2 text-base font-semibold'>
          <Calculator aria-hidden className='text-muted-foreground size-4' />
          {t('modelProbe.preview.title')}
        </h3>
        <CardDescription>{t('modelProbe.preview.note')}</CardDescription>
      </CardHeader>
      <CardContent className='space-y-4'>
        <div className='space-y-1.5'>
          <Label htmlFor={channelSelect} className='sr-only'>
            {t('modelProbe.preview.useChannel')}
          </Label>
          <NativeSelect
            id={channelSelect}
            className='w-full'
            value={selected ? channel : ''}
            onChange={(event) => setChannel(event.target.value)}
          >
            <NativeSelectOption value=''>
              {t('modelProbe.preview.useDefaults')}
            </NativeSelectOption>
            {props.channels.map((candidate) => (
              <NativeSelectOption key={candidate.id} value={candidate.id}>
                #{candidate.id} · {candidate.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          {!selected && props.settings.scope === 'selected_channels' && (
            <p className='text-muted-foreground text-xs'>
              {t('modelProbe.preview.selectedNote')}
            </p>
          )}
        </div>
        <div className='grid gap-3 @min-[34rem]/preview:grid-cols-2'>
          <TokenControl
            label={t('modelProbe.preview.expected')}
            sliderLabel={t('modelProbe.preview.adjustExpected')}
            value={expected}
            min={1}
            onChange={setExpected}
          />
          <TokenControl
            label={t('modelProbe.preview.actual')}
            sliderLabel={t('modelProbe.preview.adjustActual')}
            value={actual}
            min={1}
            onChange={setActual}
          />
        </div>
        <div
          className='bg-muted/35 flex flex-wrap gap-1 rounded-lg border p-1'
          role='group'
          aria-label={t('modelProbe.preview.requestType')}
        >
          <Button
            type='button'
            size='sm'
            className='grow'
            variant={stream ? 'ghost' : 'outline'}
            aria-pressed={!stream}
            onClick={() => setStream(false)}
          >
            {t('modelProbe.preview.nonStream')}
          </Button>
          <Button
            type='button'
            size='sm'
            className='grow'
            variant={stream ? 'outline' : 'ghost'}
            aria-pressed={stream}
            onClick={() => setStream(true)}
          >
            {t('modelProbe.preview.stream')}
          </Button>
        </div>
        <div className='flex flex-wrap gap-x-4 gap-y-2'>
          <div className='flex items-center gap-2'>
            <Switch
              id={mediaSwitch}
              checked={media}
              onCheckedChange={setMedia}
            />
            <Label htmlFor={mediaSwitch}>{t('modelProbe.preview.media')}</Label>
          </div>
          <div className='flex items-center gap-2'>
            <Switch
              id={searchSwitch}
              checked={search}
              onCheckedChange={setSearch}
            />
            <Label htmlFor={searchSwitch}>
              {t('modelProbe.preview.search')}
            </Label>
          </div>
        </div>
        <div
          aria-live='polite'
          aria-atomic='true'
          className={cn(
            'space-y-2 rounded-lg border bg-muted/35 p-3',
            abnormal && !enforcement && 'border-amber-600/25 bg-amber-500/5',
            enforcement && 'border-primary/35 bg-primary/5',
            result.action === 'pass' && 'border-emerald-600/25 bg-emerald-500/5'
          )}
        >
          <p className='text-muted-foreground text-xs font-medium'>
            {t('modelProbe.preview.outcome')}
          </p>
          {comparable && (
            <>
              <p className='font-semibold tabular-nums'>
                {t('modelProbe.preview.difference', {
                  delta: format.signed(result.delta),
                  percent: format.percent(result.percent),
                })}
              </p>
              <div className='flex flex-wrap gap-1.5 tabular-nums'>
                <ProbeBadge tone={result.meetsPercent ? 'warning' : 'neutral'}>
                  {t('modelProbe.preview.percentGate', {
                    limit: format.number(props.settings.threshold_percent),
                  })}{' '}
                  ·{' '}
                  {t(
                    result.meetsPercent
                      ? 'modelProbe.preview.gateYes'
                      : 'modelProbe.preview.gateNo'
                  )}
                </ProbeBadge>
                <ProbeBadge tone={result.meetsMinimum ? 'warning' : 'neutral'}>
                  {t('modelProbe.preview.tokenGate', {
                    limit: format.number(props.settings.min_delta_tokens),
                  })}{' '}
                  ·{' '}
                  {t(
                    result.meetsMinimum
                      ? 'modelProbe.preview.gateYes'
                      : 'modelProbe.preview.gateNo'
                  )}
                </ProbeBadge>
              </div>
            </>
          )}
          {abnormal ? (
            <ol className='list-decimal space-y-1 ps-5 leading-relaxed'>
              <li>
                {t(
                  result.notify
                    ? 'modelProbe.preview.notify'
                    : 'modelProbe.preview.noNotify'
                )}
              </li>
              <li className={enforcement ? 'font-medium' : undefined}>
                {outcome}
              </li>
            </ol>
          ) : (
            <p className='leading-relaxed'>{outcome}</p>
          )}
        </div>
      </CardContent>
    </Card>
  )
}
