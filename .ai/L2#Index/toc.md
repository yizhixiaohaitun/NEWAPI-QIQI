# NEWAPI-QIQI L2#规范索引 (Index)

> **定位**：NEWAPI-QIQI 项目规范索引  
> **架构**：ZERO v2.0.0 六层架构  
> **适用范围**：new-api 本地开发、CI 构建、线上部署

---

## 可选自适应渠道分流

- `setting/operation_setting/adaptive_routing_setting.go` 注册 `adaptive_routing_setting.enabled`，默认关闭。关闭恢复原先的手工选路（含旧数据库路径过滤顺序、边界票及缓存零权重语义）；开启后不改写手动设置，不新增重试或后台请求。
- `model/adaptive_routing.go` 管理本进程按渠道、原始模型及请求体验（流式/非流式）分别记录的最近 20 次可归因尝试，至少 5 次才生效。首段有效输出或非流整答等待满 3 秒、单次流中停顿满 2 秒扣 65 分；等待满 8 秒、单次停顿满 5 秒或反复停顿、未测到等待的首字超时或没有实际重试的失败扣 100 分；耗时不足 3 秒且实际换线的快错扣 35 分；单次只取最重一项。健康分为 100 减平均损失，取整，最低 5。流畅档按 80、60、35 分划分；至少半数尝试有问题时至少降一档。诊断的问题率是有问题尝试数/近期入窗数，不等于预测概率。恢复取决于后续样本；24 小时无新样本、重启或有界淘汰后为冷启动，不等于已证实健康。
- `model/channel_cache.go` / `model/ability.go` 在开启时先按分组、模型、请求路径、排除项筛选所有手工层。`model/adaptive_routing_pool.go` 为两套选择器与面板共用的计划：先选流畅档、再选同档手工优先级，同层按 `(手工权重+1)×健康分` 抽取。零为中性、一比零多一份基础票。普通首轮为较差档留总计不到 5% 的恢复探测，不受坏线数量和极端手动权重挤占；有排除项时重选余下最佳层，无排除的重试依复合层递进，两者不探测。亲和与指定渠道维持原约束。
- 默认与经典主题左侧「路由权重」调用 `GET /api/channel/routing_weights`，选择实际分组、原始模型、请求路径和重试条件，展示当前节点的理论池内中签率（精确比为有效票数除以总票数），不测实流量或抽签旁路；旧数据库模式保留原来只按权重排序的查询，等权时按本次查询返回顺序计首末渠道的边界票差。窗口只统计已入样的分类，不保留原始错误或未入样原因；资产请求失败不一定来自上游。`PUT` 使用现有渠道写权限和旧值比较，只调整渠道级手工权重与优先级，更新该渠道所有现有能力记录并刷新本机缓存，不影响其他字段。
- 面板和两主题的查询缺省均为非流式（只看整答等待，没有流中停顿）；切换流式后显示首段有效输出和停顿。显示主选流畅档、各自窗口的观察问题率及分类计数；手动对照是在同一批可选线路上忽略流畅性的分配，不等于关闭开关的旧规则。路由面板回归入口：`model/routing_fluency_integration_test.go`、`model/routing_weights_test.go`、`controller/routing_weights_test.go`、`router/channel_router_test.go`，验证真实选择器跨手工层、快错优于久等、理论票数、真实 HTTP 只读、写入冲突、管理权限、自动禁用不覆盖改权和并发缓存不回退。`controller/adaptive_routing_http_test.go` 使用本地上游验证实际入样与页面诊断口径。
- `service/adaptive_routing_observe.go` 分类同步尝试；普通文本转发由 `controller/adaptive_attempt.go` 合并流结束状态和 `relay/common/adaptive_timing.go` 的上游等待时间。每次尝试独立计时：连接头、心跳和空帧不当作首字；只计算上游读等待，不把下游写阻塞、其他线路的重试或计费时间算作卡顿。发出内容前的快错，只有替代请求确实发出才轻罚。用户取消、请求总预算超时和可识别的本地/参数问题不归咎渠道。异步提交和轮询不采样；竞速只记归入主流程的一路；同步资产请求沿用原归因。
- 本地验收脚本（花祈交付目录 `outputs/routing-fluency-release-20261130/e2e/verify.py`）：用 `python verify.py <已编译网关>` 启动隔离实例和三个本机模拟上游，检查慢首出、输出停顿、真实换线、恢复与两套主题的路由权重页。加 `--api-only` 跳过页面检查。
- 默认主题模型与路由 → 路由可靠性、经典主题监控设置提供 `自动分流` 开关；`routing-reliability-form.ts` 为默认主题表单映射/校验契约，独立翻译模块避免改大词库。
- 回归入口：`model/adaptive_routing_test.go`、`model/adaptive_routing_distribution_test.go`、`service/adaptive_routing_observe_test.go`、`controller/adaptive_routing_http_test.go`，覆盖关闭、降流与回流、探测票数、模型隔离、容量/过期、并发、极端权重、两种选择路径及优先级和失败排除。真实Relay入口验证故障及恢复实际写入健康状态；前端表单测试与本地Chrome验证开关保存和刷新。

## 额度增加日志

- `model/log.go`：真实日志类型 `LogTypeQuotaIncrease=8`，管理员额度增加与通用管理类型3分开；新写审计保持管理员/目标用户/请求信息，历史记录在查询读取时归类，不迁移日志数据库。
- 默认主题：`web/default/src/features/usage-logs/constants.ts` 统一类型标签/筛选，`src/routes/_authenticated/usage-logs/$section.tsx` 接受类型8；列表与详情仍显示管理员操作审计。经典主题：使用日志筛选/类型徽章/管理员详情同步支持类型8。
- 回归：`web/default/src/features/usage-logs/lib/quota-increase.test.ts` 验证显示及真实类型筛选参数；后端额度增加专项覆盖历史分页、计数、私有字段、消费统计与减少/覆盖等不误归类。

## 📋 快速导航

先读项目级规则，再读 ZERO 通用规则。

### 项目级最高优先级

- **NEWAPI-QIQI 开发规范** - `00.project-01.development-rules.md`
  - Docker 镜像必须默认在 GitHub 构建
  - 禁止默认在业务服务器上构建 Docker 镜像
  - 生产服务器只负责拉取镜像、重启容器、健康检查和回滚
  - 官方 new-api 基线必须清晰

### ZERO 通用理念

ZERO 是以文件夹路径为唯一主体的命名规范框架（路径为王）。本项目采用其六层 `.ai` 架构和通用规范。

### 📂 目录说明

- **L3#Standards/standards/** - 完整规范（当前唯一规范主版本）
  - 核心架构原则
  - 路径映射规范
  - API、数据库、前端、质量规范
  - 详细说明和多个例子

- **L3#Standards/references/** - 参考实现
  - 管理后台布局
  - 组件实现
  - 最佳实践示例

- **L3#Standards/inspirations/** - 灵感来源库
  - Claude-Code-Source 参考
  - 企业级项目经验

### 🗂️ 主题索引

#### 工具与开发流程

- **Hooks 与规范同步** - `09.tool-04.hooks.md`
  - Hook 配置规范（支持 hook 的 IDE）
  - 规范同步冲突检测流程（开发方法论级，适用所有环境）
  - 自动触发 vs 手动执行
  - 逐步纯化历史文档

- **脚本管理** - `09.tool-01.gogogo-sh.md`
  - gogogo.sh 统一入口脚本
  - 部署、开发、缓存管理

- **AI 记忆体系管理** - `09.tool-03.ai-gogogo.md`
  - gogogo.sh 8：IDE 映射管理（L1#项目概览 (Overview)/L2#规范索引 (Index)/L3#完整规范 (Standards) → 各 IDE）
  - gogogo.sh ai：AI 体系状态、Kiro specs 同步、L4#操作日志 (Changelog) 日志

- **AI 记忆体系架构** - `10.ai-memory-01.architecture.md`
  - 六层架构（L0#工作执行 (Execution) - L5#知识图谱 (Knowledge)）
  - 文档蒸馏与映射

- **六层架构命名规范** - `10.ai-memory-02.naming.md`
  - 六层架构文件命名规范
  - 各层命名方式和分类编号

