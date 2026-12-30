# CPA Quota 前端打磨审计（2026-11-29）

> 审计对象：`feat/completion` 分支，HEAD `68b9460`（四入口新 UI：对话 / 额度 / 用量 / 设置）。
> 审计方式：代码通读 + 浏览器实机渲染截图 + 同类产品对照。只新增了本报告和截图目录，没有修改业务代码。
> 截图目录：本地归档审查截图（已从公开仓库忽略，仅保留本 Markdown 报告）。

---

## 0. 执行摘要

### 0.1 总评

上一轮重做把**结构问题**基本解决了：四入口信息架构、全高对话框架、56px 导航栏、设置中心、命令面板、Toast、虚拟列表、回复版本切换、消息排队、上下文指示、额度胶囊都已经落地，旧审计里的 P0 几乎全部关闭（见 §6）。

“粗糙感”现在主要来自四个**收尾层**的问题：

1. **没有动效体系**。全仓库没有一处 `AnimatePresence`；下拉菜单、Popover、Tooltip、Toast 完全没有进出场；Dialog 和 Sheet 只有进场，关闭时瞬间消失。界面因此显得“硬”和“跳”。
2. **视觉层次太平**。浅色模式下 canvas 和 surface 的对比度只有 1.04:1，卡片几乎只靠 8% 透明度的 1px 描边分层；四级文字色中 `ink-secondary` 和 `ink-muted` 在深色模式几乎一样；全局以 11–12px 文字、12–14px 图标为主，看起来“细碎”。
3. **语义色混用**。“健康”进度条用了品牌赤陶色，“偏低”用棕橙色，深色模式下两者几乎分不出来；超限时进度条反而是空的。
4. **边角状态没有打磨**。390px 宽度下页头操作栏被裁掉；分段控件里的图标和文字上下错行；错误文案仍然出现 `HTTP 401`（项目自己的文案守卫是禁止这种写法的）；拖入图片只弹一句“请用附件按钮添加”；设置页切换分区时内容左右跳动。

结论：不需要再动架构。按 §5 的三个阶段补齐**动效 token 和弹层动画、表面与文字层级、语义色、边角状态和文案**，就能从“能用”提升到“精致”。

### 0.2 评分卡

10 分代表达到 Claude、Linear 这一级产品的完成度。评分是审计者的主观判断。

| 维度 | 分数 | 一句话 |
|---|:-:|---|
| 信息架构与导航 | 8.0 | 四入口清楚，命令面板和快捷键齐全；仍缺“前往额度/用量”这类命令 |
| 对话主流程 | 7.0 | 编辑、重试、版本、排队、停止都有；缺拖拽/粘贴、流式光标、思考计时 |
| 视觉系统（色彩/字号/层次） | 5.5 | token 已收敛，但层次平、字号偏小、语义色混用 |
| 动效 | 4.0 | token 只有 4 个，使用 6 处；弹层无进出场；没有列表增删动画 |
| 数据可视化（额度/用量） | 5.5 | 数据可读，但图表朴素，KPI 没有对比，存在空进度条和截断 |
| 文案 | 6.5 | 主界面基本是用户语言；失败提示、额度详情、高级页仍有工程术语 |
| 响应式 / 桌面原生感 | 5.0 | 390px 下页头溢出；最小窗口 720px 会切换成手机底栏；标题栏未融合 |
| 可访问性 | 6.5 | `role=log`、播报、焦点环都有；CSS 动画没有做 reduced-motion，次要文字偏小 |

### 0.3 Top 15 优先问题

| # | 严重度 | 问题 | 证据 | ID |
|---|:-:|---|---|---|
| 1 | P0 | 窄屏（<~560px）时 `DocumentPage` 的操作栏 `shrink-0` 溢出视口：额度页的视图切换和同步按钮、用量页的速度采样和刷新被裁掉 | `layouts/page-templates.tsx:59-61`；截图 `43-quota-390-*`、`44-usage-390-*` | RESP-01 |
| 2 | P0 | 回复失败文案出现 `HTTP 401/403/404/429/5xx` 和“重新发现”，违反项目自己的 `FORBIDDEN_USER_PATTERNS`；失败卡里的“重试”和下方的“重新生成”重复 | `stores/chat-store.ts:246-276`、`lib/copy.ts:39-42`；截图 `52-chat-failed-*` | COPY-01 |
| 3 | P0 | 输入框不支持拖入或粘贴图片，拖入时只弹一条 toast：“请用附件按钮添加” | `features/chat/composer.tsx:459-463` | CHAT-01 |
| 4 | P1 | 弹层体系没有动效：Dropdown、Popover、Tooltip、Toast 没有进出场；Dialog、Sheet 只有进场；全仓库 0 处 `AnimatePresence` | `components/ui/dropdown-menu.tsx:6-7`、`popover.tsx:17-26`、`dialog.tsx:24-34`、`sheet.tsx:39-51`、`toast.tsx` | MOT-01 |
| 5 | P1 | 流式输出缺少“正在写”的视觉锚点：没有尾部光标；思考块不计时；未闭合的代码块用🔒图标表示；高亮完成时代码从纯文本瞬间变成彩色 | `reasoning-block.tsx:36-47`、`code-block.tsx:333-349`、`offline-markdown.tsx:333`；截图 `50/51-*` | MOT-02 |
| 6 | P1 | 额度语义色冲突：健康用 `bg-accent`（赤陶），偏低用 `warn`（棕/橙），深色下 #E28060 和 #EAA04E 难以区分；“已超限”时剩余进度条宽度为 0，看起来像没有数据 | `components/ui/progress-meter.tsx:61-71`；截图 `10`、`33-quota-1280-dark` | VIS-03 |
| 7 | P1 | 分段控件中的图标和文字上下错行（Tailwind preflight 下 `svg` 是 block）；“剩余/已用”和“表格/卡片”两个分段控件并排，造型不一致 | `features/quota/quota-toolbar.tsx:56-75`、`segmented-control.tsx:69-71`；截图 `10/11` | VIS-07 |
| 8 | P1 | 模型选择器信息少：只显示原始 id；厂商名小写（anthropic）；“最多输出 64000”没有格式化；没有上下文长度、能力和厂商图标；思考档位 7 级没有任何说明 | `model-picker.tsx:148-181`；截图 `02`、`03` | CHAT-05 |
| 9 | P1 | 文字层级塌缩：深色 `ink-secondary #A6A098` 和 `ink-muted #98928A` 几乎相同；`text-caption`(11px) 用了 117 次、`text-meta`(12px) 用了 136 次；图标以 12/14px 为主 | `styles/globals.css:22-24,80-82`；统计见 §2.1 | VIS-01 |
| 10 | P1 | 表面层次太平：浅色 canvas/surface 对比度 1.04:1，深色 1.19:1；`--elevation-raised` 几乎看不见；卡片分层全靠描边 | `globals.css:7-12,63-70,62-64` | VIS-02 |
| 11 | P1 | 桌面最小窗口宽 720px，而手机布局断点是 767px：在 720–767px 的桌面窗口里会出现手机底部标签栏 | `cmd/app/main.go:124`、`hooks/use-media-query.ts:38` | RESP-02 |
| 12 | P1 | 窄屏对话抽屉是“卡中卡”（Sheet 自带内边距，里面的侧栏又有 `bg-subtle/40`）；手机上模型选择器仍是小 Popover | `chat-layout.tsx:130-140`、`chat-conversation-sidebar.tsx:789`；截图 `32-chat-drawer-800-*`、`41/42-*-390-*` | RESP-03 |
| 13 | P1 | 术语不统一：会话/对话混用；额度详情显示“未提供 Credits 字段（缺失 null）”，侧抽屉的关闭按钮写成“返回列表”；高级页直接显示 epoch/rev/state/connected | `chat-header.tsx:58,357`、`command-palette.tsx:55,295`、`lib/formatters.ts:425`、`quota-detail-sheet.tsx:89`；截图 `13`、`23` | COPY-02 |
| 14 | P1 | 用量页：KPI 没有环比；“已计价 — 次”；按模型排行要手动“读取排行”；图表 X 轴为 `11-28 11:21` 这种非整点刻度，且和全站“11 月 28 日”的写法不一致；面积图是纯色填充且 `animation:false` | `usage-costs.tsx:53`、`usage-models-table.tsx:151`、`usage-trend-chart.tsx:352,394-397`；截图 `14-16` | DATA-01 |
| 15 | P1 | 设置页细节：分区切换时滚动条出现/消失导致内容左右跳动；3 处原生 `<select>`；输入框有“填充井”和“描边”两种样式；没有 `Input`/`Textarea` 原语（13 处手写 `focus:ring`）；禁用的主按钮是淡粉色，不易辨认 | `settings-page.tsx:68-72`、`library-section.tsx:209`、`usage-shared.tsx:212`；截图 `17-23` | SET-01 |

---

## 1. 审计方法、范围与局限

### 1.1 方法

1. **代码通读**：`layouts/`、`features/{chat,quota,usage,settings,command,onboarding,connection}`、`components/ui`、`components/markdown`、`components/charts`、`styles/globals.css`、`lib/motion-tokens.ts`、`lib/copy.ts`、`lib/formatters.ts`、`scripts/check-design-tokens.mjs`。
2. **实机渲染**：
   - 启动 `pnpm --dir frontend dev`（`node_modules` 已存在，跳过安装），访问 `http://127.0.0.1:5173/?preview`。`src/main.tsx:7-10` 在 DEV 且 URL 含 `preview` 时调用 `installPreviewFixtures()`，注入 `src/dev/preview-fixtures.ts` 的假数据（已连接、5 个额度账号、2 个对话、用量数据，监控和桌面能力不可用）。
   - 浏览器：Chromium 自动化浏览器。因 `Emulation.setDeviceMetricsOverride` 不生效，改为在同源页面里创建一个 **固定尺寸的 iframe**（1280×800 / 800×540 / 390×844）来渲染应用，用 `prefers-color-scheme` 媒体模拟切换亮暗，再用 `Page.captureScreenshot` 截取 iframe 区域。截图实际像素是 CSS 尺寸 × 1.1（浏览器缩放），不影响布局判断。
   - **流式、思考中、失败三种状态**：fixture 的 `send` 不产生流，所以在 iframe 里动态 `import("/src/stores/chat-store.ts")`（Vite 开发模式下与应用共享同一个模块实例），直接 `setState` 注入一条 streaming / failed 消息和一个回复版本 `2/3`。这三类截图（`50-52`）是**合成状态**，只用来观察渲染样式，不代表真实时序和动画。
   - 未连接首启状态：访问不带 `?preview` 的 URL（截图 `60-62`）。
3. **对比度**：按 WCAG 2.x 相对亮度公式计算主要 token（§2.1）。
4. **竞品资料**：见附录 B。

### 1.2 局限

