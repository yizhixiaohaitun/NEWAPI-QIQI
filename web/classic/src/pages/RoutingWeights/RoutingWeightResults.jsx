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
  hasEditableRoutingValues,
  routingChanceLabel,
  routingLabel,
} from './routingWeights';

const { Text } = Typography;
const EMPTY = '—';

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

function RoutingSamples({ health }) {
  const { t } = useTranslation();
  const { successes, failures, failure_reasons, last_sample_at } = health;
  return (
    <div className='space-y-1'>
      <div>
        {t('{{total}} 次（成功 {{success}} / 失败 {{failure}}）', {
          total: successes + failures,
          success: successes,
          failure: failures,
        })}
      </div>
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
  const tier = snapshot.rows.filter((row) => row.in_pool);
  const ticketed = tier.filter((row) => row.tickets !== '0');
  const zeroBase =
    snapshot.adaptive_enabled &&
    tier.length > 0 &&
    tier.every((row) => row.source_weight === '0');
  const sameDeduction =
    ticketed.length > 1 &&
    ticketed[0].health.multiplier < 1 &&
    ticketed.every(
      (row) =>
        row.health.multiplier === ticketed[0].health.multiplier &&
        row.chance_percent === row.baseline_chance_percent,
    );
  const columns = [
    {
      title: t('渠道'),
      key: 'channel',
      width: 150,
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
      title: t('手工权重'),
      key: 'weight',
      width: 115,
      render: (_, row) => (
        <RoutingValue
          value={row.reason !== 'missing_channel' ? row.manual_weight : ''}
          source={row.source_weight}
        />
      ),
    },
    {
      title: t('手工优先级'),
      key: 'priority',
      width: 148,
      render: (_, row) => (
        <RoutingValue
          value={row.reason !== 'missing_channel' ? row.manual_priority : ''}
          source={row.source_priority}
        />
      ),
    },
    {
      title: t('健康倍率'),
      key: 'multiplier',
      width: 116,
      render: (_, { health }) => (
        <>
          <div className='tabular-nums'>×{health.multiplier}</div>
          <Text type='secondary' size='small'>
            {routingLabel(HEALTH_STATES, health.state, t)}
          </Text>
        </>
      ),
    },
    {
      title: t('有效票数'),
      dataIndex: 'tickets',
      width: 110,
      render: (tickets) => (
        <span className='break-all tabular-nums'>{tickets}</span>
      ),
    },
    {
      title: t('池内中签率'),
      dataIndex: 'chance_percent',
      width: 158,
      render: (percent, row) => (
        <div className='space-y-1 tabular-nums'>
          <Text strong>{routingChanceLabel(percent)}</Text>
          {row.baseline_chance_percent != null && (
            <Text type='secondary' size='small' className='block'>
              {t('健康扣票前: {{value}}', {
                value: routingChanceLabel(row.baseline_chance_percent),
              })}
            </Text>
          )}
        </div>
      ),
    },
    {
      title: t('候选池状态'),
      key: 'pool',
      width: 148,
      render: (_, row) => (
        <div className='space-y-1'>
          <Tag color={row.in_pool ? 'green' : 'grey'}>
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
      title: t('观察样本'),
      dataIndex: 'health',
      width: 218,
      render: (health) => <RoutingSamples health={health} />,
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
          <Tag color={snapshot.adaptive_enabled ? 'green' : 'grey'}>
            {snapshot.adaptive_enabled
              ? t('自动分流已开启')
              : t('自动分流关闭')}
          </Tag>
          <Text size='small'>
            {t('当前池优先级：{{value}}', {
              value: snapshot.priority ?? EMPTY,
            })}
          </Text>
          <Text size='small'>
            {t('池内总票数：{{value}}', { value: snapshot.total_tickets })}
          </Text>
          <Text size='small' type='secondary'>
            {t('样本窗口 {{size}}，至少 {{minimum}} 次才降权', {
              size: snapshot.window_size,
              minimum: snapshot.minimum_samples,
            })}
          </Text>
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
        <Text type='secondary' size='small' className='block'>
          {t(
            '观察样本仅统计当前节点按原始模型记录的结果；资产请求失败不一定来自上游。',
          )}
        </Text>
        {stale && (
          <Text type='warning' size='small' className='block' role='status'>
            {t('查询条件已更改，以下仍是上次查询的结果。')}
          </Text>
        )}
        {!snapshot.adaptive_enabled && !snapshot.memory_cache && (
          <Text size='small' type='secondary' className='block'>
            {t('旧数据库模式下，同权渠道排序可能随查询返回顺序变化。')}
          </Text>
        )}
        {[
          zeroBase &&
            '同层手工权重全为 0 时，基础权重按 1 计，健康倍率不同仍会有中签率差异。',
          snapshot.adaptive_enabled &&
            ticketed.length === 1 &&
            '只有一个渠道有票；即使扣票，该渠道的池内中签率仍是 100%。',
          sameDeduction && '同层有票渠道都按相同倍率扣票，因此中签率没有变化。',
          snapshot.total_tickets === '0' && '本次条件下没有可抽取的票。',
        ]
          .filter(Boolean)
          .map((message) => (
            <Text key={message} type='secondary' size='small' className='block'>
              {t(message)}
            </Text>
          ))}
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
