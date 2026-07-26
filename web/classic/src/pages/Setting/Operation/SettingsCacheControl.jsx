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
import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Button,
  Descriptions,
  Form,
  Modal,
  Space,
  Spin,
  Typography,
} from '@douyinfe/semi-ui';
import { IconCode, IconDelete, IconRefresh } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';

import { API, showError, showSuccess, showWarning } from '../../../helpers';

const RESPONSE_TEMPLATE = [
  {
    name: 'probe-cache-example',
    enabled: false,
    priority: 100,
    version: 1,
    user_ids: [1],
    model_regex: ['^gpt-.*$'],
    path_regex: ['^/v1/chat/completions$'],
    max_input_tokens: 256,
    max_request_bytes: 6144,
    max_response_bytes: 262144,
    ttl_seconds: 900,
    scope: 'user',
  },
];

const UPSTREAM_TEMPLATE = [
  {
    name: 'large-request-cache-control-example',
    enabled: false,
    priority: 100,
    channel_ids: [1],
    model_regex: ['^gpt-.*$'],
    min_input_tokens: 8192,
    min_request_bytes: 32768,
    mode: 'time_bucket',
    bucket_seconds: 600,
    sample_percent: 10,
  },
];

const pretty = (value) => {
  try {
    return JSON.stringify(JSON.parse(value || '[]'), null, 2);
  } catch {
    return value || '[]';
  }
};

const compact = (value) => {
  try {
    const parsed = JSON.parse(value || '[]');
    return Array.isArray(parsed) ? JSON.stringify(parsed) : null;
  } catch {
    return null;
  }
};

