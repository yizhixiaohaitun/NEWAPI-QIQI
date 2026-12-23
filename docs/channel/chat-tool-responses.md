# 按渠道和模型启用 Chat 函数调用转 Responses

本地源码默认**不开启工具自动转换**。`global.auto_chat_to_responses_enabled` 默认 true，已有安全的纯文本 Chat 在 OpenAI 渠道仍可自动转换。`global.chat_completions_to_responses_policy` 是旧强制规则，默认禁用；命中时仍先于自动规则，不检查工具白名单。全局请求体直通和渠道 body 直通均优先于两者。原生 `/v1/responses` 不经过此入口。

部署包含本补丁的服务端后，通过已有管理员选项机制设置 `global.auto_chat_tools_to_responses_policy`，值为下列 JSON（若管理接口要求字符串，将整个对象序列化为一个字符串）：

```json
{"enabled":true,"all_channels":false,"channel_ids":[71],"channel_types":[],"model_patterns":["^gpt-6[.]1-terra$","^gpt-5$"]}
```

- 保持自动总开关为 true。71 是测试 ID，必须替换为已确认该账号对**所有列出模型**支持 Responses 和函数调用的 OpenAI 类型渠道 ID；多个 ID 与模型按笛卡尔组合匹配。不能用 `all_channels:true` 或非空 `channel_types` 扩大范围，二者会让该工具策略失效。不探测权限，也不为仅支持 Chat 的账号新增权限。
- 规则用 Go 正则匹配客户端原名 `OriginModelName`，非映射后名称；如 `gpt-5` 映射为 `upstream-5`，仍写 `^gpt-5$`，出站用 `upstream-5`。增加或删除表达式后完整替换配置即可，不需改代码。使用锚点，避免通配。该例不代表真实模型可用性。
- 客户端仍 POST `/v1/chat/completions`。支持文本、首条 system、非空 function 列表（含 strict）、字符串或具名函数选择、parallel_tool_calls、assistant.tool_calls 和文本 tool 结果（即使续轮不再传 tools）。未知字段、非函数工具、非字符串工具结果、体参数覆盖、渠道 system prompt、同时给两个 token 上限等仍不自动切换。若有旧强制规则应单独核对；不保证 Chat 上游接受回退请求或保留非标准扩展。
- 撤销：先备份原值；将上述选项改为 `{"enabled":false,"all_channels":false,"channel_ids":[],"channel_types":[],"model_patterns":[]}` 或恢复原值，按现有配置同步机制确认各实例生效。不需关闭普通 Chat 自动转换。上游失败沿原错误路径返回，不在桥内再发 Chat；外层渠道重试、计费沿原机制。没有操作线上配置。

## 本地复测（Git Bash，Go 1.25.1，已缓存依赖）

```sh
GIN_MODE=release GOPROXY=off go test -mod=readonly ./relay ./relay/channel/openai ./service/relayconvert/internal/oai_chat ./service/relayconvert/internal/oai_responses -run '^Test(ChatToolBridge|SafeChatResponsesBridge|HeaderOnlyOverrides|OaiResponsesToChat|ChatCompletionsRequestToResponses|ResponsesResponseToChat|ResponsesStreamEventToChat|FinalizeResponsesToChat|RequestCompatibilityHTTP)' -count=1
```

`TestChatToolBridgeRoute` 通过 TextHelper / ResponsesHelper 发往本机 httptest，故意返回 400 核验单次请求、实际路径和错误；`TestChatToolBridgeReply` 直接运行桥及真实适配器检查 200 JSON、续轮文本、SSE 增量与最终快照去重、结束和用量，绕开真实结算。不覆盖部署、控制器重试、真实余额、渠道权限或线上配置加载。
