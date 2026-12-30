# ADR-003 / ADR-008 · M0 前端底座与关键能力合成实测（2026-11-28）

**结论：前端合成层（F 层）与静态离线打包审计通过；真机宿主层（D 层：Windows WebView2 窗口交互、Android WebView 触控/IME、M0-3 独立预览隔离）仍待按各自工作包补验。**

本记录对应 `ADR-003`、`ADR-008`、`ARCHITECTURE.md §1/§4` 及 `CONTRACTS.md §1–§5`（重点覆盖 `INV-009`、`INV-010`、`INV-015`、`INV-016`、`INV-024`、`INV-031`、`INV-032`、`INV-033`、`INV-034`、`INV-035` 的前端投影与守卫侧）。界面中展示的额度、CAP 明细与对话内容均显式标注为 **M0 合成原型**，未发起任何真实 CPA / CAP / 推理 / QuotaMonitor 网络请求，不将前端合成单测记作宿主真机或实服通过（`INV-035`）。

---

## 1. 环境与复现命令

- 操作系统：本机 Windows x64（工作目录 `<repo-root>/frontend`）
- 前端工具链：`Node.js v22.18.0`、`pnpm 12.5.1`、`TypeScript 5.9.3`、`Vite 7.3.8`、`Vitest 5.1.0`
- 写集隔离核对：**未修改** `frontend/src/bindings/system.ts`（只读导入生成绑定 `SystemService`、`OperationsService`、`Frame`、`Snapshot`，当前 SHA-256 `5053fe81e51c133dfe9af92f03d3182fee9be7fb84754c527903b4154e95ae0b`）

在本机 `<repo-root>/frontend` 执行以下命令，退出码全部为 **0**：

```powershell
pnpm install
pnpm install --frozen-lockfile
pnpm typecheck
pnpm test
pnpm build
```

| 命令 | 退出码 | 观察结果 |
| :--- | ---: | :--- |
| `pnpm install` / `--frozen-lockfile` | `0` | 通过 `pnpm` 供应链策略校验，无 peer 冲突、无未授权安装脚本告警 |
| `pnpm typecheck` (`tsc --noEmit`) | `0` | `strict: true` 下源码、测试与 `vite.config.ts` 全部零错误通过 |
| `pnpm test` (`vitest run`) | `0` | **5 个测试文件 / 11 项用例全部通过**（总耗时约 `3.9s`） |
| `pnpm build` (`pnpm typecheck && vite build`) | `0` | 转换 `3144` 个模块，零循环分包告警、零超大包告警，生成离线 `dist/` |

---

## 2. 锁定依赖清单（精确版本）

### 生产依赖（`dependencies`）

| 包名 | 锁定版本 | 用途说明 |
| :--- | :--- | :--- |
| `react` / `react-dom` | `19.3.1` | UI 渲染底座 |
| `mygo-runtime` | `0.10.0` | MyGo WebView IPC 绑定与 `Channel<T>` 运行时 |
| `zustand` | `5.1.0` | 归一化状态切片与 `OperationCursor`（epoch/seq）守卫 |
| `clsx` / `tailwind-merge` / `class-variance-authority` | `2.1.1` / `3.7.0` / `0.7.1` | 可控原子类合并与组件变体定义 |
| `@radix-ui/react-slot` / `tabs` / `dialog` / `tooltip` / `switch` / `select` | `1.5.0` / `1.2.1` / `1.3.1` / `1.4.1` / `1.4.1` / `2.4.1` | 键盘可访问性原语（`src/components/ui/` 自持源码） |
| `lucide-react` | `1.73.0` | 本地 SVG 图标组件（无外部图标字体请求） |
| `react-markdown` / `remark-gfm` / `remark-math` / `rehype-katex` / `katex` | `10.1.0` / `4.0.1` / `6.0.0` / `7.0.1` / `0.19.1` | 离线 Markdown AST、GFM 表格与本地数学公式排版（`trust: false`，不启用 `rehype-raw`） |
| `shiki` | `4.6.0` | 纯 JS 正则引擎（`shiki/engine/javascript`，零 WASM）+ 按需语言分包 + 浅/深双主题 Token 渲染（零 `dangerouslySetInnerHTML`） |
| `@tanstack/react-virtual` | `3.14.26` | CAP 5,000 行请求采样明细虚拟滚动 |
| `echarts` | `6.1.0` | 按需导入核心模块 + `SVGRenderer` 多系列响应式趋势图 |

