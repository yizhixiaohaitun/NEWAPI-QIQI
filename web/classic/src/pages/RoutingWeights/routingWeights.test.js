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
import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  REQUEST_PATHS,
  routingChanceLabel,
  routingObservedGrade,
  routingObservedProblems,
  routingQuery,
  routingSmoothnessTier,
  routingWeightUpdate,
} from './routingWeights.js';

const queryFields = {
  group: 'default',
  model: 'text-model',
  path: REQUEST_PATHS[0],
  retry: '',
  excluded: '',
};

test('a lookup without a selection explicitly requests non-streaming samples', () => {
  assert.deepEqual(routingQuery(queryFields).params, {
    ...queryFields,
    retry: '0',
    experience: 'nonstream',
  });
});

test('either explicit response mode keeps the rest of the query unchanged', () => {
  const fields = { ...queryFields, retry: '1', excluded: '2, 3' };
  for (const experience of ['stream', 'nonstream']) {
    assert.deepEqual(routingQuery({ ...fields, experience }).params, {
      ...fields,
      excluded: '2,3',
      experience,
    });
  }
  for (const experience of ['aggregate', 'unknown']) {
    assert.deepEqual(routingQuery({ ...fields, experience }), {
      error: '请选择响应方式',
    });
  }
});

test('the primary tier accepts numeric 0 through 3 but never treats null as 0', () => {
  for (const tier of [0, 1, 2, 3])
    assert.equal(routingSmoothnessTier(tier), tier);
  for (const tier of [null, undefined, '0', -1, 4]) {
    assert.equal(routingSmoothnessTier(tier), null);
  }
});

test('a neutral multiplier is not evidence of smoothness', () => {
  const row = (state, tier = 0, multiplier = 1, reason = 'in_pool') => ({
    reason,
    health: { state, smoothness_tier: tier, multiplier },
  });
  assert.deepEqual(routingObservedGrade(row('full'), true), {
    tier: 0,
    multiplier: 1,
  });
  assert.deepEqual(routingObservedGrade(row('reduced', 2, 0.48), true), {
    tier: 2,
    multiplier: 0.48,
  });
  for (const state of ['no_samples', 'insufficient', 'disabled']) {
    assert.equal(routingObservedGrade(row(state), true), null);
  }
  assert.equal(routingObservedGrade(row('full'), false), null);
  assert.equal(routingObservedGrade(row('full', 0, 1, 'disabled'), true), null);
  assert.equal(
    routingObservedGrade(row('full', 0, 1, 'missing_channel'), true),
    null,
  );
});

test('the observed proportion keeps fractional precision and uses counted attempts', () => {
  assert.deepEqual(
    routingObservedProblems(
      { successes: 5, failures: 2, problem_count: 3, problem_percent: 300 / 7 },
      'en',
    ),
    { percent: '42.86%', count: 3, total: 7 },
  );
  assert.deepEqual(
    routingObservedProblems(
      { successes: 5, failures: 0, problem_count: 0, problem_percent: 0 },
      'en',
    ),
    { percent: '0%', count: 0, total: 5 },
  );
  assert.equal(
    routingObservedProblems(
      { successes: 0, failures: 0, problem_count: 0, problem_percent: 0 },
      'en',
    ),
    null,
  );
  assert.equal(
    routingObservedProblems({ successes: 5, failures: 0 }, 'en'),
    null,
  );
});

test('pool chances keep backend precision and distinguish zero from not in the draw', () => {
  assert.equal(routingChanceLabel('<0.0001'), '<0.0001%');
  assert.equal(routingChanceLabel('0'), '0%');
  assert.equal(routingChanceLabel(null), '—');
});

test('editing preserves neutral weight 0, preference 1, and exact expected values', () => {
  const row = {
    id: 42,
    reason: 'disabled',
    manual_weight: '0',
    manual_priority: '9223372036854775807',
  };
  const expected = {
    id: 42,
    expected_weight: '0',
    expected_priority: row.manual_priority,
  };
  assert.deepEqual(routingWeightUpdate(row, '1', row.manual_priority).payload, {
    ...expected,
    weight: '1',
    priority: row.manual_priority,
  });
  assert.deepEqual(routingWeightUpdate(row, '0', '0').payload, {
    ...expected,
    weight: '0',
    priority: '0',
  });
  assert.equal(
    routingWeightUpdate({ ...row, reason: 'missing_channel' }, '1', '0')
      .payload,
    undefined,
  );
});
