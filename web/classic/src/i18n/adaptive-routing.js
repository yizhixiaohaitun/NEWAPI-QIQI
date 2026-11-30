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
import i18n from './i18n';

export const adaptiveRoutingTranslations = {
  en: {
    '流式按首出等待和输出停顿评估。':
      'Streaming measures the wait for the first output and stalls during output.',
    '非流式按整答等待评估，不统计流式输出停顿。':
      'Non-streaming measures the wait for the complete response, not streaming stalls.',
    '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}':
      'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}',
    '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。':
      'Only attempts recorded on this node for the original model and selected mode are shown. Asset failures may occur before reaching upstream.',
    '流式响应（路由查询）': 'Streaming',
    响应方式: 'Response mode',
    非流式: 'Non-streaming',
    请选择响应方式: 'Select a response mode.',
    '首出慢 {{slow}} · 快速可重试错误 {{quick}}':
      'Slow starts: {{slow}} · fast retryable errors: {{quick}}',
    '出现停顿的尝试数：{{value}}': 'Attempts with stalls: {{value}}',
    '实际停顿次数：{{value}}': 'Actual stall events: {{value}}',
    自动分流: 'Automatic traffic routing',
    '先看近期流畅性，体验相近时再按手工偏好分流。首出慢、输出卡顿，比能快速重试的报错扣得多。降级线路保留少量恢复探测，不改手工设置；样本仅在当前节点，重启后重置。':
      'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.',
    恢复探测: 'Recovery probe',
    '流畅性较差，本轮未入选': 'Lower smoothness band',
    本次重试跳过了之前的流畅档: 'Earlier smoothness band skipped on retry',
    '流畅档 {{band}}': 'Smoothness band {{band}}',
    '观察问题率：{{rate}}%（{{affected}}/{{total}}）':
      'Observed issue rate: {{rate}}% ({{affected}}/{{total}})',
    '首出慢 {{slow}} · 卡顿 {{stall}} · 快速重试 {{quick}}':
      'Slow starts {{slow}} · stalls {{stall}} · quick retries {{quick}}',
    '先看流畅档，同档按手工优先级选主池。权重零表示没有偏好，权重一比零多一份基础票。':
      'Smoothness comes first. Within a band, manual priority selects the main pool, then weight 1 has twice the base tickets of neutral weight 0.',
    '首出慢或输出卡顿越频繁，优先级和票数降得越多，比快速重试的报错扣得重。降级线路保留少量探测，恢复后逐步回流，不改手工设置。':
      'Frequent slow starts and stalls reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.',
    '一次尝试遇到多个问题只计一次。问题率是近期观察结果，不是预测值。':
      'An attempt with multiple problems counts once in the issue rate. This is recent history, not a forecast.',
    '开启自动分流后，先看流畅性，体验相近时再看手工偏好。':
      'When automatic routing is on, smoothness comes first, then manual preferences.',
    '忽略流畅性时：{{value}}': 'Ignoring smoothness: {{value}}',
    '主选流畅档：{{band}}（零最优）':
      'Primary smoothness band: {{band}} (0 is best)',
    '主池手工优先级：{{value}}': 'Primary manual priority: {{value}}',
  },
  'zh-CN': {
    '流式按首出等待和输出停顿评估。': '流式按首出等待和输出停顿评估。',
    '非流式按整答等待评估，不统计流式输出停顿。':
      '非流式按整答等待评估，不统计流式输出停顿。',
    '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}':
      '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}',
    '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。':
      '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。',
    '流式响应（路由查询）': '流式',
  },
  'zh-TW': {
    '流式按首出等待和输出停顿评估。': '串流按首段等待與輸出停頓評估。',
    '非流式按整答等待评估，不统计流式输出停顿。':
      '非串流按完整回覆的等待時間評估，不統計串流輸出停頓。',
    '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}':
      '完整回覆等待過久 {{slow}} · 可快速重試的錯誤 {{quick}}',
    '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。':
      '觀察樣本只包含目前節點按原始模型和查詢方式記錄的結果；資產請求失敗不一定來自上游。',
    刷新已查询的池: '重新整理已查詢的池',
    响应方式: '回應方式',
    '流式响应（路由查询）': '串流',
    非流式: '非串流',
    请选择响应方式: '請選擇回應方式。',
    '首出慢 {{slow}} · 快速可重试错误 {{quick}}':
      '首段慢 {{slow}} · 可快速重試的錯誤 {{quick}}',
    '出现停顿的尝试数：{{value}}': '發生停頓的嘗試數：{{value}}',
    '实际停顿次数：{{value}}': '實際停頓次數：{{value}}',
    自动分流: '自動分流',
    '先看近期流畅性，体验相近时再按手工偏好分流。首出慢、输出卡顿，比能快速重试的报错扣得多。降级线路保留少量恢复探测，不改手工设置；样本仅在当前节点，重启后重置。':
      '先看近期流暢度，體驗相近時再按手動偏好分流。首段回覆慢或輸出停頓，比能快速重試的錯誤扣得多。降級線路保留少量恢復探測，不改手動設定；樣本僅在目前節點，重新啟動後重設。',
    恢复探测: '恢復探測',
    '流畅性较差，本轮未入选': '流暢度較差，本輪未入選',
    本次重试跳过了之前的流畅档: '本次重試跳過了先前的流暢檔',
    '流畅档 {{band}}': '流暢檔 {{band}}',
    '观察问题率：{{rate}}%（{{affected}}/{{total}}）':
      '觀察問題率：{{rate}}%（{{affected}}/{{total}}）',
    '首出慢 {{slow}} · 卡顿 {{stall}} · 快速重试 {{quick}}':
      '首段慢 {{slow}} · 停頓 {{stall}} · 快速重試 {{quick}}',
    '先看流畅档，同档按手工优先级选主池。权重零表示没有偏好，权重一比零多一份基础票。':
      '先看流暢檔，同檔按手動優先級選主池。權重零表示沒有偏好，權重一比零多一份基礎票。',
    '首出慢或输出卡顿越频繁，优先级和票数降得越多，比快速重试的报错扣得重。降级线路保留少量探测，恢复后逐步回流，不改手工设置。':
      '首段慢或輸出停頓越頻繁，優先級與票數降得越多，比快速重試的錯誤扣得重。降級線路保留少量探測，恢復後逐步回流，不改手動設定。',
    '一次尝试遇到多个问题只计一次。问题率是近期观察结果，不是预测值。':
      '一次嘗試遇到多個問題只計一次。問題率是近期觀察結果，並非預測值。',
    '开启自动分流后，先看流畅性，体验相近时再看手工偏好。':
      '開啟自動分流後，先看流暢度，體驗相近時再看手動偏好。',
    '忽略流畅性时：{{value}}': '忽略流暢度時：{{value}}',
    '主选流畅档：{{band}}（零最优）': '主選流暢檔：{{band}}（零最佳）',
    '主池手工优先级：{{value}}': '主池手動優先級：{{value}}',
  },
  fr: {
    '流式按首出等待和输出停顿评估。':
      'Le streaming mesure le délai avant le premier contenu et les pauses pendant la réponse.',
    '非流式按整答等待评估，不统计流式输出停顿。':
      'Le mode sans streaming mesure le délai avant la réponse complète, pas les pauses du streaming.',
    '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}':
      'Attentes longues de la réponse complète : {{slow}} · erreurs vite réessayées : {{quick}}',
    '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。':
      'Seules les tentatives enregistrées sur ce nœud pour le modèle d’origine et le mode choisi sont affichées. Une requête de ressource peut échouer avant d’atteindre le serveur en amont.',
    刷新已查询的池: 'Actualiser le groupe de tirage consulté',
    响应方式: 'Mode de réponse',
    '流式响应（路由查询）': 'Réponse en streaming',
    非流式: 'Réponse sans streaming',
    请选择响应方式: 'Sélectionnez un mode de réponse.',
    '首出慢 {{slow}} · 快速可重试错误 {{quick}}':
      'Démarrages lents {{slow}} · erreurs vite réessayables {{quick}}',
    '出现停顿的尝试数：{{value}}':
      'Tentatives avec au moins une pause : {{value}}',
    '实际停顿次数：{{value}}': 'Nombre réel de pauses : {{value}}',
    自动分流: 'Routage automatique du trafic',
    '先看近期流畅性，体验相近时再按手工偏好分流。首出慢、输出卡顿，比能快速重试的报错扣得多。降级线路保留少量恢复探测，不改手工设置；样本仅在当前节点，重启后重置。':
      'La fluidité récente prime sur les préférences manuelles. Les démarrages lents et les pauses pèsent plus que les erreurs vite réessayées. Les canaux dégradés gardent une petite chance de récupération. Les réglages sont conservés ; les mesures sont locales et réinitialisées au redémarrage.',
  },
  ja: {
    '流式按首出等待和输出停顿评估。':
      'ストリーミングでは最初の出力までの待ち時間と出力中の中断を測定します。',
    '非流式按整答等待评估，不统计流式输出停顿。':
      '非ストリーミングでは応答全体が揃うまでの待ち時間を測定し、ストリーミング中の中断は数えません。',
    '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}':
      '応答全体の待ち時間超過：{{slow}} · すぐに再試行したエラー：{{quick}}',
    '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。':
      'このノードで元のモデルと選択した応答方式について記録された試行のみを表示します。アセット要求は上流に届く前に失敗することがあります。',
    刷新已查询的池: '照会済みのプールを更新',
    响应方式: '応答方式',
    '流式响应（路由查询）': 'ストリーミング',
    非流式: '非ストリーミング',
    请选择响应方式: '応答方式を選択してください。',
    '首出慢 {{slow}} · 快速可重试错误 {{quick}}':
      '応答開始遅延 {{slow}} · 素早く再試行できるエラー {{quick}}',
    '出现停顿的尝试数：{{value}}': '中断が発生した試行数：{{value}}',
    '实际停顿次数：{{value}}': '実際の中断回数：{{value}}',
    自动分流: '自動トラフィックルーティング',
    '先看近期流畅性，体验相近时再按手工偏好分流。首出慢、输出卡顿，比能快速重试的报错扣得多。降级线路保留少量恢复探测，不改手工设置；样本仅在当前节点，重启后重置。':
      '直近の応答の滑らかさを優先し、同程度なら手動設定を使います。応答の遅れや途中の停止は、すぐに再試行できたエラーより重く扱います。回復を確認する少量のリクエストを残します。設定値は変わらず、履歴はこのプロセス内で再起動時にリセットされます。',
  },
  ru: {
    '流式按首出等待和输出停顿评估。':
      'В потоковом режиме измеряются ожидание первых данных и паузы во время выдачи.',
    '非流式按整答等待评估，不统计流式输出停顿。':
      'В непотоковом режиме измеряется ожидание полного ответа, а не паузы при его выдаче.',
    '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}':
      'Долгое ожидание полного ответа: {{slow}} · ошибки с быстрым повтором: {{quick}}',
    '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。':
      'Показаны только попытки, зарегистрированные на этом узле для исходной модели и выбранного режима. Запросы ресурсов могут завершиться сбоем до обращения к вышестоящему серверу.',
    刷新已查询的池: 'Обновить просмотренный пул',
    响应方式: 'Режим ответа',
    '流式响应（路由查询）': 'Потоковый ответ',
    非流式: 'Непотоковый ответ',
    请选择响应方式: 'Выберите режим ответа.',
    '首出慢 {{slow}} · 快速可重试错误 {{quick}}':
      'Медленные старты: {{slow}} · ошибки с быстрым повтором: {{quick}}',
    '出现停顿的尝试数：{{value}}': 'Попытки с паузами: {{value}}',
    '实际停顿次数：{{value}}': 'Фактическое число пауз: {{value}}',
    自动分流: 'Автоматическая маршрутизация трафика',
    '先看近期流畅性，体验相近时再按手工偏好分流。首出慢、输出卡顿，比能快速重试的报错扣得多。降级线路保留少量恢复探测，不改手工设置；样本仅在当前节点，重启后重置。':
      'Сначала учитывается плавность ответа, затем ручные настройки. Долгое ожидание и паузы снижают приоритет сильнее, чем ошибки с быстрым повтором. Для восстановления остаётся небольшая доля запросов. Настройки не меняются; локальная история сбрасывается при перезапуске.',
  },
  vi: {
    '流式按首出等待和输出停顿评估。':
      'Chế độ luồng đo thời gian chờ phần đầu tiên và các lần ngắt quãng khi xuất nội dung.',
    '非流式按整答等待评估，不统计流式输出停顿。':
      'Chế độ không theo luồng đo thời gian chờ toàn bộ phản hồi, không tính ngắt quãng khi phát luồng.',
    '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}':
      'Chờ toàn bộ phản hồi quá lâu: {{slow}} · lỗi đã thử lại nhanh: {{quick}}',
    '观察样本仅统计当前节点按原始模型和查询方式记录的结果；资产请求失败不一定来自上游。':
      'Chỉ hiển thị các lần thử ghi nhận tại nút này theo mô hình ban đầu và chế độ đã chọn. Yêu cầu tài nguyên có thể lỗi trước khi đến máy chủ nguồn.',
    刷新已查询的池: 'Làm mới nhóm đã tra cứu',
    响应方式: 'Chế độ phản hồi',
    '流式响应（路由查询）': 'Phản hồi dạng luồng',
    非流式: 'Phản hồi không theo luồng',
    请选择响应方式: 'Chọn chế độ phản hồi.',
    '首出慢 {{slow}} · 快速可重试错误 {{quick}}':
      'Khởi đầu chậm {{slow}} · lỗi có thể thử lại nhanh {{quick}}',
    '出现停顿的尝试数：{{value}}': 'Số lần thử có ngắt quãng: {{value}}',
    '实际停顿次数：{{value}}': 'Số lần ngắt quãng thực tế: {{value}}',
    自动分流: 'Định tuyến lưu lượng tự động',
    '先看近期流畅性，体验相近时再按手工偏好分流。首出慢、输出卡顿，比能快速重试的报错扣得多。降级线路保留少量恢复探测，不改手工设置；样本仅在当前节点，重启后重置。':
      'Ưu tiên độ mượt gần đây, sau đó mới xét cấu hình thủ công. Chậm trả lời hoặc ngắt quãng bị trừ nặng hơn lỗi có thể thử lại nhanh. Kênh bị hạ vẫn có cơ hội nhỏ để phục hồi. Cấu hình không đổi; mẫu chỉ lưu tại tiến trình này và bị xóa khi khởi động lại.',
  },
};

export function registerAdaptiveRouting(instance = i18n) {
  for (const [language, strings] of Object.entries(
    adaptiveRoutingTranslations,
  )) {
    instance.addResourceBundle(language, 'translation', strings, true, true);
  }
}

registerAdaptiveRouting();