- **六层架构官方命名对照表** - `10.ai-memory-03.six-layer-naming.md`
  - 中英文命名对照表
  - 文件夹和文档引用格式
  - 从旧七层迁移到六层的步骤

#### 工作流与集成

- **工作流集成** - `08.workflow-00.integration.md`
  - CI/CD 集成
  - Git 工作流
  - 部署流程
  - 自动化测试

- **na.q.srl 部署排障经验** - `../L4#Changelog/2026-07-09-newapi-qiqi-na-q-srl-deploy-lessons.md`
  - SSH 必须优先使用 `.env` 的 `SERVER_IP` 和 `QIQI_SSH_KEY`
  - 生产 compose 文件是 `/opt/new-api/docker-compose.prod.yml`
  - 端口冲突、模板 compose 误用、健康检查和嵌套 git 仓库处理经验

### Fish Audio 语音测试与能力展示

- `controller/channel-test.go`：Fish Audio 的 `s2.1-pro` / `s2-pro` 自动测试使用非流式语音合成，转换后的二进制音频不按聊天响应校验或记录；显式其他端点不改，流式测试明确拒绝。
- `common/endpoint_type.go`、`common/endpoint_defaults.go`、`constant/endpoint_type.go`：这两个模型对外展示语音端点，其他 Fish 模型不猜测能力；渠道选择仍使用已配置的模型和分组。
- 回归：`controller/channel_test_fishaudio_test.go` 使用本地模拟上游验证实际请求与展示；不验证真实 Fish 上游、转录或线上配置。
- 定价详情的语音调用示例：`web/default/src/features/pricing/lib/audio-speech-sample.ts` 生成合成请求与二进制保存代码，不使用聊天消息或 JSON 音频解析；回归入口为 `web/default/tests/audio-speech-sample.test.ts`（`bun test`）。

### Relay 完成、断连和超时回归

- `controller/relay_completion_context_http_test.go`：通过本地模拟上游覆盖响应写出后断连仍成功、上游执行中真实取消返回 499、请求总时限返回上游超时；成功场景检查未记录错误日志。
- `controller/relay_first_byte_timeout_test.go`：覆盖首字节超时按预算重试、额度用尽及已提交的流不重放。`controller/relay_error_format.go#writeRelayHTTPError` 按原状态码写出最终对客 HTTP 错误，上游超时对客为 504；回归 `controller/relay_http_error_test.go`。

### Relay 对外错误隐私边界

- `middleware/distributor.go`：首次渠道选择失败或无渠道时，对外仅返回模型和请求 ID；分组、选中分组及底层错误只写后台日志。
- `controller/relay.go#getChannel`：重试渠道选择采用同样边界，保留原错误码和跳过重试语义。
- `middleware/auth.go#TokenAuth`：分组权限和弃用错误不返回具体分组名，后台日志保留定位信息。
- `i18n/locales/{en,zh-CN,zh-TW}.yaml`：渠道错误翻译不得包含分组或底层错误占位符。
- `service/upstream_resource.go#SanitizeFinalRelayError`：最终 HTTP/WS 错误边界同时识别上游中英文分组权限/无渠道错误；检查包装后的 message、`RelayError`/metadata/raw body，复制并净化对外错误，保留状态码、错误类型/代码、重试标记及原对象供渠道健康和后台诊断。
- `types/group_error_privacy.go`：集中定义保守语义识别与 OpenAI/Claude/嵌套错误 envelope 净化；覆盖实际的 group 下渠道获取失败、当前分组下模型无渠道、分组停用/无权限措辞，但不按固定分组名匹配。已识别错误按最小标准信封重建，仅保守保留合法错误 type/code，丢弃 provider-controlled param、metadata/details、raw/nested/数组诊断，避免敏感名称换字段泄露。
- `relay/helper/common.go`：已提交的 OpenAI、Claude、Responses SSE 与 WebSocket `WssPublicString`/`WssPublicObject` 结构化错误写出前执行同一净化；先解析 JSON 再按解码文本识别，覆盖 unicode escapes、流式数组、bare string 与嵌套 `response.error` 并统一重建。普通 completion/正常 WS 帧/拒答内容不属于错误 envelope，不改写；原始流错误只记后台日志。`relay/channel/openai/relay_realtime.go` 仅上游到客户端调用公开写出口，客户到上游仍用原始 `WssString`，不净化客户输入。
- `controller/relay.go#respondTaskError` / `publicMidjourneyError`：任务与 Midjourney 的独立错误出口同样只修改公开副本；任务检查 message、内部 Error 和附加 Data，已识别分组错误不透传附加诊断，保留状态码、计费/重试标记与后台原件。
- `model/task.go#CopyForPublicResponse` / `model/task_detail.go#SanitizeTaskPublicErrorJSON`：持久化任务的 FailReason/Data 仅在公开副本上处理；数据库原件继续供轮询、重试、计费和诊断。只处理显式失败字段和错误信封，不改写正常 prompt/output。
- `relay/relay_task.go`：`TaskModel2Dto` 统一供列表/详情使用；视频 converter 读取公开任务副本，fetch 最终响应也检查错误信封。`controller/task.go` 复用上述 DTO 与既有凭据清理。`relay/mjproxy_handler.go#coverMidjourneyTaskDto` 在公开 DTO 净化 FailReason/Description 及失败 Result 派生字段；Midjourney submit 的原始响应直写也在持久化后执行公开净化，正常成功提交字节与原始任务均不改写。
- 任务旁路回归：`controller/task_group_privacy_test.go`、`controller/relay_retry_test.go`、`model/task_group_privacy_test.go`、`relay/relay_task_group_privacy_test.go`；验证失败字段、fetch 真实写出、附加诊断、公开副本不污染原件与普通成功输出不变。
- 回归入口：`middleware/distributor_privacy_test.go`、`controller/relay_group_privacy_test.go`、`types/group_error_privacy_test.go`、`service/upstream_resource_test.go`、`relay/helper/group_error_privacy_test.go`；覆盖本地无渠道/数据库失败、上游完整 raw body 与嵌套序列化、中英文随机分组、OpenAI/Claude/Responses 流错误、后台保留原文及非分组错误/正常模型文本不受影响。

### Claude 非流式 refusal 解释兼容

- `dto/claude.go#ClaudeResponse` / `ClaudeStopDetails`：解析上游非流式 `stop_reason` 与可选 `stop_details.explanation`；缺少解释时不生成替代文案。
- `service/relayconvert/internal/claude_messages/to_oai_chat_resp.go#ResponseClaude2OpenAI`：仅在明确 `refusal`、没有正常正文且解释非空时，将上游解释逐字写入 OpenAI `message.refusal`，并同步给只读取 `message.content` 的客户端；已有正文、普通 `end_turn` 不受影响。
- `relay/channel/claude/relay-claude.go#HandleClaudeResponseData`：OpenAI 格式调用上述转换；Claude 原生格式未配置减免、未开启回包适配时继续直接透传上游响应字节；配置固定输入减免时仅按下述公开 usage 规则同步计数，不修改正文或拒绝解释。
- 回归入口：`service/relayconvert/internal/claude_messages/to_oai_chat_resp_test.go` 覆盖转换条件；`relay/channel/claude/relay_claude_test.go` 从真实非流式 handler 覆盖 OpenAI 可见性与 Claude 原生字节不变。

### Claude 原生回包格式适配（按分组）

