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
import { createInstance } from 'i18next';
import { readFileSync } from 'node:fs';

test('tool-turn explanation is visible and translated independently in Chinese and English', async () => {
  globalThis.window = { location: { search: '', hash: '', pathname: '/' } };
  const { tokenRequestCompatibilityTranslations: translations } = await import('./token-request-compatibility.js');
  const explanation = Object.keys(translations.en).find((key) => key.startsWith('For an upstream rejection containing the exact'));
  assert.ok(explanation);
  const modal = readFileSync(new URL('../components/table/tokens/modals/EditTokenModal.jsx', import.meta.url), 'utf8');
  assert.ok(modal.includes(explanation));
  assert.match(translations['zh-CN'][explanation], /有损.*不保证上游接受/);
  assert.match(translations.en[explanation], /lossy.*acceptance is not guaranteed/);
  assert.match(translations.en['工具轮次思考签名有损兼容'], /Lossy/);
  assert.match(translations.en['已移除全部助手思考块并尝试在同渠道重试 1 次；不保证上游接受。'], /attempted.*not guaranteed/);
});

test('actual classic instance registers dedicated Chinese token strings', async () => {
  // Browser bootstrap needs window.__i18n; no application APIs or browser data are used.
  globalThis.window = { location: { search: '', hash: '', pathname: '/' } };
  const { default: i18n } = await import('./i18n.js');
  await import('./token-request-compatibility.js');
  await i18n.changeLanguage('zh-CN');
  assert.equal(i18n.t('Request compatibility'), '请求兼容');
  assert.equal(i18n.t('历史思考签名兼容'), '历史思考签名兼容');
  assert.equal(i18n.t('历史思考签名兼容', { lng: 'zh-TW' }), '歷史思考簽名相容');
  assert.equal(i18n.t('兼容处理', { lng: 'en' }), 'Compatibility action');
  assert.equal(i18n.t('Thinking format adaptation'), '思考格式适配');
  assert.equal(
    i18n.t(
      'Fable 5.2 uses adaptive thinking for disabled thinking or enabled thinking without a budget.'
    ),
    'Fable 5.2：关闭思考或启用思考但未填预算时，改用自适应思考。',
  );
  assert.equal(
    i18n.t('Opus 4.7 sampling parameter adaptation'),
    'Opus 4.7 采样参数适配',
  );
  assert.equal(
    i18n.t('Omits non-default temperature for gpt-6-luna; keeps 1.'),
    '省略 gpt-6-luna 的非默认 temperature；保留 1。',
  );
  assert.equal(
    i18n.t('Enabled for new tokens; you can turn it off.'),
    '新建默认开启，可手动关闭。',
  );
});

test('registers before/after init without replacing unrelated translations', async () => {
  if (!globalThis.window)
    globalThis.window = { location: { search: '', hash: '', pathname: '/' } };
  const {
    registerTokenRequestCompatibility,
    tokenRequestCompatibilityTranslations,
  } = await import('./token-request-compatibility.js');
  for (const registerBefore of [false, true]) {
    const instance = createInstance();
    if (registerBefore) registerTokenRequestCompatibility(instance);
    await instance.init({
      lng: 'zh-CN',
      fallbackLng: 'en',
      nsSeparator: false,
      resources: { 'zh-CN': { translation: { Unrelated: '保留' } } },
    });
    if (!registerBefore) registerTokenRequestCompatibility(instance);
    assert.equal(instance.t('Unrelated'), '保留');
    for (const [language, strings] of Object.entries(
      tokenRequestCompatibilityTranslations,
    )) {
      for (const [key, value] of Object.entries(strings)) {
        assert.equal(instance.t(key, { lng: language }), value);
      }
    }
  }
});
