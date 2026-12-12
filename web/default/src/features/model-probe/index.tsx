/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import './model-probe-i18n'
import { queryOptions, useQuery } from '@tanstack/react-query'
import { ExternalLink, RefreshCw } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button, buttonVariants } from '@/components/ui/button'
import { cn } from '@/lib/utils'

import {
  channelsQueryKey,
  getLiveSettings,
  getProbeHistory,
  historyQueryKey,
  historyRefreshSeconds,
  listProbeChannels,
  settingsQueryKey,
} from './api'
import { ManualProbeSheet } from './components/ManualProbeSheet'
import { MonitorSettings } from './components/MonitorSettings'
import { ProbeHistoryPanel } from './components/ProbeHistoryPanel'
import { ProbeOverview, type LiveState } from './components/ProbeOverview'
import { supportsLiveHistory } from './payloads'
import type { ProbeSource } from './types'

function historyOptions(source: ProbeSource) {
  return queryOptions({
    queryKey: [...historyQueryKey, source],
    queryFn: ({ signal }) => getProbeHistory(source, signal),
    refetchInterval: historyRefreshSeconds * 1_000,
    refetchIntervalInBackground: false,
    retry: false,
  })
}

export function ModelProbeDashboard({
  showNewWindow = false,
}: {
  showNewWindow?: boolean
}) {
  const { t } = useTranslation()
  const historyHeading = useRef<HTMLHeadingElement>(null)
  const [source, setSource] = useState<ProbeSource>('all')
  const settings = useQuery({
    queryKey: settingsQueryKey,
    queryFn: ({ signal }) => getLiveSettings(signal),
    retry: false,
    staleTime: 30_000,
  })
  const channels = useQuery({
    queryKey: channelsQueryKey,
    queryFn: ({ signal }) => listProbeChannels(signal),
    retry: false,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  })
  const allHistory = useQuery(historyOptions('all'))
  const liveHistorySupported = supportsLiveHistory(allHistory.data)
  const liveHistory = useQuery({
    ...historyOptions('live'),
    enabled: source === 'live' || liveHistorySupported,
  })
  const activeHistory = useQuery({
    ...historyOptions('active'),
    enabled: source === 'active',
  })
  const history = { all: allHistory, live: liveHistory, active: activeHistory }[
    source
  ]
  const channelList = channels.data ?? []
  const refreshing =
    settings.isFetching ||
    channels.isFetching ||
    history.isFetching ||
    allHistory.isFetching ||
    liveHistory.isFetching
  const legacy =
    settings.data === null && !!allHistory.data && !liveHistorySupported
  const canClear =
    !!settings.data &&
    !settings.isError &&
    !allHistory.isError &&
    liveHistorySupported
  let liveState: LiveState = 'unavailable'
  if (settings.isPending) liveState = 'loading'
  else if (settings.data && !settings.isError) {
    liveState = settings.data.enabled ? 'on' : 'off'
  }

  const showHistory = (next: ProbeSource) => {
    setSource(next)
    historyHeading.current?.scrollIntoView({ block: 'start' })
    historyHeading.current?.focus({ preventScroll: true })
  }
  const refresh = () => {
    void settings.refetch()
    void channels.refetch()
    void allHistory.refetch()
    if (source === 'live' || liveHistorySupported) void liveHistory.refetch()
    if (source === 'active') void activeHistory.refetch()
  }

  return (
    <div className='@container/probe mx-auto w-full max-w-screen-2xl min-w-0 space-y-6 px-3 py-4 sm:px-5 md:space-y-8 md:px-6 md:py-6'>
      <ProbeOverview
        liveState={liveState}
        history={allHistory.data}
        recentHistory={
          liveHistory.isSuccess &&
          (liveHistorySupported || supportsLiveHistory(liveHistory.data))
            ? liveHistory.data
            : undefined
        }
        recentLoading={liveHistorySupported && liveHistory.isPending}
        loading={allHistory.isPending}
        hasError={allHistory.isError}
        legacy={legacy}
        onShowLive={() => showHistory('live')}
      >
        <Button
          type='button'
          variant='outline'
          onClick={refresh}
          disabled={refreshing}
        >
          <RefreshCw
            aria-hidden
            className={cn(refreshing && 'motion-safe:animate-spin')}
          />
          {t('modelProbe.refresh')}
        </Button>
        <ManualProbeSheet
          channels={channelList}
          channelsLoading={channels.isPending}
          channelsError={channels.isError}
          onRetryChannels={() => void channels.refetch()}
          onViewRecords={() => showHistory('active')}
        />
        {showNewWindow && (
          <a
            className={buttonVariants({ variant: 'outline' })}
            href='/model-probe-dashboard'
            target='_blank'
            rel='noopener noreferrer'
          >
            <ExternalLink aria-hidden />
            {t('modelProbe.openWindow')}
          </a>
        )}
      </ProbeOverview>
      <MonitorSettings
        persisted={settings.data}
        loading={settings.isPending}
        checking={settings.isFetching}
        hasError={settings.isError}
        onRetrySettings={() => void settings.refetch()}
        channels={channelList}
        channelsLoading={channels.isPending}
        channelsError={channels.isError}
        onRetryChannels={() => void channels.refetch()}
      />
      <ProbeHistoryPanel
        headingRef={historyHeading}
        source={source}
        onSourceChange={setSource}
        history={history.data}
        updatedAt={history.dataUpdatedAt}
        loading={history.isPending}
        hasError={history.isError}
        onRetry={() => void history.refetch()}
        canClear={canClear}
        showClearUnsupported={
          legacy ||
          (!!settings.data && !!allHistory.data && !liveHistorySupported)
        }
        legacy={legacy}
      />
    </div>
  )
}