- **静态截图无法评价动效**。动效结论全部基于代码（是否存在 `motion`、`transition`、`data-state` 样式），并标注“代码级”。
- WebView2 宿主中的原生行为（标题栏、拖拽区、Artifact 预览窗口的遮挡、系统右键菜单）**未验证**。
- Onboarding 引导只有在宿主可用且首次运行时才显示（`onboarding-flow.tsx:301-312`），浏览器预览里无法触发，相关结论只到代码级。
- Artifact 抽屉依赖 WebView2 预览能力，fixture 中不可用，**未截图**。
- 截图时浏览器窗口本身是暗色系统主题；亮色截图通过媒体模拟得到，截图中应用确实渲染为浅色（`html` 没有 `.dark` 类，已核对）。
- 第一次在真实窗口尺寸下截图（`_probe2.png`）时，助手消息没有渲染出来，只显示用户消息和“回到底部”按钮。这发生在窗口尺寸被强制改变之后，之后**没能复现**。怀疑和虚拟列表在尺寸变化时的测量时序有关，标记为“**未验证，建议回归**”（见 CHAT-09）。

### 1.3 截图索引

| 前缀 | 内容 |
|---|---|
| `01-09` | 1280 亮色：对话、模型选择器、思考档位、“+”菜单、顶栏更多菜单、会话行菜单、命令面板、快捷键帮助、空状态 |
| `10-16` | 1280 亮色：额度列表视图、卡片视图、同步菜单、账号菜单、详情抽屉、用量（三屏） |
| `17-23` | 1280 亮色：设置 7 个分区 |
| `30-35` | 1280 暗色、800 亮色、800 暗色：对话、命令面板、空状态或抽屉、额度、用量、设置·外观 |
| `40-45` | 390 亮色、390 暗色：对话、抽屉、模型选择器、额度、用量、设置 |
| `50-52` | 1280 亮/暗：思考中、流式输出、失败（合成状态） |
| `60-62` | 未连接宿主：对话、额度、状态菜单 |

---

## 2. 视觉设计

### 2.1 色彩与对比度

实测对比度（WCAG）：

| 组合 | 亮色 | 暗色 | 判定 |
|---|:-:|:-:|---|
| ink-primary / canvas | 16.89 | 16.48 | 优 |
| ink-secondary / canvas | 7.20 | 7.22 | 优 |
| ink-muted / canvas | 5.13 | 6.07 | AA |
| ink-muted / subtle（亮）· surface（暗） | 4.58 | 5.09 | 临界 |
| ink-faint / canvas | **2.87** | **3.29** | 不达标（仅用于 placeholder，5 处） |
| ink-faint / surface（暗） | — | **2.75** | 不达标 |
| accent-default 作文字 / canvas | **3.28** | 6.67 | 亮色不能用于正文 |
| accent-strong / canvas | 5.86 | 9.28 | 优 |
| 主按钮：#181715 on accent | 5.15 | 6.39 | AA |
| 白字 on #D26D4C | **3.48** | — | 不达标 |
| canvas vs surface（层次） | **1.04** | **1.19** | 几乎没有层次 |
| border-subtle 实际颜色 vs canvas | 1.18 | — | 描边很弱 |

| ID | 级别 | 现象 | 证据 | 对标 | 修改建议 |
|---|:-:|---|---|---|---|
| VIS-01 | P1 | **文字四级灰中有两级几乎相同**。深色 secondary `#A6A098` 和 muted `#98928A` 的亮度差不到 1 个 L*；亮色 7.2 和 5.1 也很接近。结果是“说明文字”和“次要文字”分不开，层级只能靠字号 | `globals.css:22-24,80-82`；`text-ink-muted` 181 次，`text-ink-secondary` 104 次 | Linear 的 label 只有 primary / secondary / tertiary 三级，相邻两级的亮度差约 15–20 L* | 收敛为 **3 级 + 1 个禁用色**。亮色：`ink #181715`、`ink-2 #4F4A44`（≈8.5:1）、`ink-3 #7A746C`（≈4.6:1）、`ink-disabled #A8A198`（只用于禁用或占位）。暗色：`#F4F0EA / #B9B2A8 / #8A847B / #5E5952`。把现在的 `ink-secondary` 映射到 `ink-2`，`ink-muted` 映射到 `ink-3`，`ink-faint` 只给 placeholder 用 |
| VIS-02 | P1 | **表面层次太平**。亮色 canvas `#FAF8F4` 和 surface `#FFFDF9` 几乎是同一个颜色；`--elevation-raised` 是 `0 1px 2px rgba(...,0.04)`，肉眼看不见；卡片、设置卡、KPI 卡、额度列表都只靠 1px 8% 的描边“画框” | `globals.css:7-12,62-64`；截图 `10`、`14`、`17` | Linear 用“基础色 + 对比度变量”生成整套 elevation；Claude 网页版正文区和侧栏之间有约 3–4% 的明度差 | 1）亮色 surface 改为 `#FFFFFF`，canvas 改为 `#F7F4EE`（对比约 1.08）；侧栏改为 `#F1EDE5`。2）`--elevation-raised` 改为 `0 1px 0 rgba(24,23,21,.04), 0 1px 3px rgba(24,23,21,.06)`。3）`--border-subtle` 从 0.08 提到 0.10，新增 `--border-hairline: rgba(24,23,21,.06)` 用于表格行分隔。4）暗色 surface `#252320` 改为 `#1E1C1A`，再用 `inset 0 1px 0 rgba(255,255,255,.05)` 做顶部高光，避免“灰块”感 |
| VIS-03 | P1 | **语义色混用**。`ProgressMeter` 中健康状态用 `bg-accent`，偏低用 `bg-warn-ink`（亮色 `#9A5A18` 深棕，暗色 `#EAA04E` 橙），超限用 danger。品牌色被当成“正常”，暗色下赤陶和橙几乎分不开（截图 `33-quota-1280-dark`），亮色下“偏低”的深棕条反而比“正常”的赤陶条更暗、更不显眼（截图 `10`） | `progress-meter.tsx:65-71` | Vercel / OpenAI 用量页：正常用中性或品牌蓝，接近上限用黄，超限用红，三档明度递进 | 1）健康条改为中性墨色：亮色 `ink-2 @ 70%`，暗色 `#CFC8BE`；或使用 `ok` 绿。赤陶只留给“选中/主操作”。2）warn 调成真正的琥珀色：亮色 `#B7791F`（≈3.4:1，用作图形可以），文字仍用 `#8A5A12`；暗色 `#E8B04A`。3）超限：剩余模式下画一条**满格**红色条并加斜纹（`repeating-linear-gradient(45deg, …)`），不要画宽度为 0 的条（`progress-meter.tsx:61-63`） |
| VIS-04 | P2 | 品牌赤陶同时用于：导航选中底色、账号首字母头像、主按钮、发送键、开关、链接、图表第 1 色、进度条。品牌色使用过多，反而让它失去“主操作”的指向 | `quota-list-row.tsx:74-84`、`nav-rail.tsx:39-41`、`globals.css:47` | Claude：赤陶色只出现在 logo、发送键和少量强调处，导航选中用中性灰底 | 导航选中改为 `bg-hover text-ink` 加一条 2px 赤陶指示条；账号头像改为厂商图标（QUOTA-02）；图表第 1 色保留赤陶，健康进度条按 VIS-03 改为中性色 |
| VIS-05 | P2 | 主按钮在亮色下是“深色字 + 赤陶底”（因为白字只有 3.48:1），观感偏“土”、不像主操作 | `button.tsx` 中 `primary: bg-accent text-accent-ink` | Claude 亮色发送键使用较深的赤陶底配白色箭头 | 亮色新增 `--accent-fill: #B4532F`（白字 4.98:1），主按钮改为 `bg-accent-fill text-white`，hover `#A04726`；暗色保持 `#E28060` 加深色字 |

### 2.2 字号阶梯与排版

现状 token（`globals.css:185-201`）：caption 11 / meta 12 / control 13 / body 14 / reading 15 / title-sm 17 / title 20 / display 26。使用次数：meta 136、caption 117、control 73、body 13、title 6、display 1。另有 `text-xs` 4 处越过了 token（`components/virtual/virtual-requests-table.tsx:202,218,292`）。

| ID | 级别 | 现象 | 建议 |
|---|:-:|---|---|
| TYPE-01 | P1 | 界面主体由 11–12px 构成：额度卡的“已用 86% · 余 14%”、重置时间、用量的“输入 1,120 万 · 输出 427 万”、消息尾部的 token 统计。在 Windows ClearType 下，中文 11px 笔画会糊 | 中文界面最小字号定为 **12px**，只用于徽章和计数；常规辅助文字用 13px。即：`caption 12/1.4`、`meta 13/1.5`、`control 13/1.45`（不变）、`body 14/1.6`；把现在用 `text-caption` 的地方逐一判断，大部分升到 `meta` |
| TYPE-02 | P2 | 页面标题 20px 加 `font-semibold`，与 17px 的卡片标题差距不大；设置页标题“设置 · 外观”和左侧导航重复 | `title` 改为 22px / 600 / `tracking-tight`；设置页标题固定为“设置”，分区名放在内容区第一张卡片之前，作为 15px 的小标题 |
| TYPE-03 | P2 | 数字：KPI 的数字是 20px semibold，单位“万”与数字同级 | KPI 数字改为 28px / 600 / `tabular-nums`，单位改为 14px `ink-3`，即“1,547<small>万</small>” |
| TYPE-04 | P2 | 空状态说明在 `max-w-sm` 里折行，出现单字孤行“能。”（截图 `60`） | 给描述文字加 `text-wrap: balance`（WebView2 基于 Chromium 114+，支持） |
| TYPE-05 | P2 | 中文正文 15px、行高 1.75 已经合理；但 `p` 的 `my-2.5` 加 `li` 的 `space-y-[0.35em]` 让列表比段落更紧 | 列表项间距统一为 `0.4em`，段落之间 `0.75em` |

### 2.3 间距、圆角、阴影、材质

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| SPACE-01 | P2 | 没有间距 token，`gap-1 / 1.5 / 2 / 2.5 / 3`、`px-2 / 2.5 / 3 / 3.5` 混用；卡片内边距有 `p-4`（设置卡）、`p-5`（Card）、`px-3.5`（KPI） | `settings-ui.tsx:29`、`card.tsx`、`usage-kpis.tsx` | 采用 4px 基准，组件内只用 `4 / 8 / 12 / 16 / 24`：卡片 `p-4`（16），卡片之间 `gap-3`（12），区块之间 `gap-6`（24）。删除 `*.5` 类的间距 |
| RADIUS-01 | P2 | 4 级圆角 `6/10/14/20` 已经收敛（旧审计 VIS-02 已解决）。但设置卡用 20（`rounded-lg`），里面的 StatusList 用 14，再里面的输入框用 10，组合起来偏“圆胖” | `settings-ui.tsx:29`、`settings-ui.tsx:79` | 卡片统一用 `md 12`，弹层用 `lg 14`，输入框和按钮用 `sm 8`，徽章用 `xs 6`，Composer 和 Dialog 用 `xl 18`。嵌套时满足“外层圆角 = 内层圆角 + 内边距”这一关系，或把内层改成无描边 |
| MAT-01 | P2 | `surface-floating`（毛玻璃）只用在 Composer、回到底部按钮和命令面板 3 处，合理。但命令面板的遮罩是灰色模糊（`backdrop-blur-[6px]`），在 WebView2 中模糊大面积内容成本高，而且背景是灰色而不是暖色 | `dialog.tsx:24` | 遮罩改为 `rgba(24,23,21,.32)`，不加 blur；命令面板本体保留 `surface-floating` |
| BORDER-01 | P2 | 卡中卡：设置卡（描边）→ StatusList（描边）→ 行（分隔线）；额度详情 → 窗口块 → 徽章 | `settings-ui.tsx:79`；截图 `17`、`13` | StatusList 去掉外描边，只保留行之间的 `divide-y`；同一视图中描边最多出现两层 |

