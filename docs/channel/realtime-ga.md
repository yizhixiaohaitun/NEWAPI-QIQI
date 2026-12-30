# OpenAI Realtime GA 对话接入

这是 New API 的网关协议支持。需要支持对应协议的 OpenAI 类型渠道和模型；不把普通聊天模型自动变成实时模型。不改客户端采集方式。

| 需要的能力 | 入口 | 前置条件 |
| --- | --- | --- |
| 服务端实时对话，网关转发事件 | `GET /v1/realtime?model=<公开名>`，升级 WebSocket | 官方 OpenAI 地址，或已确认 GA 兼容的渠道；按量倍率 |
| 浏览器实时通话，媒体直连 | `POST /v1/realtime/client_secrets` → `POST /v1/realtime/calls` | 可路由的 OpenAI 类型渠道、正数按次价；上游须实际支持 Realtime WebRTC |
| GPT-Live WebRTC | `POST /v1/live/sessions`，JSON `session` + `transport` | `gpt-live-1.2` 语音按上游累计秒数；需支持 Live API 和服务端旁路 |
| 服务端代浏览器交换 Realtime SDP | `POST /v1/realtime/calls`，multipart | 同上，无需先领临时凭证 |
| 仅听写 | `GET /v1/realtime?intent=transcription` | 见 [GA 转写](realtime-transcription-ga.md) |

## 开通和回退

渠道管理 API 的 `settings` 是 **JSON 字符串**（复数，不是代理所在的 `setting`）。无需添加 `realtime_webrtc`；该旧字段保留用于读取历史配置，但不再控制 WebRTC 是否尝试。`realtime_ga` 仅控制非官方兼容渠道的 WebSocket GA 对话，Azure 和独立的 `realtime_transcription_ga` 不变。

- WebRTC 会对符合前置条件的 OpenAI 类型渠道自动尝试 SDP 协商，不要求手工打开渠道开关。普通聊天或转写模型不会因此变成实时模型；上游必须实际支持 Realtime WebRTC。
- 自动尝试不是能力探测：建连时网关才把 SDP offer 发送给所选上游。上游拒绝或返回无效 answer 时建连失败并退还预扣；普通按次模型只在收到格式有效的成功 SDP answer 后按次结算。仅具备 HTTPS（本地回环测试可用 HTTP）、渠道凭证、可路由模型映射，且没有网关无法保证执行的请求头/参数覆盖或渠道系统提示的渠道会尝试。
- **建议用两个公开别名**，例如 `voice-ws` 按量、`voice-rtc` 按次，通过 `model_mapping` 映射到同一个上游实时模型。模型权限、选路、计价按公开名，发送给上游的 `model` 使用映射后的名字。不要为 WebRTC 改掉已有按量模型的定价；普通按次 WebRTC 必须给公开别名配置正数按次价。多渠道分发时仍须保证模型权限与计价一致；实际选中的渠道是否支持 SDP 以协商结果为准。

## WebSocket 对话与图片

服务端以 `Authorization: Bearer <New API 令牌>` 连接 `wss://<网关>/v1/realtime?model=voice-ws`。以下每个 JSON 各发一帧；先等 `session.created`，再发 `session.update`，等配置确认后再提交内容。示例使用手动轮次，图片占位串替换为实际 PNG 的 Base64。不要加 `OpenAI-Beta: realtime=v1`。

```jsonl
{"type":"session.update","session":{"type":"realtime","output_modalities":["audio"],"audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"turn_detection":null},"output":{"voice":"marin"}}}}
{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"图里有什么？"},{"type":"input_image","image_url":"data:image/png;base64,<BASE64>"}]}}
{"type":"response.create"}
```

语音可用 `input_audio_buffer.append` 后 `input_audio_buffer.commit`，手动轮次再发 `response.create`；接收 `response.output_audio.delta`、`response.done` 等事件。GA 对话按上游用量回执累加，需使用正常的正倍率按量计费；检查模型、音频、图片、输出和缓存倍率。没有可信的用量回执时不要用兼容上游开通对话。按次或阶梯表达式不是该 WS 模式的计价方式。

