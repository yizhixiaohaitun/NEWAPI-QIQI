/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version.
*/
import i18n, { type i18n as I18n } from 'i18next'

const copy = {
  title: ['模型抽检', 'Model Probe'],
  intro: [
    '对已监控的渠道不抽样，逐笔比对本地输入估算和渠道实报用量。只有上游实报了可比的输入用量，才计入校验。帮助发现疑似逆向接入或虚报用量。',
    'On monitored channels, compare local input estimates with provider reports request by request, without sampling. Count a check only when the provider reports comparable input usage. This helps spot possible reverse proxies or usage misreporting.',
  ],
  refresh: ['刷新', 'Refresh'],
  openWindow: ['新窗口打开', 'Open in new window'],
  loading: ['正在加载…', 'Loading…'],
  retry: ['重新加载', 'Reload'],
  cancel: ['取消', 'Cancel'],
  close: ['关闭', 'Close'],
  on: ['已开启', 'On'],
  off: ['已关闭', 'Off'],
  noData: ['暂无数据', 'No data yet'],
  'state.on': ['实时监控总开关已开', 'Live monitoring switch on'],
  'state.off': ['实时监控已关闭', 'Live monitoring off'],
  'state.unavailable': ['监控设置不可用', 'Live settings unavailable'],
  'state.loading': ['正在读取监控状态', 'Checking monitoring status'],
  'metric.label': ['实时监控统计', 'Live monitoring totals'],
  'metric.checked': ['已实时校验', 'Requests checked'],
  'metric.checkedNote': [
    '本实例自启动以来比对的渠道请求次数；同一用户请求换线可能计多次。',
    'Channel request comparisons on this instance since startup. One user request may count more than once if retried on another channel.',
  ],
  'metric.anomalies': ['发现疑似异常', 'Suspected anomalies'],
  'metric.anomaliesNote': [
    '偏高比例超过阈值，且多报词元数达到下限',
    'Over-reporting exceeded the percentage threshold and reached the token minimum',
  ],
  'metric.retried': ['已拦截并换渠道重试', 'Blocked and retried'],
  'metric.retriedNote': ['未向客户发送异常回复', 'Anomalous response withheld'],
  'metric.rewritten': [
    '流式已改写并同步计费',
    'Stream usage and bill corrected',
  ],
  'metric.rewrittenNote': [
    '返回用量和账单按本地估算修正',
    'Client usage and billing use the local estimate',
  ],
  'metric.recentOnly': [
    '只统计最近最多 {{limit}} 条实时记录，不是累计值',
    'Counts up to {{limit}} recent live records, not a cumulative total',
  ],
  'recent.title': ['最近实时异常', 'Latest live anomalies'],
  'recent.empty': [
    '最近记录中没有实时异常。',
    'No live anomalies in the latest records.',
  ],
  'recent.open': ['查看实时记录', 'View live records'],
  'settings.title': ['实时逆向监控设置', 'Live monitoring settings'],
  'settings.intro': [
    '先选怎么处理异常，再决定对哪些渠道生效。保存后才会影响真实请求。',
    'Choose how to handle anomalies and which channels to monitor. Changes affect real requests only after saving.',
  ],
  'settings.master': ['实时监控总开关', 'Enable live monitoring'],
  'settings.masterNote': [
    '关闭后，所有渠道停止实时比对和处置；手动抽检仍可使用。',
    'Turning this off stops live comparisons and actions across channels. Manual probes stay available.',
  ],
  'settings.presets': ['快捷预设', 'Quick presets'],
  'settings.presetNote': [
    '预设会开启总开关，填写门槛和默认处置；不会覆盖单个渠道的设置。按渠道开启时，请在下方打开需要监控的渠道。',
    'Presets turn on monitoring and fill in limits and default actions. They do not overwrite channel settings. In per-channel mode, enable the channels below.',
  ],
  'settings.currentPreset': ['当前档位', 'Current preset'],
  'settings.customPreset': ['自定义档位', 'Custom settings'],
  'settings.presetThreshold': [
    '偏高超过 {{percent}}%，且至少多 {{tokens}} 词元',
    'More than {{percent}}% higher and at least {{tokens}} extra tokens',
  ],
  'settings.observe': ['观察告警模式', 'Observe and alert'],
  'settings.observeTag': ['推荐起步', 'Good starting point'],
  'settings.observeNote': [
    '只向管理员发告警，不影响客户收到的回复。',
    'Alert administrators without changing the response.',
  ],
  'settings.standard': ['标准防护模式', 'Standard protection'],
  'settings.standardTag': ['推荐日常', 'Recommended for daily use'],
  'settings.standardNote': [
    '发告警；未发出的异常回复拦下换渠道，已发出的流式回复修正用量和账单。',
    'Alert and retry before sending a response, or correct stream usage and billing after output starts.',
  ],
  'settings.strict': ['严格拦截模式', 'Strict protection'],
  'settings.strictNote': [
    '处置与标准防护相同，但更小的偏差也会触发。',
    'Same protection as Standard, with tighter limits.',
  ],
  'settings.offline': [
    '后端尚未提供实时监控设置。下方可以试算，但不会保存或影响真实请求；手动抽检和旧记录不受影响。',
    'The server does not provide live settings yet. You can try the preview below, but nothing is saved or applied to real requests. Manual probes and history are still available.',
  ],
  'settings.loadError': [
    '暂时读不到监控设置。可先试算；请重新加载后再保存。',
    'Live settings could not be loaded. You can preview changes; reload before saving.',
  ],
  'settings.conflict': [
    '监控设置在别处更新了。请放弃当前草稿，再按最新设置修改。',
    'Monitoring settings changed elsewhere. Discard your draft before editing the latest settings.',
  ],
  'settings.limits': ['判定门槛与安全保护', 'Detection limits and safeguards'],
  'settings.limitsNote': [
    '只有渠道实报偏高的比例超过阈值，且多报词元数达到下限，才判为异常。',
    'Reported input is anomalous only if it exceeds the estimate by more than the percentage threshold and by at least the minimum token difference.',
  ],
  'settings.scope': ['作用范围', 'Monitoring scope'],
  'settings.selectedScope': [
    '按单个渠道独立设置',
    'Use individual channel settings',
  ],
  'settings.allScope': [
    '全部渠道使用统一默认设置',
    'Use shared defaults for all channels',
  ],
  'settings.selectedNote': [
    '只监控下方至少打开一个开关的渠道。',
    'Only channels with at least one switch on are monitored.',
  ],
  'settings.allNote': [
    '没有单独设置的渠道跟随此处默认值；单独设置的渠道优先用自己的开关。',
    'Channels without individual settings use these defaults. Individual settings take priority.',
  ],
  'settings.defaultAlert': ['默认告警', 'Alert by default'],
  'settings.defaultEnforce': ['默认拦截或改写', 'Enforce by default'],
  'settings.threshold': ['相对偏差（%）', 'Relative deviation (%)'],
  'settings.minimum': ['最小差值（词元）', 'Minimum difference (tokens)'],
  'settings.cooldown': ['告警间隔（分钟）', 'Alert cooldown (minutes)'],
  'settings.integerRange': [
    '请输入 {{min}} 至 {{max}} 之间的整数。',
    'Enter a whole number between {{min}} and {{max}}.',
  ],
  'settings.cooldownNote': [
    '限时合并重复告警，不影响该拦截或改写的请求。',
    'Limits repeat notifications without skipping enforcement.',
  ],
  'settings.media': [
    '保护多模态与联网搜索请求',
    'Protect media and web search requests',
  ],
  'settings.mediaNote': [
    '图片、音视频和文件的用量不易算准。开启后只按告警开关提醒，不拦截或改写。联网搜索等用量不确定的请求始终不做强制处理。',
    'Media and files are hard to estimate. When protected, alerts follow the alert switch and responses are not blocked or rewritten. Web search and other uncertain usage are always protected.',
  ],
  'settings.unsaved': ['有未保存的更改', 'Unsaved changes'],
  'settings.previewOnly': ['仅供本地试算', 'Local preview only'],
  'settings.discard': ['放弃更改', 'Discard changes'],
  'settings.save': ['保存监控设置', 'Save monitoring settings'],
  'settings.saving': ['正在保存…', 'Saving…'],
  'settings.saved': ['已保存监控设置', 'Monitoring settings saved'],
  'settings.saveError': [
    '保存失败，更改仍保留。请重试。',
    'Could not save. Your changes are still here; try again.',
  ],
  'settings.forbidden': [
    '当前账号没有保存监控设置的权限。',
    'You do not have permission to save monitoring settings.',
  ],
  'preview.title': ['效果试算预览', 'Try the current settings'],
  'preview.note': [
    '按页面上的设置试算，不发请求、不产生费用。',
    'Uses the values shown here. No request or charge is created.',
  ],
  'preview.useDefaults': ['按默认处置试算', 'Try the default actions'],
  'preview.useChannel': ['按指定渠道试算', 'Preview channel'],
  'preview.selectedNote': [
    '默认处置仅供预览；要看实际开关，请选一个渠道。',
    'Default actions are for illustration in per-channel mode. Select a channel to try its switches.',
  ],
  'preview.expected': ['本地预估输入', 'Locally estimated input'],
  'preview.actual': ['渠道实报输入', 'Provider-reported input'],
  'preview.adjustExpected': [
    '拖动调整本地预估输入',
    'Adjust local estimate with slider',
  ],
  'preview.adjustActual': [
    '拖动调整渠道实报输入',
    'Adjust reported input with slider',
  ],
  'preview.requestType': ['回复方式', 'Response mode'],
  'preview.nonStream': ['非流式请求', 'Non-streaming'],
  'preview.stream': ['流式回复（已输出）', 'Streaming (output started)'],
  'preview.media': ['含图片、音视频或文件', 'Includes images, media or files'],
  'preview.search': ['含联网搜索', 'Includes web search'],
  'preview.outcome': ['预计处置', 'Expected outcome'],
  'preview.difference': [
    '实报与预估相差 {{delta}} 词元（{{percent}}）',
    'Reported minus estimated: {{delta}} tokens ({{percent}})',
  ],
  'preview.percentGate': ['偏高超过 {{limit}}%', 'More than {{limit}}% higher'],
  'preview.tokenGate': [
    '至少多 {{limit}} 词元',
    'At least {{limit}} more tokens',
  ],
  'preview.gateYes': ['达到', 'Met'],
  'preview.gateNo': ['未达到', 'Not met'],
  'preview.notify': [
    '会向管理员发告警；若还在告警间隔内，不会重复发送。',
    'Alert administrators unless a recent notification is still in its cooldown.',
  ],
  'preview.noNotify': [
    '未开启告警，不发通知。',
    'Alerts are off, so no notification is sent.',
  ],
  'preview.unavailable': [
    '请填入有效门槛，并确保预估量和实报量都是正整数。',
    'Enter valid limits and positive, whole-number estimates and reports.',
  ],
  'preview.unmonitored': [
    '未开启监控，不会发告警或自动处理。',
    'Monitoring is off for this scenario. No alert or automatic action.',
  ],
  'preview.pass': [
    '偏高比例未超过阈值，或多报词元数未达到下限。不发告警，也不修改回复。',
    'The percentage did not exceed the threshold or the token difference was below the minimum. No alert is sent and the response stays unchanged.',
  ],
  'preview.alertOnly': [
    '不拦截、不改写，客户照常收到回复。',
    'Do not block or rewrite. The client receives the response unchanged.',
  ],
  'preview.mediaOnly': [
    '这类请求受保护，不拦截、不改写；客户照常收到回复。',
    'This request is protected. It is not blocked or rewritten, and the client receives it unchanged.',
  ],
  'preview.retry': [
    '拦下尚未发出的异常回复。有其他可用渠道时换渠道重试，否则向客户返回错误。',
    'Withhold the response and retry on another available channel. If there is none, return an error.',
  ],
  'preview.rewrite': [
    '把最后一段返回的输入用量改为 {{tokens}} 词元，客户账单也按 {{tokens}} 词元计算。',
    'Set the final streamed input usage to {{tokens}} tokens and bill the customer for {{tokens}} input tokens.',
  ],
  'channels.title': ['单渠道独立开关', 'Individual channel switches'],
  'channels.note': [
    '每组开关都适用于该渠道的全部模型。强制告警和强制处理可独立开启，修改后一起保存。',
    'Each pair of switches applies to every model on that channel. Alerts and enforcement can be turned on independently and saved together.',
  ],
  'channels.search': [
    '搜索渠道名称、编号或模型',
    'Search channel name, ID or model',
  ],
  'channels.filter': ['按渠道开关筛选', 'Filter channel switches'],
  'channels.showAll': ['全部', 'All'],
  'channels.monitoring': ['已开监控', 'Monitoring configured'],
  'channels.enforcing': ['已开强制处理', 'Enforcement configured'],
  'channels.bulkAlert': [
    '当前筛选全部开启告警',
    'Enable alerts for all matches',
  ],
  'channels.bulkEnforce': [
    '当前筛选全部开启强制处理',
    'Enable enforcement for all matches',
  ],
  'channels.bulkOff': ['全部关闭', 'Turn off all channels'],
  'channels.bulkNote': [
    '前两项作用于全部筛选结果，不限当前页；“全部关闭”忽略筛选，也关闭统一默认处置。',
    'The first two actions apply across all matching pages. Turning all channels off ignores filters and also turns off shared defaults.',
  ],
  'channels.channel': ['渠道', 'Channel'],
  'channels.status': ['渠道状态', 'Channel status'],
  'channels.enabled': ['正常使用', 'Enabled'],
  'channels.disabled': ['已停用', 'Disabled'],
  'channels.autoDisabled': ['自动停用', 'Auto-disabled'],
  'channels.unknownStatus': ['状态未知', 'Status unknown'],
  'channels.models': ['覆盖模型', 'Model coverage'],
  'channels.allModels': [
    '{{models}} 个模型，适用全部模型',
    '{{models}} models · all covered',
  ],
  'channels.alert': ['强制告警', 'Force alerts'],
  'channels.enforce': [
    '强制拦截 / 流式改写输入',
    'Force block / stream usage rewrite',
  ],
  'channels.alertFor': ['{{channel}}：强制告警', '{{channel}}: force alerts'],
  'channels.enforceFor': [
    '{{channel}}：强制拦截或流式改写',
    '{{channel}}: force block or stream rewrite',
  ],
  'channels.reset': ['恢复默认', 'Use defaults'],
  'channels.resetFor': [
    '恢复 {{channel}} 的默认处置',
    'Reset {{channel}} to defaults',
  ],
  'channels.inherited': ['跟随默认', 'Uses defaults'],
  'channels.pending': ['待保存', 'Unsaved'],
  'channels.count': [
    '匹配 {{visible}} 个，共 {{total}} 个渠道',
    '{{visible}} of {{total}} channels match',
  ],
  'channels.page': ['第 {{page}} / {{pages}} 页', 'Page {{page}} of {{pages}}'],
  'channels.previous': ['上一页', 'Previous'],
  'channels.next': ['下一页', 'Next'],
  'channels.empty': [
    '没有符合条件的渠道。',
    'No channels match these filters.',
  ],
  'channels.loadError': ['无法加载渠道列表。', 'Could not load channels.'],
  'history.title': ['检测记录', 'Detection history'],
  'history.note': [
    '异常优先排列。用量偏差是排查线索，不能单凭它确认渠道替换了模型。',
    'Anomalies are shown first. Usage differences are a signal to investigate, not proof of model substitution.',
  ],
  'history.latest': [
    '显示最多 {{limit}} 条，每 {{seconds}} 秒刷新',
    'Up to {{limit}} records · refreshed every {{seconds}} seconds',
  ],
  'history.updatedAt': ['上次刷新：{{time}}', 'Last refreshed: {{time}}'],
  'history.sources': ['按记录来源筛选', 'Filter by record source'],
  'history.all': ['全部记录', 'All records'],
  'history.live': ['真实请求实时监控', 'Live requests'],
  'history.active': ['手动主动抽检', 'Manual probes'],
  'history.liveChip': ['实时请求', 'Live request'],
  'history.activeChip': ['手动抽检', 'Manual probe'],
  'history.stream': ['流式', 'Streaming'],
  'history.nonStream': ['非流式', 'Non-streaming'],
  'history.time': ['时间 / 来源', 'Time / source'],
  'history.model': ['模型', 'Model'],
  'history.requestModel': ['请求', 'Requested'],
  'history.declaredModel': ['声明', 'Declared'],
  'history.returnedModel': ['返回', 'Returned'],
  'history.idMatch': ['模型标识匹配', 'Model ID check'],
  'history.match': ['标识一致', 'IDs match'],
  'history.mismatch': ['标识不一致', 'ID mismatch'],
  'history.idUnknown': ['标识无法判断', 'ID unavailable'],
  'history.tokens': ['输入用量（词元）', 'Input usage (tokens)'],
  'history.estimated': ['本地预估', 'Local estimate'],
  'history.reported': ['渠道实报', 'Provider report'],
  'history.rewritten': [
    '→ 客户端与账单已改写为 {{tokens}}',
    '→ Client and bill corrected to {{tokens}}',
  ],
  'history.deviation': ['偏差', 'Deviation'],
  'history.tolerance': ['可接受差值 ±{{tokens}}', 'Tolerance ±{{tokens}}'],
  'history.tokenMismatch': ['用量超出门槛', 'Usage outside limit'],
  'history.tokenMatch': ['用量在门槛内', 'Usage within limit'],
  'history.tokenUnknown': ['用量无法判断', 'Usage unavailable'],
  'history.action': ['处置结果', 'Action taken'],
  'history.requestId': ['关联请求编号', 'Related request ID'],
  'history.notified': [
    '已触发管理员通知',
    'Administrator notification triggered',
  ],
  'history.alertOnly': ['仅告警', 'Alert only'],
  'history.mediaOnly': ['多模态或联网仅告警', 'Media / search alert only'],
  'history.retried': [
    '已拦截并换渠道重试',
    'Blocked and retried on another channel',
  ],
  'history.blocked': ['已拦截返回错误', 'Blocked with an error'],
  'history.rewrittenAction': [
    '流式已改写用量并同步计费',
    'Stream usage and billing corrected',
  ],
  'history.pass': ['通过', 'Passed'],
  'history.unknown': ['无法判断', 'Inconclusive'],
  'history.anomaly': ['检测到异常', 'Anomaly detected'],
  'history.failed': ['检测失败', 'Check failed'],
  'history.legacy': [
    '当前服务未提供实时请求记录，仍可查看手动抽检记录。',
    'This server does not provide live request history. Manual probe history is still available.',
  ],
  'history.empty': [
    '这个来源还没有检测记录。',
    'No records for this source yet.',
  ],
  'history.error': ['无法加载检测记录。', 'Could not load detection history.'],
  'history.stale': [
    '刷新失败，目前显示的是上次加载的记录。',
    'Refresh failed. Showing the last loaded records.',
  ],
  'history.clear': ['清空历史记录', 'Clear history'],
  'history.clearUnsupported': [
    '暂未确认当前服务支持清空历史。',
    'History clearing support has not been confirmed for this server.',
  ],
  'history.clearConfirm': [
    '将删除“{{source}}”的全部历史记录，不限于当前显示的条数。这不会更改监控设置，删除后无法恢复。',
    'Permanently delete every record in “{{source}}”, including records not shown here. Monitoring settings will not change.',
  ],
  'history.clearing': ['正在清空…', 'Clearing…'],
  'history.cleared': ['已清空检测记录', 'Detection history cleared'],
  'history.deleted': [
    '已删除 {{countText}} 条检测记录',
    '{{countText}} detection records deleted',
  ],
  'history.clearError': [
    '无法清空历史记录，请确认服务已支持此操作且账号有权限。',
    'Could not clear history. Check that the server supports this action and you have permission.',
  ],
  'manual.title': ['手动发单抽检', 'Send a manual probe'],
  'manual.note': [
    '向选中的渠道发送一条固定的低用量请求，核对声明的模型与渠道返回的模型。',
    'Send one fixed, low-usage request through the selected channel to compare the declared and returned models.',
  ],
  'manual.selectChannel': ['请选择渠道', 'Select a channel'],
  'manual.requestModel': ['请求模型', 'Request model'],
  'manual.officialModel': ['声明的官方模型标识', 'Declared official model ID'],
  'manual.officialModelNote': [
    '填写你期望渠道返回的官方模型标识。',
    'Enter the official model ID you expect the channel to return.',
  ],
  'manual.caution': [
    '结果只能作为排查线索；渠道可能改写返回内容，隐藏提示也可能改变用量。固定请求的正文不会写入记录。',
    'This is a diagnostic signal. Channels may rewrite responses, and hidden prompts can change usage. The fixed request body is not stored in probe history.',
  ],
  'manual.run': ['立即抽检', 'Run probe now'],
  'manual.running': [
    '正在发送并等待结果…',
    'Sending and waiting for a result…',
  ],
  'manual.result': ['本次抽检结果', 'Latest probe result'],
  'manual.done': ['抽检完成', 'Probe completed'],
  'manual.failed': [
    '抽检请求失败。请检查渠道和模型后重试。',
    'The probe failed. Check the channel and model, then try again.',
  ],
  'manual.forbidden': [
    '当前账号没有发起手动抽检的权限。',
    'You do not have permission to run a manual probe.',
  ],
  'manual.errorDetails': ['查看渠道原始错误', 'Show original channel error'],
  'manual.viewRecords': ['查看手动抽检记录', 'View manual probe history'],
} as const

export function registerModelProbeI18n(instance: I18n) {
  const register = () => {
    const bundle = (column: 0 | 1) =>
      Object.fromEntries(
        Object.entries(copy).map(([key, labels]) => [
          `modelProbe.${key}`,
          labels[column],
        ])
      )
    const chinese = bundle(0)
    instance.addResourceBundle('zh', 'translation', chinese, true, true)
    instance.addResourceBundle('zhCN', 'translation', chinese, true, true)
    instance.addResourceBundle('en', 'translation', bundle(1), true, true)
  }
  if (instance.isInitialized) register()
  else instance.once('initialized', register)
}

registerModelProbeI18n(i18n)