### 2.4 图标与品牌

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| ICON-01 | P2 | 图标尺寸：`h-3.5`（14px）158 处、`h-3`（12px）58 处、`h-4` 42 处、`h-5` 16 处；lucide 默认线宽为 2，在 12px 下显得粗笨 | 统计命令见 §1 | 只用三档：**14px（行内/菜单）· 16px（按钮）· 20px（导航）**；全局设置 `strokeWidth={1.75}`（可以封装一个 `Icon` 组件，或用 CSS `svg.lucide { stroke-width: 1.75 }`）；禁止 12px 图标 |
| ICON-02 | P2 | 思考块的展开符是文本字符“›”，不是图标，基线和旋转中心都不准 | `reasoning-block.tsx:36-44` | 改为 `ChevronRight` 14px，`transition-transform duration-[var(--dur-fast)]` |
| ICON-03 | P2 | 未闭合代码围栏用🔒 `Lock` 图标表示，用户会理解为“受保护/锁定”，含义不符 | `code-block.tsx:333-349`；截图 `51-*` | 生成中显示一个 3 点脉冲或 `Loader2` 小图标，tooltip 写“正在生成”；只有 HTML 降级为源码时才显示 `Code2` 图标，提示“仅显示源码” |
| BRAND-01 | P2 | 品牌标识已经是正式 SVG（旧审计 VIS-10 已解决），但导航栏中的 logo 只是一个 36px 方块，没有悬停或点击行为 | `nav-rail.tsx:189` | 点击 logo 打开“关于 / 检查更新”Popover，或跳转到对话首页；hover 时 logo 的弧形描边做一次 300ms 的 dash 动画（品牌微交互） |

### 2.5 信息密度与层级（按页面）

- **对话页**（截图 `01`、`30`）：结构是对的。问题是**“助手”标签太弱**（12px muted），没有模型图标；用户气泡 `bg-subtle` 在亮色下和代码块底色 `bg-sunken` 太接近（`user-message.tsx:153`、`offline-markdown.tsx:344`），一屏里有两块相似的米色块。建议：用户气泡改为 `bg-[--bg-hover]` 并去掉边框，代码块改为 `bg-elevated` 加描边，两者一个“实色”一个“线框”。
- **额度页**（截图 `10`）：在 1280 宽度下，列表视图的重置时间列被截成“4 小时后重置 · 今…”。原因是列宽固定且使用 `truncate`。建议：重置列只显示“4 小时后”，完整时间放进 tooltip；或在 ≥1200px 时让该列 `min-width: 13rem`。
- **用量页**（截图 `14`）：4 个 KPI 没有主次之分，而且都是“数字 + 小字”。建议把“费用”作为主 KPI（跨两列，带迷你走势线），其它三个缩小。
- **设置页**（截图 `17-23`）：卡片宽度只有约 630px，在 1280 宽度下右侧留白很大（`contentClassName="max-w-6xl"`，但导航占了 176px）。建议设置内容区 `max-w-2xl`，整体左对齐，减少视线移动；或采用 macOS 系统设置式布局：侧栏贴左，内容区居中。

### 2.6 图表视觉

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| CHART-01 | P1 | 面积图纯色填充 `areaStyle.opacity: 0.32`，暗色下变成一大片泥棕色（截图 `34-usage-1280-dark`） | `usage-trend-chart.tsx:397` | 改为纵向渐变：`new echarts.graphic.LinearGradient(0,0,0,1,[{offset:0,color:rgba(accent,.28)},{offset:1,color:rgba(accent,0)}])`；线宽 1.75；最后一个点画实心圆点，并加一圈 4px 的光晕 |
| CHART-02 | P1 | X 轴刻度是数据点的原始时间 `11-28 11:21`，不是整点，并且和全站的“11 月 28 日”写法不一致 | 截图 `14`；`formatters.ts:340,355` | 24 小时范围用 `HH:00`（每 3 或 4 小时一个刻度），7 天范围用 `M/D`，月度用 `D 日`；数据桶按整点对齐 |
| CHART-03 | P2 | `animation: false`，切换 Token/请求数或范围时直接跳变 | `usage-trend-chart.tsx:352` | 开启 `animationDuration: 280, animationEasing: 'cubicOut'`；首次渲染时 `animationDurationUpdate: 180`；`prefers-reduced-motion` 时关闭 |
| CHART-04 | P2 | Y 轴“60.0 万 / 50.0 万”带有多余的 `.0` | 截图 `14` | 整数刻度去掉小数位：`60 万`；同时用 `splitNumber: 4` 减少网格线 |
| CHART-05 | P2 | tooltip 背景用 `surface`，没有阴影 | `usage-trend-chart.tsx:355-362` | 加 `extraCssText: 'box-shadow: var(--elevation-overlay); border-radius: 10px;'`；数值使用 `tabular-nums` |

---

## 3. 动画与动效

### 3.1 现状盘点（代码级）

- `lib/motion-tokens.ts`：`SPRING_PILL`、`SPRING_PANEL`、`EASE_OUT_QUINT`、`DURATION {fast .12, base .18, slow .28}`、`WORKSPACE_ENTER_TRANSITION`。
- 引入 `motion/react` 的组件只有 6 个：`app.tsx`、`dialog`、`sheet`、`disclosure`、`segmented-control`、`reasoning-block`（另有 dev 工作台）。
- Tailwind 写死的时长：`duration-150`×4、`duration-200`×1、`duration-300`×2（不经过 token）。
- `animate-spin`×24、`animate-pulse`×3，**都没有 `motion-safe:` 前缀**；全仓库 `motion-safe` / `motion-reduce` 使用 0 次。`MotionConfig reducedMotion="user"`（`app.tsx:47`）只覆盖 motion 组件，不影响 CSS 动画。
- **0 处 `AnimatePresence`**，所以所有 motion 元素只有进场，没有退场。

### 3.2 问题清单

| ID | 级别 | 现象 | 证据 | 对标 | 建议（时长 / 曲线） |
|---|:-:|---|---|---|---|
| MOT-01 | P1 | **弹层没有进出场**。下拉菜单、Popover、Tooltip、HoverCard、ContextMenu 打开时瞬间出现，关闭时瞬间消失；Toast 也没有滑入和滑出，`swipeDirection="right"` 没有配套的 transform 样式，滑动关闭时元素不会跟手 | `dropdown-menu.tsx:6-7`、`popover.tsx:17-26`、`tooltip.tsx:27-35`、`toast.tsx:21-29` | Linear、Raycast：菜单从触发点方向做 `scale .96→1` 加 `opacity`，耗时约 120–150ms；关闭更快，约 100ms | 用 Radix 的 `data-state` 和 `data-side` 加 CSS keyframes，不必引入新依赖：`[data-state=open]{animation: pop-in var(--dur-fast) var(--ease-out)}`、`[data-state=closed]{animation: pop-out 100ms var(--ease-in)}`；`pop-in: from{opacity:0;transform:translateY(var(--slide,-4px)) scale(.97)}`；按 `data-side=top/bottom/left/right` 设置 `--slide`；`transform-origin: var(--radix-dropdown-menu-content-transform-origin)`。Toast：`[data-state=open]` 从右侧滑入 16px，耗时 220ms；`[data-swipe=move]{transform:translateX(var(--radix-toast-swipe-move-x))}`；`[data-swipe=end]` 继续滑出，耗时 160ms |
| MOT-02 | P1 | **流式输出缺少节奏感**：没有尾部光标；“正在思考”只有文字微光，没有计时；思考结束后自动折叠，没有“已思考 8 秒”这样的总结；首个 token 到达前只有“正在生成…”和一个转圈图标 | `reasoning-block.tsx:16-47`、`assistant-message.tsx:207-213` | Claude：思考时显示“Thinking…”加计时，结束后折叠为“Thought for 8s”；ChatGPT：流式时尾部有一个闪烁圆点 | 1）流式时在最后一个块级元素后追加 `<span class="stream-caret"/>`：`width: .5em; height: 1em; background: var(--accent); border-radius: 2px; animation: caret 1s steps(2) infinite`，reduced-motion 时为静态。2）`ReasoningBlock` 记录 `startedAt`，流式时显示“正在思考 · 6 秒”，结束后显示“已思考 8 秒”（需要后端提供时间戳，否则由前端计时，标注为近似值）。3）首 token 之前显示 3 行骨架（宽度 92% / 76% / 54%，`bg-subtle`，带 shimmer） |
| MOT-03 | P1 | **代码块高亮跳变**：流式时 `deferHighlight`，结束后从纯文本瞬间换成 Shiki 高亮（截图 `51` 中是未着色的纯文本），会出现一次颜色闪烁 | `offline-markdown.tsx:333`、`code-block.tsx:367-383` | — | 高亮结果替换时对 `<code>` 做 120ms 的 `opacity .6→1` 过渡；或者流式时先用低成本的正则着色（关键字和字符串），减小视觉落差 |
| MOT-04 | P1 | **Dialog / Sheet 关闭时瞬间消失**；遮罩没有淡入淡出 | `dialog.tsx:24-34`、`sheet.tsx:39-51` | Radix + motion 的标准做法：`forceMount` 配合 `AnimatePresence` | 给 `DialogContent` 和 `SheetContent` 加 `forceMount`，外层包 `AnimatePresence`；退场 `opacity 0, scale .98`，耗时 120ms，曲线 `ease-in [0.4,0,1,1]`；遮罩 `opacity 0→1`，耗时 180ms。Sheet 退场 `x: ±24`，耗时 160ms |
| MOT-05 | P1 | **列表增删没有动画**：新消息、新会话、删除会话、置顶移动、队列项加入/移除、Toast 堆叠都是瞬间变化 | 0 处 `AnimatePresence` / `layout` | Linear 的列表项新增：`height 0→auto` 加 `opacity`，耗时 180ms | 会话列表项：`motion.li layout="position"` 加 `AnimatePresence initial={false}`，进场 `opacity 0, y:-4`，退场 `opacity 0, height 0`，耗时 160ms。**消息列表是虚拟列表**，不要用 layout 动画；只给“新追加的尾部消息”做一次 `opacity 0→1, y 6→0`，耗时 180ms，用 `data-new` 标记 |
| MOT-06 | P2 | 导航栏选中态瞬间切换；设置分区导航同样如此 | `nav-rail.tsx:36-44`、`settings-page.tsx:88-93` | Linear 侧栏：选中背景用共享的 layoutId 滑动 | 选中背景改为 `motion.span layoutId="rail-active"`，使用 `SPRING_PILL`（项目已有的模式，分段控件就是这样做的，`segmented-control.tsx:58-63`） |
| MOT-07 | P2 | 工作区切换只有 120ms 的 opacity，而且 `hidden` 立即生效，离开的页面没有过渡 | `app.tsx:50-64` | — | 保持现状即可（桌面工具切页越快越好），但把时长改用 `--dur-fast` token；不建议加位移 |
| MOT-08 | P2 | hover 和 press：按钮有 `active:scale-[0.98]`，很好；但列表行、导航项、菜单项没有按压反馈，`transition-colors` 的时长是 Tailwind 默认 150ms | `button.tsx:7`、`nav-rail.tsx:21-22` | — | 统一为 `transition-[background-color,color,transform] duration-[var(--dur-fast)]`；列表行 `active:bg-hover`；图标按钮 `active:scale-95` |
| MOT-09 | P2 | 没有骨架屏：额度首次加载、用量分区加载、会话加载都只有 `Loader2` 转圈图标或空白 | `usage-region-state.tsx:106-115` | Vercel 仪表盘：所有卡片先显示骨架 | 新增 `components/ui/skeleton.tsx`：`bg-subtle rounded-sm`，shimmer 为 1.4s 线性；额度列表骨架 3 行，KPI 骨架 4 张，图表骨架是一条灰色区域 |
| MOT-10 | P1 | reduced-motion 覆盖不完整：`animate-spin`、`animate-pulse`、`transition-[width] duration-300` 都没有降级 | 统计见 §3.1 | — | 全局 CSS：`@media (prefers-reduced-motion: reduce){ *,*::before,*::after{animation-duration:.01ms!important;animation-iteration-count:1!important;transition-duration:.01ms!important} }`，但要保留 `Loader2` 的旋转（加载指示属于功能性动画），可以用 `.allow-motion` 白名单 |
| MOT-11 | P2 | 额度进度条宽度变化 300ms ease-out 不经过 token；同步完成后数值直接跳变，没有数字滚动 | `progress-meter.tsx:121`、`quota-toolbar.tsx:299` | Vercel 用量：数字变化有 400ms 的计数过渡 | 进度条改用 `--dur-slow` 和 `--ease-out`；KPI 数字变化时做 400ms 的计数动画（reduced-motion 时关闭） |
| MOT-12 | P2 | Artifact 抽屉打开/关闭没有动画（宽度直接生效） | `artifact-drawer.tsx:458` | Claude：Artifact 面板从右侧滑入，约 250ms | 由于 WebView2 原生预览窗口需要在动画结束后再定位（`artifact-drawer.tsx:271-372` 的遮挡守卫），建议只对 React 外壳做 `x: 24→0` 加 opacity，耗时 200ms；`onAnimationComplete` 之后再同步原生窗口的位置。**未验证** |