### 开发与测试依赖（`devDependencies`）

| 包名 | 锁定版本 | 用途说明 |
| :--- | :--- | :--- |
| `tailwindcss` / `@tailwindcss/vite` | `4.3.5` | Tailwind CSS v4 编译器与设计系统 CSS 变量集成 |
| `@vitejs/plugin-react` / `vite` / `typescript` | `5.2.0` / `7.3.8` / `5.9.3` | React Fast Refresh、生产离线打包与严格类型检查 |
| `vitest` / `jsdom` | `5.1.0` / `31.0.1` | 前端合成单测运行器与 DOM 环境 |
| `@testing-library/react` / `jest-dom` / `user-event` | `16.3.3` / `7.0.1` / `14.6.10` | 组件交互、无障碍角色与 DOM 断言 |
| `@types/node` / `@types/react` / `@types/react-dom` | `22.20.5` / `19.3.3` / `19.3.0` | TypeScript 类型定义 |

---

## 3. 构建产物分析与零外链 / CSP 安全审计

### 3.1 `frontend/dist` 包体分布

- 总计：**78 个文件，3,677,758 字节（约 3.51 MiB）**
  - `dist/index.html`：`1,154 B`（gzip `0.53 kB`）
  - `dist/assets/index-pwTOvkKQ.css`：`55,676 B`（gzip `10.54 kB`，含 Tailwind v4 工具类与 KaTeX 样式）
  - `dist/assets/KaTeX_*` 本地字体：**60 个文件（20 组 `.woff2` + `.woff` + `.ttf`），共 `1,076,572 B`**（设置 `assetsInlineLimit: 0` 确保所有字体均作为独立静态资产输出至 `/assets/`）
  - 核心与按需 JS 分包（共 16 个 `.js` 文件，`2,544,356 B`）：
    - `index-BUQB73LH.js`：`473.89 kB`（gzip `153.64 kB`，应用壳、5 工作区、Radix 原语与虚拟表）
    - `vendor-charts-DdqpBPXl.js`：`544.05 kB`（gzip `186.57 kB`，按需裁剪后的 ECharts + ZRender SVG）
    - `vendor-katex-uLN8M5ZI.js`：`261.06 kB`（gzip `77.49 kB`）
    - `vendor-markdown-DVygNUwT.js`：`205.79 kB`（gzip `64.58 kB`）
    - `vendor-shiki-core-x7lJMcqF.js`：`162.98 kB`（gzip `48.06 kB`，仅核心与纯 JS 引擎 + 双主题）
    - 按需动态加载语法包（仅在对应代码块出现时加载）：`json` (`2.82 kB`)、`yaml` (`10.51 kB`)、`sql` (`23.67 kB`)、`bash` (`41.48 kB`)、`go` (`46.82 kB`)、`markdown` (`59.34 kB`)、`python` (`69.95 kB`)、`html` (`110.55 kB`)、`javascript` (`174.83 kB`)、`tsx` (`175.54 kB`)、`typescript` (`181.08 kB`)

### 3.2 生产 CSP 与零外部资源检查

1. **生产 HTML CSP（`dist/index.html`）**：
   ```text
   default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; connect-src 'none'; base-uri 'none'; form-action 'none'
   ```
   - `connect-src 'none'`：严格阻断主窗口一切外部 HTTP/WebSocket/SSE 连接（`INV-034`）。
   - `script-src 'self'`：无需 `'unsafe-inline'`、无需 `'unsafe-eval'`、无需 `'wasm-unsafe-eval'`（Shiki 采用纯 JS 引擎，不加载 `.wasm`）。
   - `font-src 'self'`：允许且仅允许加载打包在 `/assets/KaTeX_*` 下的本地数学字体。
   - `style-src 'self' 'unsafe-inline'`：满足 KaTeX 公式排版定位样式、`@tanstack/react-virtual` 行位移 `transform: translateY(...)` 与 Shiki Token 双主题颜色变量。
2. **外链与隐私扫描**：
   - `dist/assets/*.css` 共检出 `60` 处 `url(...)`，**60/60 全部指向 `/assets/KaTeX_*` 本地路径**，外部 `http://` / `https://` 引用数为 **0**。
   - 全量扫描 `dist/` 全部 78 个文件，常见 CDN 域名（`googleapis`、`gstatic`、`jsdelivr`、`unpkg`、`cdnjs`、`cloudflare` 等）命中数为 **0**。
   - 全量扫描 `frontend/src/` 运行时代码：`dangerouslySetInnerHTML`、`fetch(`、`WebSocket`、`EventSource`、`localStorage`、`sessionStorage` 调用数为 **0**。

