# Astra 24 小时持续推理

通过 `POST /v1/responses` 选择支持持续推理和托管时钟的原生 Responses 上游。普通转发即可，不要求开启原包透传。该模式按请求开启，不改变默认推理强度。不要配置覆盖 `reasoning` 或 `tools` 的渠道参数，也不要转成 Chat Completions、Messages 或 Gemini。

```json
{
  "model": "gpt-6.3-astra",
  "input": "检查赛程中是否有时间冲突",
  "reasoning": {"experimental": {"persistent": {"deadline": "24h"}}},
  "tools": [{"type": "clock"}],
  "store": false,
  "include": ["reasoning.encrypted_content"],
  "stream": true
}
```

- `24h` 是当前唯一支持的值。不要同时指定 `reasoning.effort`、`truncation`、`conversation` 或多智能体功能。普通函数可以与托管 `clock` 共存。
- 首次启用时在响应的 `output` 中检查 `type: "reasoning_deadline"`、`reason: "activated"` 和 UTC `deadline`。仅凭 HTTP 200 或请求带有 `clock` 不能确认启用。
- 使用上面的 `store:false` 时，按顺序发送原 `input`、完整的上次 `output` 和本地函数的 `function_call_output`。保留密文、消息 `phase`、时间提醒和时钟记录。时钟由上游执行，客户端不要另发时钟结果。续轮仍带相同的 `reasoning` 和 `tools`。
- 工具耗时计入本轮 24 小时；模型可以提前结束。续轮未返回新截止时间时沿用原值。只有主动续时才在工具结果后紧接 `{"type":"configuration_update","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`，中转不会自行添加。
- 到期检查 `status: "incomplete"` 的 `incomplete_details.reason: "reasoning_deadline_exceeded"`（流式为 `response.incomplete`）。即使没有文本，也不应将到期当作空流重试。过期后提交工具结果可能收到 HTTP 400。

这里使用普通 HTTP 或 SSE，不提供后台任务轮询。24 小时是模型单轮上限，不会延长客户端、中转或反向代理的连接超时。
