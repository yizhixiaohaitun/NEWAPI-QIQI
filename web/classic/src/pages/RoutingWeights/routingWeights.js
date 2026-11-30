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

export const ROUTING_WEIGHTS_URL = '/api/channel/routing_weights';
export const DEFAULT_ROUTING_EXPERIENCE = 'nonstream';

export const ROUTING_EXPERIENCE_LABELS = {
  stream: '流式响应（路由查询）',
  nonstream: '非流式',
};

export const REQUEST_PATHS = [
  '/v1/chat/completions',
  '/v1/responses',
  '/v1/messages',
  '/v1/embeddings',
  '/v1/images/generations',
  '/v1/audio/speech',
  '/v1/audio/transcriptions',
];

export const POOL_REASONS = {
  in_pool: '当前候选池',
  recovery_probe: '恢复探测',
  worse_smoothness: '流畅性较差，本轮未入选',
  retry_skipped_smoothness: '本次重试跳过了之前的流畅档',
  single_candidate: '唯一有票渠道',
  no_tickets: '零票数',
  excluded: '已排除',
  other_priority: '不在本次选中的优先级层',
  not_matched: '未匹配选路模型',
  path_mismatch: '请求路径不匹配',
  disabled: '渠道已禁用',
  missing_channel: '渠道记录不存在',
};

export const HEALTH_STATES = {
  no_samples: '无样本',
  insufficient: '样本不足',
  reduced: '已降权',
  full: '未降权',
  disabled: '自动分流关闭',
};

export const FAILURE_REASONS = {
  first_byte_timeout: '首字节超时',
  rate_limited: '限流',
  upstream_5xx: '上游 5xx',
  transport: '传输错误',
  response_read: '响应读取错误',
  stream: '流式响应错误',
  asset_request: '资产请求失败',
  unknown: '未知失败',
};

export function routingChannelPermissions(self) {
  const channel = self?.permissions?.admin_permissions?.channel;
  return {
    read: channel?.read === true,
    write: channel?.write === true,
  };
}

// The management endpoint uses integer strings for values that may exceed
// Number.MAX_SAFE_INTEGER. Never round them through a JS Number.
const MAX_INT64 = 9223372036854775807n;
const MIN_INT64 = -9223372036854775808n;
const MAX_WEIGHT = 2147483647n;
const byteLength = (value) => new TextEncoder().encode(value).length;

function decimalInRange(value, min, max) {
  const pattern = min >= 0n ? /^\d+$/ : /^-?\d+$/;
  if (typeof value !== 'string' || !pattern.test(value)) return null;
  const integer = BigInt(value);
  return integer >= min && integer <= max ? integer.toString() : null;
}

export function routingQuery({
  group,
  model,
  path,
  retry,
  excluded,
  experience = DEFAULT_ROUTING_EXPERIENCE,
}) {
  if (!group || group === 'auto' || byteLength(group) > 255) {
    return { error: '请选择实际分组' };
  }
  // Do not normalize the model name: health uses the exact original name,
  // and matching-model fallback is decided by the selector on the server.
  if (!model?.trim() || byteLength(model) > 255) {
    return { error: '请填写有效的原始模型名' };
  }
  if (
    !path?.startsWith('/') ||
    byteLength(path) > 2048 ||
    /[?#\r\n]/.test(path)
  ) {
    return { error: '请填写不含查询参数的请求路径' };
  }
  const retryValue = decimalInRange(retry.trim() || '0', 0n, MAX_INT64);
  if (retryValue === null) {
    return { error: '重试序号必须是非负整数' };
  }
  let excludedValue = '';
  if (excluded.trim()) {
    const parts = excluded.split(',');
    if (parts.length > 100 || byteLength(excluded) > 2048) {
      return { error: '一次最多可排除一百个渠道' };
    }
    const ids = parts.map((part) => decimalInRange(part.trim(), 1n, MAX_INT64));
    if (ids.some((id) => id === null)) {
      return { error: '排除渠道请填写用逗号分隔的正整数编号' };
    }
    excludedValue = [...new Set(ids)].join(',');
  }
  if (
    !Object.prototype.hasOwnProperty.call(ROUTING_EXPERIENCE_LABELS, experience)
  ) {
    return { error: '请选择响应方式' };
  }
  return {
    params: {
      group,
      model,
      path,
      retry: retryValue,
      excluded: excludedValue,
      experience,
    },
  };
}

export function hasEditableRoutingValues(row) {
  return (
    row.reason !== 'missing_channel' &&
    Number.isSafeInteger(row.id) &&
    row.id > 0 &&
    typeof row.manual_weight === 'string' &&
    /^\d+$/.test(row.manual_weight) &&
    typeof row.manual_priority === 'string' &&
    /^-?\d+$/.test(row.manual_priority)
  );
}

export function routingWeightUpdate(row, weight, priority) {
  if (!hasEditableRoutingValues(row)) {
    return { error: '请刷新后再修改渠道权重' };
  }
  const newWeight = decimalInRange(weight.trim(), 0n, MAX_WEIGHT);
  if (newWeight === null) {
    return { error: '权重必须是 0 到 2147483647 之间的整数' };
  }
  const newPriority = decimalInRange(priority.trim(), MIN_INT64, MAX_INT64);
  if (newPriority === null) {
    return { error: '优先级必须在有符号六十四位整数范围内' };
  }
  if (newWeight === row.manual_weight && newPriority === row.manual_priority) {
    return { error: '权重和优先级未改变' };
  }
  return {
    payload: {
      id: row.id,
      weight: newWeight,
      priority: newPriority,
      expected_weight: row.manual_weight,
      expected_priority: row.manual_priority,
    },
  };
}

export function routingSmoothnessTier(tier) {
  return Number.isInteger(tier) && tier >= 0 && tier <= 3 ? tier : null;
}

export function routingObservedGrade({ health, reason }, adaptiveEnabled) {
  if (
    !adaptiveEnabled ||
    reason === 'disabled' ||
    reason === 'missing_channel' ||
    (health.state !== 'full' && health.state !== 'reduced')
  ) {
    return null;
  }
  return {
    tier: routingSmoothnessTier(health.smoothness_tier),
    multiplier: health.multiplier,
  };
}

export function routingObservedProblems(health, language) {
  const total = health.successes + health.failures;
  const { problem_count: count, problem_percent: percent } = health;
  if (!(total > 0) || !Number.isInteger(count) || !Number.isFinite(percent)) {
    return null;
  }
  return {
    count,
    total,
    percent: new Intl.NumberFormat(language, {
      style: 'percent',
      maximumFractionDigits: 2,
    }).format(percent / 100),
  };
}

export function routingChanceLabel(percent) {
  return percent == null ? '—' : `${percent}%`;
}

export function routingLabel(labels, key, t) {
  return Object.prototype.hasOwnProperty.call(labels, key)
    ? t(labels[key])
    : key || '—';
}
