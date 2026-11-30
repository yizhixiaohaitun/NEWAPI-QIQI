/*
Copyright (C) 2025 QuantumNous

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

import React from 'react';
import { Button, Card, Table, Tag, Typography } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { timestamp2string } from '../../helpers';
import {
  FAILURE_REASONS,
  HEALTH_STATES,
  POOL_REASONS,
  ROUTING_EXPERIENCE_LABELS,
  hasEditableRoutingValues,
  routingChanceLabel,
  routingLabel,
  routingObservedGrade,
  routingObservedProblems,
  routingSmoothnessTier,
} from './routingWeights';

const { Text } = Typography;
const EMPTY = '—';
const TIER_COLORS = ['green', 'amber', 'orange', 'red'];

function RoutingValue({ value, source }) {
  const { t } = useTranslation();
  return (
    <div className='break-all tabular-nums'>
      <div>{value || EMPTY}</div>
      {source && value !== source && (
        <Text type='secondary' size='small'>
          {t('选路值：{{value}}', { value: source })}
        </Text>
      )}
    </div>
  );
}

function RoutingSmoothness({ row, adaptiveEnabled }) {
  const { t } = useTranslation();
  const grade = routingObservedGrade(row, adaptiveEnabled);
  const state = adaptiveEnabled ? row.health.state : 'disabled';
  const channelUnavailable =
    row.reason === 'disabled' || row.reason === 'missing_channel';
  return (
    <div className='space-y-1 tabular-nums'>
      {grade?.tier != null ? (
        <Tag color={TIER_COLORS[grade.tier]}>
          {t('流畅档 {{band}}', { band: grade.tier })}
        </Tag>
      ) : (
        <Text size='small' type='secondary'>
          {channelUnavailable ? EMPTY : routingLabel(HEALTH_STATES, state, t)}
        </Text>
      )}
      {grade && (
        <Text size='small' type='secondary' className='block'>
          {t('权重倍率：×{{multiplier}}', { multiplier: grade.multiplier })}
        </Text>
      )}
    </div>
  );
}

function RoutingSamples({ health, streaming }) {
  const { t, i18n } = useTranslation();
  const {
    successes,
    failures,
    failure_reasons,
    last_sample_at,
    slow_start_count,
    stall_count,
    stall_events,
    quick_retry_count,
  } = health;
  const observed = routingObservedProblems(health, i18n.resolvedLanguage);
  const hasBreakdown = [slow_start_count, quick_retry_count].every(
    Number.isInteger,
  );
  const hasStallCounts =
    streaming && observed && (stall_count != null || stall_events != null);
  return (
    <div className='space-y-1 tabular-nums'>
      {observed && (
        <Text strong size='small' className='block'>
          {t('观察问题率：{{percent}}（{{count}}/{{total}}）', observed)}
        </Text>
      )}
      <div>
        {t('{{total}} 次（成功 {{success}} / 失败 {{failure}}）', {
          total: successes + failures,
          success: successes,
          failure: failures,
        })}
      </div>
      {observed && hasBreakdown && (
        <Text size='small' type='secondary' className='block'>
          {t(
            streaming
              ? '首出慢 {{slow}} · 快速可重试错误 {{quick}}'
              : '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}',
            { slow: slow_start_count, quick: quick_retry_count },
          )}
        </Text>
      )}
      {hasStallCounts && (
        <Text size='small' type='secondary' className='block'>
          {stall_count != null && (
            <span className='block'>
              {t('出现停顿的尝试数：{{value}}', { value: stall_count })}
            </span>
          )}
          {stall_events != null && (
            <span className='block'>
              {t('实际停顿次数：{{value}}', { value: stall_events })}
            </span>
          )}
        </Text>
      )}
      {Object.entries(failure_reasons || {}).map(([reason, count]) => (
        <div key={reason}>
          <Text size='small' type='secondary'>
            {t('{{reason}}：{{count}} 次', {
              reason: routingLabel(FAILURE_REASONS, reason, t),
              count,
            })}
          </Text>
        </div>
      ))}
      {last_sample_at != null && (
        <Text size='small' type='secondary'>
          {t('最近采样：{{time}}', { time: timestamp2string(last_sample_at) })}
        </Text>
      )}
    </div>
  );
}

export default function RoutingWeightResults({
  snapshot,
  params,
  writable,
  stale,
  onEdit,
}) {
  const { t } = useTranslation();
  const adaptiveEnabled = snapshot.adaptive_enabled;
  const streaming = params.experience === 'stream';
  const primaryTier = adaptiveEnabled
    ? routingSmoothnessTier(snapshot.smoothness_tier)
    : null;
  const hasManualComparison = snapshot.rows.some(
    (row) => row.baseline_chance_percent != null,
  );
  const columns = [
    {
      title: t('渠道'),
      key: 'channel',
      width: 132,
      render: (_, row) => (
        <div className='break-all'>
          <div>{row.name || EMPTY}</div>
          <Text type='secondary' size='small'>
            #{row.id}
          </Text>
        </div>
      ),
    },
    {
      title: t('候选池状态'),
      key: 'pool',
      width: 144,
      render: (_, row) => (
        <div className='space-y-1'>
          <Tag
            color={
              row.reason === 'recovery_probe'
                ? 'amber'
                : row.in_pool
                  ? 'green'
                  : 'grey'
            }
          >
            {row.in_pool ? t('池内') : t('池外')}
          </Tag>
          {row.reason !== 'in_pool' && (
            <div>
              <Text size='small'>
                {routingLabel(POOL_REASONS, row.reason, t)}
              </Text>
            </div>
          )}
        </div>
      ),
    },
    {
      title: t('流畅档'),
      key: 'smoothness',
      width: 130,
      render: (_, row) => (
        <RoutingSmoothness row={row} adaptiveEnabled={adaptiveEnabled} />
      ),
    },
    {
      title: t('观察样本'),
      dataIndex: 'health',
      width: 238,
      render: (health) => (
        <RoutingSamples health={health} streaming={streaming} />
      ),
    },
    {
      title: t('手工优先级'),
      key: 'priority',
      width: 122,
      render: (_, row) => (
        <RoutingValue
          value={row.reason !== 'missing_channel' ? row.manual_priority : ''}
          source={row.source_priority}
        />
      ),
    },
    {
      title: t('手工权重'),
      key: 'weight',
      width: 114,
      render: (_, row) => (
        <RoutingValue
          value={row.reason !== 'missing_channel' ? row.manual_weight : ''}
          source={row.source_weight}
        />
      ),
    },
    {
      title: t('池内中签率'),
      dataIndex: 'chance_percent',
      width: 160,
      render: (percent, row) => (
        <div className='space-y-1 tabular-nums'>
          <Text strong>{routingChanceLabel(percent)}</Text>
          {row.baseline_chance_percent != null && (
            <Text type='secondary' size='small' className='block'>
              {t('忽略流畅性时：{{value}}', {
                value: routingChanceLabel(row.baseline_chance_percent),
              })}
            </Text>
          )}
        </div>
      ),
    },
    {
      title: t('有效票数'),
      dataIndex: 'tickets',
      width: 98,
      render: (tickets, row) => (
        <span className='break-all tabular-nums'>
          {row.in_pool ? tickets : EMPTY}
        </span>
      ),
    },
  ];

  if (writable) {
    columns.push({
      title: t('操作'),
      key: 'actions',
      width: 86,
      render: (_, row) => (
        <Button
          size='small'
          theme='borderless'
          aria-label={t('调整 {{name}}', { name: row.name || `#${row.id}` })}
          disabled={stale || !hasEditableRoutingValues(row)}
          onClick={() => onEdit(row)}
        >
          {t('编辑')}
        </Button>
      ),
    });
  }

  const details = [
    [t('实际分组'), params.group],
    [t('原始模型'), params.model],
    [t('请求路径'), params.path],
    [t('响应方式'), t(ROUTING_EXPERIENCE_LABELS[params.experience])],
    [t('匹配模型'), snapshot.matched_model || EMPTY],
    [t('重试序号'), params.retry],
    [t('已排除渠道'), params.excluded || EMPTY],
    [t('观察节点'), snapshot.node || EMPTY],
    [t('选路来源'), snapshot.memory_cache ? t('内存缓存') : t('数据库能力表')],
    [t('观察时间'), timestamp2string(snapshot.observed_at)],
    [t('节点启动时间'), timestamp2string(snapshot.node_started_at)],
  ];

  return (
    <Card className='min-w-0'>
      <div className='mb-4 space-y-3'>
        <div className='flex flex-wrap items-center gap-x-4 gap-y-2'>
          <h2 className='text-base font-semibold'>{t('路由池快照')}</h2>
          <Tag color={adaptiveEnabled ? 'green' : 'grey'}>
            {adaptiveEnabled ? t('自动分流已开启') : t('自动分流关闭')}
          </Tag>
          <Text size='small'>
            {t('主选流畅档：{{band}}', { band: primaryTier ?? EMPTY })}
          </Text>
          <Text size='small'>
            {t('主池手工优先级：{{value}}', {
              value: snapshot.priority ?? EMPTY,
            })}
          </Text>
          <Text size='small'>
            {t('池内总票数：{{value}}', { value: snapshot.total_tickets })}
          </Text>
          {adaptiveEnabled && (
            <Text size='small' type='secondary'>
              {t(
                '每路最近 {{size}} 次尝试，至少 {{minimum}} 个样本才评估流畅性',
                {
                  size: snapshot.window_size,
                  minimum: snapshot.minimum_samples,
                },
              )}
            </Text>
          )}
        </div>
        <dl className='grid grid-cols-2 gap-x-4 gap-y-2 lg:grid-cols-3 2xl:grid-cols-5'>
          {details.map(([label, value]) => (
            <div key={label} className='min-w-0'>
              <dt>
                <Text type='secondary' size='small'>
                  {label}
                </Text>
              </dt>
              <dd className='m-0 break-words'>
                <Text size='small'>{value}</Text>
              </dd>
            </div>
          ))}
        </dl>
        {adaptiveEnabled && (
          <Text type='secondary' size='small' className='block'>
            {t(
              '先按流畅档选主池，同档先比手工优先级。权重 0 仍可获得有效票；其他条件相同，权重 1 更容易中签。',
            )}{' '}
            {t('流畅档 0 最优，3 最差；无样本或样本不足不代表健康。')}
          </Text>
        )}
        <Text type='secondary' size='small' className='block'>
          {t(
            '一次尝试遇到多个问题只计一次。问题率是近期观察结果，不是预测值。',
          )}{' '}
          {t(
            '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。',
          )}
        </Text>
        {hasManualComparison && (
          <Text type='secondary' size='small' className='block'>
            {t(
              '“忽略流畅性”是对同一批候选渠道的手工对照，不代表关闭自动分流后的结果。',
            )}
          </Text>
        )}
        {stale && (
          <Text type='warning' size='small' className='block' role='status'>
            {t('查询条件已更改，以下仍是上次查询的结果。')}
          </Text>
        )}
        {!adaptiveEnabled && !snapshot.memory_cache && (
          <Text size='small' type='secondary' className='block'>
            {t('旧数据库模式下，同权渠道排序可能随查询返回顺序变化。')}
          </Text>
        )}
        {snapshot.total_tickets === '0' && (
          <Text type='secondary' size='small' className='block'>
            {t('本次条件下没有可抽取的票。')}
          </Text>
        )}
      </div>
      <Table
        size='small'
        rowKey='id'
        columns={columns}
        dataSource={snapshot.rows}
        scroll={{
          x: columns.reduce((width, column) => width + column.width, 0),
        }}
        pagination={{ pageSize: 20, hideOnSinglePage: true }}
        empty={t('没有匹配的渠道')}
      />
    </Card>
  );
}