- 默认关闭。默认主题「系统管理 → 计费与支付 → 分组定价」和经典主题「分组与模型定价设置 → 分组相关设置」的多选共用 `ClaudeResponseFormatGroups`（分组名 JSON 数组，`[]` 关闭）。`auto` 本身不可启用，以实际成功路由的 `RelayInfo.UsingGroup` 为准。手动指定渠道时，仅在渠道属于请求的具体分组时应用该组配置；组外或未确定具体分组时不适配。
- `model/option.go` 在写入前校验，和其他路由选项一起刷新；`setting/operation_setting/claude_response_format.go` 保存只读运行时分组集合，请求不查配置数据库。
- `relay/claude_handler.go` 按每次实际路由判断是否适配，仅限原生 `/v1/messages`。全局或渠道原样透传、入站或出站覆盖中的 `diagnostics` / `safeguards` 均跳过本适配，不改变原有请求参数、选路、重试或计费。
- `relay/channel/claude/response_format.go` 只调整非流式成功对象和 SSE `message_start.message`；`msg_bdrk_…` 生成稳定的 `msg_01…` 本站消息别名（不可当作上游诊断凭证），其他 ID 保持。缺少的 `diagnostics` 补 `null`，缺少的 `usage.inference_geo` 和 `usage.speed` 也仅补 `null`，不猜测真实值。含非空诊断的回包保持原样；仅非流式可省略空的 `safeguard_results: []`。响应头和追踪 ID、正文、工具和签名、错误及非空安全结果均沿用原有路径。
- 回归：`controller/relay_claude_response_format_http_test.go`（通过设置接口及 `/v1/messages` 验证跨组回退、关闭和特殊请求透传）、`relay/channel/claude/response_format_test.go`（JSON/SSE、OpenAI/错误及有效元数据保真）、`relay/claude_response_format_bedrock_test.go`（Bedrock SDK 非流式及流式组间对照）、`model/option_claude_response_format_test.go`（配置验证、入库及重载）。

### Claude Opus 5.5 原生流并行重试

- `controller/relay_hedge.go`：延迟备用仅由「路由可靠性」中显式配置且匹配模型的 JSON `stream_hedge` 启用；缺失规则、默认 `[]`、模型不匹配或 `delay_ms: 0` 均关闭，旧环境变量 `STREAM_HEDGE_DELAY_MS` 不再生效。开启 `retry_same_channel_first` 时，初始 Claude 原生流按同一间隔先尝试原渠道，再尝试同组其他兼容渠道。只发布最先产出有效内容的一路并取消其余请求；每个备用消耗一次既有重试额度并共用请求总时限。
- `controller/relay.go`：初始并行阶段未提交时，普通可重试错误和单路有效输出等待超时可以在剩余预算内继续换渠道，排除该阶段已尝试的单 key 渠道；上游真实 HTTP 504、请求总超时、亲和及指定渠道仍沿用原有停止策略。已提交不重放。回归 `controller/relay_hedge_test.go`。
- 请求体上限：`controller/relay_hedge.go#raceRelayStream` 通过 `setting/operation_setting/channel_retry_policy.go#GetStreamHedgeMaxBodyBytes` 读取 `stream_hedge.max_body_mb`（1–128，省略为 16，原为写死 1 MiB）；超过或已落盘的请求体走普通单路。回归 `setting/operation_setting/channel_retry_policy_test.go#TestChannelRetryPolicyStreamHedgeMaxBody`，以及 `controller/relay_hedge_test.go` 的 `json_same_channel_wins_large_body`（1.3 MB 请求开出同渠道备用）和 `json_capped_large_body`（显式设 1 时不开）。

- Claude 原生空流重试：`relay/claude_handler.go` 按实际出站请求排除服务端工具、有状态内容及无法安全检查的直通请求；`relay/channel/claude/relay-claude.go` 在安全前导仍未发给客户端时识别空 `message_stop`、仅结构帧后正常 EOF。确认的空流仍用原错误文案与 `bad_response_body`，但由 `controller/relay.go` 交给既有渠道规则和映射后的状态码判定。没有备选时返回原错误；零数据断流、已提交内容、审核与特殊终止、取消和预算停止条件不放宽。回归 `controller/relay_claude_empty_retry_http_test.go`。

- `relay/channel/claude/relay-claude.go#HandleStreamFinalResponse`：上游没有完整用量时，已有输出的估算同步进结算读取的 Anthropic 用量，保留缓存和完整的原报用量；真空回复仍可自动回退。回归 `relay/channel/claude/stream_billing_usage_test.go`、`controller/relay_claude_hedge_settlement_test.go`，后一项使用本地 HTTP 断开胜出流并对账，确认只结算一次。

### 分组与渠道重试选择链路

- `middleware/distributor.go#Distribute`：首次随机选择或渠道亲和命中时，在请求上下文记录实际 auto 分组；亲和命中同时记录配置索引及已访问分组。
- `service/channel_select.go#CacheGetRandomSatisfiedChannel`：跨分组开启后，重试按配置顺序选择尚未访问的可用分组，每个新分组从其首选优先级开始；无渠道分组直接跳过，耗尽后不回绕。请求内单 key 渠道一旦失败，后续选择会排除该渠道，即使它同时属于多个 Auto 分组；固定组及关闭跨组时同样不回打已失败渠道，但多 key 渠道保留既有 key 轮换。
- `model/channel_cache.go#GetRandomSatisfiedChannelExcluding` / `model/ability.go#GetChannelExcluding`：缓存与数据库选择路径都先排除请求内失败渠道，再从最高尚可用优先级选择，避免重试索引跳过未尝试的优先级；数据库排除路径不再预查旧重试优先级，最后渠道被禁用时正常返回耗尽。
- `controller/relay.go` / `controller/seedance_asset.go`：Relay、RelayTask 与 Seedance 共用 `RetryParam` 和请求级失败渠道集合；仅在错误满足重试策略后标记失败。`shouldRetry` 先执行显式 SkipRetry、剩余预算和指定渠道等停止条件，再处理 `channel:*` 与资源不足错误，避免指定渠道切换到组内其他渠道；客户端取消、亲和禁止重试及请求总超时同样停止。
- 回归入口：`service/channel_select_cross_group_test.go` 覆盖分组顺序与边界；`service/channel_select_failed_channel_test.go`、`model/channel_excluding_test.go` 和 `model/channel_excluding_path_test.go` 覆盖固定组、缓存/数据库优先级一致性及高级路由过滤后选择最高兼容层级；`controller/relay_auto_group_http_test.go` 从真实 `/v1/chat/completions` 入口连接 A=500、B=200 mock 上游，覆盖同一渠道横跨两个 Auto 分组时 `use_channel=461,464`；`controller/relay_fixed_group_http_test.go` 先建立真实 `/v1/messages` 请求头亲和，再验证固定组 A=503（上游分组无可用渠道）后立即走 B=200 且 `use_channel=461,464`；`controller/relay_auto_group_retry_test.go` 覆盖控制器逐次选择及耗尽。

### 渠道固定输入 Token 减免

- `dto/channel_settings.go#ChannelSettings`：渠道设置保存 `input_token_deduction` 与可选 `input_token_deduction_by_group`；分组条目（包括显式 `0`）按成功请求最终 `RelayInfo.UsingGroup` 优先于渠道默认值。
- `model/channel.go#ValidateSettings`：拒绝默认值或分组值中的负数；设置沿现有渠道缓存和请求上下文传递，不新增请求级数据库查询。
- `service/input_token_deduction.go`：从归一化计费用量创建独立副本，仅减文本输入；顺序为普通文本、cache read、cache write（5m 后 1h），下限为零，保持缓存明细一致，不改输出、图像或音频。`AdjustUsageForClient` / `AdjustClaudeUsageForClient` 将同一规则应用到独立的公开副本并移除内部 `billing_usage`，结算仍接收原始 usage，避免二次扣减。
- `service/text_quota.go#PostTextConsumeQuota`：普通倍率、cache read/write、tiered 参数、最终结算和消费日志共用扣减后的计费用量；固定按次价格不因 token 减免消失。管理员日志 `admin_info` 保存原文本输入和实际减免，普通日志仅显示扣后输入。
- 对外 usage：`relay/channel/claude/relay-claude.go` 覆盖 Claude 原生与 OpenAI 兼容的流/非流 usage；`relay/channel/openai/{relay-openai.go,helper.go,usage.go,relay_responses.go,responses_via_chat.go}` 覆盖 Chat Completions、Responses 及协议转换流/非流写出。公开 usage 的总量、`prompt_cache_hit_tokens`、`text_tokens`、cache read/write、`cached_creation_tokens`、Claude 5m/1h 别名和嵌套 cache creation 明细同步减免；Responses 在写出与结算前从完整 `input_tokens_details` 归一化独立副本。公开 JSON 使用 `json.RawMessage` 定点改写已支持的计数，顶层 `usage.cached_tokens/cache_write_tokens/cached_creation_tokens`、`choices[].usage.cached_tokens` 与 `timings.cache_n` 也同步；未知字段（包括超出 float64 精度的大整数和高精度 `cost`）、正常正文/拒绝语义保持不变，内部审计快照不外发。回归 `relay/channel/openai/input_token_deduction_usage_test.go`、`relay/channel/openai/relay_responses_test.go` 和 `relay/channel/claude/relay_claude_test.go` 覆盖真实流/非流写出、这些别名及精确数值保留。
- 默认主题入口：`web/default/src/features/channels/components/drawers/channel-mutate-drawer.tsx` 在高级设置中编辑渠道默认和当前分组减免，已有减免配置自动展开；`web/default/src/features/channels/lib/channel-form.ts` 负责完整加载、校验及保存，`web/default/src/features/channels/lib/input-token-deduction.ts` 保留未知 setting 字段并区分留空继承与显式 `0`。
- 经典主题入口：`web/classic/src/components/table/channels/modals/EditChannelModal.jsx` 与同目录 `inputTokenDeduction.js` 提供同等编辑及加载保存语义，不更改已有配置结构。
- 回归入口：`service/input_token_deduction_test.go`（含 SQLite 余额/消费日志、缓存与协议语义、最终分组、tiered/按次边界和 benchmark）、`model/channel_input_token_deduction_test.go`（配置验证）、`web/default/src/features/channels/lib/input-token-deduction.test.ts`（留空/零/未知配置保留和整数校验）。

