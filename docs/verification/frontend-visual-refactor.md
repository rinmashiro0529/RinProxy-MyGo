# 前端全量视觉重构验收报告（对齐 iOS 参考端品牌设计与 Liquid Glass 动效系统）

2026-11-28，按内部视觉重构计划书（步骤 2–6）完成 `cpa-quota-mygo` 前端全量视觉重构、Liquid Glass 控制层与物理弹簧动效接入、右侧 Master–Detail 账号详情抽屉、连接配置模态框及第 7 套视觉系统回归测试，并通过本机全量类型检查、7 套单元/集成测试、离线生产打包与静态安全扫描门禁。

本报告严格遵循 `INV-035`：前端合成测试（F 层）与静态离线构建门禁通过**不代表** Windows 真实 WebView2 宿主窗口端到端交互（D 层）或真实外部 CPA 实例兼容（R 层）已验收。

---

## 1. 写集隔离与并发边界核验

- **冻结生成绑定未触碰**：`frontend/src/bindings/system.ts` 保持只读未修改（当前 WP-09 生成态 SHA-256：`361c0d71cba48f32872aaebfb1dea58c4f3adede5e3eacd8ccb18048401464e7`）。
- **依赖与构建安全策略未触碰**：未再修改 `frontend/package.json`（已锁版 `"motion": "14.14.0"`）、`frontend/pnpm-lock.yaml`、`frontend/vite.config.ts`（离线严格 CSP 原样保留）与 `frontend/src/test/setup.ts`。
- **后端与测试资产零触碰**：未修改任何 Go 源码/测试（`cmd/`、`internal/`、`tests/`）、`testdata/`、`scripts/` 或其他文档。

### 新增与修改文件清单

| 路径 | 类型 | 关键改动说明 |
| :--- | :--- | :--- |
| `frontend/index.html` | 修改 | 补充 `<meta name="color-scheme" content="light dark" />`，保持零外链、零内联脚本。 |
| `frontend/src/styles/globals.css` | 修改 | 完整落地 iOS 参考端浅色羊皮纸（`#FAF8F4` / `#FFFDF9`）与深色曜石（`#131211` / `#252320`）色板、赤陶品牌色（`#D26D4C` / `#E28060`）、高对比交互色（`#A64024` / `#F5A37D`）、`--font-serif`、`.liquid-glass` 与 `@media (prefers-reduced-transparency: reduce)` 自动回退。 |
| `frontend/src/lib/motion-tokens.ts` | 新增 | 定义共享胶囊弹簧 `SPRING_PILL`、抽屉/弹窗弹簧 `SPRING_PANEL` 与工作区非阻塞入场缓动 `EASE_OUT_QUINT`。 |
| `frontend/src/lib/server-preview.ts` | 新增 | 提供纯前端只读 URL 规范化预览 `previewNormalizedServerUrl`（识别 `/v0/management` 与 `/management.html` 后缀、拦截非 HTTPS / 内嵌凭据 / 查询参数）。 |
| `frontend/src/lib/formatters.ts` | 修改 | 保持既有全部导出签名 100% 兼容，新增内置窗口标题汉化 `localizeWindowTitle`、相对时效徽章 `formatFreshnessBadge` 与结构化错误提示 `presentErrorNotice`。 |
| `frontend/src/stores/navigation-store.ts` | 修改 | 新增 `themeMode: "system" \| "light" \| "dark"`（动态监听 `prefers-color-scheme: dark` 并保留 `theme` / `toggleTheme` 兼容）、`quotaDisplayMode: "remaining" \| "used"`、`connectionSheetOpen`，并在 `resetNavigationForTest()` 完整重置。 |
| `frontend/src/components/ui/{button,card,badge,dialog,progress-meter,select,switch,tabs,tooltip}.tsx` | 修改 | 升级为 20px 圆角暖色内容卡、赤陶深墨主按钮、Liquid Glass 次按钮、`active:scale-[0.98]` 微按压、`ProgressMeter` 双比例主读数切换（副行保留 `已用 X% · 余 Y%`，未知比例零进度填充条）。 |
| `frontend/src/components/ui/{sheet,disclosure,segmented-control}.tsx` | 新增 | 基于 `@radix-ui/react-dialog` 封装右侧滑出 `Sheet`、平滑折叠面板 `Disclosure`、以及带 `motion` `layoutId` 共享弹簧胶囊的 `SegmentedControl`。 |
| `frontend/src/app.tsx` | 修改 | 全局包裹 `<MotionConfig reducedMotion="user">`，工作区同步帧挂载入场过渡（不使用阻塞式 `AnimatePresence mode="wait"`），挂载受控 `<ConnectionSheet />`。 |
| `frontend/src/layouts/app-shell.tsx` | 修改 | 重构为紧凑 `w-52`/`w-15` Liquid Glass 侧栏（兼容 `800×540` 默认窗口）、`motion` 共享激活胶囊、顶栏连接呼吸灯胶囊与展开详情弹层、移动端悬浮 Liquid Glass 五栏底栏，移除主界面 `INV-*`/`ADR-*` 说教文案。 |
| `frontend/src/features/connection/{connection-form,connection-sheet,connection-workspace}.tsx` | 新增/修改 | 抽离共享连接表单（严格保持零密码框、非 `<form>` 包裹确保连接页默认态 DOM `<input>` 数量严格为 `1`）；模态框在 `open === false` 时返回 `null` 不挂载 DOM；连接页升级为当前连接、配置服务、监控入口、三态外观与比例偏好、隐私折叠说明、二次确认忘记连接分组卡片与监控二级页。 |
| `frontend/src/features/quota/quota-workspace.tsx` | 修改 | 未连接态暖调居中引导（含唤起 `ConnectionSheet` 与跳转连接页按钮）；已连接态顶部额度摘要、搜索框、5 类账号筛选 `SegmentedControl`、剩余/已用比例切换、衬线账号卡，以及非模态右侧 Master–Detail 详情 `Sheet`（支持直接点击左侧其他账号无缝切换详情）。 |
| `frontend/src/features/accounts/accounts-workspace.tsx` | 修改 | 升级为服务健康摘要横幅（含折叠同步批次详情）与精致账号诊断表；严格守住 `INV-032` 五个脱敏单元格 `textContent === aria-label === title` 原样等于 Go Core 字符串（平台大写仅用 CSS `uppercase`）。 |
| `frontend/src/features/usage/usage-workspace.tsx` | 修改 | 解耦导出纯 Props 视图层 `UsageWorkspaceView`（默认喂入合成压测数据，预留 WP-10 `CAPService` 接线口），含栏目分段切换、时间范围选择、折叠访问口径说明与独立资源窗口卡片。 |
| `frontend/src/components/charts/usage-trend-chart.tsx` | 修改 | ECharts SVG 趋势图浅/深色轴线、网格、Tooltip 与四序列重配为羊皮纸/曜石暖色盘（赤陶、鼠尾草绿、暖琥珀、暖灰柱）。 |
| `frontend/src/components/virtual/virtual-requests-table.tsx` | 修改 | 升级为 `SegmentedControl` 筛选胶囊、Liquid Glass 吸顶表头、暖色斑马悬停行与失败行砖红柔光底色，完整保留 5,000 行虚拟滚动与 `UInt64` 精确十进制串属性。 |
| `frontend/src/features/chat/chat-workspace.tsx` | 修改 | 对齐 `ChatMessageView` / `ChatComposerView`：右侧暖赤陶用户气泡、无外框编辑排版助手回复（`Sparkles` 模型头 + 平滑折叠思考过程 + 底部用量栏）、顶栏折叠流式演练抽屉、悬浮 Liquid Glass 输入舱 + `/` 技能建议胶囊；保持单消息切片订阅（历史消息 `data-render-count === "1"`）与 CJK IME 守卫。 |
| `frontend/src/components/markdown/{offline-markdown,code-block,shiki-highlighter}.ts*` | 修改 | 升级衬线标题、暖调引用块、圆角 GFM 表格与代码块样式，保留未闭合围栏提示、外链图片拦截与本地纯 JS Shiki 语法高亮。 |
| `frontend/src/test/navigation-shell.test.tsx` | 修改 | 对齐移除说教标题后的自然语言文案与右侧详情抽屉挂载断言，保留全部五工作区、监控二级路由、返回栈跨页保持与主题切换校验。 |
| `frontend/src/test/visual-design-system.test.tsx` | 新增 | 新增第 7 套测试文件（4 项综合回归测试），覆盖三态主题与 `matchMedia` 动态联动、双比例模式（含 125% 超额与 `null` 未知零进度填充条）、搜索与 5 类筛选及重置、`ConnectionSheet` 模态框、Master–Detail 右侧详情抽屉无缝切换与 `/` 技能建议胶囊。 |
| `docs/verification/frontend-visual-refactor.md` | 新增 | 本实测验证报告。 |