### 3.3 动效 token 建议

在 `globals.css` 增加 CSS 变量，并同步到 `motion-tokens.ts`（两边共用同一组数值）：

| token | 值 | 用途 |
|---|---|---|
| `--dur-instant` | 80ms | 按压、颜色反馈 |
| `--dur-fast` | 120ms | hover、菜单、tooltip、工作区切换 |
| `--dur-base` | 180ms | 弹层进场、列表项、折叠 |
| `--dur-slow` | 280ms | 抽屉、对话框、进度条、图表 |
| `--dur-exit` | 100ms | 所有退场（比进场快约 30%） |
| `--ease-out` | `cubic-bezier(0.22, 1, 0.36, 1)`（= EASE_OUT_QUINT） | 进场 |
| `--ease-in` | `cubic-bezier(0.4, 0, 1, 1)` | 退场 |
| `--ease-in-out` | `cubic-bezier(0.65, 0, 0.35, 1)` | 位置互换、layout |
| `SPRING_PILL` | 保持 440/34/0.8 | 选中指示器 |
| `SPRING_PANEL` | 保持 380/36/0.9 | Dialog / Sheet 进场 |

规则：进场使用 ease-out，退场使用 ease-in 并且更快；位移不超过 8px，缩放不低于 0.96；`scripts/check-design-tokens.mjs` 增加 `duration-\d+` 和 `ease-\[` 两个指标，上限设为 0。

---

## 4. 交互设计

### 4.1 信息架构与导航

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| IA-01 | P2 | 命令面板的“操作”组里有 7 条“打开设置：xxx”，占满首屏；没有“前往额度”“前往用量”“切换到深色”这类导航命令 | `command-palette.tsx:104-110`；截图 `07` | 首屏顺序：最近会话 3 条 → 导航（对话/额度/用量/设置）→ 常用操作（新建、同步额度、切换主题 ▸ 子菜单）。设置分区改为输入“设置”后再展开的二级列表 |
| IA-02 | P2 | 额度页“表格”视图实际是带进度条的列表行，不是表格；用户切换时预期会落空 | `quota-toolbar.tsx:56-75`；截图 `10` | 改名为“列表 / 卡片”，图标用 `Rows3` 和 `LayoutGrid` |
| IA-03 | P2 | 状态点菜单（导航栏底部“已连接”）里的“快速连接 / 更换服务或密钥 / 重新检测”与设置·连接重复；“桌面核心：未连接桌面宿主运行时”属于工程表述 | `nav-rail.tsx:96-165`；截图 `62` | 菜单只保留：状态说明、“打开连接设置”、“重新检测”；“桌面核心”改为“桌面服务：运行中 / 未运行”，只在异常时显示 |

### 4.2 对话主流程

| ID | 级别 | 现象 | 证据 | 对标 | 建议 |
|---|:-:|---|---|---|---|
| CHAT-01 | P0 | 拖入图片被拦截并提示“请用附件按钮添加”；粘贴图片也没有处理 | `composer.tsx:454-463` | Claude、ChatGPT、LobeChat、Cherry Studio 都支持拖拽和粘贴 | 如果宿主的 `pickImages` 只能弹窗选择，需要后端新增 `importImageFromBytes`（或类似接口），这属于接口变更，需要先确认。前端：拖入时整个 Composer 显示 2px 虚线赤陶描边和“松开以添加图片”的遮罩；粘贴图片时直接生成附件 chip。在后端支持之前，至少把 toast 改为可操作的文案：“暂不支持拖入，点击 + 选择图片”，并附带一个“选择图片”按钮（toast 已支持 action） |
| CHAT-02 | P1 | 失败卡同时有“重试”（卡内）和“重新生成”（操作栏），两者行为相同 | `assistant-message.tsx:258-291`；截图 `52` | ChatGPT：失败时只保留一个“重新生成”按钮 | 尾部消息失败时隐藏操作栏中的“重新生成”，只保留卡内的主按钮“重试”；失败卡改为 `bg-danger-bg` 加左侧 2px danger 色条，不再使用四边描边 |
| CHAT-03 | P1 | 生成中的停止键是 `secondary` 圆钮中一个 14px 黑方块，视觉权重低于发送键；用户可能找不到 | `composer.tsx:755-761`；截图 `50` | Claude：停止键与发送键在同一个位置，形状相同，变成实心方块 | 停止键改为 `variant="primary"` 的同尺寸圆钮，图标为白色方块（10px，圆角 2px），并加 1.2s 的环形进度描边动画表示“生成中” |
| CHAT-04 | P1 | 用户消息的编辑铅笔在气泡左侧 hover 时才出现，触屏和键盘用户不易发现；编辑态是一个内嵌卡片，“保存并重发”按钮用的是 xs 尺寸 | `user-message.tsx:103-139,186-200` | ChatGPT：hover 时在气泡下方显示“复制 / 编辑”图标行 | 用户消息下方加一个 hover 操作行（复制、编辑），尾部的用户消息常驻显示；编辑态在原气泡位置展开为 Composer 样式，Enter 发送、Esc 取消，按钮用 sm 尺寸 |
| CHAT-05 | P1 | 模型选择器：原始 id、厂商小写、“最多输出 64000”、无上下文窗口和能力标签、无图标；思考档位 7 级（自动/关闭/低/中等/高/超高/最大）没有解释，也不区分当前模型是否支持 | `model-picker.tsx:148-181`；`composer.tsx:241-290`；截图 `02`、`03` | Raycast：按公司分组，旁边面板显示速度、智能、成本、上下文长度、是否支持图片和工具；LobeChat 的 `ModelInfoTags` 显示 vision、reasoning、上下文 `200K` | 每行：`[厂商图标] Claude Sonnet 4 · 200K` 加能力小图标（👁 图像、🧠 推理）；厂商分组标题用正式品牌名（Anthropic / OpenAI）；数字格式化为 `64K`；档位菜单每项加一行 12px 说明（如“低 · 更快、更省”），把 7 级合并为分段控件 `自动 · 关 · 低 · 中 · 高 · 最大`；当前模型不支持的档位置灰并说明原因 |
| CHAT-06 | P2 | 思考块是纯文本（`whitespace-pre-wrap`），不渲染 Markdown | `reasoning-block.tsx:49-57` | Claude 思考内容支持基本 Markdown | 用 `OfflineMarkdown` 的精简版（不含代码高亮和数学公式）渲染，字号 13px、`ink-3` |
| CHAT-07 | P2 | 消息没有右键菜单；会话列表有 ContextMenu（`chat-conversation-sidebar.tsx:440-525`），但消息区域没有 | — | Cherry Studio：消息右键可复制、编辑、重新生成、删除 | 助手消息右键：复制 / 复制 Markdown / 重新生成 / 查看详情；用户消息右键：复制 / 编辑 |
| CHAT-08 | P2 | 生成中的会话在侧栏用一个 1.5×1.5 的脉冲点表示，顶栏标题后面也有一个，两处都很小，不易察觉 | `chat-conversation-sidebar.tsx:320`、`chat-header.tsx:315-321` | — | 侧栏：用 12px 的 `Loader2` 替代脉冲点；顶栏：去掉圆点（Composer 的停止键已经表达了“生成中”） |
| CHAT-09 | P2 | **未验证**：窗口尺寸剧烈变化后，助手消息曾经没有渲染（`_probe2.png`） | `message-list.tsx:87-109` | — | 回归测试：从 1058×661 改为 1280×800 后，检查 `virtualizer.measure()` 是否在 `observeElementRect` 回调中重新测量；必要时在宽度变化时调用 `virtualizer.measure()` |
| CHAT-10 | P2 | 空状态：技能卡只有标题和模板文字，没有图标；“深入原理解析”的描述是“逐段解释以下代码…”，标题和内容不符；“翻译”卡的描述只有“请翻译：” | `stores/chat-store.ts:88-89`；截图 `09` | Claude 空状态：4 个带图标的建议，点击后填入输入框 | 每张卡片加 16px 图标（Languages / ListChecks / PenLine / Code2）；标题改为“解释代码”；描述统一为“动词 + 对象”的一句话；卡片 hover 时 `bg-hover` 加右侧 `ArrowUpRight` 渐显 |
| CHAT-11 | P2 | 输入框 placeholder 太长：“输入消息，/ 使用技能，Enter 发送，Shift+Enter 换行”，在 390 宽度下折成两行（截图 `40`） | `composer.tsx:663` | Claude：“How can I help you today?”；ChatGPT：“询问任何问题” | placeholder 改为“输入消息，按 / 使用技能”；Enter/Shift+Enter 的说明移到快捷键帮助和首次使用提示中 |

