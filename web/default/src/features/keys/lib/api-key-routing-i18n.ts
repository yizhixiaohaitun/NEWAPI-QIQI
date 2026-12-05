/*
Copyright (C) 2023-2026 QuantumNous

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
import i18n from 'i18next'

// Keep the routing copy within the API keys feature. Other languages fall back to English.
const translations = {
  zhCN: {
    'Use existing group settings': '沿用原分组设置',
    'Pick a strategy to automatically use your available groups. Exclusions are optional.':
      '点选一个策略，就会在当前可用分组里自动选路。排除项可不填。',
    'Previously selected groups': '原来选定的分组',
    'This key keeps its previous group range unless you switch to all available groups.':
      '这把密钥保留原分组范围，除非你改为使用所有可用分组。',
    'Use all available groups': '使用所有可用分组',
    'All available groups': '所有可用分组',
    'Excluding groups: {{groups}}': '排除：{{groups}}',
    'Excluded groups': '排除分组',
    'Select groups to exclude (optional)': '选择要排除的分组（可选）',
    'Only select groups you want automatic routing to skip.':
      '只选自动路由不该走的分组。',
    'Keep at least one available routing group.': '至少保留一个可用路由分组。',
    'Exclude at most 50 groups.': '最多排除五十个分组。',
    'Exclude only concrete groups.': '只能排除具体分组。',
    'Price compares the billing multipliers you pay for the same model.':
      '价格优先比较同一模型实际使用的计费倍率。',
    'Provider routing': '提供商路由',
    'Custom routing': '自定义路由',
    'When off, this key uses the single group or site automatic group setting.':
      '关闭后，此密钥使用单个分组或站点的自动分组设置。',
    'Routing groups': '路由分组',
    'Select routing groups': '选择路由分组',
    'Select one or more available groups. With multiple groups, requests can fall back across groups by default.':
      '选择一个或多个可用分组。选中多个分组时，请求默认可以跨组回退。',
    'Loading routing groups…': '正在加载路由分组…',
    'Could not load routing groups.': '无法加载路由分组。',
    'Available routing groups have not loaded. Try again or turn off custom routing.':
      '可用分组尚未加载，请重试或关闭自定义路由。',
    'Select at least one routing group.': '请至少选择一个路由分组。',
    'Remove routing groups that are no longer available.':
      '请移除已不可用的路由分组。',
    'Provider routing mode': '提供商路由模式',
    'Automatic routing': '自动路由',
    'Specific providers': '指定提供商',
    'Routing strategy': '路由策略',
    'Default order': '默认顺序',
    'Prefer lower price': '价格优先',
    'Prefer lower latency': '低延迟优先',
    'Prefer stability': '稳定性优先',
    'Prefer higher throughput': '高吞吐优先',
    'Price prefers a lower user billing multiplier for the same model. Latency and throughput use measured data and fall back to the default order when there is not enough data.':
      '价格优先指同一模型优先使用用户计费倍率较低的线路。延迟与吞吐根据实测数据排序，数据不足时使用默认顺序。',
    'Provider priority': '提供商优先顺序',
    'Excluded providers': '忽略的提供商',
    'Select providers in priority order': '选择要按顺序使用的提供商',
    'Select providers to exclude': '选择要忽略的提供商',
    'Only providers published by the administrator and available to you can be added.':
      '只能添加管理员已公开、且当前账号可用的提供商。',
    'Providers are tried in the order shown. Use the buttons to change their priority.':
      '按列表顺序尝试提供商，可用按钮调整优先顺序。',
    'Loading routing providers…': '正在加载路由提供商…',
    'Could not load routing providers. Your selections are kept unless you remove them.':
      '无法加载路由提供商。已有选项会保留，除非你手动移除。',
    'Select at least one routing group to load available providers.':
      '请先选择至少一个路由分组以加载可选提供商。',
    'Available routing providers have not loaded. Try again or switch to automatic routing.':
      '可用提供商尚未加载，请重试或切换为自动路由。',
    'Remove providers that are not available in the selected groups.':
      '请移除所选分组中不可用的提供商。',
    'No published providers are available to select.': '没有可选的公开提供商。',
    'Clear provider exclusions': '清空忽略的提供商',
    'Select at least one provider.': '请至少选择一个提供商。',
    'A provider cannot be both prioritized and excluded.':
      '同一个提供商不能同时设为优先和忽略。',
    'Move {{provider}} up': '上移 {{provider}}',
    'Move {{provider}} down': '下移 {{provider}}',
    'Move up': '上移',
    'Move down': '下移',
    'Could not load this API key. Close and reopen the editor to try again.':
      '无法加载此 API Key，请关闭后重新打开编辑器重试。',
    'Loading API key…': '正在加载 API Key…',
  },
  zhTW: {
    'Use existing group settings': '沿用原群組設定',
    'Pick a strategy to automatically use your available groups. Exclusions are optional.':
      '點選一個策略，就會在目前可用群組中自動選路。排除項目可不填。',
    'Previously selected groups': '原先選定的群組',
    'This key keeps its previous group range unless you switch to all available groups.':
      '這把金鑰保留原群組範圍，除非你改為使用所有可用群組。',
    'Use all available groups': '使用所有可用群組',
    'All available groups': '所有可用群組',
    'Excluding groups: {{groups}}': '排除：{{groups}}',
    'Excluded groups': '排除群組',
    'Select groups to exclude (optional)': '選擇要排除的群組（選填）',
    'Only select groups you want automatic routing to skip.':
      '只選自動路由不該使用的群組。',
    'Keep at least one available routing group.': '至少保留一個可用路由群組。',
    'Exclude at most 50 groups.': '最多排除五十個群組。',
    'Exclude only concrete groups.': '只能排除具體群組。',
    'Price compares the billing multipliers you pay for the same model.':
      '價格優先比較同一模型實際使用的計費倍率。',
    'Provider routing': '供應商路由',
    'Custom routing': '自訂路由',
    'When off, this key uses the single group or site automatic group setting.':
      '關閉後，此金鑰會使用單一群組或站點的自動分組設定。',
    'Routing groups': '路由群組',
    'Select routing groups': '選擇路由群組',
    'Select one or more available groups. With multiple groups, requests can fall back across groups by default.':
      '選擇一個或多個可用群組。選取多個群組時，請求預設可跨群組遞補。',
    'Loading routing groups…': '正在載入路由群組…',
    'Could not load routing groups.': '無法載入路由群組。',
    'Available routing groups have not loaded. Try again or turn off custom routing.':
      '尚未載入可用群組，請重試或關閉自訂路由。',
    'Select at least one routing group.': '請至少選擇一個路由群組。',
    'Remove routing groups that are no longer available.':
      '請移除已無法使用的路由群組。',
    'Provider routing mode': '供應商路由模式',
    'Automatic routing': '自動路由',
    'Specific providers': '指定供應商',
    'Routing strategy': '路由策略',
    'Default order': '預設順序',
    'Prefer lower price': '價格優先',
    'Prefer lower latency': '低延遲優先',
    'Prefer stability': '穩定性優先',
    'Prefer higher throughput': '高輸送量優先',
    'Price prefers a lower user billing multiplier for the same model. Latency and throughput use measured data and fall back to the default order when there is not enough data.':
      '價格優先是指同一模型優先使用使用者計費倍率較低的線路。延遲與輸送量依實測資料排序，資料不足時使用預設順序。',
    'Provider priority': '供應商優先順序',
    'Excluded providers': '忽略的供應商',
    'Select providers in priority order': '選擇要依序使用的供應商',
    'Select providers to exclude': '選擇要忽略的供應商',
    'Only providers published by the administrator and available to you can be added.':
      '僅可新增管理員已公開且目前帳號可用的供應商。',
    'Providers are tried in the order shown. Use the buttons to change their priority.':
      '依照清單順序嘗試供應商，可使用按鈕調整優先順序。',
    'Loading routing providers…': '正在載入路由供應商…',
    'Could not load routing providers. Your selections are kept unless you remove them.':
      '無法載入路由供應商。現有選項會保留，除非你手動移除。',
    'Select at least one routing group to load available providers.':
      '請先選擇至少一個路由群組以載入可選供應商。',
    'Available routing providers have not loaded. Try again or switch to automatic routing.':
      '尚未載入可用供應商，請重試或切換為自動路由。',
    'Remove providers that are not available in the selected groups.':
      '請移除所選群組中無法使用的供應商。',
    'No published providers are available to select.': '沒有可選的公開供應商。',
    'Clear provider exclusions': '清除忽略的供應商',
    'Select at least one provider.': '請至少選擇一個供應商。',
    'A provider cannot be both prioritized and excluded.':
      '同一個供應商不能同時設為優先和忽略。',
    'Move {{provider}} up': '向上移動 {{provider}}',
    'Move {{provider}} down': '向下移動 {{provider}}',
    'Move up': '上移',
    'Move down': '下移',
    'Could not load this API key. Close and reopen the editor to try again.':
      '無法載入此 API Key，請關閉後重新開啟編輯器再試。',
    'Loading API key…': '正在載入 API Key…',
  },
}

const register = () => {
  for (const [language, strings] of Object.entries(translations)) {
    i18n.addResourceBundle(language, 'translation', strings, true, true)
  }
}

if (i18n.isInitialized) register()
else i18n.once('initialized', register)
