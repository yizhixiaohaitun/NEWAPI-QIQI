import type { i18n as I18n } from 'i18next'

import i18n from './config'

export const adaptiveRoutingTranslations = {
  en: {
    'Streaming measures the wait for the first output and stalls during output.':
      'Streaming measures the wait for the first output and stalls during output.',
    'Non-streaming measures the wait for the complete response, not streaming stalls.':
      'Non-streaming measures the wait for the complete response, not streaming stalls.',
    'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}':
      'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}',
    'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.':
      'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.',
    'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.',
    'In pool': 'In pool',
    'Out of pool': 'Out of pool',
    'Automatic traffic routing': 'Automatic traffic routing',
    'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.':
      'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.',
  },
  zhCN: {
    'Streaming measures the wait for the first output and stalls during output.':
      '流式按首出等待和输出停顿评估。',
    'Non-streaming measures the wait for the complete response, not streaming stalls.':
      '非流式按整答等待评估，不统计流式输出停顿。',
    'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}':
      '整答等待过久 {{slow}} · 快速可重试错误 {{quick}}',
    'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.':
      '每个进程按渠道、原始模型和响应方式分别保留最近 {{size}} 次入样尝试，至少 {{min}} 个样本才评估。连续 24 小时无新样本、记录被淘汰或进程重启后，这些记录会清空。',
    'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      '整答等待过久比快速重试的报错扣得重，可能降低选路顺位和有效票。少量恢复探测让渠道有机会恢复，不改手工设置。',
    'In pool': '池内',
    'Out of pool': '池外',
    'Response mode': '响应方式',
    'Streaming response': '流式',
    'Non-streaming response': '非流式',
    'Select a response mode.': '请选择响应方式。',
    'Slow starts: {{slow}} · fast retryable errors: {{quick}}':
      '首出慢 {{slow}} · 快速可重试错误 {{quick}}',
    'Attempts with stalls: {{value}}': '出现停顿的尝试数：{{value}}',
    'Actual stall events: {{value}}': '实际停顿次数：{{value}}',
    'Automatic traffic routing': '自动分流',
    'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.':
      '先看近期流畅性，体验相近时再按手工偏好分流。首出慢、输出卡顿，比能快速重试的报错扣得多。降级线路保留少量恢复探测，不改手工设置；样本仅在当前节点，重启后重置。',
    'Channel retry policy (JSON)': '渠道重试规则（JSON）',
    'Channel retry policy help':
      '粘贴 JSON 数组。添加流式重试时请保留已有报错规则。保存后立即对新请求生效，无需重启。',
    'Recovery probe': '恢复探测',
    'Lower smoothness band': '流畅性较差，本轮未入选',
    'Earlier smoothness band skipped on retry': '本次重试跳过了之前的流畅档',
    'Primary smoothness band (0 is best)': '主选流畅档（零最优）',
    'Primary manual priority': '主池手工优先级',
    'Smoothness band {{band}}': '流畅档 {{band}}',
    'Ignoring smoothness': '忽略流畅性时',
    'Observed issue rate: {{rate}}% ({{affected}}/{{total}})':
      '观察问题率：{{rate}}%（{{affected}}/{{total}}）',
    'Slow starts {{slow}} · stalls {{stall}} · quick retries {{quick}}':
      '首出慢 {{slow}} · 卡顿 {{stall}} · 快速重试 {{quick}}',
    'Smoothness comes first. Within a band, manual priority selects the main pool, then weight 1 has twice the base tickets of neutral weight 0.':
      '先看流畅档，同档按手工优先级选主池。权重零表示没有偏好，权重一比零多一份基础票。',
    'Frequent slow starts and stalls reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      '首出慢或输出卡顿越频繁，优先级和票数降得越多，比快速重试的报错扣得重。降级线路保留少量探测，恢复后逐步回流，不改手工设置。',
    'An attempt with multiple problems counts once in the issue rate. This is recent history, not a forecast.':
      '一次尝试遇到多个问题只计一次。问题率是近期观察结果，不是预测值。',
    'View the theoretical in-pool chance, not actual traffic. Automatic routing considers smoothness before manual preferences.':
      '这里显示池内理论中签率，不是实际流量。开启自动分流后，先看流畅性，体验相近时再看手工偏好。',
    'With automatic routing on, manual priority and weight apply within similar smoothness. A weight of zero is neutral.':
      '开启自动分流后，同一流畅档内才按手工优先级和权重选路。权重零表示没有偏好。',
  },
  zhTW: {
    'Streaming measures the wait for the first output and stalls during output.':
      '串流按首段等待與輸出停頓評估。',
    'Non-streaming measures the wait for the complete response, not streaming stalls.':
      '非串流按完整回覆的等待時間評估，不統計串流輸出停頓。',
    'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}':
      '完整回覆等待過久 {{slow}} · 可快速重試的錯誤 {{quick}}',
    'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.':
      '每個程序按渠道、原始模型和回應方式分別保留最近 {{size}} 次取樣嘗試，至少 {{min}} 個樣本才評估。連續 24 小時無新樣本、紀錄被淘汰或程序重新啟動後，這些紀錄會清空。',
    'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      '完整回覆等待過久比快速重試的錯誤扣得重，可能降低路由順位與票數。少量恢復探測讓渠道有機會恢復，不變更手動設定。',
    'In pool': '池內',
    'Out of pool': '池外',
    'Response mode': '回應方式',
    'Streaming response': '串流',
    'Non-streaming response': '非串流',
    'Select a response mode.': '請選擇回應方式。',
    'Slow starts: {{slow}} · fast retryable errors: {{quick}}':
      '首段慢 {{slow}} · 可快速重試的錯誤 {{quick}}',
    'Attempts with stalls: {{value}}': '發生停頓的嘗試數：{{value}}',
    'Actual stall events: {{value}}': '實際停頓次數：{{value}}',
    'Automatic traffic routing': '自動分流',
    'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.':
      '先看近期流暢度，體驗相近時再按手動偏好分流。首段回覆慢或輸出停頓，比能快速重試的錯誤扣得多。降級線路保留少量恢復探測，不改手動設定；樣本僅在目前節點，重新啟動後重設。',
    'Recovery probe': '恢復探測',
    'Lower smoothness band': '流暢度較差，本輪未入選',
    'Earlier smoothness band skipped on retry': '本次重試跳過了先前的流暢檔',
    'Primary smoothness band (0 is best)': '主選流暢檔（零最佳）',
    'Primary manual priority': '主池手動優先級',
    'Smoothness band {{band}}': '流暢檔 {{band}}',
    'Ignoring smoothness': '忽略流暢度時',
    'Observed issue rate: {{rate}}% ({{affected}}/{{total}})':
      '觀察問題率：{{rate}}%（{{affected}}/{{total}}）',
    'Slow starts {{slow}} · stalls {{stall}} · quick retries {{quick}}':
      '首段慢 {{slow}} · 停頓 {{stall}} · 快速重試 {{quick}}',
    'Smoothness comes first. Within a band, manual priority selects the main pool, then weight 1 has twice the base tickets of neutral weight 0.':
      '先看流暢檔，同檔按手動優先級選主池。權重零表示沒有偏好，權重一比零多一份基礎票。',
    'Frequent slow starts and stalls reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      '首段慢或輸出停頓越頻繁，優先級與票數降得越多，比快速重試的錯誤扣得重。降級線路保留少量探測，恢復後逐步回流，不改手動設定。',
    'An attempt with multiple problems counts once in the issue rate. This is recent history, not a forecast.':
      '一次嘗試遇到多個問題只計一次。問題率是近期觀察結果，並非預測值。',
    'View the theoretical in-pool chance, not actual traffic. Automatic routing considers smoothness before manual preferences.':
      '這裡顯示池內理論中籤率，不是實際流量。開啟自動分流後，先看流暢度，體驗相近時再看手動偏好。',
    'With automatic routing on, manual priority and weight apply within similar smoothness. A weight of zero is neutral.':
      '開啟自動分流後，同一流暢檔內才按手動優先級與權重選路。權重零表示沒有偏好。',
  },
  fr: {
    'Streaming measures the wait for the first output and stalls during output.':
      'Le streaming mesure le délai avant le premier contenu et les pauses pendant la réponse.',
    'Non-streaming measures the wait for the complete response, not streaming stalls.':
      'Le mode sans streaming mesure le délai avant la réponse complète, pas les pauses du streaming.',
    'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}':
      'Attentes longues de la réponse complète : {{slow}} · erreurs vite réessayées : {{quick}}',
    'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.':
      'Chaque processus conserve jusqu’à {{size}} tentatives enregistrées par canal, modèle d’origine et mode de réponse. Il faut au moins {{min}} échantillons. Les données sont effacées après 24 heures sans mesure, une éviction ou un redémarrage.',
    'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      'Les attentes longues de la réponse complète réduisent davantage la priorité et les tickets que les erreurs vite réessayées. Quelques essais permettent de vérifier le rétablissement. Les paramètres enregistrés ne changent pas.',
    'In pool': 'Dans le groupe de tirage',
    'Out of pool': 'Hors du groupe de tirage',
    'Response mode': 'Mode de réponse',
    'Streaming response': 'Réponse en streaming',
    'Non-streaming response': 'Réponse sans streaming',
    'Select a response mode.': 'Sélectionnez un mode de réponse.',
    'Slow starts: {{slow}} · fast retryable errors: {{quick}}':
      'Démarrages lents {{slow}} · erreurs vite réessayables {{quick}}',
    'Attempts with stalls: {{value}}':
      'Tentatives avec au moins une pause : {{value}}',
    'Actual stall events: {{value}}': 'Nombre réel de pauses : {{value}}',
    'Automatic traffic routing': 'Routage automatique du trafic',
    'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.':
      'La fluidité récente prime sur les préférences manuelles. Les démarrages lents et les pauses pèsent plus que les erreurs vite réessayées. Les canaux dégradés gardent une petite chance de récupération. Les réglages sont conservés ; les mesures sont locales et réinitialisées au redémarrage.',
  },
  ja: {
    'Streaming measures the wait for the first output and stalls during output.':
      'ストリーミングでは最初の出力までの待ち時間と出力中の中断を測定します。',
    'Non-streaming measures the wait for the complete response, not streaming stalls.':
      '非ストリーミングでは応答全体が揃うまでの待ち時間を測定し、ストリーミング中の中断は数えません。',
    'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}':
      '応答全体の待ち時間超過：{{slow}} · すぐに再試行したエラー：{{quick}}',
    'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.':
      'プロセスごとにチャネル、元のモデル、応答方式別に直近 {{size}} 回の試行を記録します。評価には {{min}} 件以上が必要です。24 時間記録がない場合や、記録の削除・再起動時には消去されます。',
    'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      '応答全体の待ち時間が長いと、すぐに再試行したエラーよりも優先順位と抽選票が大きく下がります。少数の回復確認で順位を戻せます。保存済みの設定は変わりません。',
    'In pool': '抽選対象',
    'Out of pool': '抽選対象外',
    'Response mode': '応答方式',
    'Streaming response': 'ストリーミング',
    'Non-streaming response': '非ストリーミング',
    'Select a response mode.': '応答方式を選択してください。',
    'Slow starts: {{slow}} · fast retryable errors: {{quick}}':
      '応答開始遅延 {{slow}} · 素早く再試行できるエラー {{quick}}',
    'Attempts with stalls: {{value}}': '中断が発生した試行数：{{value}}',
    'Actual stall events: {{value}}': '実際の中断回数：{{value}}',
    'Automatic traffic routing': '自動トラフィックルーティング',
    'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.':
      '直近の応答の滑らかさを優先し、同程度なら手動設定を使います。応答の遅れや途中の停止は、すぐに再試行できたエラーより重く扱います。回復を確認する少量のリクエストを残します。設定値は変わらず、履歴はこのプロセス内で再起動時にリセットされます。',
  },
  ru: {
    'Streaming measures the wait for the first output and stalls during output.':
      'В потоковом режиме измеряются ожидание первых данных и паузы во время выдачи.',
    'Non-streaming measures the wait for the complete response, not streaming stalls.':
      'В непотоковом режиме измеряется ожидание полного ответа, а не паузы при его выдаче.',
    'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}':
      'Долгое ожидание полного ответа: {{slow}} · ошибки с быстрым повтором: {{quick}}',
    'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.':
      'Процесс хранит до {{size}} записанных попыток для каждого канала, исходной модели и режима ответа. Нужны хотя бы {{min}} наблюдений. Данные удаляются после 24 часов без новых наблюдений, при вытеснении или перезапуске.',
    'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      'Долгое ожидание полного ответа снижает приоритет и число билетов сильнее, чем ошибки с быстрым повтором. Небольшая доля проб помогает каналу восстановиться. Сохранённые настройки не меняются.',
    'In pool': 'В розыгрыше',
    'Out of pool': 'Вне розыгрыша',
    'Response mode': 'Режим ответа',
    'Streaming response': 'Потоковый ответ',
    'Non-streaming response': 'Непотоковый ответ',
    'Select a response mode.': 'Выберите режим ответа.',
    'Slow starts: {{slow}} · fast retryable errors: {{quick}}':
      'Медленные старты: {{slow}} · ошибки с быстрым повтором: {{quick}}',
    'Attempts with stalls: {{value}}': 'Попытки с паузами: {{value}}',
    'Actual stall events: {{value}}': 'Фактическое число пауз: {{value}}',
    'Automatic traffic routing': 'Автоматическая маршрутизация трафика',
    'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.':
      'Сначала учитывается плавность ответа, затем ручные настройки. Долгое ожидание и паузы снижают приоритет сильнее, чем ошибки с быстрым повтором. Для восстановления остаётся небольшая доля запросов. Настройки не меняются; локальная история сбрасывается при перезапуске.',
  },
  vi: {
    'Streaming measures the wait for the first output and stalls during output.':
      'Chế độ luồng đo thời gian chờ phần đầu tiên và các lần ngắt quãng khi xuất nội dung.',
    'Non-streaming measures the wait for the complete response, not streaming stalls.':
      'Chế độ không theo luồng đo thời gian chờ toàn bộ phản hồi, không tính ngắt quãng khi phát luồng.',
    'Long waits for the complete response: {{slow}} · fast retryable errors: {{quick}}':
      'Chờ toàn bộ phản hồi quá lâu: {{slow}} · lỗi đã thử lại nhanh: {{quick}}',
    'Each process keeps up to {{size}} recorded attempts per channel, original model, and response mode. A minimum of {{min}} samples is needed. State is lost after 24 hours without samples, eviction, or a restart.':
      'Mỗi tiến trình lưu tối đa {{size}} lần thử đã ghi nhận cho mỗi kênh, mô hình ban đầu và chế độ phản hồi. Cần ít nhất {{min}} mẫu. Dữ liệu bị xóa sau 24 giờ không có mẫu mới, khi bị loại hoặc khi khởi động lại.',
    'Long waits for the complete response reduce priority and tickets more than fast retries. Small recovery probes allow a channel to move back up. Saved settings do not change.':
      'Chờ toàn bộ phản hồi quá lâu làm giảm ưu tiên và số vé nhiều hơn lỗi được thử lại nhanh. Các lượt thăm dò nhỏ giúp kênh có cơ hội phục hồi. Cấu hình đã lưu không đổi.',
    'In pool': 'Trong nhóm xét chọn',
    'Out of pool': 'Ngoài nhóm xét chọn',
    'Response mode': 'Chế độ phản hồi',
    'Streaming response': 'Phản hồi dạng luồng',
    'Non-streaming response': 'Phản hồi không theo luồng',
    'Select a response mode.': 'Chọn chế độ phản hồi.',
    'Slow starts: {{slow}} · fast retryable errors: {{quick}}':
      'Khởi đầu chậm {{slow}} · lỗi có thể thử lại nhanh {{quick}}',
    'Attempts with stalls: {{value}}': 'Số lần thử có ngắt quãng: {{value}}',
    'Actual stall events: {{value}}': 'Số lần ngắt quãng thực tế: {{value}}',
    'Automatic traffic routing': 'Định tuyến lưu lượng tự động',
    'Route by recent smoothness first, then manual preference. Slow starts and stalls weigh more than quickly retried errors. Degraded channels keep a small recovery chance. Saved settings stay unchanged; samples are local to this process and reset on restart.':
      'Ưu tiên độ mượt gần đây, sau đó mới xét cấu hình thủ công. Chậm trả lời hoặc ngắt quãng bị trừ nặng hơn lỗi có thể thử lại nhanh. Kênh bị hạ vẫn có cơ hội nhỏ để phục hồi. Cấu hình không đổi; mẫu chỉ lưu tại tiến trình này và bị xóa khi khởi động lại.',
  },
} as const

export function registerAdaptiveRoutingTranslations(instance: I18n) {
  const register = () => {
    for (const [language, strings] of Object.entries(
      adaptiveRoutingTranslations
    )) {
      instance.addResourceBundle(language, 'translation', strings, true, true)
    }
  }
  if (instance.isInitialized) register()
  else instance.once('initialized', register)
}

registerAdaptiveRoutingTranslations(i18n)