### 4.3 键盘、焦点与命令面板

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| KEY-01 | P2 | 每个 `Tooltip` 都包了独立的 `TooltipProvider`，所以在相邻按钮之间移动时没有“跳过延迟”，每次都要重新等 400ms | `tooltip.tsx:8-16` | 在 `App` 根部放一个 `TooltipProvider delayDuration={500} skipDelayDuration={300}`，`Tooltip` 不再自带 Provider |
| KEY-02 | P2 | 13 处输入框用 `focus:ring-2`（鼠标点击时也显示焦点环），其它地方用 `focus-visible` | `grep "focus:ring-2 focus:ring-focus-ring"` | 文本输入使用 `focus-visible:` 或 `focus-within` 的描边加深（`border-line-strong` + 3px `accent-soft` 外环），统一封装到 `Input` 原语中 |
| KEY-03 | P2 | 快捷键帮助只列出 7 个；没有 `Ctrl+Shift+C`（复制最后回复）、`Ctrl+R`（重新生成）、`Ctrl+F`（会话内查找） | `lib/shortcuts.ts:33-39` | 参考 Raycast：`Ctrl+R` 重新生成；按需求选择性加入，并在命令面板中显示快捷键 |
| KEY-04 | P2 | 命令面板没有“最近使用”记忆，空查询时总是同样的顺序 | `command-palette.tsx` | 记录最近执行的 5 条命令，空查询时置顶显示 |

### 4.4 错误、空、加载、离线状态

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| STATE-01 | P1 | 未连接宿主时对话页只有一个居中的图标和两行字，没有下一步操作；额度页倒是有“连接 CPA 服务 / 前往连接设置”两个按钮 | `chat-workspace.tsx:362-371`；截图 `60`、`61` | 对话页也给出操作：“打开连接设置”；标题改为“对话需要在桌面应用中使用”，去掉“未连接桌面核心 ·”前缀 |
| STATE-02 | P2 | 用量页“按模型排行”空状态要求用户手动点“读取排行”（旧审计 USAGE-01 的残留） | `usage-models-table.tsx:151` | 进入页面或切换范围时自动读取；失败时再显示“重试” |
| STATE-03 | P2 | 额度诊断空状态“暂无账号诊断记录。”放在一张大空卡片里，占了很大的面积 | 截图 `10` | 没有记录时折叠成一行文字，放在页底 |

### 4.5 表单与设置

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| SET-01 | P1 | 分区切换时，长页面出现滚动条、短页面没有，内容左右跳动约 6px（截图 `17` 和 `18` 中导航的 x 坐标不同） | `page-templates.tsx:44` | 在 `DocumentPage` 的滚动容器加 `scrollbar-gutter: stable` |
| SET-02 | P1 | 3 处原生 `<select>`（默认联网搜索服务、桌面工具、用量分页）在 WebView2 中是系统外观 | `library-section.tsx:209`、`advanced-desktop-tools.tsx:67`、`usage-shared.tsx:212` | 改用已有的 `components/ui/select.tsx` |
| SET-03 | P1 | 输入框有两种视觉：连接、监控页是 `bg-subtle` 的填充井（截图 `17`、`21`），技能库是白底描边（截图 `20`）；没有统一的 `Input` / `Textarea` 原语 | 16 个 feature 文件中手写 `<input>/<textarea>` | 新增 `components/ui/input.tsx` 和 `textarea.tsx`：高度 32，`rounded-sm`，`bg-elevated border-line`，hover 时 `border-line-strong`，聚焦时 `border-accent` 加 `0 0 0 3px var(--accent-soft)`；全站替换 |
| SET-04 | P2 | 禁用的主按钮（“验证并切换”“保存配置”）是 55% 透明度的赤陶色，看起来像粉色可点击按钮 | 截图 `17`、`21` | 禁用态统一为 `bg-subtle text-ink-disabled border-transparent`，不要用透明度 |
| SET-05 | P2 | 技能库的“还原 / 保存”浮在页面右下角，没有底板，会压住内容 | 截图 `20` | 改为 sticky 底栏：`bg-canvas/90 backdrop-blur border-t`，只在有未保存修改时滑入（`--dur-base`），并显示“有未保存的修改” |
| SET-06 | P2 | 外观设置中字号是 `14 / 15 / 16` 三个裸数字，没有预览 | 截图 `19` | 分段控件下方放一段实时预览的示例消息；字号标签改为“小 / 标准 / 大” |

### 4.6 额度与用量的可操作性

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| QUOTA-01 | P1 | 每个窗口同时显示“14% 剩余”（标题右侧）和“已用 86% · 余 14%”（下方），信息重复 | `progress-meter.tsx` 第 3 行；截图 `10` | 第 3 行只显示补充信息：重置时间，或“剩余额度偏低”之类的状态；“已用/剩余”的另一种表示放进 tooltip |
| QUOTA-02 | P1 | 账号头像是厂商首字母（Codex → “C”），对用户没有意义；“Claude 团队”显示为“A”（anthropic） | `quota-list-row.tsx:74-84` | 使用厂商图标。可以评估 LobeHub `lobe-icons`（MIT 许可）的静态 SVG，**只拷贝需要的 5–10 个图标到本地**，不新增 npm 依赖 |
| QUOTA-03 | P2 | 详情抽屉右上角的“返回列表”其实是关闭抽屉；抽屉没有遮罩（背景卡片没有变暗），所以用户不清楚它是模态还是检查器 | `quota-detail-sheet.tsx:89`；截图 `13` | 改为 X 图标按钮（aria-label“关闭详情”）；如果要做成检查器，就让列表收窄、抽屉并排显示，而不是覆盖在上面 |
| QUOTA-04 | P2 | 列表行的重置时间被截断（见 §2.5） | 截图 `10`、`33` | 见 §2.5 |
| DATA-01 | P1 | 用量 KPI 没有与上一周期对比；“费用构成”显示“已计价 — 次 · 未计价 — 次”，以及四行“—” | `usage-costs.tsx:53`、`usage-kpis.tsx:128`；截图 `14` | KPI 下方显示“较前 24 小时 ↑12%”（绿色或红色，费用上升用 warn 色）；数据缺失时整行隐藏，或写成“暂无计价数据” |
| DATA-02 | P2 | 页头控件太多：5 段范围选择 + “更多” + 开关“速度采样” + 刷新。“速度采样”是统计术语 | `usage-page.tsx:351-357`；截图 `14` | 范围控件保留 `24 小时 · 7 天 · 30 天 · 更多 ▾`；“速度采样”移到“请求明细”标签页内，改名为“统计响应速度” |

### 4.7 窄屏与桌面原生感

| ID | 级别 | 现象 | 证据 | 建议 |
|---|:-:|---|---|---|
| RESP-01 | P0 | 390px 下页头操作栏溢出被裁切 | `page-templates.tsx:59-61`（`flex shrink-0 flex-wrap`）；截图 `43`、`44` | 操作栏改为 `flex min-w-0 max-w-full flex-wrap`，在 `<md` 时改为 `w-full`；额度页在窄屏把视图切换和比例切换收进一个 `⋯` 菜单；用量页的范围控件改为横向滚动（`overflow-x-auto` + 渐隐边） |
| RESP-02 | P1 | 桌面窗口最小宽度 720 小于手机断点 767，会出现手机底部标签栏 | `main.go:124`、`use-media-query.ts:38` | 把 `MinWidth` 提到 800（需要改 Go，属于跨模块，要先确认）；或者把断点改为 `max-width: 639px` 并验证 640–767 区间的布局 |
| RESP-03 | P1 | 窄屏抽屉“卡中卡”；手机上模型选择器是小 Popover | `chat-layout.tsx:130-140`、`chat-conversation-sidebar.tsx:789` | 抽屉模式下 `SheetContent` 用 `p-0` 并隐藏标题栏（侧栏自带“新建”行），侧栏 `bg-transparent`；`<640px` 时 Popover 改为底部 Sheet（`side="bottom"`，最大高度 70vh） |
| NATIVE-01 | P2 | 使用系统默认标题栏，深色主题下仍是白色或系统色标题栏（**未验证**，依赖 mygo 是否暴露 DWM 标题栏颜色接口） | `mygo.config.ts`、`main.go:124` | 如果 mygo 支持：设置 caption 颜色为 `--bg-canvas`，或使用 Mica；否则保持原状。属于宿主改动，需要先确认 |
| NATIVE-02 | P2 | 全局没有屏蔽 WebView2 的默认右键菜单（“返回 / 刷新 / 检查”），在消息和空白处右键会弹出浏览器菜单（**未验证**，需要在宿主中确认 mygo 的默认设置） | `grep contextmenu` 0 处 | 在非输入区域 `preventDefault` 默认菜单，并为消息提供自定义菜单（CHAT-07） |
| NATIVE-03 | P2 | 所有页面滚动条都是 6px 细条，很好；但侧栏和消息区在内容不足时也保留滚动轨道 | `globals.css:269-287` | 保持；配合 SET-01 的 `scrollbar-gutter` 一起处理 |

---

## 5. 文字 / UX 写作

### 5.1 问题清单

