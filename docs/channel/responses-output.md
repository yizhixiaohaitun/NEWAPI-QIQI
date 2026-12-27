# Responses 输出模式

控制原生 `POST /v1/responses` 返回给客户端的普通 JSON 和流式 SSE。保存后对新请求生效；同一个请求的所有事件与重试使用同一模式。它不修改发给模型的内容，也不改变计费、缓存或原有用量修正。

- 默认主题：`/system-settings/models/global` → 全局模型配置 → Responses 输出模式。
- 经典主题：`/console/setting?tab=models` → 模型相关设置 → 全局设置 → Responses 输出模式。
- 后台选项：`general_setting.responses_output_mode`。缺省或读到非法值时使用 `official`，保存时拒绝非法值。

| 模式 | `instructions` | `tools` | 上游回显的 `input` 和纯 Codex 心跳 |
| --- | --- | --- | --- |
| 官方兼容 `official`（默认） | 上游回显非空值时只使用客户端原始指令，否则为 `null` | 只保留客户端声明并由上游回显的工具及字段 | 去除 |
| 精简输出 `lean` | `null` | `[]` | 去除 |
| 原始透传 `raw` | 沿用原有返回 | 沿用原有返回 | 不额外过滤 |

前两种模式只处理已存在的字段，不给缺失字段补值。工具按类型、名称、MCP 服务标签匹配，命名空间内递归匹配；不回显 MCP 的 `authorization` 和 `headers`。`raw` 可能暴露渠道预设、内部工具和输入历史，只适合可信环境排查兼容问题，并非逐字节透传。

[OpenAI Responses 对象](https://platform.openai.com/docs/api-reference/responses/object)本身包含指令和工具定义。流式的 `response.created`、`response.in_progress`、`response.completed` 等事件可重复携带整个对象，所以兼容模式不保证返回很短。客户端发送的工具定义很多时，如不依赖回显，可切到精简输出。两者都保留 `output`、工具调用及其参数、推理密文、事件顺序和原始序号，不裁剪正文或工具调用中的同名字段。

只过滤 `codex.client.keepalive` 纯心跳（可带非负整数序号）；含审核、错误或额外数据的帧保留。该选项不处理 `/v1/responses/compact`、Chat 转换、Realtime，也不会对模型生成的文本或自定义元数据进行脱敏。
