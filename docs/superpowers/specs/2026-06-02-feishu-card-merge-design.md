# 飞书 card 模式：进度与答复合并为一张折叠卡

- 日期：2026-06-02
- 状态：已批准，待实现
- 适用平台：Feishu（`progress_style = "card"`）

## 背景与问题

用户在飞书私聊 coding agent 时，一次提问会收到**两条消息**：

1. **进度卡**：实时显示「💭 思考 / 🔧 工具调用 / 🧾 工具结果」，完成后变绿、停止更新，footer 提示"完整答复见下一条消息"。
2. **独立的最终答复消息**：真正的回答。

过程与结论割裂成两条，观感零散。用户希望**合并成一张卡**，且把思考/工具等中间过程**折叠**起来，默认只突出最终答案。

## 现状机制（已锁定，含代码证据）

飞书 `card` 模式实际走 `compactProgressWriter`（下称 cp）路径，**不走**另外两条卡片路径：

- `streamCard = nil`：飞书未实现 `StreamingCardPlatform.CreateStreamingCard`，故 `core/engine.go:3529` 的流式卡路径不激活，`buildCardContent`（`engine.go:3159`）那段「思考/工具/答案平铺」与飞书无关。
- `hasRichCard = false`：飞书虽实现 `RichCardSupporter.BuildRichCard`（`feishu.go:4399`），但 `engine.go:3707` 要求 `[display] mode = "rich"` 才激活；默认 `legacy`，用户未配置 → 关闭。
- **实走 cp 路径**：`SupportsProgressCardPayload() = true`（`feishu.go:310`），cp 用 `BuildProgressCardPayloadV2`（`core/progress_compact.go:93`）产出 V2 payload，经 `UpdateMessage`（`feishu.go:3738`）刷新；`running→completed` 状态机由 `cp.Finalize`（`progress_compact.go:499`）驱动。
- 最终答复在 `EventResult`（`engine.go:4126`）末尾作为**普通消息**独立发送。

证据文案（`feishu.go:3285`，`progressStateMeta` 的 completed 分支）：
> "本过程卡片已停止更新，完整答复见下一条消息。"

## 目标形态

**一张卡贯穿整个回合：**

- **执行中**（state=running）：标题「Agent · 进行中」(蓝)，过程 entries 实时**展开**滚动显示，保留"在干活"的反馈。
- **完成时**（state=completed）：标题「Agent · 已完成」(绿)，过程整体收进 `collapsible_panel`（`expanded:false`，自动折叠），**最终答案并入同一张卡、置顶常驻**，**不再发送独立答复消息**。
- **失败时**（state=failed）：标题「Agent · 失败」(红)，过程折叠，错误信息并入主体。

这是"完全合并为一条"（用户已确认）+「执行中展开 / 完成自动折叠」。

## 改造方案（集中在现状 cp 路径，最小侵入）

1. **`core/progress_compact.go`**
   - `cp.Finalize` 增加「最终答案」入参（或新增 `cp.FinalizeWithAnswer(state, answer)`）。
   - `ProgressCardPayload` 结构增加 `Answer string` 字段；`BuildProgressCardPayloadV2` 接收并写入 answer。
   - 折叠状态由 `state` 推导（running=展开），无需新增字段。

2. **飞书侧 payload 渲染**（`feishu.go` 的 `renderProgressEntryElement` 及其卡片组装处）
   - 过程 entries 包进 `collapsible_panel`，`expanded = (state == running)`，标题如「🔧 执行过程 (N 步)」。
   - `answer` 渲染为折叠面板**之外**的主体 markdown，置于卡片顶部。
   - completed 时若无 answer（静默回复等）则保持原行为。

3. **`core/engine.go` `EventResult`（4126+）**
   - 完成时把 `fullResponse` 交给 cp 并入卡片（替代当前的独立 `send`）。
   - 仅当 cp 成功并入答案时**跳过**原独立答复发送；cp 不可用/失败则回退到现有独立发送逻辑（保持兼容）。
   - 保留既有的 silent reply、footer、context indicator 等处理。

4. **超长答案兜底**
   - 飞书交互卡片 JSON 体积上限约 30KB。当 answer 超过安全阈值时：卡内放截断版 + 一句"完整内容见下一条"，并补发完整答复为独立消息（即极端情况下退回当前两条行为）。

## 飞书折叠面板 schema（已查证）

```json
{
  "tag": "collapsible_panel",
  "expanded": false,
  "header": { "title": { "tag": "plain_text", "content": "🔧 执行过程 (3 步)" } },
  "elements": [ { "tag": "markdown", "content": "..." } ]
}
```

注意：折叠面板内**不支持 form 组件**；过程区为纯展示，无影响。

## 已否决的备选方案

- **启用 rich-card 路径**（`CardMode=rich` + 改 `BuildRichCard`）：需改全局 display 配置、影响所有平台，动静远大于改 cp 路径。否。
- **给 `core.Card` 抽象新增 `CardCollapsible` 元素**：通用但波及所有卡片平台渲染与降级，属过度设计。否。

## 风险与退路

- **主要风险**：折叠面板在**高频流式刷新**下的表现（展开态是否保持、是否闪烁、刷新频率限制）。
  - **实现第一步必须做最小实测验证**。若不可用，退到「执行中也折叠、靠标题/footer 显示进度（如"🔧 执行中 N 步…"）」，仍能达成"合并为一条"。
- **卡片体积上限**：见超长答案兜底。
- **兼容性**：cp 不可用或非飞书平台、`compact`/`legacy` 风格不受影响（改动仅在 card + payload 分支内生效）。

## 验收标准

1. 飞书 `card` 模式下，一次提问只产生**一张卡片消息**（正常长度答案，非超长兜底场景）。
2. 执行中卡片实时显示过程；完成后过程折叠、答案置顶常驻于同一张卡。
3. `compact` / `legacy` 风格行为不变。
4. 超长答案有可预期的降级（截断 + 兜底补发），不报错、不丢内容。
5. 单元测试覆盖：payload 含 answer 时的序列化、折叠状态随 state 切换、超长截断逻辑。

## 测试计划

- `core/progress_compact_test.go`：`BuildProgressCardPayloadV2` 带 answer / 不带 answer、running vs completed 的 payload 断言。
- 飞书渲染单测：`collapsible_panel` 结构、`expanded` 随 state、answer 主体位置。
- 手动验证：真实飞书私聊跑一次普通任务 + 一次超长答案任务，对照验收标准。
