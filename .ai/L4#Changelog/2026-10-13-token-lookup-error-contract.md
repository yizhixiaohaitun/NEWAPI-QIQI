# 2026-10-13 令牌查询内部错误契约

- 授权：只读星爱线上 API/Kedo-dev 现场，隔离 worktree 修复、本地提交并合回当前 canonical 分支；不推送、不发布镜像、不部署。
- 基线：`fix/client-close-quota-429-consolidated-20260822` / `a52bd72d2`。遵循历史 canonical increment 方式，不合入整支 release；原有 seedance、relay_info、web locale 脏改未纳入提交。
- 线上 `/api/status`：`newapi-qiqi-20261010-efec063`。`efec063` 模型鉴权已经将 SQL 故障返回500通用数据库错误；readonly token查询则将所有错误当401，当前canonical早已修正readonly分类。因此不能把用户 `/v1/responses` 真401归因于DB故障被误报。
- 修改：`middleware/auth.go` 的模型 token查询/readonly查询内部错误使用503 + `token_lookup_failed` + `Retry-After: 1`，真实缺行继续401。SQL错误不在响应中泄露，服务端日志保留。这样调用方可明确退避重试，而不误导用户更新密钥。
- 回归：`middleware/token_lookup_error_test.go` 验证GORM缺行、timeout、连接失败、池耗尽，模型/readonly、en/zh-CN/zh-TW，状态/code/header/不泄露；`model/token_lookup_error_test.go` 验证真实Redis拒连后的SQL fallback：缺行→无效，超时→ErrDatabase。
- `go test ./middleware ./model ./common -count=1` exit0。Go overlay加载修复前auth.go再运行同一契约回归exit1，断言旧500/code/header不合契约，非编译失败。
- 只读一次81 bytes模型请求HTTP200（gpt-6.1-sol、9 input/5 output）。用户request id时间为UTC，故障是本地21:51，不是13:51；保留日志证明附近429和多个401并发，1000条token日志没有对应401 request id。原body大小与服务器auth/access/Redis/SQL现场日志不可得，实际401根因未证实。
- Kedo相关增量将当前请求层从仅502扩展500/502/503/504，HTTP状态优先于Invalid token文案，不重放工具。详细取证见 kedoclaw `.ai-dev-log/gateway-token-rate-investigation-20261013.md`。
- 不改token状态/额度/缓存语义/限流配置，不修改安装版或原有会话。