| ID | 级别 | 现文案 | 位置 | 问题 | 建议文案 |
|---|:-:|---|---|---|---|
| COPY-01 | P0 | 推理密钥鉴权未通过（HTTP 401），请重新发现或切换推理密钥 | `chat-store.ts:257` | 状态码；“重新发现”是实现术语；违反 `copy.ts:39-42` 的守卫 | 推理密钥无效或已过期。前往「设置 · 推理与模型」重新选择密钥。[去设置] |
| | | 推理访问权限受限（HTTP 403） | `:259` | 同上，不可操作 | 当前密钥无权使用这个模型。换一个模型，或联系 CPA 管理员。 |
| | | 当前模型或推理端点不可用（HTTP 404） | `:261` | 同上 | 这个模型暂时不可用。请换一个模型再试。 |
| | | 触发推理速率或配额限制（HTTP 429） | `:263` | 同上 | 请求过于频繁或额度已用完。稍后重试，或在「额度」页查看余量。 |
| | | 上游推理服务返回异常（HTTP 5xx） | `:265` | 同上 | 模型服务暂时出错。稍后重试。 |
| | | 单帧数据超出安全体积上限 | `:271` | 工程术语 | 回复内容过大，已停止接收。 |
| | | 上游返回内容不符合流式协议规范 | `:273` | 工程术语 | 模型返回了无法识别的内容。请重试。 |
| | | 续写未产生新增内容：模型仅重复了已有上文或未输出后续字符，本次尝试未追加正文 | `:249` | 太长 | 继续生成没有产生新内容。 |
| COPY-02 | P1 | 会话设置 / 搜索操作、会话或模型 / 显示或隐藏会话列表 | `chat-header.tsx:58,357`、`command-palette.tsx:55,295`、`shortcuts.ts:36` | 与“对话列表”“新建对话”混用 | 统一为“对话”：对话设置 / 搜索操作、对话或模型 / 显示或隐藏对话列表。“会话”只用于监控相关的远端会话 |
| COPY-03 | P1 | 未提供 Credits 字段（缺失 null） | `formatters.ts:425` | 原始字段名和 null | 无积分信息（详情抽屉中这一节整体隐藏，只在诊断模式显示） |
| COPY-04 | P1 | 档位已省略（请求 explicit → 兼容剥离） | `assistant-message.tsx:36` | 英文枚举和工程表述 | 该模型不支持思考档位，已按默认方式回答 |
| | | 档位已降级（请求 high → 实际 medium） | `:39,42` | 英文枚举 | 思考档位已自动调整为「中」 |
| COPY-05 | P2 | 返回列表 | `quota-detail-sheet.tsx:89` | 动词不符 | （X 图标）关闭 |
| COPY-06 | P2 | 未连接桌面核心 · 对话需要在桌面应用中使用 | `chat-workspace.tsx:369` | 用“·”连接两个句子，前半句是术语 | 对话需要在桌面应用中使用 |
| COPY-07 | P2 | 桌面核心：未连接桌面宿主运行时 | `nav-rail.tsx:84-89` | “宿主运行时” | 桌面服务未运行 |
| COPY-08 | P2 | 速度采样 / 读取排行 / 刷新诊断 / 重新检测 / 同步 / 刷新此账号 | 多处 | 同一类“取数据”动作用了 6 个动词 | 术语表：拉取远端最新数据统一用「刷新」；额度的全量拉取保留「同步」（产品核心动作）；检测连通性用「检测」。删除“读取 xx” |
| COPY-09 | P2 | 请用附件按钮添加 | `composer.tsx:462` | 不可操作 | 暂不支持拖入图片，点击 + 选择图片 [选择图片] |
| COPY-10 | P2 | 今天想聊点什么？/ 直接输入问题，或键入 / 使用技能 | `chat-empty-state.tsx:57-58` | 可以保留；第二行与 placeholder 重复 | 第二行删除，或改为显示当前模型：“使用 Claude Sonnet 4” |
| COPY-11 | P2 | 高级页：会话 epoch / 凭据修订 rev / 连接状态 state / connected / v1 / can_create_session | 截图 `23`；`advanced-section.tsx:58` | 高级页可以出现诊断信息，但应有说明和复制入口 | 卡片标题改为“诊断信息（供排查问题时提供给支持人员）”，值使用等宽字体，整卡提供“复制诊断信息”按钮；`connected` 显示为“已连接（connected）” |

### 5.2 数字、时间、单位格式

| ID | 现状 | 建议 |
|---|---|---|
| FMT-01 | `12 月 3 日 18:21`（数字和“月/日”之间有空格，`formatters.ts:340,355`）与图表的 `11-28 11:21` 并存 | 中文日期不加空格：`12月3日 18:21`；图表刻度用 `11/28`、`18:00`；统一由 `formatters.ts` 输出 |
| FMT-02 | `最多输出 64000`、`输入 412 · 输出 238 · 合计 650` | token 数大于等于 1,000 时用 `64K`；消息尾部改为 `650 tokens`，hover 显示明细 |
| FMT-03 | `1,547 万` 与 `$30.40` | 合理；确保“万”和数字之间统一有半角空格或统一没有（目前是有空格）。建议改为无空格的 `1,547万`，符合中文排版习惯（可选，团队约定即可） |
| FMT-04 | `0.2%` 上下文环 | 低于 1% 时显示 `<1%`，避免让人误以为精确到小数 |
| FMT-05 | 中英混排：`Token 明细`、`总 Token`、`Credits` | 统一为中文“Token”首字母大写，可接受；`Credits` 改为“积分” |

---

## 6. 可访问性与性能体验（简要）

| ID | 级别 | 现象 | 建议 |
|---|:-:|---|---|
| A11Y-01 | P1 | CSS 动画没有 reduced-motion 降级（见 MOT-10） | 同 MOT-10 |
| A11Y-02 | P2 | placeholder 使用 `ink-faint`，对比度 2.87（WCAG 对 placeholder 不强制，但在 Windows 高 DPI 下几乎看不清） | placeholder 统一使用 `ink-3`（≈4.6:1） |
| A11Y-03 | P2 | `h1` 对话标题用 `tabIndex=0` 加双击重命名，屏幕阅读器用户不知道可以按 F2 | `chat-header.tsx:236-249` | 加 `aria-describedby` 提示“按 F2 重命名” |
| A11Y-04 | P2 | 额度状态图标用 `role="img"` 加 aria-label，很好；进度条有 `aria-valuetext`，很好 | — | 保持 |
| PERF-01 | P2 | 虚拟列表、Shiki 按需加载、ECharts 分包都已经到位 | — | 保持；建议在 Composer 的 `surface-floating` 上加 `contain: paint`，降低毛玻璃的重绘范围 |
| PERF-02 | P2 | `brand-canvas-glow` 径向渐变（`globals.css:233-249`）当前没有被使用？（`grep` 结果为 0，**未验证**是否有动态 class） | 如果确实没有使用，删除 |

---

## 7. 同类产品对照（逐条）

| 对标点 | 优秀做法 | 本项目现状 | 差距与动作 |
|---|---|---|---|
| **布局（Claude / ChatGPT / Cherry Studio）** | 侧栏 + 对话列 + 可选右侧面板；Cherry Studio 顶栏从左到右是侧栏开关、助手、模型选择器 | 完全一致（`chat-layout.tsx`） | 已达标 |
| **消息流（Claude）** | 助手消息无背景，用户消息是浅色气泡；操作行 hover 出现；尾部消息常驻 | 一致；版本切换 `‹ 2/3 ›` 已有 | 补充用户消息的操作行（CHAT-04） |
| **输入框（Cherry Studio / Claude）** | 左侧 + 和 🌐，右侧档位和发送；`/` 唤出工具；拖拽和粘贴 | 布局一致；缺拖拽和粘贴 | CHAT-01 |
| **消息排队（Open WebUI）** | 输入框上方显示排队区，每项可“立即发送 / 编辑 / 删除” | 有排队条，只有“移除” | 增加“立即发送”（中断当前回复并发送）和“编辑”（放回输入框） |
| **模型切换（Raycast / LobeChat）** | 按公司分组、可搜索；侧面板显示速度、智能、成本、上下文和能力；`Ctrl+Shift+M` | 已有分组、搜索、快捷键；缺图标、能力、上下文、友好名称 | CHAT-05 |
| **思考与流式（Claude）** | “Thinking…”计时，结束后显示“Thought for Ns”；Artifact 在右侧面板 | 有微光文字，无计时；有 Artifact 抽屉 | MOT-02 |
| **空状态（Claude / Cherry Studio）** | 问候语加居中输入框加 3–4 个建议 | 一致；建议卡缺图标，文案不一致 | CHAT-10 |
| **会话组织（Open WebUI）** | 文件夹、标签、置顶、拖拽进文件夹；`Ctrl+K` 搜索全部；空查询时显示“置顶与最近” | 置顶、文件夹、搜索都有；不能拖拽进文件夹；命令面板空查询不显示最近使用 | 增加拖拽（`dnd` 可用原生 HTML5 DnD，不需要新依赖）；KEY-04 |
| **设置页（Cherry Studio 外观）** | 主题、字体、消息样式（气泡/平铺）、衬线、思考自动折叠、消息大纲、字号滑块 | 有消息样式、衬线、字号 | 增加“思考内容默认折叠”和字号预览（SET-06） |
| **快捷启动（ChatGPT Windows）** | `Alt+Space` 呼出伴随小窗，支持截图附件 | 无 | 可作为后续差异化项（宿主能力，需要单独评估） |
| **交互与动效（Linear）** | 主题由“基础色 + 强调色 + 对比度”三个变量生成，elevation 由主题派生；侧栏、标签、标题降噪；菜单动效短而统一 | 颜色 token 是手写的两套；没有 elevation 派生；弹层无动效 | §8 的 token 表；MOT-01 |
| **用量仪表盘（OpenAI / Vercel）** | OpenAI：按 API key、模型、项目筛选；Metrics 多选；Group by；导出 CSV；明确说明“不可用不等于 0”。Vercel：每个图表都能点进分项明细 | 有范围、Token/请求数切换、模型费用表；没有筛选、分组、导出和环比 | DATA-01；用量图表点击某个模型时联动筛选；“导出 CSV”可以放到 `⋯` 菜单 |

---

## 8. 设计系统重建建议

### 8.1 颜色 token（保留品牌羊皮纸 / 曜石 / 赤陶）

| token | 亮色 | 暗色 | 说明 |
|---|---|---|---|
| `--bg-canvas` | `#F7F4EE` | `#131211` | 页面底色（亮色稍加深，以拉开与卡片的差距） |
| `--bg-sidebar` | `#F1EDE5` | `#171615` | 导航栏和会话侧栏（新增） |
| `--bg-surface` | `#FFFFFF` | `#1E1C1A` | 卡片 |
| `--bg-elevated` | `#FFFFFF` | `#272421` | 弹层 |
| `--bg-subtle` | `#EFEAE1` | `#2A2724` | 分段控件底、骨架 |
| `--bg-hover` | `#E9E3D8` | `#33302C` | hover / 用户气泡 |
| `--bg-sunken` | `#F3EFE7` | `#191816` | 行内代码 |
| `--ink` | `#181715` | `#F4F0EA` | 主文字 |
| `--ink-2` | `#4F4A44` | `#B9B2A8` | 次文字 |
| `--ink-3` | `#7A746C` | `#8A847B` | 辅助文字（≥4.5:1） |
| `--ink-disabled` | `#A8A198` | `#5E5952` | 禁用、placeholder 以外的弱化 |
| `--border` | `rgba(24,23,21,.10)` | `rgba(255,255,255,.10)` | 默认描边 |
| `--border-strong` | `rgba(24,23,21,.18)` | `rgba(255,255,255,.18)` | hover、输入框 |
| `--border-hairline` | `rgba(24,23,21,.06)` | `rgba(255,255,255,.06)` | 表格行分隔 |
| `--accent` | `#D26D4C` | `#E28060` | 品牌色（图形、指示条） |
| `--accent-fill` | `#B4532F` | `#E28060` | 主按钮底（亮色配白字，暗色配深字） |
| `--accent-text` | `#A64024` | `#F5A37D` | 链接、强调文字 |
| `--accent-soft` | `rgba(210,109,76,.12)` | `rgba(226,128,96,.16)` | 选中底 |
| `--ok` | `#2F7D5B` | `#5BBE8F` | 健康 |
| `--warn` | `#B7791F`（图形）/ `#8A5A12`（文字） | `#E8B04A` | 偏低 |
| `--danger` | `#B33A2A` | `#EA6D5C` | 超限、错误 |
| `--meter-normal` | `#6F685F` | `#CFC8BE` | 健康进度条（中性） |

