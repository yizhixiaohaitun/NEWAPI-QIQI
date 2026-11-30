import assert from 'node:assert/strict'
import { test } from 'node:test'

import {
  routingQuerySchema,
  routingUpdateSchema,
  toRoutingPoolQuery,
} from './forms.ts'

const fields = {
  group: 'default',
  model: 'text-model',
  path: '/v1/chat/completions',
  retry: '0',
  excluded: '1, 2',
}
const poolParams = { ...fields, excluded: '1,2' }

test('a lookup without a selection explicitly requests non-streaming samples', () => {
  assert.deepEqual(toRoutingPoolQuery(routingQuerySchema.parse(fields)), {
    ...poolParams,
    experience: 'nonstream',
  })
})

test('either explicit response mode keeps the rest of the query unchanged', () => {
  for (const experience of ['stream', 'nonstream']) {
    const query = routingQuerySchema.parse({ ...fields, experience })
    assert.deepEqual(toRoutingPoolQuery(query), { ...poolParams, experience })
  }
  for (const experience of ['aggregate', 'unknown']) {
    assert.equal(
      routingQuerySchema.safeParse({ ...fields, experience }).success,
      false
    )
  }
})

test('the editor accepts neutral weight zero and rejects a blank weight', () => {
  assert.deepEqual(routingUpdateSchema.parse({ weight: '0', priority: '-1' }), {
    weight: '0',
    priority: '-1',
  })
  assert.equal(
    routingUpdateSchema.safeParse({ weight: '', priority: '-1' }).success,
    false
  )
})