---

## 2. 本机门禁与静态安全扫描实测结果

工作目录：`<repo-root>`

| 验证项 | 执行命令 | 退出码 | 实测结果 |
| :--- | :--- | ---: | :--- |
| 类型检查与零死代码校验 | `pnpm --dir frontend exec tsc --noEmit --noUnusedLocals --noUnusedParameters` | `0` | 严格模式零类型错误、零未使用 import / 局部变量 / 参数 |
| 标准类型门禁 | `pnpm --dir frontend typecheck` | `0` | `tsc --noEmit` 通过 |
| 全量前端测试套件 | `pnpm --dir frontend test` | `0` | **7 个测试文件 / 20 项测试用例 100% PASS** |
| 生产离线打包 | `pnpm --dir frontend build` | `0` | 转换 `3581` 个模块，产出 `frontend/dist/index.html`（`1.21 kB`，SHA-256 `1aae23bf7d4e1f8cecd4862b1a899088d15f81537d1ce247e939ec8230e5b841`） |
| 静态安全红线扫描 | `Select-String` 扫描 `frontend/src/**/*.{ts,tsx}`（排除 `*.test.*`）的密码框、危险 HTML 注入、外链请求与 Web Storage | `0` | **命中数为 `0`**（`REDLINE_COUNT=0`） |
| 生产产物外链与 CSP 核验 | 检查 `frontend/dist/index.html` 的 CSP Meta 与 `http://` / `https://` | `0` | 保留完整离线严格 CSP（`default-src 'none'; ... connect-src 'none'`），外部 URL 命中数为 **`0`**（`DIST_EXTERNAL_URLS=0`） |

---

## 3. 注意事项与后续衔接说明

1. **WP-10 `CAPService` 无缝接线口**：`frontend/src/features/usage/usage-workspace.tsx` 已导出纯 Props 视图组件 `UsageWorkspaceView`（支持受控 `selectedRange`、`accessMode`、`isBusy`、`onRefresh`、`onCancel`、`regions`、`trendData`、`requestRows`、`completenessBadge`），WP-10 接入 `CAPService` Store 时可直接传入实时快照属性替换默认合成数据。
2. **桌面宿主实窗视觉巡检（D 层）**：待后端并发工作包收尾并执行 `mygo build` 后，建议在 Windows WebView2 默认 `800×540` 紧凑窗口与宽屏窗口下对 Liquid Glass 毛玻璃、三态主题及右侧详情抽屉做一次实机视觉巡检。