### 系统徽标本地上传

- 默认主题：`web/default/src/features/system-settings/general/system-info-section.tsx` 使用本地文件选择、即时预览、更换、移除及设置表单保存/重置；读取代际与卸载清理防止 reset/unmount 后晚完成的读取覆盖表单，保存失败不更新已保存基线。`logo-image.ts` 按文件内容识别并用浏览器解码 PNG/JPEG/WebP/GIF，限制 256 KiB、4096×4096 像素，并转换为持久化 data URL。已有 HTTP(S) Logo URL 继续兼容。
- 经典主题：`web/classic/src/components/settings/OtherSetting.jsx` 与同目录 `logoImage.js` 提供相同的内容识别、完整解码、尺寸限制、读取竞态保护、预览、移除和保存语义；成功后刷新 `/api/status`、localStorage 与 Header。
- 后端边界：`controller/logo_option.go` 在通用 Option 更新入口执行严格 base64、`image.DecodeConfig` 格式/尺寸检查和完整 `image.Decode`，拒绝截断图片及 SVG/HTML 等主动内容。值仍存入既有 `Logo` option，不新增文件目录、请求级查询或部署卷；`web/default/src/features/system-settings/hooks/use-update-option.ts` 将 Logo 纳入 status 刷新路径。
- 回归入口：`controller/logo_option_test.go` 覆盖完整解码、截断、256 KiB 与尺寸边界；`model/logo_option_storage_test.go` 覆盖 SQLite data URL 往返和 MySQL longtext/PostgreSQL text 类型；`web/default/src/features/system-settings/general/logo-image.test.ts` 覆盖内容识别、浏览器解码和尺寸/大小拒绝。两个主题均需生产构建验证。

### 🎯 核心概念

#### 路径为王 (Path is King)

文件夹路径是唯一主体，数据库表、API路由、后端类、权限点全部从路径自动推导：
开始
```
文件夹路径（唯一主体）
pages/admin/users/config/levels/
        ↓ 自动映射
数据库表：admin_users_config_levels
API路径：/api/admin/users/config/levels
后端类名：AdminUsersConfigLevels
权限标识：admin.users.config.levels
```

#### AI 友好命名

- **命名哲学**：`04.quality-00.naming-philosophy.md`
  - 完整描述 > 缩写简写
  - AI 友好 > 人类打字方便
  - 行业通用 > 项目特定
  - 精准语义 > 模糊简称

- **AI 友好命名扩展规范**：`04.quality-02.ai-friendly-naming.md`
  - 长度不是成本，40-60 字符的完整命名是默认
  - 结构要素不允许省略（主体 + 子能力 + 角色层 + 扩展名）
  - 平铺优先，结构靠命名而非目录
  - 抽象化模糊词禁用（`util`、`helper`、`manager` 等单独使用）
  - 缩写白名单收敛到行业标准

### 🤖 对 AI 的友好性

- ✅ 简洁的目录结构便于 LLM 理解
- ✅ L2 先定位，L3 按需读取
- ✅ 清晰的规范便于 Agent 执行
- ✅ 支持所有主流 AI IDE

### 📚 了解更多

