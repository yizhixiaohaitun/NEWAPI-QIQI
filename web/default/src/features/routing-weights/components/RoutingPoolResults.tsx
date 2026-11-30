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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'

import { routingExperienceLabels } from '../lib/forms'
import type { RoutingPool, RoutingPoolQuery, RoutingRow } from '../types'

const reasonLabels = {
  in_pool: 'In the selected tier',
  recovery_probe: 'Recovery probe',
  worse_smoothness: 'Lower smoothness band',
  retry_skipped_smoothness: 'Earlier smoothness band skipped on retry',
  not_matched: 'Model did not match',
  path_mismatch: 'Path not supported',
  other_priority: 'Different priority tier',
  excluded: 'Excluded for this request',
  disabled: 'Channel disabled',
  no_tickets: 'Zero tickets in this tier',
  single_candidate: 'Only channel with tickets',
  missing_channel: 'Channel record missing',
} satisfies Record<RoutingRow['reason'], string>

const healthLabels = {
  disabled: 'Adaptive routing off',
  no_samples: 'No current samples',
  insufficient: 'Not enough samples',
  full: 'No deduction',
  reduced: 'Tickets reduced',
} satisfies Record<RoutingRow['health']['state'], string>

const failureLabels: Record<string, string> = {
  first_byte_timeout: 'First-byte timeout',
  rate_limited: 'HTTP 429 rate limit',
  upstream_5xx: 'Upstream HTTP 5xx',
  transport: 'Upstream request transport error',
  response_read: 'Response read error',
  stream: 'Stream read error',
  asset_request: 'Asset request or proxy setup error',
  unknown: 'Unclassified failure',
}

type RoutingPoolResultsProps = {
  pool: RoutingPool
  scope: RoutingPoolQuery
  editable: boolean
  stale: boolean
  onEdit: (row: RoutingRow) => void
}

