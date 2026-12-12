/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  recordDisposition,
  recordSource,
  recordTokenDeviation,
  type RecordDisposition,
} from '../records'
import type { ProbeResult } from '../types'
import { useProbeFormat } from '../use-probe-format'
import { ProbeBadge, type ProbeTone } from './ProbePresentation'

const dispositions = {
  alert_only: { key: 'modelProbe.history.alertOnly', tone: 'warning' },
  media_alert_only: { key: 'modelProbe.history.mediaOnly', tone: 'warning' },
  retried: { key: 'modelProbe.history.retried', tone: 'strong' },
  blocked: { key: 'modelProbe.history.blocked', tone: 'danger' },
  stream_rewritten: {
    key: 'modelProbe.history.rewrittenAction',
    tone: 'strong',
  },
  pass: { key: 'modelProbe.history.pass', tone: 'positive' },
  unknown: { key: 'modelProbe.history.unknown', tone: 'neutral' },
  deviation: { key: 'modelProbe.history.anomaly', tone: 'warning' },
  failed: { key: 'modelProbe.history.failed', tone: 'danger' },
} as const satisfies Record<RecordDisposition, { key: string; tone: ProbeTone }>

type RecordProps = { result: ProbeResult }

export function RecordAction({ result }: RecordProps) {
  const { t } = useTranslation()
  const { tone, key } = dispositions[recordDisposition(result)]
  return (
    <ProbeBadge
      tone={tone}
      className='h-auto max-w-full justify-start py-1 leading-tight whitespace-normal'
    >
      {t(key)}
    </ProbeBadge>
  )
}

export function RecordTimeSource({ result }: RecordProps) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  const live = recordSource(result) === 'live'
  return (
    <div className='space-y-1.5'>
      <p className='text-xs tabular-nums'>{format.date(result.created_at)}</p>
      <div className='flex flex-wrap items-center gap-1'>
        <ProbeBadge>
          {t(
            live
              ? 'modelProbe.history.liveChip'
              : 'modelProbe.history.activeChip'
          )}
        </ProbeBadge>
        {live && typeof result.is_stream === 'boolean' && (
          <span className='text-muted-foreground text-xs'>
            {t(
              result.is_stream
                ? 'modelProbe.history.stream'
                : 'modelProbe.history.nonStream'
            )}
          </span>
        )}
      </div>
    </div>
  )
}

export function RecordChannel({ result }: RecordProps) {
  return (
    <div className='min-w-0 space-y-0.5'>
      {result.channel_name && (
        <p className='font-medium wrap-anywhere'>{result.channel_name}</p>
      )}
      <p className='text-muted-foreground font-mono text-xs'>
        {result.channel_id > 0 ? `#${result.channel_id}` : '—'}
      </p>
    </div>
  )
}

function ModelLine({ label, value }: { label: string; value: string }) {
  return (
    <div className='flex flex-wrap items-baseline gap-x-1.5'>
      <span className='text-muted-foreground text-xs'>{label}</span>
      <span className='min-w-0 font-mono text-xs wrap-anywhere'>
        {value || '—'}
      </span>
    </div>
  )
}

export function RecordModels({ result }: RecordProps) {
  const { t } = useTranslation()
  const manual = recordSource(result) === 'active'
  const idStatuses = {
    match: { key: 'modelProbe.history.match', tone: 'positive' },
    mismatch: { key: 'modelProbe.history.mismatch', tone: 'warning' },
    unknown: { key: 'modelProbe.history.idUnknown', tone: 'neutral' },
  } as const
  const status = result.id_status
  const idStatus =
    idStatuses[status === 'match' || status === 'mismatch' ? status : 'unknown']
  return (
    <div className='space-y-1'>
      <ModelLine
        label={t('modelProbe.history.requestModel')}
        value={result.request_model}
      />
      {manual && (
        <ModelLine
          label={t('modelProbe.history.declaredModel')}
          value={result.declared_model}
        />
      )}
      <ModelLine
        label={t('modelProbe.history.returnedModel')}
        value={result.actual_model}
      />
      {manual && (
        <ProbeBadge
          tone={idStatus.tone}
          className='h-auto max-w-full py-0.5 whitespace-normal'
        >
          {t(idStatus.key)}
        </ProbeBadge>
      )}
    </div>
  )
}

