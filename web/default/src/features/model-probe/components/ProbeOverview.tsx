/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import {
  Activity,
  ArrowRight,
  ChartNoAxesCombined,
  Route,
  ShieldCheck,
  TriangleAlert,
} from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'

import { historyLimit } from '../api'
import {
  countRecentLiveRecords,
  isAnomaly,
  recordTokenDeviation,
  visibleProbeRecords,
} from '../records'
import type { ModelProbeSummary, ProbeHistory } from '../types'
import { useProbeFormat } from '../use-probe-format'
import { ProbeBadge } from './ProbePresentation'
import { RecordAction } from './ProbeRecordDetails'

const metrics = [
  {
    field: 'total_checked',
    label: 'modelProbe.metric.checked',
    note: 'modelProbe.metric.checkedNote',
    icon: Activity,
  },
  {
    field: 'live_anomaly_count',
    label: 'modelProbe.metric.anomalies',
    note: 'modelProbe.metric.anomaliesNote',
    icon: TriangleAlert,
  },
  {
    field: 'retried_count',
    label: 'modelProbe.metric.retried',
    note: 'modelProbe.metric.retriedNote',
    icon: Route,
  },
  {
    field: 'rewritten_count',
    label: 'modelProbe.metric.rewritten',
    note: 'modelProbe.metric.rewrittenNote',
    icon: ShieldCheck,
  },
] as const satisfies ReadonlyArray<{
  field: keyof ModelProbeSummary
  label: string
  note: string
  icon: typeof Activity
}>

export type LiveState = 'on' | 'off' | 'unavailable' | 'loading'

const stateTones = {
  on: 'positive',
  off: 'neutral',
  unavailable: 'warning',
  loading: 'neutral',
} as const

type ProbeOverviewProps = {
  liveState: LiveState
  history?: ProbeHistory
  recentHistory?: ProbeHistory
  recentLoading: boolean
  loading: boolean
  hasError: boolean
  legacy: boolean
  onShowLive: () => void
  children: ReactNode
}

export function ProbeOverview(props: ProbeOverviewProps) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  const recent = visibleProbeRecords(
    (props.recentHistory ?? props.history)?.results ?? [],
    'live'
  )
    .filter(isAnomaly)
    .slice(0, 3)
  const recentCounts =
    props.recentHistory && countRecentLiveRecords(props.recentHistory.results)
  let recentEmptyMessage = 'modelProbe.recent.empty'
  if (props.loading || props.recentLoading) {
    recentEmptyMessage = 'modelProbe.loading'
  } else if (props.hasError) recentEmptyMessage = 'modelProbe.history.error'
  else if (props.legacy) recentEmptyMessage = 'modelProbe.history.legacy'
  return (
    <div className='space-y-4'>
      <header className='flex flex-wrap items-start justify-between gap-4'>
        <div className='max-w-3xl min-w-0 space-y-2'>
          <div className='flex flex-wrap items-center gap-2.5'>
            <h1 className='text-2xl leading-tight font-semibold tracking-tight'>
              {t('modelProbe.title')}
            </h1>
            <ProbeBadge tone={stateTones[props.liveState]}>
              {t(`modelProbe.state.${props.liveState}`)}
            </ProbeBadge>
          </div>
          <p className='text-muted-foreground text-sm leading-relaxed text-pretty'>
            {t('modelProbe.intro')}
          </p>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          {props.children}
        </div>
      </header>
      <dl
        className='grid min-w-0 grid-cols-2 gap-2.5 @min-[48rem]/probe:grid-cols-4'
        aria-label={t('modelProbe.metric.label')}
      >
        {metrics.map(({ field, label, note, icon: Icon }) => {
          const serverValue = props.history?.summary?.[field]
          const recentValue =
            field === 'total_checked' ? undefined : recentCounts?.[field]
          const value = serverValue ?? recentValue
          let detail: string = note
          if (value == null) {
            detail =
              props.loading ||
              (field !== 'total_checked' && props.recentLoading)
                ? 'modelProbe.loading'
                : 'modelProbe.noData'
          } else if (serverValue == null) {
            detail = 'modelProbe.metric.recentOnly'
          }
          return (
            <Card
              key={field}
              className='min-w-0 gap-1.5 rounded-xl px-3 py-3 sm:px-4'
            >
              <dt className='flex items-start gap-1.5 text-xs leading-snug font-medium sm:text-sm'>
                <Icon
                  aria-hidden
                  className='text-muted-foreground mt-0.5 size-3.5 shrink-0'
                />
                {t(label)}
              </dt>
              <dd className='text-2xl leading-none font-semibold wrap-anywhere tabular-nums'>
                {format.number(value)}
              </dd>
              <dd className='text-muted-foreground text-xs leading-snug'>
                {t(detail, { limit: historyLimit })}
              </dd>
            </Card>
          )
        })}
      </dl>
      <Card className='min-w-0 gap-0 py-0'>
        <div className='flex flex-wrap items-center justify-between gap-2 px-4 py-2'>
          <h2 className='flex min-w-0 items-center gap-2 text-sm font-semibold'>
            <ChartNoAxesCombined
              aria-hidden
              className='text-muted-foreground size-4 shrink-0'
            />
            {t('modelProbe.recent.title')}
          </h2>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={props.onShowLive}
          >
            {t('modelProbe.recent.open')}
            <ArrowRight aria-hidden />
          </Button>
        </div>
        {recent.length > 0 ? (
          <ul className='divide-y border-t text-sm'>
            {recent.map((result) => {
              const { delta, percent } = recordTokenDeviation(result)
              return (
                <li
                  key={result.id}
                  className='grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-start gap-x-3 gap-y-1.5 px-4 py-2.5 @min-[46rem]/probe:grid-cols-[minmax(0,1fr)_auto_minmax(0,12rem)_auto] @min-[46rem]/probe:items-center'
                >
                  <div className='min-w-0'>
                    <p
                      className='truncate font-medium'
                      title={result.channel_name}
                    >
                      {result.channel_name || `#${result.channel_id}`}
                    </p>
                    <p
                      className='text-muted-foreground truncate font-mono text-xs'
                      title={result.request_model}
                    >
                      {result.request_model || '—'}
                    </p>
                  </div>
                  <p className='text-muted-foreground text-end text-xs tabular-nums'>
                    {format.signed(delta)}
                    {percent !== null && <> ({format.percent(percent)})</>}
                  </p>
                  <div className='min-w-0'>
                    <RecordAction result={result} />
                  </div>
                  <p className='text-muted-foreground self-center text-end text-xs tabular-nums'>
                    {format.date(result.created_at)}
                  </p>
                </li>
              )
            })}
          </ul>
        ) : (
          <p className='text-muted-foreground border-t px-4 py-3 text-sm'>
            {t(recentEmptyMessage)}
          </p>
        )}
      </Card>
    </div>
  )
}
