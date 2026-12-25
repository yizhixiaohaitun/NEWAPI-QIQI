# OpenAI Realtime GA 转写渠道

`/v1/realtime?intent=transcription&model=<公开路由模型>` 使用专用转写入口。路由模型仍用于渠道选择、token 模型权限和计费；选路及渠道模型映射完成后，标准 GA 上游 URL 仅保留 `intent=transcription` 和其他查询项，不携带路由 `model`。首次 `session.update` 的 `session.audio.input.transcription.model` 会替换为该渠道最终映射后的上游模型，并在上游 `session.updated` 确认一致后回传公开模型名。

- 官方 `api.openai.com` OpenAI 渠道默认走 GA，不发送 Realtime Beta 头或子协议。
- 其他 OpenAI 兼容渠道默认拒绝转写，不向未确认上游发握手。仅在明确确认上游支持同一 GA 转写协议后，在该渠道「其他设置」加 `"realtime_transcription_ga": true`；关闭/删除该值可撤销。它只影响 OpenAI 类型的专用转写握手，不改普通 Realtime、Azure 或其他渠道。
- 客户端可以只连 `/v1/realtime?intent=transcription`。若附加 `&model=<公开模型>`，必须与首个 `session.update` 中的公开模型一致。不需要提交上游凭据子协议。

## 实时听写示例

收到 `session.created` 后发送以下配置（参考 [OpenAI 实时转写指南](https://developers.openai.com/api/docs/guides/realtime-transcription)）：

```json
{
  "type": "session.update",
  "session": {
    "type": "transcription",
    "audio": {
      "input": {
        "format": {"type": "audio/pcm", "rate": 24000},
        "transcription": {
          "model": "gpt-live-transcribe",
          "languages": ["zh-cn", "en"],
          "keywords": ["AC-42"],
          "prompt": "客户正在咨询 AC-42。",
          "delay": "low"
        },
        "turn_detection": null
      }
    }
  }
}
```

- `transcription` 内只有 `model` 必填。`languages` 为语言代码数组，实际支持的语言和提示长度由上游决定；旧客户端的 `language` 在公开模型或映射目标为 `gpt-live-transcribe` 时转换为单元素数组，其他模型保持单数。两种写法不能同时传。`keywords` 为单行字符串数组，不能包含 `<`、`>`、回车或换行。`delay` 可取 `minimal`、`low`、`medium`、`high`、`xhigh`。
- 手动分段：`turn_detection` 可省略或为 `null`，网关发往上游时明确设为 `null`。不支持 `server_vad` 或 `semantic_vad`。Live 回执省略此字段时，网关补回 `null`；客户端看到的会话 ID 与 `session.created` 一致。
- 等到 `session.updated` 再用 `input_audio_buffer.append` 分块发送 Base64 编码的单声道 PCM16 24 kHz 音频。Live 上游可以在提交前返回 `conversation.item.input_audio_transcription.delta`，网关立即转发。客户端在一句结束时发 `input_audio_buffer.commit`，以同一 `item_id` 的 `input_audio_buffer.committed` 和 `conversation.item.input_audio_transcription.completed` 定稿；之后才能开始下一句。网关每条连接只接受一次配置，改配置请重新连接。

## `gpt-live-transcribe` 计费

仅此实时转写入口的公开模型或最终映射精确命中 `gpt-live-transcribe` 时，按音频时长 **$0.017/分钟**，再乘实际分组倍率和活动折扣。4 倍分组无折扣时一分钟 **$0.068**，使用 500000 quota/美元时为 34000 quota。每次连接先预留一秒，不是起步价。仅统计音频，不叠加输出文字、旧 token 倍率或按次价。

以每句上游 `usage.type=duration` 的 `seconds` 为准，保留小数秒；缺失或只报有效 token 用量时，按成功发送的 PCM16 单声道 24 kHz 字节数除以 48000，断线未完成的句子也按已发送音频处理。按累计总量预留，结束一次结算，零秒退回，拒绝的分片不收费。其他模型保持原计费方式。参见[官方听写费率](https://developers.openai.com/api/docs/models/gpt-live-transcribe)。

## 旧协议

显式旧版 `OpenAI-Beta: realtime=v1` 或 `openai-beta.realtime-v1` 子协议在客户端升级前返回 HTTP 400；若渠道头覆盖在选路后才引入上述标记，客户端收到 `unsupported_realtime_beta` 错误事件。两者均不会连接上游。请移除旧版标记并按 GA 格式发送；不要给未知上游打开该开关。普通对话的协议选择、WebRTC 及图片输入另见 [Realtime GA 对话接入](realtime-ga.md)，与本转写开关独立。
