# Claude mixed tool-result/text and system continuation signature recovery

## Scope
Explicit upstream `Invalid `signature` in `thinking` block` rejection only; existing compatibility/raw/output/cancellation/channel-budget gates unchanged. Local implementation and localhost simulation only; no servers, real paid upstream, push, image publication or deployment.

## Behavior
- Mixed user `tool_result` followed by `text` is a continuation, never a new genuine user boundary. Keep the strict historical boundary classifier via its existing wrapper; only explicit-rejection recovery opts into mixed text classification.
- When the active continuation has thinking, validate all client tool IDs, unique pairing and final non-system user-result position. Accept opaque text-only system strings/block arrays without changing pending tool state or message order.
- Only after full validation, remove all assistant thinking/redacted_thinking atomically using the existing lossy EC006 path. Preserve every other raw JSON field, including user text/results/system and new thinking configuration.
- Unsupported media/unknown/server-tool content, text before tool results, malformed system, duplicate/unmatched IDs, prefill and empty assistant after deletion still abort unchanged. No-active-thinking system continuation retains the old conservative policy; historical cleanup is not loosened.

## Regression
`relay/claude_signature_mixed_continuation_test.go`: system strings/arrays at five positions with/without mixed text, strict historical rejection control, malformed/pairing/prefill boundaries; localhost Helper HTTP400/429/500/SSE error, ordinary errors, success/off/raw/output/start/cancellation/second-error/reentry gates. Private `NEWAPI_CLAUDE_MIXED_SIGNATURE_ATTACHMENT` replays complete SHA256 0cce9eb1…aac0 fixture (5 messages) through Claude/AWS stream/nonstream and HTTP/SSE matrix; first messages equal original, retry differs only by one thinking deletion and EC006.

Old f09c5bf84 implementation overlaid under the new original-fixture test fails before recovery; final implementation passes. Relevant Go packages and build are checked by role delivery `outputs/newapi-signature-mixed-system-fix-20261112/verify.py`. Provider acceptance and signature failure source are not established by a mock; this remains lossy best effort. Prior 447-message thinking-only historical request remains outside this policy.

Existing UI capability descriptions remain accurate: paired client-only tools, lossy attempt, preserved text/tools/settings, one same-channel retry; no new toggle or event added.