export function RoutingPoolResults(props: RoutingPoolResultsProps) {
  const { t } = useTranslation()
  const { pool, scope } = props
  const streaming = scope.experience === 'stream'
  const ticketed = pool.rows.filter((row) => row.in_pool && row.tickets !== '0')
  const hasDeduction =
    pool.adaptive_enabled && ticketed.some((row) => row.health.multiplier < 1)
  const sameChance = ticketed.every(
    (row) => row.chance_percent === row.baseline_chance_percent
  )
  const equalMultipliers = ticketed.every(
    (row) => row.health.multiplier === ticketed[0]?.health.multiplier
  )

  return (
    <section
      className='bg-card overflow-hidden rounded-xl border'
      aria-labelledby='routing-current-pool'
    >
      <div className='space-y-3 border-b p-4 md:p-5'>
        <div className='flex flex-wrap items-start justify-between gap-3'>
          <div className='min-w-0 space-y-1'>
            <h2 id='routing-current-pool' className='text-base font-semibold'>
              {t('Pool snapshot')}
            </h2>
            <p className='text-muted-foreground text-xs break-all'>
              {scope.group} · {scope.model} · {scope.path} · {t('Retry')}{' '}
              {scope.retry || '0'}
              {scope.excluded &&
                ` · ${t('Excluded channel IDs')}: ${scope.excluded}`}
            </p>
          </div>
          <div className='flex flex-wrap items-center gap-1.5'>
            <Badge variant={pool.adaptive_enabled ? 'default' : 'secondary'}>
              {t(
                pool.adaptive_enabled
                  ? 'Adaptive routing on'
                  : 'Adaptive routing off'
              )}
            </Badge>
            <Badge variant='outline'>
              {t(pool.memory_cache ? 'Memory cache' : 'Database')}
            </Badge>
          </div>
        </div>
        <dl className='flex flex-wrap gap-x-6 gap-y-2 text-sm tabular-nums'>
          <div>
            <dt className='text-muted-foreground text-xs'>
              {t('Response mode')}
            </dt>
            <dd>{t(routingExperienceLabels[scope.experience])}</dd>
          </div>
          <div>
            <dt className='text-muted-foreground text-xs'>
              {t('Current node')}
            </dt>
            <dd className='break-all'>{pool.node || '—'}</dd>
          </div>
          <div>
            <dt className='text-muted-foreground text-xs'>
              {t('Process started')}
            </dt>
            <dd>
              {pool.node_started_at
                ? new Date(pool.node_started_at * 1000).toLocaleString()
                : '—'}
            </dd>
          </div>
          <div>
            <dt className='text-muted-foreground text-xs'>
              {t('Snapshot time')}
            </dt>
            <dd>{new Date(pool.observed_at * 1000).toLocaleString()}</dd>
          </div>
          <div>
            <dt className='text-muted-foreground text-xs'>
              {t(
                pool.adaptive_enabled
                  ? 'Primary manual priority'
                  : 'Selected priority'
              )}
            </dt>
            <dd>{pool.priority ?? '—'}</dd>
          </div>
          {pool.adaptive_enabled && pool.smoothness_tier != null && (
            <div>
              <dt className='text-muted-foreground text-xs'>
                {t('Primary smoothness band (0 is best)')}
              </dt>
              <dd>{pool.smoothness_tier}</dd>
            </div>
          )}
          <div>
            <dt className='text-muted-foreground text-xs'>
              {t('Channels with tickets')}
            </dt>
            <dd>{ticketed.length}</dd>
          </div>
          <div>
            <dt className='text-muted-foreground text-xs'>
              {t('Total tickets')}
            </dt>
            <dd>{pool.total_tickets}</dd>
          </div>
          {pool.matched_model !== scope.model && (
            <div>
              <dt className='text-muted-foreground text-xs'>
                {t('Matched model after normalization')}
              </dt>
              <dd className='break-all'>{pool.matched_model}</dd>
            </div>
          )}
        </dl>
        <div className='bg-muted/60 space-y-1 rounded-lg p-3 text-sm'>
          <p>
            <strong>{t('Theoretical in-pool chance')}</strong>
            {' · '}
            {t(
              'Tickets divided by total pool tickets; not actual traffic share. Affinity and pinned channels can skip the draw. Auto group, retry and racing behavior also affect actual traffic.'
            )}
          </p>
          {props.stale && (
            <p role='status'>
              {t('Conditions changed. Run the lookup again before editing.')}
            </p>
          )}
          {!pool.adaptive_enabled && !pool.memory_cache && (
            <p>
              {t(
                'With legacy database routing, tied weights use the order returned by the database.'
              )}
            </p>
          )}
          {ticketed.length === 0 && (
            <p>{t('No channels have tickets under these conditions.')}</p>
          )}
          {ticketed.length === 1 && (
            <p>
              {t(
                'Only one channel has tickets: reducing its tickets cannot change its 100% chance in this pool.'
              )}
            </p>
          )}
          {ticketed.length > 1 &&
            hasDeduction &&
            equalMultipliers &&
            sameChance && (
              <p>
                {t(
                  'All ticketed channels were reduced by the same multiplier, so their displayed chances did not change.'
                )}
              </p>
            )}
          {!props.editable && (
            <p>
              {t(
                'Routing settings are read-only without channel write permission.'
              )}
            </p>
          )}
          {pool.adaptive_enabled && (
            <p>
              {t(
                'Smoothness comes first. Within a band, manual priority selects the main pool, then weight 1 has twice the base tickets of neutral weight 0.'
              )}
            </p>
          )}
        </div>
      </div>
      {pool.rows.length === 0 && (
        <p className='text-muted-foreground px-4 py-4 text-sm'>
          {t('No channel records found for this group and model.')}
        </p>
      )}
      {pool.rows.length > 0 && (
        <div
          className='overflow-x-auto'
          tabIndex={0}
          role='region'
          aria-label={t('Routing weight details')}
        >
          <table className='w-full min-w-[58rem] text-left text-sm'>
            <thead className='bg-muted/40 text-muted-foreground text-xs'>
              <tr>
                {[
                  t('Channel'),
                  t('Manual weight / priority'),
                  t('Health multiplier'),
                  t('Effective tickets'),
                  t('Theoretical in-pool chance'),
                  t('Samples and diagnosis'),
                  t('Action'),
                ].map((label) => (
                  <th key={label} scope='col' className='px-4 py-3 font-medium'>
                    {label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {pool.rows.map((row) => (
                <RoutingResultRow
                  key={row.id}
                  row={row}
                  streaming={streaming}
                  total={pool.total_tickets}
                  editable={props.editable}
                  stale={props.stale}
                  onEdit={props.onEdit}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
      <details className='text-muted-foreground border-t px-4 py-3 text-xs md:px-5'>
        <summary className='cursor-pointer text-sm'>
          {t('How to read the multiplier')}
        </summary>
        <p className='mt-2'>
          {t(
            streaming
              ? 'Frequent slow starts and stalls reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.'
              : 'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.'
          )}
        </p>
        <p className='mt-1'>
          {t(
            'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.',
            { size: pool.window_size, min: pool.minimum_samples }
          )}
        </p>
        <p className='mt-1'>
          {t(
            'An attempt with multiple problems counts once in the issue rate. This is recent history, not a forecast.'
          )}{' '}
          {t(
            'Only recorded outcomes are counted. This does not include ignored attempts, async tasks, or every racing lane; no original error text is stored here.'
          )}
        </p>
      </details>
    </section>
  )
}

type RoutingResultRowProps = Pick<
  RoutingPoolResultsProps,
  'editable' | 'stale' | 'onEdit'
> & { row: RoutingRow; streaming: boolean; total: string }

function RoutingResultRow(props: RoutingResultRowProps) {
  const { t } = useTranslation()
  const { row } = props
  const chance = row.chance_percent
  const {
    successes,
    failures: failedAttempts,
    problem_count,
    problem_percent,
    slow_start_count,
    stall_count,
    stall_events,
    quick_retry_count,
  } = row.health
  const totalAttempts = successes + failedAttempts
  const hasProblemRate =
    totalAttempts > 0 &&
    Number.isInteger(problem_count) &&
    Number.isFinite(problem_percent)
  const hasBreakdown = [slow_start_count, quick_retry_count].every(
    Number.isInteger
  )
  const hasStallCounts =
    props.streaming &&
    hasProblemRate &&
    (stall_count != null || stall_events != null)
  const failures = Object.entries(row.health.failure_reasons)
  const differentSource =
    row.manual_weight !== '' &&
    (row.manual_weight !== row.source_weight ||
      row.manual_priority !== row.source_priority)
  return (
    <tr className='hover:bg-muted/30 border-t align-top'>
      <th scope='row' className='min-w-36 px-4 py-3 font-medium'>
        <span className='block max-w-56 break-words'>
          {row.name || `#${row.id}`}
        </span>
        <div className='mt-1 flex flex-wrap items-center gap-1.5'>
          <span className='text-muted-foreground text-xs font-normal'>
            #{row.id}
          </span>
          <Badge variant={row.in_pool ? 'secondary' : 'outline'}>
            {t(row.in_pool ? 'In pool' : 'Out of pool')}
          </Badge>
        </div>
        {row.reason !== 'in_pool' && (
          <span className='text-muted-foreground mt-1 block text-xs font-normal'>
            {t(reasonLabels[row.reason])}
          </span>
        )}
      </th>
      <td className='px-4 py-3 tabular-nums'>
        {row.manual_weight || '—'} / {row.manual_priority || '—'}
        {differentSource && (
          <span className='text-muted-foreground block text-xs'>
            {t('Used by selector')}: {row.source_weight} / {row.source_priority}
          </span>
        )}
      </td>
      <td className='px-4 py-3 tabular-nums'>
        <span
          className={
            row.health.state === 'reduced'
              ? 'text-destructive font-semibold'
              : undefined
          }
        >
          ×{row.health.multiplier.toFixed(2)}
        </span>
        <span className='text-muted-foreground block text-xs'>
          {t(healthLabels[row.health.state])}
        </span>
        {row.health.smoothness_tier != null &&
          ['full', 'reduced'].includes(row.health.state) && (
            <span className='text-muted-foreground block text-xs'>
              {t('Smoothness band {{band}}', {
                band: row.health.smoothness_tier,
              })}
            </span>
          )}
      </td>
      <td className='px-4 py-3 tabular-nums'>
        {row.in_pool ? row.tickets : '—'}
      </td>
      <td className='min-w-36 px-4 py-3 tabular-nums'>
        {chance === null ? (
          '—'
        ) : (
          <>
            <span className='text-base font-semibold'>{chance}%</span>
            <span className='text-muted-foreground ml-1.5 inline-block text-xs'>
              {row.tickets}/{props.total}
            </span>
            <progress
              aria-hidden='true'
              className='accent-primary block h-1 w-24 max-w-full'
              max={100}
              value={Number(chance.replace(/^[<>]/, ''))}
            />
            {row.baseline_chance_percent != null &&
              row.baseline_chance_percent !== chance && (
                <span className='text-muted-foreground block pt-1 text-xs'>
                  {t('Ignoring smoothness')}: {row.baseline_chance_percent}%
                </span>
              )}
          </>
        )}
      </td>
      <td className='px-4 py-3'>
        <div className='whitespace-nowrap tabular-nums'>
          {t('{{success}} successful / {{failure}} failed', {
            success: successes,
            failure: failedAttempts,
          })}
        </div>
        <div className='mt-1 text-xs tabular-nums'>
          {hasProblemRate && (
            <div className='font-medium'>
              {t('Observed issue rate: {{rate}}% ({{affected}}/{{total}})', {
                rate: Number(problem_percent.toFixed(1)),
                affected: problem_count,
                total: totalAttempts,
              })}
            </div>
          )}
          {hasProblemRate && hasBreakdown && (
            <div className='text-muted-foreground'>
              {t(
                props.streaming
                  ? 'Slow starts: {{slow}} · fast retryable errors: {{quick}}'
                  : 'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}',
                { slow: slow_start_count, quick: quick_retry_count }
              )}
            </div>
          )}
          {hasStallCounts && (
            <div className='text-muted-foreground'>
              {stall_count != null && (
                <div>
                  {t('Attempts with stalls: {{value}}', { value: stall_count })}
                </div>
              )}
              {stall_events != null && (
                <div>
                  {t('Actual stall events: {{value}}', { value: stall_events })}
                </div>
              )}
            </div>
          )}
        </div>
        <span className='text-muted-foreground block text-xs'>
          {t('Last sample')}:{' '}
          {row.health.last_sample_at
            ? new Date(row.health.last_sample_at * 1000).toLocaleString()
            : '—'}
        </span>
        {failures.length > 0 && (
          <details open className='text-muted-foreground mt-1 text-xs'>
            <summary className='cursor-pointer'>
              {t('Recorded failure categories')}
            </summary>
            <ul className='mt-1 space-y-0.5'>
              {failures.map(([reason, count]) => (
                <li key={reason}>
                  {t(failureLabels[reason] ?? failureLabels.unknown)} ×{count}
                </li>
              ))}
            </ul>
          </details>
        )}
      </td>
      <td className='px-4 py-3'>
        <Button
          size='sm'
          variant='outline'
          onClick={() => props.onEdit(row)}
          disabled={
            !props.editable || props.stale || row.reason === 'missing_channel'
          }
          aria-label={`${t('Adjust')} ${row.name || `#${row.id}`}`}
        >
          {t('Adjust')}
        </Button>
      </td>
    </tr>
  )
}