### 8.2 字号

| token | 尺寸 / 行高 / 字重 | 用途 |
|---|---|---|
| `caption` | 12 / 1.4 / 500 | 徽章、计数、kbd |
| `meta` | 13 / 1.5 / 400 | 辅助说明、时间 |
| `control` | 13 / 1.45 / 500 | 按钮、菜单、标签 |
| `body` | 14 / 1.6 / 400 | 界面正文 |
| `reading` | 15 / 1.75 / 400 | 消息正文（可调 14–17） |
| `title-sm` | 16 / 1.4 / 600 | 卡片标题 |
| `title` | 22 / 1.3 / 600 | 页面标题 |
| `display` | 28 / 1.2 / 600 | 空状态问候（衬线）、KPI 数字 |

### 8.3 间距（4px 基准）

`space-1 4` · `space-2 8` · `space-3 12` · `space-4 16` · `space-6 24` · `space-8 32`。组件内边距：按钮 `0 12`，输入框 `0 10`，卡片 `16`，弹层 `6`（菜单）/ `16`（Popover），对话框 `20`。

### 8.4 圆角

`xs 6`（徽章、kbd、行内代码）· `sm 8`（按钮、输入框、菜单项）· `md 12`（卡片、代码块）· `lg 14`（弹层、Popover、Toast）· `xl 18`（Composer、Dialog）· `full`（分段控件、头像、发送键）。

### 8.5 阴影 / elevation

| token | 亮色 | 暗色 |
|---|---|---|
| `raised` | `0 1px 0 rgba(24,23,21,.04), 0 1px 3px rgba(24,23,21,.06)` | `inset 0 1px 0 rgba(255,255,255,.05), 0 0 0 1px rgba(255,255,255,.06)` |
| `overlay` | `0 8px 24px -8px rgba(24,23,21,.18), 0 2px 6px -2px rgba(24,23,21,.08)` | `inset 0 1px 0 rgba(255,255,255,.07), 0 0 0 1px rgba(255,255,255,.09), 0 16px 40px -12px rgba(0,0,0,.6)` |
| `modal` | `0 24px 64px -16px rgba(24,23,21,.28), 0 4px 12px -4px rgba(24,23,21,.1)` | 保持现值 |
| `focus` | `0 0 0 3px var(--accent-soft)` 加 `border-color: var(--accent)` | 同左 |

### 8.6 动效

见 §3.3。

### 8.7 组件原语补齐

`Input`、`Textarea`、`Skeleton`、`Kbd`（已有）、`Icon`（统一线宽和尺寸）、`StatDelta`（KPI 环比）、`ProviderIcon`（本地 SVG）。`check-design-tokens.mjs` 增加：`duration-\d+`、`ease-\[`、`text-(xs|sm|base|lg)\b`、`focus:ring`、`<select`，上限都设为 0。

---

## 9. 分阶段落地路线

### 阶段 A：修复和止血（约 1–2 天）

| 任务 | 涉及文件 | 验收标准 |
|---|---|---|
| RESP-01 页头操作栏溢出 | `layouts/page-templates.tsx`、`features/quota/quota-toolbar.tsx`、`features/usage/usage-page.tsx` | 390×844 截图中所有控件可见；没有横向滚动 |
| VIS-07 分段控件图标错行 | `components/ui/segmented-control.tsx`（label 外层改为 `inline-flex items-center gap-1`） | `10`、`11` 截图中图标和文字在同一行 |
| COPY-01 失败文案去除 HTTP 码 | `stores/chat-store.ts:246-276` | `findForbiddenUserTerms` 对所有失败文案返回空；补充单测 |
| CHAT-02 失败卡去重 | `features/chat/assistant-message.tsx`、`message-actions.tsx` | 失败的尾部消息只出现一个“重试” |
| VIS-03 超限条为空 | `components/ui/progress-meter.tsx:61-71` | 超限时显示满格红色斜纹条 |
| SET-01 滚动条跳动 | `layouts/page-templates.tsx` | 切换 7 个设置分区，导航的 x 坐标不变 |
| COPY-03/05/06 零散文案 | `lib/formatters.ts`、`quota-detail-sheet.tsx`、`chat-workspace.tsx` | `copy-guard.test.tsx` 通过；新增文案用例 |

### 阶段 B：设计系统与动效（约 3–5 天）

| 任务 | 涉及文件 | 验收标准 |
|---|---|---|
| 颜色、字号、阴影、圆角 token 重建（§8） | `styles/globals.css`、`components/ui/*` | 对比度表全部达到 AA；`design-tokens.test.ts` 和 `visual-design-system.test.tsx` 更新后通过；亮暗截图对比层次明显 |
| 动效 token 加弹层动画（MOT-01/04/10） | `globals.css`、`lib/motion-tokens.ts`、`dropdown-menu.tsx`、`popover.tsx`、`tooltip.tsx`、`hover-card.tsx`、`context-menu.tsx`、`toast.tsx`、`dialog.tsx`、`sheet.tsx` | 所有弹层都有进出场；reduced-motion 下没有位移动画；`lint:design` 增加时长检查并通过 |
| `Input`/`Textarea`/`Skeleton` 原语和替换（SET-02/03、MOT-09） | `components/ui/` 新文件和 16 个 feature 文件（**超过 10 个文件，属于批量替换，需要先确认**） | `grep "<select"` 为 0；`grep "focus:ring-2 focus:ring-focus-ring"` 为 0 |
| 语义色和进度条（VIS-03/04、QUOTA-01） | `progress-meter.tsx`、`quota-list-row.tsx`、`nav-rail.tsx` | 暗色截图中正常、偏低、超限三档一眼可分 |
| TooltipProvider 上提（KEY-01） | `app.tsx`、`tooltip.tsx` | 相邻图标按钮之间移动，第二个 tooltip 立即出现 |

### 阶段 C：体验增强（约 1–2 周，部分需要后端）

| 任务 | 涉及文件 | 验收标准 | 依赖 |
|---|---|---|---|
| 流式光标、思考计时、首 token 骨架（MOT-02/03） | `assistant-message.tsx`、`reasoning-block.tsx`、`offline-markdown.tsx`、`code-block.tsx` | 录屏中流式过程有光标，思考结束显示“已思考 N 秒” | 思考时长：如果后端不提供，标注为前端近似值 |
| 拖拽 / 粘贴图片（CHAT-01） | `composer.tsx`、`attachment-chip.tsx` | 拖入和粘贴都能生成附件 | **需要新的宿主接口，属于接口变更，需确认** |
| 模型选择器升级（CHAT-05） | `model-picker.tsx`、`composer.tsx`、新增 `components/provider-icon.tsx` | 显示图标、友好名称、上下文、能力；档位有说明 | 友好名称、能力字段如果 `/v1/models` 不提供，需要前端维护映射表 |
| 用量环比、自动读取排行、图表美化（DATA-01/02、CHART-*） | `usage-*.tsx`、`usage-trend-chart.tsx` | KPI 有 ±%；没有“读取排行”按钮；X 轴为整点刻度 | 环比需要上一周期的数据（后端或额外请求） |
| 列表增删和导航指示动画（MOT-05/06） | `chat-conversation-sidebar.tsx`、`nav-rail.tsx`、`settings-page.tsx` | 新建、删除、置顶有过渡；导航选中背景滑动 | — |
| 窄屏抽屉和底部选择器（RESP-02/03） | `chat-layout.tsx`、`model-picker.tsx`、`cmd/app/main.go` | 390 宽度下模型选择器是底部 Sheet；720–767 宽度不出现手机底栏 | 改 `MinWidth` 属于跨模块改动，需确认 |

---

## 10. 旧审计复核表（对照 `docs/design-audit/frontend-design-audit.md`，提交 `7ad0887`）

图例：✅ 已解决　◐ 部分解决　✗ 未解决　? 未验证

