/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { FlaskConical, LoaderCircle, X } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from '@/components/ui/sheet'

import {
  historyQueryKey,
  manualProbeErrorDetail,
  probeHttpStatus,
  runManualProbe,
} from '../api'
import type { ProbeChannel } from '../types'
import { PanelNotice } from './ProbePresentation'
import {
  RawProbeError,
  RecordDeviation,
  RecordField,
  RecordModels,
  RecordOutcome,
  RecordTokens,
} from './ProbeRecordDetails'

type ManualProbeSheetProps = {
  channels: ProbeChannel[]
  channelsLoading: boolean
  channelsError: boolean
  onRetryChannels: () => void
  onViewRecords: () => void
}

export function ManualProbeSheet(props: ManualProbeSheetProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const id = useId()
  const goToHistory = useRef(false)
  const [channelId, setChannelId] = useState('')
  const [requestModel, setRequestModel] = useState('')
  const [officialModel, setOfficialModel] = useState('')
  const selected = props.channels.find(
    (channel) => String(channel.id) === channelId
  )
  const probe = useMutation({
    mutationFn: runManualProbe,
    retry: false,
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: historyQueryKey })
    },
  })
  const canRun =
    !!selected &&
    !!requestModel.trim() &&
    !!officialModel.trim() &&
    !probe.isPending
  const failed = probe.isError || probe.data?.success === false
  const result = probe.data?.result
  const detail =
    result?.error || probe.data?.detail || manualProbeErrorDetail(probe.error)

  const changeChannel = (value: string) => {
    const channel = props.channels.find(
      (candidate) => String(candidate.id) === value
    )
    const firstModel = channel?.testModel || channel?.models[0] || ''
    setChannelId(value)
    setRequestModel(firstModel)
    setOfficialModel(firstModel)
    probe.reset()
  }

  return (
    <Sheet
      onOpenChangeComplete={(open) => {
        if (!open && goToHistory.current) {
          goToHistory.current = false
          props.onViewRecords()
        }
      }}
    >
      <SheetTrigger render={<Button type='button' />}>
        <FlaskConical aria-hidden />
        {t('modelProbe.manual.title')}
      </SheetTrigger>
      <SheetContent
        className='w-full gap-0 sm:max-w-lg'
        showCloseButton={false}
      >
        <SheetHeader className='shrink-0 gap-1.5 border-b p-5 pe-14'>
          <SheetTitle className='text-lg font-semibold'>
            {t('modelProbe.manual.title')}
          </SheetTitle>
          <SheetDescription>{t('modelProbe.manual.note')}</SheetDescription>
          <SheetClose
            render={
              <Button
                type='button'
                variant='ghost'
                size='icon-sm'
                className='absolute end-4 top-4'
              />
            }
          >
            <X aria-hidden />
            <span className='sr-only'>{t('modelProbe.close')}</span>
          </SheetClose>
        </SheetHeader>
        <div className='min-h-0 flex-1 space-y-5 overflow-y-auto overscroll-contain p-5'>
          {props.channelsError && (
            <PanelNotice onRetry={props.onRetryChannels}>
              {t('modelProbe.channels.loadError')}
            </PanelNotice>
          )}
          <form
            id={id}
            className='space-y-4'
            onSubmit={(event) => {
              event.preventDefault()
              if (!canRun || !selected) return
              probe.mutate({
                channelId: selected.id,
                target_model_id: requestModel.trim(),
                official_model_id: officialModel.trim(),
              })
            }}
          >
            <div className='space-y-1.5'>
              <Label htmlFor={`${id}-channel`}>
                {t('modelProbe.channels.channel')}
              </Label>
              <NativeSelect
                id={`${id}-channel`}
                className='w-full'
                required
                value={selected ? channelId : ''}
                disabled={props.channelsLoading || probe.isPending}
                onChange={(event) => changeChannel(event.target.value)}
              >
                <NativeSelectOption value=''>
                  {t(
                    props.channelsLoading
                      ? 'modelProbe.loading'
                      : 'modelProbe.manual.selectChannel'
                  )}
                </NativeSelectOption>
                {props.channels.map((channel) => (
                  <NativeSelectOption key={channel.id} value={channel.id}>
                    #{channel.id} · {channel.name}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor={`${id}-model`}>
                {t('modelProbe.manual.requestModel')}
              </Label>
              <Input
                id={`${id}-model`}
                autoComplete='off'
                list={`${id}-models`}
                required
                value={requestModel}
                disabled={probe.isPending}
                onChange={(event) => setRequestModel(event.target.value)}
              />
              <datalist id={`${id}-models`}>
                {selected?.models.map((model) => (
                  <option key={model} value={model} />
                ))}
              </datalist>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor={`${id}-official`}>
                {t('modelProbe.manual.officialModel')}
              </Label>
              <Input
                id={`${id}-official`}
                autoComplete='off'
                required
                value={officialModel}
                disabled={probe.isPending}
                onChange={(event) => setOfficialModel(event.target.value)}
                aria-describedby={`${id}-official-note`}
              />
              <p
                id={`${id}-official-note`}
                className='text-muted-foreground text-xs'
              >
                {t('modelProbe.manual.officialModelNote')}
              </p>
            </div>
          </form>
          <p className='bg-muted/40 text-muted-foreground rounded-lg border px-3 py-2.5 text-xs leading-relaxed'>
            {t('modelProbe.manual.caution')}
          </p>
          {failed && (
            <div className='space-y-2'>
              <PanelNotice tone='danger'>
                {t(
                  probeHttpStatus(probe.error) === 403
                    ? 'modelProbe.manual.forbidden'
                    : 'modelProbe.manual.failed'
                )}
              </PanelNotice>
              <RawProbeError detail={detail} />
            </div>
          )}
          {(result || probe.data?.success) && (
            <div className='space-y-3 rounded-lg border p-3' aria-live='polite'>
              <h3 className='text-sm font-semibold'>
                {t(
                  result ? 'modelProbe.manual.result' : 'modelProbe.manual.done'
                )}
              </h3>
              {result && (
                <>
                  <RecordOutcome result={result} hideError={failed} />
                  <dl className='grid grid-cols-2 gap-3'>
                    <RecordField
                      label={t('modelProbe.history.model')}
                      className='col-span-2'
                    >
                      <RecordModels result={result} />
                    </RecordField>
                    <RecordField label={t('modelProbe.history.tokens')}>
                      <RecordTokens result={result} />
                    </RecordField>
                    <RecordField label={t('modelProbe.history.deviation')}>
                      <RecordDeviation result={result} />
                    </RecordField>
                  </dl>
                </>
              )}
            </div>
          )}
        </div>
        <SheetFooter className='shrink-0 flex-row flex-wrap items-center justify-end border-t p-4'>
          <SheetClose
            render={<Button type='button' size='sm' variant='ghost' />}
            onClick={() => {
              goToHistory.current = true
            }}
          >
            {t('modelProbe.manual.viewRecords')}
          </SheetClose>
          <Button type='submit' size='sm' form={id} disabled={!canRun}>
            {probe.isPending ? (
              <LoaderCircle aria-hidden className='motion-safe:animate-spin' />
            ) : (
              <FlaskConical aria-hidden />
            )}
            {t(
              probe.isPending
                ? 'modelProbe.manual.running'
                : 'modelProbe.manual.run'
            )}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