export function RecordTokens({ result }: RecordProps) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  return (
    <div className='min-w-0 space-y-1 tabular-nums'>
      <div className='grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2 gap-y-0.5 text-xs'>
        <span className='text-muted-foreground'>
          {t('modelProbe.history.estimated')}
        </span>
        <strong className='text-end font-semibold wrap-anywhere'>
          {format.number(result.expected_tokens)}
        </strong>
        <span className='text-muted-foreground'>
          {t('modelProbe.history.reported')}
        </span>
        <strong className='text-end font-semibold wrap-anywhere'>
          {format.number(result.actual_tokens)}
        </strong>
      </div>
      {result.rewritten_tokens != null && (
        <p className='border-primary/40 bg-primary/5 text-foreground rounded-md border px-2 py-1 text-xs leading-snug font-semibold wrap-anywhere'>
          {t('modelProbe.history.rewritten', {
            tokens: format.number(result.rewritten_tokens),
          })}
        </p>
      )}
    </div>
  )
}

export function RecordDeviation({ result }: RecordProps) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  const { delta, percent } = recordTokenDeviation(result)
  let tokenHint = delta === null ? 'modelProbe.history.tokenUnknown' : null
  if (
    result.token_status === 'mismatch' ||
    result.token_status === 'deviation'
  ) {
    tokenHint = 'modelProbe.history.tokenMismatch'
  } else if (
    result.token_status === 'match' ||
    result.token_status === 'passed'
  ) {
    tokenHint = 'modelProbe.history.tokenMatch'
  }
  return (
    <div className='space-y-0.5 text-xs tabular-nums'>
      <p className='font-semibold wrap-anywhere'>
        {format.signed(delta)}
        {percent !== null && <> ({format.percent(percent)})</>}
      </p>
      {tokenHint && <p className='text-muted-foreground'>{t(tokenHint)}</p>}
      {recordSource(result) === 'active' && result.token_tolerance > 0 && (
        <p className='text-muted-foreground'>
          {t('modelProbe.history.tolerance', {
            tokens: format.number(result.token_tolerance),
          })}
        </p>
      )}
    </div>
  )
}

export function RawProbeError({ detail }: { detail?: string }) {
  const { t } = useTranslation()
  if (!detail) return null
  return (
    <details className='text-muted-foreground max-w-full text-xs'>
      <summary className='cursor-pointer leading-relaxed'>
        {t('modelProbe.manual.errorDetails')}
      </summary>
      <p className='bg-muted mt-1 rounded-md p-2 font-mono wrap-anywhere whitespace-pre-wrap'>
        {detail}
      </p>
    </details>
  )
}

export function RecordOutcome({
  result,
  hideError = false,
}: RecordProps & { hideError?: boolean }) {
  const { t } = useTranslation()
  return (
    <div className='space-y-1'>
      <RecordAction result={result} />
      {result.notified === true && (
        <p className='text-muted-foreground text-xs'>
          {t('modelProbe.history.notified')}
        </p>
      )}
      {!hideError && <RawProbeError detail={result.error} />}
    </div>
  )
}

export function RecordRequestId({ result }: RecordProps) {
  return (
    <p className='text-muted-foreground font-mono text-xs wrap-anywhere'>
      {result.request_id || '—'}
    </p>
  )
}

export function RecordField({
  label,
  children,
  className,
}: {
  label: string
  children: ReactNode
  className?: string
}) {
  return (
    <div className={`min-w-0 space-y-1 ${className ?? ''}`}>
      <dt className='text-muted-foreground text-xs'>{label}</dt>
      <dd>{children}</dd>
    </div>
  )
}
