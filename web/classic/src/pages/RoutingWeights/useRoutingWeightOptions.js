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

import { useEffect, useState } from 'react';
import { API } from '../../helpers';
import {
  ROUTING_WEIGHTS_URL,
  routingChannelPermissions,
} from './routingWeights';

export async function routingGet(url, signal, params) {
  // Do not share a cancellable request through the global GET deduplicator.
  const { data } = await API.get(url, {
    params,
    signal,
    disableDuplicate: true,
    skipErrorHandler: true,
  });
  if (data?.success !== true) throw new Error(data?.message);
  return data.data;
}

export const routingErrorDetail = (error) =>
  error?.response ? error.response.data?.message : error?.message;

export function useRoutingWeightOptions(group, setGroup) {
  const [access, setAccess] = useState({ loading: true });
  const [groups, setGroups] = useState({ loading: true, items: [] });
  const [models, setModels] = useState(null);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const load = async () => {
      let permissions;
      try {
        const self = await routingGet('/api/user/self', signal);
        permissions = routingChannelPermissions(self);
        if (signal.aborted) return;
        setAccess({ ...permissions, loading: false });
      } catch (error) {
        if (!signal.aborted) {
          setAccess({
            loading: false,
            error: routingErrorDetail(error) || true,
          });
        }
        return;
      }
      if (!permissions.read) return;
      try {
        const options = await routingGet(
          `${ROUTING_WEIGHTS_URL}/options`,
          signal,
        );
        if (signal.aborted) return;
        const items = (options.groups || []).filter(
          (name) => name && name !== 'auto',
        );
        setGroups({ loading: false, items });
        if (items.length === 1) setGroup(items[0]);
      } catch (error) {
        if (!signal.aborted) {
          setGroups({
            loading: false,
            items: [],
            error: routingErrorDetail(error) || true,
          });
        }
      }
    };
    load();
    return () => controller.abort();
  }, [setGroup]);

  useEffect(() => {
    if (!access.read || !group) return;
    const controller = new AbortController();
    const { signal } = controller;
    setModels({ group, loading: true, items: [] });
    routingGet(`${ROUTING_WEIGHTS_URL}/options`, signal, { group })
      .then((options) => {
        if (!signal.aborted) {
          setModels({ group, loading: false, items: options.models || [] });
        }
      })
      .catch((error) => {
        if (!signal.aborted) {
          setModels({
            group,
            loading: false,
            items: [],
            error: routingErrorDetail(error) || true,
          });
        }
      });
    return () => controller.abort();
  }, [access.read, group]);

  return {
    access,
    groups,
    models:
      models?.group === group ? models : { loading: Boolean(group), items: [] },
  };
}