| 旧 ID | 状态 | 证据 / 说明 |
|---|:-:|---|
| IA-01 首页改为对话 | ✅ | `app.tsx:15` 顺序为 chat/quotas/usage/settings；`workspace-items.ts` |
| IA-02 设置中心 | ✅ | `settings-page.tsx:28-36` 共 7 个分区 |
| IA-03 账号合并到额度 | ✅ | 额度页“表格/卡片”加账号诊断（截图 `10`） |
| IA-04 推理配置移出聊天 | ✅ | `inference-section.tsx`；`InferenceSetupCard` 只在未绑定时出现 |
| IA-05 技能库入口 | ✅ | 设置·记忆与技能；“+”菜单“管理技能”（`composer.tsx:704`） |
| IA-06 监控放进设置 | ✅ | `monitor-section.tsx` |
| COPY-01 工程术语 | ◐ | 主界面已清理；失败提示（HTTP 码）、Credits null、档位降级文案、高级页仍有（§5） |
| COPY-02 术语表 | ◐ | 刷新/同步/读取/检测仍然并存；会话/对话混用 |
| COPY-03 格式统一 | ◐ | 已用“万”和千分位；日期写法不一致（FMT-01） |
| VIS-01 字号 | ◐ | 已有 token、无任意值（`lint:design` 通过）；但仍以 11–12px 为主 |
| VIS-02 圆角 | ✅ | 4 级 token，无任意值 |
| VIS-03 等宽滥用 | ✅ | `font-mono` 只剩 3 处 |
| VIS-04 卡中卡 | ◐ | 设置卡 → StatusList → 行，仍为三层 |
| VIS-05 玻璃滥用 | ✅ | `surface-floating` 只有 3 处 |
| VIS-06 徽章噪音 | ✅ | 回复头只保留模型名和必要徽章 |
| VIS-07 强调色多重角色 | ◐ | 主按钮、导航、头像、健康进度条仍用赤陶色（VIS-03/04） |
| VIS-08 阴影 token | ✅ | `--elevation-raised/overlay/modal` |
| VIS-09 图标尺寸线宽 | ◐ | 已收敛为 12/14/16/20，但 12px 仍有 58 处，线宽未统一 |
| VIS-10 品牌标识 | ✅ | `assets/brand-mark.svg` |
| VIS-11 对比度 | ◐ | 主文字达标；ink-faint 只有 2.87 |
| LAYOUT-01 全高对话框架 | ✅ | `AppFrame` / `DocumentPage`（`page-templates.tsx`） |
| LAYOUT-02 大卡片外框 | ✅ | 已移除 |
| LAYOUT-03 顶栏职责 | ✅ | 全局顶栏已移除，状态移到导航栏底部 |
| LAYOUT-04 移动端对话 | ◐ | 抽屉已实现；新问题：页头溢出、卡中卡（RESP-01/03） |
| INT-01 命令面板和快捷键 | ✅ | `command-palette.tsx`、`shortcuts.ts` |
| INT-02 Toast | ✅ | `toast.tsx`（但没有动效，见 MOT-01） |
| INT-03 弹层用 Radix | ✅ | 状态菜单为 DropdownMenu |
| INT-04 原生 select | ◐ | 从 8 处降到 3 处 |
| INT-05 右键和更多菜单 | ◐ | 会话列表已有；消息区没有（CHAT-07） |
| INT-06 空间记忆 | ✅ | 侧栏开关进入偏好；工作区 keep-alive（`app.tsx:50`） |
| MOTION-01 卸载工作区 | ✅ | `visitedWorkspaces` keep-alive |
| MOTION-02 流式滚动抖动 | ✅ | sentinel 加 ResizeObserver 跟随（`message-list.tsx:133-168`） |
| MOTION-03 动效 token | ◐ | token 已有，但只在 6 处使用；Tailwind 写死的时长 7 处 |
| MOTION-04 生成态微动效 | ◐ | 有 shimmer；没有计时、光标、骨架 |
| A11Y-01 小字 | ◐ | 同 VIS-01 |
| A11Y-02 aria-live | ✅ | `role="log"`、`ChatCompletionAnnouncer` |
| A11Y-03 焦点环 | ◐ | 13 处 `focus:` 而不是 `focus-visible:` |
| A11Y-04 tooltip | ✅ | `IconButton` 自带 Tooltip |
| PERF-01 虚拟列表 | ✅ | `@tanstack/react-virtual` |
| PERF-02 高亮跳变 | ◐ | 流式时延迟高亮，结束后仍会跳变（MOT-03） |
| PERF-03 blur 开销 | ✅ | 已收敛 |
| CHAT-01/02/04/06 框架、顶栏、窄屏、行宽 | ✅ | `chat-layout.tsx`、`max-w-3xl` |
| CHAT-05 回复头噪音 | ✅ | 截图 `01` |
| CHAT-07 引用顺序 | ✅ | 思考 → 正文 → 来源（`assistant-message.tsx:199-231`） |
| CHAT-08 思考块样式 | ✅ | 一行触发器加左竖线 |
| CHAT-09 版本切换 | ✅ | `‹ 2/3 ›`（截图 `50`） |
| CHAT-10 中断状态 | ◐ | 文案已改善；未闭合围栏用锁图标（ICON-03） |
| CHAT-11 用户消息 seq | ✅ | 已删除 |
| CHAT-12 代码块头 | ✅ | 图标按钮、换行、折叠 |
| CHAT-13 外链打开 | ✅（代码级） | `offline-markdown.tsx:151-158`，配合 `openExternalLink` |
| CHAT-14 消息样式 | ✅ | 外观设置提供“气泡/文档流” |
| CHAT-15 自适应输入框 | ✅ | 1–10 行，可展开编辑 |
| CHAT-16 附件 | ◐ | 有附件选择；不支持拖拽和粘贴（CHAT-01） |
| CHAT-17 技能键盘选择 | ✅ | `composer-skill-menu.tsx` |
| CHAT-18 档位靠近输入框 | ✅ | “思考：自动 ▾” |
| CHAT-19 联网开关 | ✅ | 输入框“联网”按钮 |
| CHAT-20 消息排队 | ✅ | `QueuedMessagesBar` |
| CHAT-21 上下文指示 | ✅ | `context-meter.tsx` |
| CHAT-22 会话列表分组 | ✅ | 今天/昨天/…分组 |
| CHAT-23 新建按钮职责 | ✅ | 系统设定移到空状态 |
| CHAT-24 置顶、文件夹、导出 | ✅ | 均已实现 |
| CHAT-25 搜索 | ✅ | 侧栏搜索按钮加 Ctrl+K |
| CHAT-26 空状态 | ✅ | 问候语加居中输入框加建议 |
| CHAT-27 推理引导 | ✅（代码级） | Onboarding 4 步加 `InferenceSetupCard` |
| CHAT-28 演练工具 | ✅ | 只在 DEV 下出现（`advanced-section.tsx:11-15`） |
| SHELL-01 56px 导航栏 | ✅ | `nav-rail.tsx` |
| SHELL-02 返回按钮 | ✅ | 已移除 |
| SHELL-03 主题三态 | ✅ | 外观设置 |
| SHELL-04 默认窗口 | ✅ | 1200×800（`main.go:124`）；但最小宽度 720 引出 RESP-02 |
| SHELL-05 移动底栏 | ✅ | 标准 4 项标签栏 |
| QUOTA-01 摘要卡 | ✅ | 改为页头副标题“5 个账号 · 2 个偏低” |
| QUOTA-02 刷新入口 | ✅ | 同步分体按钮（截图 `12`） |
| QUOTA-03 紧凑列表 | ✅ | 默认列表视图 |
| QUOTA-04 重置时间 | ✅ | “4 小时后重置 · 今天 22:21” |
| QUOTA-05 进度条 | ◐ | 已改为 6px 无描边；语义色和超限空条问题仍在（VIS-03） |
| QUOTA-06 平台图标 | ✗ | 仍是首字母头像（QUOTA-02） |
| QUOTA-07 详情抽屉 | ◐ | 已精简；仍有“Credits 字段（缺失 null）” |
| QUOTA-08 排序和停用 | ✅ | 停用账号置底、淡化（截图 `10`） |
| QUOTA-09 额度胶囊 | ✅ | `quota-capsule.tsx` |
| USAGE-01 手动查询 | ◐ | 主数据自动读取；“读取排行”和“速度采样”仍需手动 |
| USAGE-02 页面结构 | ✅ | KPI → 趋势 → 排行和费用 |
| USAGE-03 分区状态卡 | ✅ | 改为模块内状态 |
| USAGE-04 访问方式 | ✅ | 改为提示条加设置入口 |
| USAGE-05 数字缩写 | ✅ | “1,547 万” |
| USAGE-06 趋势图 | ◐ | 已改为单轴面积图；没有按模型着色，视觉朴素（CHART-*） |
| USAGE-07 反引号 | ✅ | 未见 |
| USAGE-08 范围控件 | ◐ | 分段控件加“更多” |
| ACC-01 账号页并入 | ✅ | — |
| ACC-02 颜色依赖文案 | ? | 未专门核对 |
| ACC-03 plugin 原值 | ? | 未专门核对 |
| CONN-01 连接页拆分 | ✅ | 设置·连接 |
| CONN-02 密钥行 | ◐ | 已改为单行“管理密钥 · 尚未输入密钥 [输入密钥]”，但仍是两层填充井 |
| CONN-03 首次引导 | ✅（代码级） | `onboarding-flow.tsx` |
| CONN-04 监控开发者面板 | ✅ | 移到高级与诊断 |
| CONN-05 桌面测试工具 | ✅ | 移到高级 |
| CONN-06 危险区 | ✅ | 截图 `17`、`21` |

---

## 附录 A：关键证据速查

- 页头溢出：`frontend/src/layouts/page-templates.tsx:59-61`
- 分段控件：`frontend/src/components/ui/segmented-control.tsx:69-71`、`frontend/src/features/quota/quota-toolbar.tsx:56-75`
- 失败文案：`frontend/src/stores/chat-store.ts:246-276`；守卫：`frontend/src/lib/copy.ts:39-42`
- 拖拽：`frontend/src/features/chat/composer.tsx:454-463`
- 进度条颜色：`frontend/src/components/ui/progress-meter.tsx:61-71`
- 动效 token：`frontend/src/lib/motion-tokens.ts:1-24`
- 弹层：`frontend/src/components/ui/{dropdown-menu,popover,tooltip,toast,dialog,sheet}.tsx`
- 颜色 token：`frontend/src/styles/globals.css:5-113`
- 字号 token：`frontend/src/styles/globals.css:185-206`
- 模型选择器：`frontend/src/features/chat/model-picker.tsx:148-181`
- 窗口尺寸：`cmd/app/main.go:124`；断点：`frontend/src/hooks/use-media-query.ts:38`

## 附录 B：参考资料

- Linear — How we redesigned the Linear UI (part Ⅱ)：https://linear.app/now/how-we-redesigned-the-linear-ui
- Linear changelog — New Linear UI（对比度提升、主题生成器）：https://linear.app/changelog/2024-03-20-new-linear-ui
- Linear 三变量主题系统解析：https://www.thedjpetersen.com/llm-thoughts/linear-theme/
- Open WebUI 功能总览：https://docs.openwebui.com/features/
- Open WebUI 消息队列：https://docs.openwebui.com/features/chat-conversations/chat-features/message-queue
- Open WebUI 文件夹与项目：https://docs.openwebui.com/features/chat-conversations/chat-features/conversation-organization/
- Open WebUI 历史与搜索（Ctrl+K、置顶与最近）：https://docs.openwebui.com/features/chat-conversations/chat-features/history-search/
- Raycast AI Chat 手册：https://manual.raycast.com/ai/ai-chat
- Raycast Agents（原 Presets）：https://manual.raycast.com/ai/agents
- Raycast 模型选择器描述（分组、侧栏能力评分、Shift+Cmd+M）：https://www.starryhope.com/mac/raycast-ai-mac/
- Cherry Studio 对话界面：https://cherryai.com/docs/en/cherrystudio/preview/chat/
- Cherry Studio 外观设置（气泡/平铺、衬线、思考自动折叠、字号）：https://cherryai.com/docs/en/pre-basic/settings/display/
- LobeHub lobe-icons（AI 品牌图标，MIT）：https://github.com/lobehub/lobe-icons/
- LobeChat ModelSelect（能力标签、上下文显示）：https://cdn.jsdelivr.net/npm/@lobehub/chat@1.143.3/src/components/ModelSelect/index.tsx
- Claude 界面指南（Artifact 面板、档位与扩展思考）：https://howlly.info/claude-ai-chat-interface/
- ChatGPT Windows 应用（Alt+Space 伴随窗口）：https://help.openai.com/en/articles/9982051-using-the-chatgpt-windows-app
- ChatGPT Windows 发布说明（Ctrl+K 搜索、侧栏重设计）：https://help.openai.com/en/articles/10003026-windows-app-release-notes
- OpenAI 用量与费用仪表盘：https://help.openai.com/en/articles/10478918-reviewing-api-usage-and-costs
- Vercel 用量仪表盘：https://vercel.com/blog/sophisticated-usage-dashboard
- Vercel Academy — 阅读 Usage 页：https://vercel.com/academy/optimize-your-vercel-account/read-the-usage-page