当客户端在生成中断开时，网关会尝试取消已知的响应，最多等 2 秒接收最后的 `response.done`。按响应 ID 去重；取消且用量为零的会话退预扣。用量只取实际收到的 `response.done.usage`，上游失联或漏报可能产生未计入的成本。余额不足以追加预扣时终止会话，实扣不超过已预留金额，差额在消费日志标记。额外单独收费的输入转写、工具等不包含在该回执内，开通前请核算；独立听写请使用专用转写入口。

在上述 Realtime GA WebSocket 入口，视觉指客户端主动发送 `input_image` 单帧，不是把连续摄像头视频轨交给模型，也不会自动打开任何采集设备。此限制不适用于下文独立的 GPT-Live WebRTC 视频协商；是否看得懂、支持何种视频编解码取决于上游模型。

## 浏览器 WebRTC

**应用后端**验证自己的用户后，持 New API 长期令牌向网关发 `POST /v1/realtime/client_secrets`，`Content-Type: application/json`：

```json
{"expires_after":{"anchor":"created_at","seconds":60},"session":{"type":"realtime","model":"voice-rtc","audio":{"output":{"voice":"marin"}}}}
```

返回顶层字段 `value`（`ek_` 开头）、`expires_at`（Unix 秒）和 `session`。只将 `value` 及必要的过期时间交给浏览器。`session` 是本机已接受的初始配置和本地会话标识，不是上游实例；提供方最终校验及默认值以建连后的 `session.created` 为准。不要把长期令牌、上游密钥、私有指令或工具凭据放进网页。

**浏览器**在本地 `pc`（RTCPeerConnection）上添加用户许可的音频轨或接收方向，创建数据通道，再把 SDP 发回**同一网关**：

```js
const events = pc.createDataChannel('oai-events');
const offer = await pc.createOffer();
await pc.setLocalDescription(offer);
if (pc.iceGatheringState !== 'complete') {
  await new Promise(resolve => {
    const check = () => {
      if (pc.iceGatheringState === 'complete') {
        pc.removeEventListener('icegatheringstatechange', check);
        resolve();
      }
    };
    pc.addEventListener('icegatheringstatechange', check);
    check();
  });
}
const answer = await fetch(`${gateway}/v1/realtime/calls`, {
  method: 'POST',
  headers: { Authorization: `Bearer ${value}`, 'Content-Type': 'application/sdp' },
  body: pc.localDescription.sdp,
});
if (!answer.ok) throw new Error((await answer.json()).error.message);
await pc.setRemoteDescription({type:'answer', sdp:await answer.text()});
```

成功为 200/201 和原始 `application/sdp`；可读取规范化的 `Location`（若提供）。`events` 打开后可用 `events.send(JSON.stringify(event))` 传上述图文和控制事件；音频走媒体轨。网页应自行处理 `pc.ontrack`、错误及关闭。一个会话不要同时提交两种建连请求。

**另一种方式**：在应用后端用长期令牌直接 POST `/v1/realtime/calls`。`multipart/form-data` 使用 `sdp`（offer）和 `session`（上例内层对象的 JSON 字符串），支持普通 FormData 字段和 SDK 的类型化文件部件。若只有原始 `application/sdp` 且使用长期令牌，带 `?model=voice-rtc`。网关要求明确路由模型，不猜默认模型。会话上限 64 KiB，单份 SDP 上限 128 KiB。Realtime WebRTC 不支持独立转写、SIP 操作或 `?call_id=` 旁路接入。

### GPT-Live WebRTC

GPT-Live 使用独立的 Live API 会话协议，不把 `type: live` 当成 Realtime GA 会话转发。客户端向网关的 `POST /v1/live/sessions` 发送 JSON：

```json
{
  "session": {"type": "live", "model": "gpt-live-1.2", "audio": {"output": {"voice": "marin"}}},
  "transport": {"type": "webrtc", "sdp": "<完整 SDP offer>"}
}
```

