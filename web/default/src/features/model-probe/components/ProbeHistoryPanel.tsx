/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Trash2 } from 'lucide-react'
import { useState, type Ref } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

import {
  clearProbeHistory,
  historyLimit,
  historyQueryKey,
  historyRefreshSeconds,
} from '../api'
import { visibleProbeRecords } from '../records'
import type { ProbeHistory, ProbeResult, ProbeSource } from '../types'
import { useProbeFormat } from '../use-probe-format'
import { PanelNotice } from './ProbePresentation'
import {
  RecordChannel,
  RecordDeviation,
  RecordField,
  RecordModels,
  RecordOutcome,
  RecordRequestId,
  RecordTimeSource,
  RecordTokens,
} from './ProbeRecordDetails'

const sourceKeys = {
  all: 'modelProbe.history.all',
  live: 'modelProbe.history.live',
  active: 'modelProbe.history.active',
} as const
const columns = [
  { key: 'modelProbe.history.time', width: 'w-[14%]', cell: RecordTimeSource },
  { key: 'modelProbe.channels.channel', width: 'w-[12%]', cell: RecordChannel },
  { key: 'modelProbe.history.model', width: 'w-[18%]', cell: RecordModels },
  { key: 'modelProbe.history.tokens', width: 'w-[16%]', cell: RecordTokens },
  {
    key: 'modelProbe.history.deviation',
    width: 'w-[11%]',
    cell: RecordDeviation,
  },
  { key: 'modelProbe.history.action', width: 'w-[17%]', cell: RecordOutcome },
  {
    key: 'modelProbe.history.requestId',
    width: 'w-[12%]',
    cell: RecordRequestId,
  },
] as const

