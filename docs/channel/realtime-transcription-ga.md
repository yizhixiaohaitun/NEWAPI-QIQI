# OpenAI Realtime GA 转写渠道

`/v1/realtime?intent=transcription&model=<公开路由模型>` 使用专用转写入口。路由模型仍用于渠道选择、token 模型权限和计费；选路及渠道模型映射完成后，标准 GA 上游 URL 仅保留 `intent=transcription` 和其他查询项，不携带路由 `model`。首次 `session.update` 的 `session.audio.input.transcription.model` 会替换为该渠道最终映射后的上游模型，并在上游 `session.updated` 确认一致后回传公开模型名。

- 官方 `api.openai.com` OpenAI 渠道默认走 GA，不发送 Realtime Beta 头或子协议。
- 其他 OpenAI 兼容渠道默认拒绝转写，不向未确认上游发握手。仅在明确确认上游支持同一 GA 转写协议后，在该渠道「其他设置」加 `"realtime_transcription_ga": true`；关闭/删除该值可撤销。它只影响 OpenAI 类型的专用转写握手，不改普通 Realtime、Azure 或其他渠道。
- 客户端地址仍为 `/v1/realtime?intent=transcription&model=<公开模型>`，收到 `session.created` 后发送 GA `session.update`，转写模型放在 `session.audio.input.transcription.model`。不需要提交上游凭据子协议。

显式旧版 `OpenAI-Beta: realtime=v1` 或 `openai-beta.realtime-v1` 子协议在客户端升级前返回 HTTP 400；若渠道头覆盖在选路后才引入上述标记，客户端收到 `unsupported_realtime_beta` 错误事件。两者均不会连接上游。请移除旧版标记并按 GA 格式发送；不要给未知上游打开该开关。普通 Realtime 继续保留其现有 Beta 行为。