网关将公开模型按渠道映射后转发到该渠道的 `/v1/live/sessions`，再把上游的 `session.id` 和 SDP answer 按 Live API 的 JSON 结构返回。浏览器把 `transport.sdp` 设为 remote answer；媒体和数据通道随后由浏览器与上游直连，数据通道使用 Live API 事件协议（例如 `session.started`），不是上面的 Realtime GA 事件协议。也可以先向 `POST /v1/realtime/client_secrets` 签发本地短期凭证，把返回的 `value` 作为 `POST /v1/live/sessions` 的 Bearer token；session 中应使用 `type: live`。这条路由只创建 WebRTC Live 会话，不提供通用 Live WebSocket、SIP 或后续会话控制 API。

#### `gpt-live-1.2` 语音按时长结算

- 公开名或渠道映射终点精确命中 `gpt-live-1.2` 时，普通语音 **$0.05/分钟**、暂停推理的待机 **$0.02/分钟**，按秒合并后乘以实际分组倍率和活动折扣。4 倍组无折扣分别为 **$0.20、$0.08/分钟**。静音、没说话、等待后台不等于暂停。旧的按次价或 token 倍率不叠加。其他 WebRTC 模型仍按次。
- 预留 15 秒普通语音费用（4 倍组 $0.05）。上游累计计费秒数已包含初始化抵扣，**不另加 15 秒**。例：上游报普通语音 60 秒、暂停 30 秒，4 倍组共 $0.24。网关只用服务端 `session.usage.updated` / `session.closed.usage` 的秒数，不看前端计时。`active_seconds`、`paused_seconds` 的和须等于 `seconds`，仅有总秒数视为普通语音。
- 上游返回有效 SDP 后，网关使用同一渠道与组织通过 `wss://<上游>/v1/live/sessions/{session_id}/attach` 连接可信旁路。握手失败不返回 SDP，退回用户预扣；可能仍有上游初始化成本。上游需支持旁路、累计用量事件和 `session.close`。中途只增加预留，结束只结算一笔。累计秒数不会回退；总秒数不变时，用 `event_id` 识别已处理的用量回放，防止断线重连后旧的普通/待机拆分覆盖新拆分。新的有效最终回执优先。余额不足、60 秒无新用量或用量更新的去重记录异常（单个 ID 超过 1024 字节或同一总秒数超过 1024 个不同 ID）会请求关闭，断线最多再接一次请求结束。不能假设旁路断开就意味着媒体已结束。
- 没收到最终回执时只结算已确认的累计量，释放多余预留；从未收到用量则不收费，消费记录标记 `usage_incomplete`。无法补足已发生的费用时以已预留额度为限，记录 `settlement_failed` / `unsettled_quota`。计量在进程内，正常停机请求关闭并等待结算，强制终止或上游彻底失联仍须核账。
- 允许 Live WebRTC 协商音频、视频及数据通道（例如 H.264 视频）；视频帧直连上游，不经过网关计量。按奇奇于 2026-12-30 的明确决定，视频不另设费率、不推算视频秒数或视频 token，也不加视频专属费用；仍只按服务端旁路确认的音频活动/待机秒数使用现有 Live 时长费率结算。拒绝收费的 Responses/Decisions 委派及触发器；前端数据通道仅能关闭、静音/取消静音和追加指令、思考、评论，不能事后改收费配置。配置别名请保证所有路由使用同一计费类型，避免同名异价。
- 建会的 HTTPS 请求可用 HTTP/2。首次连接和重连计量旁路时，网关单独使用 HTTP/1.1 WebSocket Upgrade，沿用渠道代理和证书配置。反向代理要支持该路径的 WebSocket 升级，无需全局关闭 HTTP/2。
- **排查 `502 live_meter_unavailable`**：用响应头 `X-Oneapi-Request-Id` 在网关日志查 `Live meter attach failed`。`handshake status=401/403` 核对上游凭据、组织、旁路权限及代理策略；`404` 核对 `/attach` 路由与会话是否仍有效；`tls_verify` 核对证书与信任链；`transport` / `timeout` 核对网络、代理与升级转发。`unsupported_media` / `invalid_session_id` / `invalid_endpoint` 表示上游应答或渠道地址未通过检查，`canceled` / `shutting_down` 分别表示请求取消或网关停机。通话中断线后重连失败查 `Live meter reattach failed`，并核对消费记录中的 `usage_incomplete`。
- 参考：[Live 模型定价](https://developers.openai.com/api/docs/models/gpt-live-1.2)、[语音延迟与成本](https://developers.openai.com/api/docs/guides/voice-latency-cost)、[Live 旁路协议](https://developers.openai.com/api/reference/resources/live/sideband-websocket)。

### 凭证与费用

- 本地 `ek_` 不是 OpenAI 密钥，不能拿到 OpenAI、其他接口或 WS 上用。默认有效 600 秒，可配 10–7200 秒。签发不扣费；同一凭证可在有效期内多次建连，每次单独计费。不可用另一份 session 覆盖签发配置。数据通道直连后，后续会话更新由上游处理，不应把初始指令当成不可变的权限控制。
- 凭证仅存单进程内存，重启失效，多副本要将签发与使用路由到同一进程。每用户最多 32 个、全进程最多 1024 个未过期凭证。每次建连重新查父令牌、账号、IP、分组、模型权限、渠道、价格和额度；注意应用后端与浏览器出口 IP 可能不同。撤销凭证或关渠道不能切断已直连的媒体。
- 其他按次 WebRTC 模型：网关看不到后续直连媒体的完整用量。必须显式配置正的按次价格 `ModelPrice`，按现有分组/折扣计算并足额预扣，收到通过基本 SDP 格式检查的上游成功应答后结算一次；上游拒绝、协议错误等未取得应答时退回预扣，不跟随重定向。**计费点不是连通 ICE 或首次说话**：客户端断网、播放失败或通话时长不会改变该笔费用。不要依赖前端自报 token 计费；开通前按上游最长会话成本评估风险。只写按次消费记录，不记录 SDP 或临时凭证正文。
- `401` 重新签发并检查父令牌、过期及实例；`403` 检查模型权限、IP 和额度；`400/415` 核对会话与请求类型；`429` 检查速率和凭证数量；`503 webrtc_requires_call_price` 检查公开模型的正数按次价格；`503 webrtc_unavailable` 检查是否为可路由的 OpenAI 类型渠道及 HTTPS、凭证、策略覆盖等网关前置条件；`502 webrtc_upstream_error` 或 `502 invalid_sdp_answer` 表示上游拒绝或响应不符合 SDP 协议，不能据此把该上游当成已支持。

## 本机复验

- `go test -mod=readonly -run=TestRealtime ./router ./middleware -count=1`：真实网关路由、内存 SQLite、本机模拟上游，含 GA、Live 和转写测试。
- `go test -mod=readonly -tags=rtc_browser ./router -run '^TestRealtimeWebRTCChrome$' -count=1 -v`：可选，需要 `python`、Playwright Python 和已安装的 Chrome；用两个本机 RTCPeerConnection 验证 Realtime GA SDP、DataChannel 发图与回执，不打开摄像头或麦克风。
- `go test -mod=readonly -tags=rtc_browser ./router -run '^TestRealtimeWebRTCLiveChrome$' -count=1 -v`：用两个本机 RTCPeerConnection 实测 Live JSON 建连、SDP answer、DataChannel 打开和关闭事件。模拟上游同一端口使用 HTTP/2 建会、HTTP/1.1 升级 WSS 并单独发送计量回执，不访问真实模型。
- 参考：[官方 Realtime WebRTC 指南](https://developers.openai.com/api/docs/guides/realtime-webrtc)、[Live API 官方 Node SDK](https://github.com/openai/openai-node/blob/master/src/resources/live/live.ts)、[Realtime Calls SDK](https://github.com/openai/openai-node/blob/master/src/resources/realtime/calls.ts)、[Realtime Client Secrets SDK](https://github.com/openai/openai-node/blob/master/src/resources/realtime/client-secrets.ts)。