function ProbeRecords({ records }: { records: ProbeResult[] }) {
  const { t } = useTranslation()
  return (
    <>
      <div className='hidden @min-[60rem]/probe:block'>
        <Table
          aria-labelledby='model-probe-history'
          className='table-fixed [&_td_*]:text-xs [&_th_*]:text-xs'
        >
          <TableHeader className='bg-muted/45'>
            <TableRow>
              {columns.map(({ key, width }) => (
                <TableHead
                  key={key}
                  scope='col'
                  className={`${width} h-9 px-3 text-xs whitespace-normal`}
                >
                  {t(key)}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {records.map((result) => (
              <TableRow key={result.id}>
                {columns.map(({ key, cell: Cell }) => (
                  <TableCell
                    key={key}
                    className='px-3 py-3 align-top whitespace-normal'
                  >
                    <Cell result={result} />
                  </TableCell>
                ))}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      <ul
        className='divide-y @min-[60rem]/probe:hidden'
        aria-labelledby='model-probe-history'
      >
        {records.map((result) => (
          <li key={result.id} className='space-y-3 px-4 py-4'>
            <div className='flex flex-wrap items-start justify-between gap-2'>
              <RecordTimeSource result={result} />
              <RecordOutcome result={result} />
            </div>
            <dl className='grid grid-cols-2 gap-3 border-t pt-3'>
              <RecordField label={t('modelProbe.channels.channel')}>
                <RecordChannel result={result} />
              </RecordField>
              <RecordField label={t('modelProbe.history.deviation')}>
                <RecordDeviation result={result} />
              </RecordField>
              <RecordField label={t('modelProbe.history.model')}>
                <RecordModels result={result} />
              </RecordField>
              <RecordField label={t('modelProbe.history.tokens')}>
                <RecordTokens result={result} />
              </RecordField>
              {result.request_id && (
                <RecordField
                  label={t('modelProbe.history.requestId')}
                  className='col-span-2'
                >
                  <RecordRequestId result={result} />
                </RecordField>
              )}
            </dl>
          </li>
        ))}
      </ul>
    </>
  )
}

type ProbeHistoryPanelProps = {
  headingRef: Ref<HTMLHeadingElement>
  source: ProbeSource
  onSourceChange: (source: ProbeSource) => void
  history?: ProbeHistory
  updatedAt: number
  loading: boolean
  hasError: boolean
  onRetry: () => void
  canClear: boolean
  showClearUnsupported: boolean
  legacy: boolean
}

export function ProbeHistoryPanel(props: ProbeHistoryPanelProps) {
  const { t } = useTranslation()
  const format = useProbeFormat()
  const queryClient = useQueryClient()
  const [clearSource, setClearSource] = useState<ProbeSource | null>(null)
  const clear = useMutation({
    mutationFn: clearProbeHistory,
    retry: false,
    onSuccess: (deleted) => {
      setClearSource(null)
      void queryClient.invalidateQueries({ queryKey: historyQueryKey })
      toast.success(
        deleted === undefined
          ? t('modelProbe.history.cleared')
          : t('modelProbe.history.deleted', {
              countText: format.number(deleted),
            })
      )
    },
  })
  const records = props.history
    ? visibleProbeRecords(props.history.results, props.source)
    : []
  let message = 'modelProbe.history.empty'
  if (props.loading) message = 'modelProbe.loading'
  else if (props.legacy && props.source === 'live') {
    message = 'modelProbe.history.legacy'
  }

  return (
    <section className='space-y-3' aria-labelledby='model-probe-history'>
      <div className='flex flex-wrap items-end justify-between gap-2'>
        <div className='space-y-1'>
          <h2
            id='model-probe-history'
            ref={props.headingRef}
            tabIndex={-1}
            className='scroll-mt-4 text-lg font-semibold'
          >
            {t('modelProbe.history.title')}
          </h2>
          <p className='text-muted-foreground text-sm'>
            {t('modelProbe.history.note')}
          </p>
        </div>
        <p className='text-muted-foreground text-xs tabular-nums'>
          {t('modelProbe.history.latest', {
            limit: historyLimit,
            seconds: historyRefreshSeconds,
          })}
        </p>
      </div>
      <Card className='min-w-0 gap-0 py-0'>
        <div className='flex flex-wrap items-center justify-between gap-3 border-b p-3'>
          <div
            role='group'
            aria-label={t('modelProbe.history.sources')}
            className='bg-muted/45 flex flex-wrap items-center gap-1 rounded-lg border p-1'
          >
            {(Object.keys(sourceKeys) as ProbeSource[]).map((source) => (
              <Button
                key={source}
                type='button'
                size='sm'
                variant={props.source === source ? 'outline' : 'ghost'}
                aria-pressed={props.source === source}
                onClick={() => props.onSourceChange(source)}
              >
                {t(sourceKeys[source])}
              </Button>
            ))}
          </div>
          <div className='flex max-w-full flex-wrap items-center gap-2'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={!props.canClear || clear.isPending}
              onClick={() => {
                clear.reset()
                setClearSource(props.source)
              }}
            >
              <Trash2 aria-hidden />
              {t('modelProbe.history.clear')}
            </Button>
            {props.showClearUnsupported && (
              <p className='text-muted-foreground text-xs'>
                {t('modelProbe.history.clearUnsupported')}
              </p>
            )}
          </div>
        </div>
        {props.hasError && (
          <div className='p-3'>
            <PanelNotice onRetry={props.onRetry}>
              {t(
                props.history
                  ? 'modelProbe.history.stale'
                  : 'modelProbe.history.error'
              )}
            </PanelNotice>
          </div>
        )}
        {records.length > 0 ? (
          <ProbeRecords records={records} />
        ) : (
          !props.hasError && (
            <p
              role='status'
              className='text-muted-foreground px-4 py-8 text-center text-sm'
            >
              {t(message)}
            </p>
          )
        )}
        {props.updatedAt > 0 && (
          <p className='bg-muted/25 text-muted-foreground rounded-b-xl border-t px-4 py-2 text-xs tabular-nums'>
            {t('modelProbe.history.updatedAt', {
              time: format.date(props.updatedAt),
            })}
          </p>
        )}
      </Card>
      <ConfirmDialog
        open={clearSource !== null}
        onOpenChange={(open) => {
          if (!open && !clear.isPending) setClearSource(null)
        }}
        title={t('modelProbe.history.clear')}
        desc={t('modelProbe.history.clearConfirm', {
          source: t(sourceKeys[clearSource ?? 'all']),
        })}
        confirmText={t(
          clear.isPending
            ? 'modelProbe.history.clearing'
            : 'modelProbe.history.clear'
        )}
        cancelBtnText={t('modelProbe.cancel')}
        destructive
        isLoading={clear.isPending}
        disabled={!props.canClear}
        handleConfirm={() => {
          if (clearSource && props.canClear && !clear.isPending) {
            clear.mutate(clearSource)
          }
        }}
      >
        {clear.isError && (
          <PanelNotice tone='danger'>
            {t('modelProbe.history.clearError')}
          </PanelNotice>
        )}
      </ConfirmDialog>
    </section>
  )
}