- [L1 项目指南](../L1#Overview/guide.md)
- [AI 记忆体系架构](../L3#Standards/standards/10.ai-memory-01.architecture.md)
- [六层架构命名规范](../L3#Standards/standards/10.ai-memory-03.six-layer-naming.md)

---

## Claude Sonnet 5.5 thinking 格式兼容（2026-11-11）

- `dto/claude_thinking.go` 将 Sonnet 5.5 及既有命名规则对应的日期、Bedrock/Vertex、effort 别名纳入 adaptive 转换；仅转换 enabled，保留 disabled、无 thinking 和采样参数，不推断其他型号能力。沿用兼容开关、原始透传与最终覆盖规则；jp/au 未纳入 Sonnet。
- 回归：`dto/claude_sonnet55_test.go` 和 `relay/sonnet55_thinking_test.go`；附件仅本地回放，不发送真实上游。

## Claude thinking 格式兼容与公开错误边界（2026-10-12）

- 能力与格式单入口：`dto/claude_thinking.go`；下述能力适配受 SK 请求兼容集合总开关控制（见后续章节），错误/隐私边界不受该开关控制。仅明确 Opus 4.7/既有 4.8/5.5 名单及原生 Bedrock/Vertex 名称，旧 enabled+budget 转 adaptive+独立 output_config.effort。4096 采用项目 high 软引导，非硬预算等价；已有 effort/扩展、未提供 thinking 保留；4.7/4.8 显式 disabled 不变。依据本次 Bedrock 拒绝 enabled 与 disabled 的两份证据，仅 5.5 的显式 disabled（含原生/别名、转换及末端参数覆盖）迁为 adaptive 并移除 budget；已有 effort high/medium 等优先，无 effort 时 low 尽量保留少思考意图，不承诺关闭思考，5.5 不猜采样/tool_choice/display 能力。
- 请求链：`service/relayconvert/internal/oai_chat/to_claude_messages_req.go`、`service/relayconvert/internal/oai_responses/to_claude_messages_req.go` 与 Claude/AWS/Vertex adaptor；`relay/claude_thinking.go` 在 `relay/claude_handler.go`、`relay/compatible_handler.go`、`relay/responses_handler.go` 的最终 JSON 参数覆盖后保护。显式原始 passthrough 不改字节；Responses converter 已支持，不新增 Claude/AWS 的原生 /responses endpoint 支持。
- 公开错误：`types/public_error_format.go` 保留原始诊断副本，仅识别 Bedrock SDK ValidationException 包装（含用户原报错无 `api error` 前缀及 SDK 带前缀两种形式）；`types/error.go` 按 HTTP status/有效 type 映射 Claude 协议类型，修复空 code 导致 <nil>。`controller/relay_error_format.go`、`controller/relay.go` 和 `relay/helper/common.go` 复用 HTTP/SSE 公开边界，不改正常正文/拒答或重试计费。
- 可读参数与编号：`common/protocol_field_mask.go`、`common/str.go` 仅完整协议字段路径保守豁免，URL/域名/API key 继续脱敏；`common/request_id_message.go`、`common/utils.go` 清理已知尾部 request id 后加本层单一编号。
- 回归：`dto/claude_thinking_test.go`、`relay/claude_thinking_test.go`（模型映射/override 后实际 loopback HTTP 捕获及可选 `NEWAPI_CLAUDE_ATTACHMENT` 附件回放）、`types/public_error_format_test.go`、`controller/relay_error_format_test.go`、`relay/helper/public_error_format_test.go`、`common/protocol_field_mask_test.go`。请求回放仅测试捕获端返回 400，不调用生产计费上游。同步运行 service/input 减免、Claude refusal、OpenAI、AWS、Vertex、relayconvert 包。新增 `dto/claude_disabled_test.go`（5.5 与 4.7/4.8 disabled 能力边界、effort/别名/精确数值/幂等）、`relay/claude_disabled_test.go`（流/非流 Claude/Chat 实际 loopback 出站、AWS/Vertex 参数覆盖后 marshal、Responses/Chat 转换）；精确附件回放按原 max_tokens 与可选字段断言，`NEWAPI_CLAUDE_CAPTURE` 可保存本地出站证据。错误回放验证 masked disabled+双 ID 的 HTTP/SSE 公开副本仅单一本层 ID、effort 可读、raw 不变；`status_code=%d` 在 `types/error.go` 本层只作日志包装，不逆向还原外部已脱敏路径、不扩大公开错误正则。

### Claude 工具续聊签名有损恢复（2026-11-11）

- 关键词回归：`relay/claude_signature_keyword_test.go` 通过真实 ClaudeHelper + localhost 覆盖 HTTP500、HTTP200 SSE error 归500、历史/活动配对、普通500不触发、开关/raw/Flush/已流出开始帧/取消/二次拒绝/第二次不同错误及同渠道重入一次预算；不改变纯thinking空消息原子拒绝策略。本次447消息附件仍受历史纯thinking消息保护，不可用合成恢复成功冒充原附件已可恢复。AWS SDK内部重试是另一机制，未将其500自动重试当作兼容重试通过。

- `relay/claude_signature_tool_recovery.go` 在状态映射前按上游错误精确文案识别、不再限制 HTTP 状态码（包括 HTTP500 与流内错误归一的500）： ``Invalid `signature` in `thinking` block``；普通限流不触发。`ClaudeHelper` 沿用 SK 兼容开启、非 raw、未输出/Flush、请求与上游上下文有效、同渠道最多一次的门槛；二次失败保留真实错误。
- 用户明确选择优先恢复续聊：有活动 thinking 且最后真实输入后的纯客户端 `tool_use/tool_result` 完整配对时，删除所有 assistant 的 `thinking/redacted_thinking`，不留下依赖已修改前缀的签名。保留消息数量、正文、工具与结果顺序、thinking/output_config 和未知精确数值。这是有损最佳努力，不等价于正常工具轮次，不保证上游接受；不验签、不补造签名、不关闭新请求思考。
- 活动 thinking 的客户端工具续轮新增支持同一 user 内先 tool_result 后 text、以及续轮中字符串或 text 块数组 system：混合文本仍视为续轮，不当成新用户边界；system 只校验内容形状，不改变工具配对状态。仅在全部工具 ID 完整唯一配对、最终非 system 消息为结果 user 时有损移除全部 assistant thinking，所有文本/结果/system 原文及顺序保留。混合媒体、未知/服务器工具、结果前文本、重复或缺失 ID、未配对调用、助手预填、移除后空消息均不降级；无活动 thinking 时沿用严格历史清理。纯函数采用 RawMessage，字符串历史助手回复原样保留。
- 事件 `QIQI-EC-006` / `claude_tool_thinking_signature_retry` / `strip_tool_turn_thinking_and_retry` / `retry_started` 与 EC005 历史清理分开；两主题管理员日志说明明确“有损、尝试、不保证接受”，不伪造成功或数量，普通用户 admin_info 隔离保留。令牌请求兼容说明及独立中英文/繁中翻译同步。
- 回归：`relay/claude_signature_tool_recovery_test.go` 的独立删除 oracle、配对/保守边界与可选 `NEWAPI_CLAUDE_TOOL_SIGNATURE_ATTACHMENT`（57 消息、19 thinking，Claude/真实 AWS SDK 流/非流 localhost）；`claude_signature_http_test.go` 覆盖成功不变、400/429、映射前状态、一次重试、二次错误、SK/raw/输出/取消。模拟只证明转换与重试，不证明真实签名或真实上游接受；附件不入仓、不发付费模型。前端回归沿两主题 compatibility-reference 与 token-request-compatibility、默认 claude-signature-reference 测试。
- 重试额度存于入站 Gin 请求上下文并按渠道 ID 分隔；控制器换同渠道其他 key、再次进入 helper 也不能再兼容重试。历史清理遇纯思考消息须整次放弃，不能先改前缀又留下签名。数值保真承诺仅为首次实际出站到二次；已有 DTO/SDK 首次 any 序列化不在本轮修复范围，新增 HTTP 大数工具参数测试覆盖此边界。
- 末尾 `system` 不拦截已结束轮次的历史恢复：定位最后真实 user 时跨过，原文、内容形状、位置与消息数量不改。无活动 thinking 时仍只允许 system-only 后缀，system 与无思考活动续轮组合拒绝；有活动 thinking 时使用上述完整工具配对及 system 形状校验进入 EC006 有损策略，不借用 EC005 历史清理。未知角色、混合媒体、移除后空消息仍原子放弃；签名拒绝按精确关键词、不限状态码。
- 新回归：`relay/claude_signature_system_boundary_test.go` 覆盖 system 字符串/块数组及相对真实 user 的位置、活动工具/未知角色/空消息边界，并由真实 Helper × Claude/AWS × 流/非流 × HTTP400/429/成功/关闭/raw/输出/重复拒绝验证。`NEWAPI_CLAUDE_SYSTEM_SIGNATURE_ATTACHMENT` 可回放 SHA256 为 `21c5ebfd…b24c` 的完整39消息附件，检查首次出站 messages 与原件一致、重试仅删14个历史 thinking 并产生 EC005；不使用删 system 对照作为修复证据。
- 新回归 `relay/claude_signature_mixed_continuation_test.go`：混合结果文本 × system 字符串/块数组 × 5个位置，独立仅删除 thinking oracle；未知内容/无配对/重复/媒体/预填/空system等反例，真实Helper HTTP400/429/500/HTTP200 SSE错误与禁用/raw/Flush/流已开始/二次拒绝/同渠道重入；`NEWAPI_CLAUDE_MIXED_SIGNATURE_ATTACHMENT` 回放SHA256 `0cce9eb1…aac0`完整5消息原件，Claude/AWS流非流及四错误路径，仅删1thinking并记EC006。大数仅保证首次实际出站到重试无新增变化，原件另核对首次messages不变。
- 2026-11-11 当轮仅本地提交；当轮不推送、构建线上镜像、更新或访问服务器。

- 2026-11-26 补强：`controller/relay_hedge.go` 把同渠道一次恢复额度跨并行流与串行换 key 共享，仍只允许获胜流输出和结算。并行流只在上游 HTTP 错误且尚未选出输出时恢复，不从已进入 HTTP 200 的流复制前导帧；原有串行流恢复门槛不变。显式签名拒绝后，允许移除仅含已知 thinking/redacted_thinking、无附带字段的已完成助手消息；活动/未知/带元数据的空消息仍原子放弃。混合 tool_result 后文本、穿插纯文本 system 的无思考工具续轮，仅在完整配对后允许历史恢复。正常签名不改，兼容关闭/raw 不改。回归：`controller/relay_hedge_test.go`（并行预算、Fable HTTP 400 恢复、HTTP 200 流内错误不回放），`relay/claude_signature_history_recovery_test.go`（已拒绝的纯思考历史、system/混合续轮，出站前后独立比对）。上面 11 月 11 日小节描述当时的严格边界。

- 发布检查：`relay/claude_signature_release_test.go` 用带 system 通知的合成工具续轮和原生流式签名往返作镜像发布门槛；两项均实际通过才发布。`NEWAPI_CLAUDE_LONG_SIGNATURE_ATTACHMENT` 可本地回放 762 条消息的完整请求，模拟拒绝后仅删 143 个思考块，不把真实附件放入仓库。明确拒绝时 `ClaudeHelper` 只记录入站和传输前“正文非空、签名缺失”的数量，不记录思考正文或签名值；数量用于定位，不能验签或追溯客户端组装。

### Claude 历史 thinking 签名兼容（原 HTTP400，现按精确关键词）

- `relay/claude_handler.go#ClaudeHelper`：仅 SK 请求兼容开启、非原始透传、客户端尚未写入或 Flush、请求与上游总上下文均未取消/超时，且状态码映射前的上游错误含完整 ``Invalid `signature` in `thinking` block`` 时，同渠道最多重发一次。普通成功和其他错误不改；同时接住常规 `DoRequest` HTTP 错误与 AWS 在 `DoResponse` 中真正调用 SDK 后的错误。每次都重新 `DoRequest`，刷新 AWS 已组装请求；二次失败按真实错误走原有状态映射，不覆盖成首次签名错误，不关闭 thinking。
- `relay/claude_signature_history.go#stripHistoricalClaudeThinking`：从最终转换/覆盖后的首次 JSON 保存副本，仅删除最后一个非纯 `tool_result` 用户输入之前的历史 assistant `thinking/redacted_thinking`，不转文本，不动消息数量、正文、工具调用与结果顺序、当前工具续轮或顶层 thinking/output_config。用 `json.RawMessage` 保留未知字段与数字文本；用户内容不明、工具结果与普通输入混合时不尝试，移除后会成为空消息的历史块保守保留。本轮不修已有 Claude/AWS `any` 首次序列化的数字边界，只保证首次实际出站到二次不新增改写。
- 回归：`relay/claude_signature_history_test.go` 验证保守裁剪、活动工具轮次、未知字段及精确数值；`relay/claude_signature_http_test.go#TestClaudeSignatureRetryHTTP` 经 localhost mock 覆盖 Claude 与真实 AWS SDK 流/非流、成功不改、仅重发一次、第二次不同错误、开关关闭/raw/非目标签名错误/按关键词不限状态/映射前状态/已输出/Flush/PING/开始帧/取消/上游总上下文终止不重发，比较首次实际出站与二次只有历史块差异。成功路径使用隔离内存库并关闭消费日志与 Redis，不触碰用户状态。
- 本轮附件独立可选入口：设置 `NEWAPI_CLAUDE_SIGNATURE_ATTACHMENT` 后仅运行 `TestClaudeSignatureAttachmentReplay`，不复用旧 `TestClaudeAdaptiveAttachmentReplay` 的 high/无 display 断言；核对 54 条消息、12 个历史 thinking、`adaptive/display=summarized/effort=medium`，Claude/AWS 流式均只向 localhost 回放，附件内容不写进仓库或输出。
- 签名兼容参考提示：复用 `service/relay_compatibility.go` 的请求级事件与既有成功/错误日志附加链，`QIQI-EC-005` / `claude_historical_thinking_signature_retry` 只在确实清理历史思考块并发起同渠道一次重试时记录；`retry_started` 仅说明已尝试，不证明真实上游恢复，且不记录签名或请求正文。默认主题沿用管理员使用日志“参考”列，由 `web/default/src/features/usage-logs/components/columns/compatibility-reference.tsx` 展示；经典主题由 `web/classic/src/hooks/usage-logs/useUsageLogsData.jsx` 调用同目录 `compatibility-reference.js` 在管理员日志详情展示同项。令牌编辑“请求兼容”附静态能力说明，无新增独立开关；无事件的请求及旧日志不补造触发记录，普通用户仍由既有 `admin_info` 过滤隔离。直接回归入口：`relay/claude_signature_http_test.go`、`service/relay_compatibility_test.go`（真实成功日志附加、事件去重、无事件不补造）、上述两主题提示实现的同名 `.test.tsx` / `.test.js`、两主题 `src/i18n/token-request-compatibility.test.*` 及 production build。

**最后更新**：2026-11-04

### 令牌查询内部错误契约（2026-10-13）

- `model/token.go:ValidateUserToken` / `GetTokenByKey` 与 `model/token_cache.go`：Redis故障fallback SQL，缺行与数据库错误分开；不改变token缓存、额度、有效期语义。
- `middleware/auth.go:TokenAuth` / `TokenAuthReadOnly`：查询内部故障503 + `token_lookup_failed` + `Retry-After: 1`；真实缺行401。线上efec063的readonly误报仅属于日志鉴权入口，不拿它解释模型401。
- 回归：`middleware/token_lookup_error_test.go`（缺行、SQL timeout/连接/池错误，多语言、状态/code/header、不泄露）、`model/token_lookup_error_test.go`（真实Redis拒连+SQL fallback）。`go test ./middleware ./model ./common -count=1` 通过；baseline Go overlay负例失败。
- 现场与限制：`.ai/L4#Changelog/2026-10-13-token-lookup-error-contract.md`；未部署、实际401根因未证实。

### SK 请求兼容集合（2026-10-14）

- 2026-11-22 Fable 5.2：仅针对最终 Claude Messages 目标 `claude-fable-5-2`，在 SK 默认请求兼容开启、非原始透传时，出口覆盖完成后将 `disabled` 或 `enabled` 缺预算（含 null）转为 `adaptive`。保留显式 `output_config.effort`；没有档位时，`disabled` 使用 `low`（不代表关闭思考），缺预算的 `enabled` 沿用 `high`。不补猜预算，不改显式预算、其他模式、`max_tokens`、消息或工具，不为这两类错误新增重试。原生 HTTP 以最终 JSON 模型为准；Bedrock、Vertex 以实际传输选定的模型为准。入口 `dto/claude_thinking.go`、`relay/claude_thinking.go`，专项 `dto/claude_fable_thinking_test.go` 与 `relay/claude_fable_thinking_test.go`。

- 2026-10-20 温度补充：`dto/luna_temperature.go` 精确匹配映射及末端覆盖后的 `gpt-6-luna`，只移除非默认 temperature（含 0/0.3），保留 1、缺省及其他采样参数；不泛化 gpt-6 系列/后缀、不做错误后重发。`relay/claude_thinking.go` 的既有 SK 末端 gate 在 OpenAI Chat/Responses DTO 分支调用，普通 OpenAI、Chat→Responses 与高级 none/Chat↔Responses/Claude→Chat 共享；`relay/gemini_handler.go` 仅在高级 Gemini→Chat 出站 DTO 应用同一 Luna 规则，不改变原生 Gemini 请求；关闭不动、raw 分支不进入。`dto/luna_temperature_test.go` 与 `relay/luna_temperature_test.go` 捕获本地实际 HTTP，覆盖开关、流式、映射进出、末端覆盖、system/messages/tools 与 global/channel 原字节；两主题独立翻译模块和表单说明同步增补；经典主题初始化注册用既有 i18next 23 支持的 on/off，确保初始化前加载也能显示新增说明。

- 补审短链：`controller/token.go` status-only → `model/token.go` `UpdateStatus()` 只持久化 status、锁内重读提交态再同步刷新 cache；controller 旧读 true/保存 false/迟到 status 写屏障在 `controller/token_request_compatibility_close_test.go`。
- raw gate 在 `relay/claude_handler.go` normalizer/后缀及协议转换之前；`relay/request_compatibility_close_test.go` 捕获 global/channel raw 的 Anthropic/Vertex 原字节及 AWS SDK 既有封装（移走 model/stream，集合不改字段或 ModelId）。raw 不关闭计费、错误处理或隐私链。
- OpenAI 代理入口 `relay/channel/openai/adaptor.go` gate 仅限 Claude 集合后缀与已确认 4.7 sampling，不整体关闭协议转换；OpenRouter 非 Claude 后缀/显式 reasoning 保持。`dto/claude_sampling.go` 末端 override 同规则。`service/relayconvert/internal/claude_messages/to_oai_chat_req.go` gate 反向合成后缀，不 gate messages/tools/reasoning 映射。
- 补审 HTTP 矩阵 `relay/request_compatibility_close_test.go`：普通 OpenAI Chat/Responses、advanced none、mapped 显式 Claude→Chat、on/off、裸/effort/thinking 后缀、末端 override；penalty 仍属 OpenAI 协议字段，不根据 temperature 废弃错误扩大删除范围。`relay/channel/openai/request_compatibility_test.go` 与 `relay/request_compatibility_policy_test.go` 保证关闭仍保留非目标 reasoning 协议。

- 持久化与 API：`model/token.go` 的 `Token.RequestCompatibilityEnabled *bool`，无 GORM default；`BeforeCreate` 补 true，历史 NULL 有效值为 on；`controller/token.go` 支持后端缺省/批量多次创建 on 和显式 false，公开 masked token 输出有效 bool；更新省略/null 保留，status_only 不修改兼容设置。数据库迁移及重开不会把 false 改回 true。
- 缓存：`model/token_cache.go` 版本 2，v1（可能缺字段）回源 SQL 一次重建；正常命中不新增请求 SQL。设置更新同步刷新，刷新失败同步失效并返回 SQL 已提交的部分失败；刷新/删除均失败时旧缓存可能保留至恢复/TTL，不承诺跨 SQL/Redis 原子回滚。进程内读穿填充与更新有序，避免迟到填充覆盖设置更新；不引入跨实例分布式事务。
- 开关链：`constant/context_key.go`、`middleware/auth.go` 的 `SetupContextForToken` 经 `common.SetContextKey` 写入 `*bool`；`dto/request_compatibility.go` 提供 request-local 读取，`relay/common/relay_info.go` 持有 token 策略，`relay/common/request_compatibility.go` 及 `service/relayconvert/request_registry.go` 将其传给既有转换器。nil 为兼容旧 token/caller 的 on，false 在 converter、Claude/AWS/Vertex adaptor 以及末端参数覆盖 guard 均保留，不用进程全局开关隔离 SK。
- 集合范围：关闭会停用现有 Claude thinking 能力迁移（4.7/4.8 enabled→adaptive、5.5 enabled/disabled→adaptive，effort/扩展保留）、模型 effort/thinking 后缀能力处理（含既有 4.6-thinking）及下述 4.7 采样适配；普通协议转换仍保留，包括 Chat reasoning/budget 表达到 Claude 旧 enabled 格式。错误隐私、公开错误、计费/usage/refusal 不属于集合，不关闭或回退。
- 采样白名单：`dto/claude_thinking.go`、`dto/claude_sampling.go` 仅识别 Opus 4.7 原名、日期/版本、AWS us/eu/apac/global/jp/au 与 anthropic 前缀、Vertex @别名及既有 effort/thinking 后缀；有无 thinking、显式 disabled 均移除 temperature/top_p/top_k。依据 AWS 官方 `https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-anthropic-claude-opus-4-7.html`，不据此泛化 4.8/5.5 或未来模型；jp/au 新别名亦限 4.7。其余模型及合法采样保留原行为。
- 请求出口：`service/relayconvert/internal/oai_chat/to_claude_messages_req.go`、`service/relayconvert/internal/oai_responses/to_claude_messages_req.go` 和 Claude/AWS/Vertex adaptor 在 typed 转换时遵守策略；`relay/claude_handler.go`、`relay/claude_thinking.go`、`relay/chat_completions_via_responses.go` 及既有 compatible/responses helper 在模型映射/参数覆盖后再保护。Claude Messages 使用整组规则；OpenAI Chat/Responses 代理渠道及 Chat→Responses 仅执行 4.7 采样规则，不插入 Claude thinking/output_config。原始 passthrough 分支保持原字节，UI 不承诺在该分支强制适配。
- 默认主题：`web/default/src/features/keys/components/api-keys-mutate-drawer.tsx`、`web/default/src/features/keys/lib/api-key-form.ts`、`web/default/src/features/keys/types.ts`；经典主题：`web/classic/src/components/table/tokens/modals/EditTokenModal.jsx`、同目录 `requestCompatibility.js`。新建默认 on（含经典 tokenCount 循环），编辑 false/null/缺字段按有效值加载，保存明确发送 bool；两主题显示“请求兼容”总开关、思考/4.7采样两条简述、普通转换与原始透传边界。独立翻译模块 `web/default/src/i18n/token-request-compatibility.ts`、`web/classic/src/i18n/token-request-compatibility.js`，不混入 locale 文件。
- 后端回归：`model/token_request_compatibility_test.go`、`controller/token_request_compatibility_test.go`、`middleware/token_request_compatibility_test.go`（真实 Gin/SQLite API、缺省/false/省略/null/status_only、缓存版本与立即刷新、迁移/文件 SQLite 重开、SQL/Redis 故障；Redis 用 `TEST_REDIS_ADDR` 指定本地专用实例）；既有 token lookup 503 契约保留。
- 出口回归：`dto/request_compatibility_test.go`、`relay/request_compatibility_test.go`（用户精确 JSON 开关 on/off、流/非流、Claude 与 OAI/Responses、mapping/末端 override/raw passthrough、AWS/Vertex marshal）、`relay/request_compatibility_policy_test.go`（Chat/Responses thinking/effort/旧4.6后缀）、`relay/request_compatibility_concurrent_test.go`（真实并发 16 个不同 SK，两渠道 on/off，先初始化全局客户端、独立 ctx/server/info、主 goroutine 收集断言）。`NEWAPI_COMPAT_CAPTURE_DIR` 可保存 HTTP 出站；捕获服务器返回本地 400，不调用真实模型。
- 前端回归：`web/default/src/features/keys/lib/api-key-request-compatibility.test.ts`、`web/default/src/i18n/token-request-compatibility.test.ts`、`web/classic/src/components/table/tokens/modals/requestCompatibility.test.js`、`web/classic/src/i18n/token-request-compatibility.test.js`；两主题需 production build，生成 routeTree 不属于产品增量。隔离表单 Playwright 验证创建 on、编辑 false/null/缺字段、保存和批量 payload；不操作用户会话或线上实例。

### Gemini 原生工具签名历史保真

- `dto/gemini.go`：原生 `FunctionCall` 保留服务端 `id`，接收的 `args` 使用 `json.RawMessage`，不经 float64 往返而改写大整数或高精度小数；程序化协议转换仍可使用 map 构造参数。`GeminiPart.UnmarshalJSON` 同时识别 `function_call/function_response/thought_signature` 与驼峰写法，统一输出驼峰；签名值和所在 part、思考/并行调用顺序不重排，不为缺失签名补伪值。
- `dto/gemini_native_fidelity.go` 保留原生 content/part 未知字段和显式空文本，已知字段仍由可编辑 DTO 决定；`GeminiFunctionResponse.response` 继续提供 map 接口，但数字按原 JSON 精度解码，避免工具结果大整数/小数经 float64 往返。`relay/gemini_handler.go#GeminiHelper` 的原生转换链继续处理模型映射、思考配置及渠道参数，不强制全局 raw passthrough。
- `common/json.go#UnmarshalUseNumber` 是局部保精度解码入口，不改变普通 Unmarshal；`relay/common/override.go#pruneObjects` 在根对象和指定路径裁剪时使用它，保留未裁掉的数字原值。回归：`common/json_number_test.go`、`relay/common/override_precision_test.go`、`dto/gemini_native_fidelity_test.go`；HTTP 历史回归同时检查空 text 字段存在、扩展字段和工具结果数值。
- 回归：`dto/gemini_native_history_test.go` 覆盖 ID、精确参数、缺省/null/空参数及下划线签名历史；`relay/gemini_native_history_test.go#TestGeminiNativeHistory` 经真实 Helper/Adaptor/DeepCopy 向 localhost HTTP 捕获 JSON/SSE × camel/snake 四条出站链，逐项核对两个调用与响应 ID、签名位置/仅一次、思考与参数精度。mock 返回固定 400 在计费前停止，不调用真实模型；通过不等于现场 `Corrupted thought signature` 根因已确认或线上续轮已恢复。

### 上游错误换渠道重试（2026-10-29）

- JSON 可选规则 `ChannelRetryPolicy`：`setting/operation_setting/channel_retry_policy.go` 校验并原子发布普通报错规则和可选 `stream_hedge`；`model/option.go` 负责落库、启动加载与定期同步。`controller/relay.go#shouldRetry` 仍在专用重试路径之后匹配普通报错；Relay 入口按客户端模型名读取 `stream_hedge.models`（省略不限符合条件的模型、空数组不启用任何模型）。流式备用必须由 JSON 规则显式启用；不再保留未配置规则时的启动参数备用。原生 Claude 协议、同组选择、计费与请求总时限不变。默认主题「模型与路由 → 路由可靠性」使用 `routing-reliability-form.ts` 映射 JSON 编辑框；使用说明见 `docs/channel/retry-policy.md`。配置、落库和实际换路回归见 `setting/operation_setting/channel_retry_policy_test.go`、`model/option_channel_retry_policy_test.go`、`controller/relay_retry_keyword_http_test.go`、`controller/relay_hedge_test.go`。
- Azure Responses 资源不匹配的 HTTP 400：`relay/responses_state_compat.go` 复用加密推理恢复，在普通 Responses 请求带有内联用户消息、不依赖已识别的远程会话状态、未向客户端写出响应时，只在当前渠道清除加密推理条目并重试一次；保留正文、调用、调用结果、明文推理与 `include`。`relay/common/responses_reasoning_compat.go` 对依赖 `previous_response_id`、`conversation`、引用条目或压缩上下文的请求禁用此降级，仍使用已有亲和逻辑。一次降级失败不再跨渠道重发原始密文。回归 `relay/common/responses_reasoning_compat_test.go`、`controller/relay_responses_foreign_resource_test.go`。
- 上游过载码：`controller/relay.go#shouldRetry` 明确识别 `server_is_overloaded` 与 `servers_is_overloaded`，仅429或5xx且未提交输出时重试；取消、超时、指定渠道、亲和停止、SkipRetry、预算及审核已提交继续优先停止。回归 `controller/relay_overload_retry_test.go`、`controller/relay_retry_keyword_http_test.go`（关闭自动协议转换与通用5xx策略验证代码识别）、`controller/relay_responses_context_window_retry_test.go`（两码SSE/输出边界）。
- 报错关键词：`setting/operation_setting/retry_keywords.go` 保存 `AutomaticRetryKeywords`（每行一条、忽略大小写子串，默认含 prompt 被判违规文案），`model/option.go` 落库加载，`controller/relay.go` 在状态码规则之外命中关键词即换渠道；两套后台设置页均为多行输入框。回归 `setting/operation_setting/retry_keywords_test.go`、`controller/relay_retry_keyword_http_test.go`。
- HTTP 200 流内限流错误：`relay/channel/openai/stream_retry.go` 缓冲尚无可见输出的 Chat 帧，`relay-openai.go`/`relay_responses.go` 在输出前遇到 error envelope 时不外泄前导帧并返回可重试错误，已有正文后保持原流不换渠道；`relay/compatible_handler.go` 开启时延迟流头。复用 Responses 流错误重试开关。回归 `relay/channel/openai/stream_retry_test.go`、`controller/relay_chat_stream_rate_limit_retry_test.go`、`controller/relay_stream_rate_limit_http_test.go`。HTTP 200 Responses 流内上下文窗口报错、纯空结束及无有效输出前的解析失败，使用同一开关和独立流错误预算，不再只依赖关键词；普通 HTTP 400 不因此全局重试。`relay_responses.go` 依据原始 JSON 区分空增量/空结束与正文、思考、拒绝、工具及多模态输出，保留扁平或嵌套错误原文；已输出、未知事件、4 MiB 缓冲上限提交、客户端取消、超时、指定渠道、亲和禁止和预算耗尽均保留禁止重放边界。回归 `relay/channel/openai/relay_responses_empty_retry_test.go`、`controller/relay_empty_stream_retry_test.go`、`controller/relay_responses_context_window_retry_test.go` 覆盖同一客户端连接切换渠道、失败前导帧隔离、原输入保留、空流与错误格式、真实输出后不重放和独立预算耗尽。后者的 `TestRelayHTTPResponsesOverloadedRetry` 用过载原文 `Our servers are currently overloaded. Please try again later.` 回放扁平 error、嵌套 error、response.error、response.failed，以及正文/推理/工具输出后不重放；清空关键词且普通状态码只允许 429，验证专用流错误预算独立生效。回放事件为合成的受支持格式，不冒充截图对应的原始生产事件。`TestRelayHTTPResponsesSafetyBlockRetry` 使用截图安全拦截原文验证同一客户端连接换渠道、重复错误、预算耗尽保留原文，以及正文/推理/完整工具或拒答输出后不重放；另以不含生产正文和工具参数的合成数据回放审计记录中的事件顺序。`relay/channel/openai/responses_partial_tool_retry.go` 在上述重试开关开启时暂存匹配同一 item 与 output_index 的未完成 function_call 参数片段，及该截图中识别到的严格形状的 moderation metadata；成功时在工具参数 done 一并按原顺序发出，出错时未提交才换渠道，流式工具参数因此可能延后。未知或不匹配事件、真实正文/思考/拒答、完整工具、缓冲超过4 MiB 仍立即提交后禁止重放。`relay/channel/openai/responses_partial_tool_retry_test.go` 覆盖完整成功、输出后错误、事件不匹配及缓冲上限。
- 流式审核元数据保真：`relay/channel/openai/stream_retry.go` 递归识别 `prompt_filter_results`、`content_filter_results`、`content_filter_offsets`、`safeguards`、`safeguard_results`、`openai_chatgpt_moderation_metadata`（含嵌套、空数组/null），收到后立即提交并经原始 JSON 输出；后续上游错误只保留同一连接的部分流，不换渠道、不重放或经 DTO 重建审核帧。Responses 同一帧同时含审核字段与 error 时只写出一次。回归 `relay/channel/openai/stream_retry_test.go`、`controller/relay_first_byte_timeout_test.go`、`controller/relay_chat_stream_rate_limit_retry_test.go`；无任何正文字节仍沿 `FirstByteWatch` 90 秒同连接重试，非流式路径不变。

- 原生 Responses 的事件名与投递：`relay/helper/stream_scanner.go` 仍逐 `data:` 行交付，仅把在前的事件名关联到接下来一条数据，不承诺多行 SSE 帧合并。仅 `error`、`response.error`、`response.failed` 在 JSON 缺少 `type` 时补判，普通通知和正文不被覆盖。`types/group_error_privacy.go` 保留错误码的原始数字精度及原有字符串白名单；分组描述仍脱敏。`relay/channel/openai/responses_delivery_writer.go` 捕获显式提交、4 MiB 自动冲刷和直接写入的本地错误，停写、取消上游；`controller/relay.go` 不发补充错误、不换路，只走失败退款。已交付输出后收到的上游终止仍按原用量结算。实际 HTTP/SSE 和付费回归见 `controller/relay_responses_delivery_boundary_test.go`。 原有 `relay/channel/openai/relay_responses_error_boundary_test.go` 与 `controller/relay_responses_context_window_retry_test.go#TestRelayHTTPResponsesSSEErrorBoundary` 继续验证终止收流。
- 流式上游首字节超时：`relay/common/first_byte_timeout.go` 的 `FirstByteWatch` 由 `relay/channel/api_request.go` 仅为 OpenAI Chat/Responses 流式 HTTP 尝试启用，`controller/relay.go` 在无下游输出时保留同连接重试；`common/init.go` 读取 `STREAM_FIRST_BYTE_TIMEOUT`，默认90秒、0关闭。任意上游HTTP正文字节（含审核、心跳、角色帧）停止计时，不等同可见首字；`service/log_info_generate.go` 记录 `upstream_first_byte_ms`。回归 `relay/common/first_byte_timeout_test.go`、`controller/relay_first_byte_retry_test.go`、`controller/relay_first_byte_timeout_test.go`、`service/first_byte_log_test.go`。

### 看板消耗分布金额饼图

- `web/default/src/features/dashboard/lib/charts.ts` 生成 `spec_quota_pie`，按模型汇总金额，前 15 项之外合为其他；百分比和 tooltip 复用原始 quota 汇总。
- `components/models/consumption-distribution-chart.tsx` 在柱状图、面积图与饼图间切换；`constants.ts` / `types.ts` / `lib/filters.ts` 维护默认偏好。
- 直接验证：default 前端 `tsgo -b`、`rsbuild build`，确认消耗分布三种视图及金额总量保持一致。