function CacheControlForm({ options, refresh, config }) {
  const { t } = useTranslation();
  const [enabled, setEnabled] = useState(false);
  const [rules, setRules] = useState('[]');
  const [baseline, setBaseline] = useState({ enabled: false, rules: '[]' });
  const [saving, setSaving] = useState(false);
  const [statsLoading, setStatsLoading] = useState(false);
  const [stats, setStats] = useState({});

  useEffect(() => {
    const next = {
      enabled: Boolean(options?.[config.enabledKey]),
      rules: options?.[config.rulesKey] || '[]',
    };
    setEnabled(next.enabled);
    setRules(pretty(next.rules));
    setBaseline(next);
  }, [config.enabledKey, config.rulesKey, options]);

  const normalizedRules = useMemo(() => compact(rules), [rules]);
  const dirty =
    enabled !== baseline.enabled ||
    (normalizedRules !== null && normalizedRules !== compact(baseline.rules));

  const fetchStats = useCallback(async () => {
    setStatsLoading(true);
    try {
      const res = await API.get(config.statsPath);
      if (res.data.success) setStats(res.data.data || {});
    } catch {
      showError(t('统计读取失败'));
    } finally {
      setStatsLoading(false);
    }
  }, [config.statsPath, t]);

  useEffect(() => {
    fetchStats();
  }, [fetchStats]);

  const save = async () => {
    if (normalizedRules === null) {
      showError(t('规则必须是 JSON 数组'));
      return;
    }
    if (!dirty) {
      showWarning(t('没有需要保存的修改'));
      return;
    }
    setSaving(true);
    try {
      if (baseline.enabled && !enabled) {
        const res = await API.put('/api/option/', {
          key: config.enabledKey,
          value: false,
        });
        if (!res.data.success) throw new Error(res.data.message);
      }
      if (normalizedRules !== compact(baseline.rules)) {
        const res = await API.put('/api/option/', {
          key: config.rulesKey,
          value: normalizedRules,
        });
        if (!res.data.success) throw new Error(res.data.message);
      }
      if (!baseline.enabled && enabled) {
        const res = await API.put('/api/option/', {
          key: config.enabledKey,
          value: true,
        });
        if (!res.data.success) throw new Error(res.data.message);
      }
      setBaseline({ enabled, rules: normalizedRules });
      setRules(pretty(normalizedRules));
      showSuccess(t('保存成功'));
      refresh();
      fetchStats();
    } catch (error) {
      showError(error?.message || t('保存失败'));
    } finally {
      setSaving(false);
    }
  };

  const clear = () => {
    Modal.confirm({
      title: t('清空响应缓存'),
      content: t('确认清空当前全部平台响应缓存？'),
      okType: 'danger',
      onOk: async () => {
        const res = await API.delete(config.clearPath);
        if (!res.data.success) throw new Error(res.data.message);
        showSuccess(t('缓存已清空'));
        fetchStats();
      },
    });
  };

  return (
    <Spin spinning={saving}>
      <Form style={{ marginBottom: 15 }}>
        <Form.Section text={t(config.title)}>
          <Form.Switch
            field={`${config.enabledKey}-ui`}
            label={t('启用')}
            checked={enabled}
            onChange={setEnabled}
          />
          <div style={{ marginTop: 12, marginBottom: 8 }}>
            <Space wrap>
              <Button
                icon={<IconCode />}
                onClick={() =>
                  setRules(JSON.stringify(config.template, null, 2))
                }
              >
                {t('载入停用示例')}
              </Button>
            </Space>
          </div>
          <Form.TextArea
            field={`${config.rulesKey}-ui`}
            label={t('规则')}
            value={rules}
            onChange={setRules}
            autosize={{ minRows: 12, maxRows: 28 }}
            validateStatus={normalizedRules === null ? 'error' : 'default'}
            style={{ fontFamily: 'monospace' }}
          />
          <Space wrap style={{ marginTop: 12 }}>
            <Button theme='solid' onClick={save} disabled={!dirty}>
              {t('保存')}
            </Button>
            <Button
              onClick={() => {
                setEnabled(baseline.enabled);
                setRules(pretty(baseline.rules));
              }}
              disabled={!dirty}
            >
              {t('重置')}
            </Button>
          </Space>
        </Form.Section>
      </Form>

      <Typography.Title heading={6}>{t('运行统计')}</Typography.Title>
      <Descriptions
        row
        data={config.statFields.map((field) => ({
          key: t(field.label),
          value: String(stats[field.key] ?? 0),
        }))}
      />
      <Space wrap style={{ marginTop: 12 }}>
        <Button
          icon={<IconRefresh />}
          loading={statsLoading}
          onClick={fetchStats}
        >
          {t('刷新')}
        </Button>
        {config.clearPath && (
          <Button icon={<IconDelete />} type='danger' onClick={clear}>
            {t('清空缓存')}
          </Button>
        )}
      </Space>
    </Spin>
  );
}

export function SettingsResponseCache(props) {
  return (
    <CacheControlForm
      {...props}
      config={{
        title: '响应缓存',
        enabledKey: 'response_cache_setting.enabled',
        rulesKey: 'response_cache_setting.rules',
        statsPath: '/api/option/response_cache_stats',
        clearPath: '/api/option/response_cache',
        template: RESPONSE_TEMPLATE,
        statFields: [
          { key: 'hits', label: '命中' },
          { key: 'misses', label: '未命中' },
          { key: 'writes', label: '写入' },
          { key: 'errors', label: '错误' },
          { key: 'redis_enabled', label: 'Redis 就绪' },
        ],
      }}
    />
  );
}

export function SettingsUpstreamCacheControl(props) {
  return (
    <CacheControlForm
      {...props}
      config={{
        title: '上游缓存控制',
        enabledKey: 'upstream_cache_control_setting.enabled',
        rulesKey: 'upstream_cache_control_setting.rules',
        statsPath: '/api/option/upstream_cache_control_stats',
        template: UPSTREAM_TEMPLATE,
        statFields: [
          { key: 'applied', label: '已应用请求' },
          { key: 'injected_tokens', label: '注入 Token' },
          { key: 'cache_read_tokens', label: '上游缓存读取 Token' },
          { key: 'cache_creation_tokens', label: '上游缓存创建 Token' },
          { key: 'errors', label: '错误' },
          { key: 'secret_ready', label: '密钥就绪' },
        ],
      }}
    />
  );
}