---

## 4. 自动化单测覆盖矩阵（`pnpm test`）

| 测试文件 | 验证重点與对应合同 / INV | 结果 |
| :--- | :--- | :--- |
| `src/test/operation-guard-and-store.test.ts` | `UInt64` 十进制串（含 `9007199254740993` > $2^{53}-1$ 与 `18446744073709551615`）精确 `BigInt` 比较；过滤重复 `seq`、乱序旧 `seq`、跨 `epoch` 帧、终态后迟到帧；缺帧触发 `resyncRequired` 并由 `Snapshot` 对齐恢复（`INV-033`） | 通过（3 项） |
| `src/test/chat-ime-and-slice.test.tsx` | 中文 IME `compositionStart/End`、`isComposing: true`、`keyCode: 229` 及 `Shift+Enter` 均不误触发发送；流式增量推送期间仅活跃消息重绘（历史消息 `data-render-count` 恒为 `1`）；上滑停止抢底并弹出「回到底部」（`ADR-003`） | 通过（2 项） |
| `src/test/navigation-shell.test.tsx` | 非 MyGo 环境 `SystemService.health()` 优雅降级为“离线预览态”；顶级 5 工作区切换、独立子路由返回栈保留、「监控与活动」作为连接管理二级页而非第六工作区；浅色/深色主题切换（`ADR-008`、`INV-031`） | 通过（1 项） |
| `src/test/offline-markdown.test.tsx` | GFM 表格、行内与块级 KaTeX 节点、Shiki 离线语法 Token 高亮、未闭合流式代码围栏安全标记、拦截外链图片与拒绝执行内联 `<script>`（`ADR-003`、`INV-024`） | 通过（2 项） |
| `src/test/virtual-table-and-formatters.test.tsx` | 5,000 行数据集仅挂载约 19 行可视 DOM；`18446744073709551615` 逐字符精确渲染不舍入；严格区分精确零值（`0` / `$0.00`）、未知（`未知` / `nil seq`）与 Codex `125%` 超额余量钳制（`INV-009`、`INV-010`、`INV-015`、`INV-016`） | 通过（2 项） |

---

## 5. 留给后续业务包的前端接点与待真机补验项

### 5.1 已就绪的真实绑定接点

- **`src/lib/bridge-client.ts`**：已只读对接 `src/bindings/system.ts` 中的 `SystemService.health()` 与 `OperationsService`（`watch` / `cancel` / `getSnapshot`，基于 `mygo-runtime` 的 `new Channel<Frame>()`），并提供 `mapWireSnapshotToCursorSnapshot` 将十进制串水位直接送入 `src/stores/operation-guard.ts`。
- **后续 WP-06 / WP-08 / WP-10 / WP-13 / WP-17**：当后端 `mygo generate` 新增 `ConnectionService`、`QuotaService`、`CAPService`、`ChatService`、`MonitorService` 绑定文件后，只需在 `src/lib/bridge-client.ts` 增补只读转发方法，并把各工作区中的 M0 合成常量替换为对应 Zustand slice 的 `OperationsPort` 订阅即可，无需推翻布局、组件底座或游标守卫。

### 5.2 未运行 / 待真机宿主（D 层）补验项

1. **Windows WebView2 真实窗口交互与热重载（WP-00 / WP-01）**：本次在本机完成了 Node/Vitest/Vite 构建与静态审计，尚未在 `CPA Quota.exe` 内嵌 WebView2 窗口中做人工多 DPI 缩放、真实微软拼音/搜狗输入法按键序列及 `OperationsService.watch` 60 秒高频流联调实测。
2. **Android 系统 WebView 真机验证（WP-23）**：窄屏 `< 768px` 底栏与安全区适配已在响应式样式与测试中就绪，但移动端软键盘顶起视口、系统返回键拦截、前后台重建与 Gboard 中文输入法仍须在 Android 真机 APK 中独立实测。
3. **不可信 HTML 独立预览窗隔离（WP-02 / M0-3）**：当前主窗对 `html` 代码围栏严格采取“仅展示源码 + 复制、禁止主窗 DOM 执行”的安全策略；只有当宿主层独立无桥 WebView 通过 M0-3 全矩阵验证后，才可由按钮调用 `OpenStaticPreview(snippetID)`。
