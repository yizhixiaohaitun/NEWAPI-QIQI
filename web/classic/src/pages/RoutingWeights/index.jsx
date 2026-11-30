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

import React, { useEffect, useRef, useState } from 'react';
import {
  Banner,
  Button,
  Card,
  Input,
  Modal,
  Select,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { API } from '../../helpers';
import '../../i18n/adaptive-routing';
import RoutingWeightResults from './RoutingWeightResults';
import {
  DEFAULT_ROUTING_EXPERIENCE,
  REQUEST_PATHS,
  ROUTING_EXPERIENCE_LABELS,
  ROUTING_WEIGHTS_URL,
  hasEditableRoutingValues,
  routingQuery,
  routingWeightUpdate,
} from './routingWeights';
import {
  routingErrorDetail,
  routingGet,
  useRoutingWeightOptions,
} from './useRoutingWeightOptions';

const { Text, Title } = Typography;

function Notice({ type, message, detail }) {
  return (
    <div role={type === 'danger' ? 'alert' : 'status'}>
      <Banner
        fullMode={false}
        closeIcon={null}
        type={type}
        description={
          detail && detail !== message ? (
            <>
              <div>{message}</div>
              <div>{detail}</div>
            </>
          ) : (
            message
          )
        }
      />
    </div>
  );
}

export default function RoutingWeights() {
  const { t } = useTranslation();
  const [group, setGroup] = useState('');
  const [model, setModel] = useState('');
  const [path, setPath] = useState(REQUEST_PATHS[0]);
  const [experience, setExperience] = useState(DEFAULT_ROUTING_EXPERIENCE);
  const [retry, setRetry] = useState('');
  const [excluded, setExcluded] = useState('');
  const { access, groups, models } = useRoutingWeightOptions(group, setGroup);
  const [writeRevoked, setWriteRevoked] = useState(false);
  const [result, setResult] = useState(null);
  const [submitted, setSubmitted] = useState(false);
  const [edit, setEdit] = useState(null);
  const [saving, setSaving] = useState(false);
  const [saveNotice, setSaveNotice] = useState(null);
  const snapshotRequest = useRef(null);
  const savingLock = useRef(false);
  const mounted = useRef(false);
  const writable = access.read && access.write && !writeRevoked;
  const draft = routingQuery({
    group,
    model,
    path,
    retry,
    excluded,
    experience,
  });
  const stale = Boolean(
    result?.snapshot &&
    JSON.stringify(draft.params) !== JSON.stringify(result.params),
  );

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      snapshotRequest.current?.abort();
    };
  }, []);

  async function loadSnapshot(params) {
    snapshotRequest.current?.abort();
    const controller = new AbortController();
    snapshotRequest.current = controller;
    const { signal } = controller;
    setResult({ params, loading: true });
    try {
      const snapshot = await routingGet(ROUTING_WEIGHTS_URL, signal, params);
      if (!signal.aborted) setResult({ params, snapshot });
    } catch (error) {
      if (!signal.aborted)
        setResult({ params, error: routingErrorDetail(error) || true });
    }
  }

  function query(event) {
    event.preventDefault();
    if (!access.read || savingLock.current || edit || result?.loading) return;
    setSubmitted(true);
    if (!draft.params) return;
    setSaveNotice(null);
    loadSnapshot(draft.params);
  }

  function refreshSnapshot() {
    if (!access.read || !result || result.loading || edit || savingLock.current)
      return;
    setSaveNotice(null);
    loadSnapshot(result.params);
  }

  function beginEdit(row) {
    if (
      !writable ||
      stale ||
      !result?.snapshot ||
      !hasEditableRoutingValues(row)
    )
      return;
    setEdit({ row, weight: row.manual_weight, priority: row.manual_priority });
  }

  async function confirmEdit() {
    if (!writable || !edit || stale || !result?.snapshot || savingLock.current)
      return;
    if (!edit.payload) {
      const update = routingWeightUpdate(edit.row, edit.weight, edit.priority);
      setEdit({ ...edit, ...update });
      return;
    }

    const { params } = result;
    savingLock.current = true;
    setSaving(true);
    setSaveNotice(null);
    let notice;
    try {
      const { data } = await API.put(ROUTING_WEIGHTS_URL, edit.payload, {
        skipErrorHandler: true,
      });
      if (data?.success !== true) throw new Error(data?.message);
      notice = { type: 'success', message: '渠道路由设置已保存。' };
    } catch (error) {
      const status = error.response?.status;
      if (status === 403 && mounted.current) setWriteRevoked(true);
      notice = {
        type: 'danger',
        message:
          status === 409
            ? '渠道权重或优先级已被更改，本次未覆盖。请核对刷新后的值再编辑。'
            : status === 404
              ? '渠道已不存在，本次未保存。'
              : status === 403
                ? '没有渠道写入权限，本次未保存。'
                : '未能确认保存结果，请核对刷新后的值。',
        detail: status === 409 ? undefined : routingErrorDetail(error),
      };
    } finally {
      // Never retry the write or rebase its expected values automatically.
      // Discard the editor and re-read the snapshot on both success and error.
      if (mounted.current) {
        setEdit(null);
        setSaveNotice(notice);
        await loadSnapshot(params);
        setSaving(false);
      }
      savingLock.current = false;
    }
  }

  const queryBusy = Boolean(result?.loading || saving);
  const modelSuggestions = models.items
    .filter((name) => name.toLowerCase().includes(model.toLowerCase()))
    .slice(0, 100);

  return (
    <section
      className='mt-[60px] min-w-0 space-y-4 px-2'
      aria-labelledby='routing-weights-title'
    >
      <div className='flex flex-wrap items-center gap-3'>
        <Title id='routing-weights-title' heading={4}>
          {t('路由权重')}
        </Title>
        {access.read && !writable && <Tag>{t('只读')}</Tag>}
      </div>
      {access.loading ? (
        <Spin tip={t('加载中')} />
      ) : access.error ? (
        <Notice
          type='danger'
          message={t('无法读取渠道权限')}
          detail={access.error}
        />
      ) : !access.read ? (
        <Notice type='warning' message={t('没有渠道读取权限')} />
      ) : (
        <>
          <Card className='min-w-0'>
            <form onSubmit={query} className='space-y-3'>
              <Text type='secondary' size='small' className='block'>
                {t(
                  '中签率按当前条件下的池内有效票数计算；不统计实际流量，也不计渠道亲和、指定渠道、竞速或自动分组切换。',
                )}{' '}
                {t('开启自动分流后，先看流畅性，体验相近时再看手工偏好。')}
              </Text>
              {groups.error && (
                <Notice
                  type='danger'
                  message={t('无法加载实际分组')}
                  detail={groups.error}
                />
              )}
              <div className='grid items-end gap-3 sm:grid-cols-2 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.35fr)_minmax(0,1.35fr)_minmax(8rem,1fr)_auto]'>
                <div className='min-w-0 space-y-1'>
                  <div id='routing-weights-group-label'>{t('实际分组')}</div>
                  <Select
                    aria-labelledby='routing-weights-group-label'
                    aria-required
                    className='w-full'
                    filter
                    loading={groups.loading}
                    optionList={groups.items.map((name) => ({
                      label: name,
                      value: name,
                    }))}
                    placeholder={t(
                      groups.items.length || groups.loading
                        ? '请选择实际分组'
                        : '没有可用的实际分组',
                    )}
                    value={group || undefined}
                    onChange={setGroup}
                    disabled={
                      queryBusy || groups.loading || !groups.items.length
                    }
                  />
                </div>
                <div className='min-w-0 space-y-1'>
                  <label htmlFor='routing-weights-model'>{t('原始模型')}</label>
                  <Input
                    id='routing-weights-model'
                    list='routing-weights-models'
                    aria-required
                    className='w-full'
                    showClear
                    placeholder={t('选择或输入原始模型名')}
                    value={model}
                    onChange={setModel}
                    disabled={queryBusy}
                  />
                  <datalist id='routing-weights-models'>
                    {modelSuggestions.map((name) => (
                      <option key={name} value={name} />
                    ))}
                  </datalist>
                </div>
                <div className='min-w-0 space-y-1'>
                  <label htmlFor='routing-weights-path'>{t('请求路径')}</label>
                  <Input
                    id='routing-weights-path'
                    list='routing-weights-paths'
                    aria-required
                    className='w-full'
                    showClear
                    placeholder={REQUEST_PATHS[0]}
                    value={path}
                    onChange={setPath}
                    disabled={queryBusy}
                  />
                  <datalist id='routing-weights-paths'>
                    {REQUEST_PATHS.map((option) => (
                      <option key={option} value={option} />
                    ))}
                  </datalist>
                </div>
                <div className='min-w-0 space-y-1'>
                  <label htmlFor='routing-weights-experience'>
                    {t('响应方式')}
                  </label>
                  <select
                    id='routing-weights-experience'
                    name='experience'
                    aria-describedby='routing-weights-experience-help'
                    className='h-8 w-full rounded border border-solid border-[var(--semi-color-border)] bg-[var(--semi-color-bg-0)] px-2 text-sm text-[var(--semi-color-text-0)] disabled:opacity-50'
                    value={experience}
                    onChange={(event) => setExperience(event.target.value)}
                    disabled={queryBusy}
                  >
                    {Object.entries(ROUTING_EXPERIENCE_LABELS).map(
                      ([value, label]) => (
                        <option key={value} value={value}>
                          {t(label)}
                        </option>
                      ),
                    )}
                  </select>
                </div>
                <div className='flex flex-wrap gap-2'>
                  <Button
                    htmlType='submit'
                    theme='solid'
                    type='primary'
                    loading={queryBusy}
                    disabled={groups.loading || groups.items.length === 0}
                  >
                    {t('查询')}
                  </Button>
                  {result && (
                    <Button
                      htmlType='button'
                      disabled={queryBusy || Boolean(edit)}
                      onClick={refreshSnapshot}
                    >
                      {t('刷新已查询的池')}
                    </Button>
                  )}
                </div>
              </div>
              <Text
                id='routing-weights-experience-help'
                type='secondary'
                size='small'
                className='block'
              >
                {t(
                  experience === 'nonstream'
                    ? '非流式按整答等待评估，不统计流式输出停顿。'
                    : '流式按首出等待和输出停顿评估。',
                )}
              </Text>
              {models.error && (
                <Notice
                  type='warning'
                  message={t('无法加载模型建议，可直接输入原始模型名')}
                  detail={models.error}
                />
              )}
              <details className='text-sm'>
                <summary className='w-fit cursor-pointer'>
                  {t('可选条件：重试、排除渠道')}
                </summary>
                <div className='mt-3 grid gap-3 sm:grid-cols-[minmax(8rem,1fr)_minmax(0,3fr)]'>
                  <div className='space-y-1'>
                    <label htmlFor='routing-weights-retry'>
                      {t('重试序号')}
                    </label>
                    <Input
                      id='routing-weights-retry'
                      inputMode='numeric'
                      placeholder='0'
                      value={retry}
                      onChange={setRetry}
                      disabled={queryBusy}
                    />
                  </div>
                  <div className='space-y-1'>
                    <label htmlFor='routing-weights-excluded'>
                      {t('已排除渠道')}
                    </label>
                    <Input
                      id='routing-weights-excluded'
                      placeholder={t('用逗号分隔渠道编号，例如 12,34')}
                      value={excluded}
                      onChange={setExcluded}
                      disabled={queryBusy}
                    />
                  </div>
                </div>
              </details>
              {submitted && draft.error && (
                <Notice type='danger' message={t(draft.error)} />
              )}
            </form>
          </Card>
          {saveNotice && (
            <Notice
              type={saveNotice.type}
              message={t(saveNotice.message)}
              detail={saveNotice.detail}
            />
          )}
          {result?.error && (
            <Notice
              type='danger'
              message={t('无法读取路由权重，请重新查询')}
              detail={result.error}
            />
          )}
          {result?.snapshot && (
            <RoutingWeightResults
              snapshot={result.snapshot}
              params={result.params}
              writable={writable}
              stale={stale}
              onEdit={beginEdit}
            />
          )}
        </>
      )}
      {writable && edit && (
        <Modal
          visible
          title={
            edit.payload ? t('确认保存渠道路由设置') : t('编辑渠道路由设置')
          }
          okText={edit.payload ? t('确认保存') : t('下一步')}
          cancelText={edit.payload ? t('返回编辑') : t('取消')}
          onOk={confirmEdit}
          onCancel={() => {
            if (savingLock.current) return;
            setEdit(edit.payload ? { ...edit, payload: null } : null);
          }}
          confirmLoading={saving}
          // The two steps are distinct actions; Semi debounces repeated clicks on the same button.
          okButtonProps={{
            key: edit.payload ? 'save' : 'preview',
            'aria-label': edit.payload ? t('确认保存') : t('下一步'),
          }}
          cancelButtonProps={{
            key: edit.payload ? 'back' : 'cancel',
            disabled: saving,
            'aria-label': edit.payload ? t('返回编辑') : t('取消'),
          }}
          maskClosable={false}
          closeOnEsc={!saving}
          closable={!saving}
        >
          <div className='space-y-3 break-words'>
            <Text strong>
              #{edit.row.id} {edit.row.name}
            </Text>
            <Notice
              type='warning'
              message={t(
                '保存会修改该渠道在所有分组和模型的手工权重与优先级，不仅限于当前查询。',
              )}
            />
            {edit.payload ? (
              <div className='space-y-1 tabular-nums'>
                <div>
                  {t('手工权重')}：{edit.payload.expected_weight} →{' '}
                  {edit.payload.weight}
                </div>
                <div>
                  {t('手工优先级')}：{edit.payload.expected_priority} →{' '}
                  {edit.payload.priority}
                </div>
              </div>
            ) : (
              <>
                <div className='space-y-1'>
                  <label htmlFor='routing-edit-weight'>{t('手工权重')}</label>
                  <Input
                    id='routing-edit-weight'
                    inputMode='numeric'
                    value={edit.weight}
                    onChange={(weight) =>
                      setEdit({ ...edit, weight, error: null })
                    }
                  />
                </div>
                <div className='space-y-1'>
                  <label htmlFor='routing-edit-priority'>
                    {t('手工优先级')}
                  </label>
                  <Input
                    id='routing-edit-priority'
                    value={edit.priority}
                    onChange={(priority) =>
                      setEdit({ ...edit, priority, error: null })
                    }
                  />
                </div>
                {edit.error && <Notice type='danger' message={t(edit.error)} />}
              </>
            )}
          </div>
        </Modal>
      )}
    </section>
  );
}
