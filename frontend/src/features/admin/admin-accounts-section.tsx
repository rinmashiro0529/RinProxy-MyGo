import {
  Clock,
  Cpu,
  Eye,
  EyeOff,
  FilterX,
  Inbox,
  RefreshCw,
  RotateCcw,
  Search,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import type { AuthFileEntry, AuthFileFieldsPatch } from "@/bindings/system";
import {
  formatProviderDisplayName,
  ProviderIcon,
} from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  registerInspectorEntityRenderer,
  useInspectorStore,
} from "@/features/inspector/inspector-store";
import { cn } from "@/lib/utils";
import {
  matchesAdminAccountTarget,
  useAdminStore,
} from "@/stores/admin-store";
import { useNavigationStore } from "@/stores/navigation-store";
import {
  AdminKvRow,
  AdminReadOnlyLockButton,
  type DiffPreviewItem,
  extractCooldownItems,
  formatAdminCountdown,
  formatAdminTimestamp,
  formatByteSize,
  hasOmniInspectorDock,
  MaskedJsonViewer,
  MonoText,
  maskEmailForDisplay,
  RecentRequestsMiniBars,
  SectionErrorBanner,
  StickyDiffBar,
} from "./admin-shared";

type AccountStatusFilter =
  | "all"
  | "active"
  | "cooling"
  | "disabled"
  | "unavailable";

function classifyAdminAuthFile(
  entry: AuthFileEntry,
): Exclude<AccountStatusFilter, "all"> {
  if (entry.disabled) {
    return "disabled";
  }
  if (entry.unavailable) {
    return "unavailable";
  }
  const cooldowns = extractCooldownItems(entry.cooldowns);
  if (
    cooldowns.length > 0 ||
    Boolean(entry.nextRetryAfter) ||
    entry.status.toLowerCase() === "cooling"
  ) {
    return "cooling";
  }
  return "active";
}

function statusBadgeForAuthFile(entry: AuthFileEntry): {
  label: string;
  tone: "ok" | "warn" | "danger" | "neutral";
} {
  const kind = classifyAdminAuthFile(entry);
  if (kind === "disabled") {
    return { label: "已禁用", tone: "neutral" };
  }
  if (kind === "unavailable") {
    return { label: entry.status || "不可用", tone: "danger" };
  }
  if (kind === "cooling") {
    return { label: "冷却中", tone: "warn" };
  }
  const lower = entry.status.toLowerCase();
  if (lower === "error" || lower === "failed") {
    return { label: entry.status, tone: "danger" };
  }
  return { label: entry.status || "活跃", tone: "ok" };
}

function parseOptionalInt(raw: string): {
  valid: boolean;
  empty: boolean;
  value: number | null;
} {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { valid: true, empty: true, value: null };
  }
  if (!/^-?\d+$/.test(trimmed)) {
    return { valid: false, empty: false, value: null };
  }
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed)) {
    return { valid: false, empty: false, value: null };
  }
  return { valid: true, empty: false, value: parsed };
}

function AccountFieldsEditor({
  entry,
  readOnlyLock,
  mutating,
  onSubmitPatch,
}: {
  entry: AuthFileEntry;
  readOnlyLock: boolean;
  mutating: boolean;
  onSubmitPatch: (name: string, patch: AuthFileFieldsPatch) => Promise<unknown>;
}) {
  const [priorityText, setPriorityText] = useState(
    entry.priority !== null ? String(entry.priority) : "",
  );
  const [noteText, setNoteText] = useState(entry.note ?? "");
  const [weightText, setWeightText] = useState(
    entry.weight !== null ? String(entry.weight) : "",
  );
  const [clearWeight, setClearWeight] = useState(false);
  const [websocketsVal, setWebsocketsVal] = useState<boolean | null>(
    entry.websockets,
  );
  const [retryText, setRetryText] = useState(
    entry.requestRetry !== null ? String(entry.requestRetry) : "",
  );
  const [clearRetry, setClearRetry] = useState(false);

  const controlsDisabled = readOnlyLock || mutating || !entry.name;

  const resetDraft = () => {
    setPriorityText(entry.priority !== null ? String(entry.priority) : "");
    setNoteText(entry.note ?? "");
    setWeightText(entry.weight !== null ? String(entry.weight) : "");
    setClearWeight(false);
    setWebsocketsVal(entry.websockets);
    setRetryText(entry.requestRetry !== null ? String(entry.requestRetry) : "");
    setClearRetry(false);
  };

  const { patch, diffs, invalidError } = useMemo(() => {
    const nextPatch: AuthFileFieldsPatch = {};
    const nextDiffs: DiffPreviewItem[] = [];
    let error: string | null = null;

    const pri = parseOptionalInt(priorityText);
    if (!pri.valid) {
      error = "priority 须为整数";
    } else if (!pri.empty && pri.value !== entry.priority) {
      nextPatch.priority = pri.value!;
      nextDiffs.push({
        field: "priority",
        before: entry.priority !== null ? String(entry.priority) : "默认",
        after: String(pri.value),
      });
    }

    if (noteText !== (entry.note ?? "")) {
      nextPatch.note = noteText;
      nextDiffs.push({
        field: "note",
        before: entry.note ? entry.note : "空",
        after: noteText ? noteText : "空",
      });
    }

    const wgt = parseOptionalInt(weightText);
    if (!wgt.valid) {
      error = error ?? "weight 须为整数";
    } else if ((clearWeight || wgt.empty) && entry.weight !== null) {
      nextPatch.clearWeight = true;
      nextDiffs.push({
        field: "weight",
        before: String(entry.weight),
        after: "默认（清空）",
      });
    } else if (!clearWeight && !wgt.empty && wgt.value !== entry.weight) {
      nextPatch.weight = wgt.value!;
      nextDiffs.push({
        field: "weight",
        before: entry.weight !== null ? String(entry.weight) : "默认",
        after: String(wgt.value),
      });
    }

    if (websocketsVal !== null && websocketsVal !== entry.websockets) {
      nextPatch.websockets = websocketsVal;
      nextDiffs.push({
        field: "websockets",
        before:
          entry.websockets === null
            ? "默认"
            : entry.websockets
              ? "开启"
              : "关闭",
        after: websocketsVal ? "开启" : "关闭",
      });
    }

    const rty = parseOptionalInt(retryText);
    if (!rty.valid) {
      error = error ?? "request_retry 须为整数";
    } else if ((clearRetry || rty.empty) && entry.requestRetry !== null) {
      nextPatch.clearRequestRetry = true;
      nextDiffs.push({
        field: "request_retry",
        before: String(entry.requestRetry),
        after: "默认（清空）",
      });
    } else if (!clearRetry && !rty.empty && rty.value !== entry.requestRetry) {
      nextPatch.request_retry = rty.value!;
      nextDiffs.push({
        field: "request_retry",
        before:
          entry.requestRetry !== null ? String(entry.requestRetry) : "默认",
        after: String(rty.value),
      });
    }

    return { patch: nextPatch, diffs: nextDiffs, invalidError: error };
  }, [
    clearRetry,
    clearWeight,
    entry.note,
    entry.priority,
    entry.requestRetry,
    entry.websockets,
    entry.weight,
    noteText,
    priorityText,
    retryText,
    websocketsVal,
    weightText,
  ]);

  return (
    <section
      data-testid="admin-account-fields-card"
      className="space-y-3 rounded-md border border-line bg-surface p-3.5"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <SlidersHorizontal
            className="h-3.5 w-3.5 text-accent-strong"
            aria-hidden="true"
          />
          <h4 className="text-meta font-semibold text-ink">
            调度参数与备注
          </h4>
        </div>
        <Badge tone={readOnlyLock ? "neutral" : "active"}>
          {readOnlyLock ? "只读锁定" : "可编辑"}
        </Badge>
      </div>

      <div className="grid gap-3 sm:grid-cols-2">
        <label className="space-y-1 text-caption text-ink-secondary">
          <span className="font-medium">优先级</span>
          <Input
            uiSize="sm"
            type="number"
            aria-label="账号优先级"
            data-testid="admin-account-field-priority"
            disabled={controlsDisabled}
            placeholder="未设置（默认）"
            value={priorityText}
            onChange={(e) => setPriorityText(e.target.value)}
          />
        </label>

        <div className="space-y-1 text-caption text-ink-secondary">
          <div className="flex items-center justify-between">
            <span className="font-medium">权重</span>
            <Button
              variant="ghost"
              size="xs"
              disabled={
                controlsDisabled || (entry.weight === null && !weightText)
              }
              data-testid="admin-account-clear-weight-btn"
              onClick={() => {
                setWeightText("");
                setClearWeight(true);
              }}
            >
              清空
            </Button>
          </div>
          <Input
            uiSize="sm"
            type="number"
            aria-label="账号权重"
            data-testid="admin-account-field-weight"
            disabled={controlsDisabled}
            placeholder={clearWeight ? "将恢复默认" : "未设置（默认）"}
            value={weightText}
            onChange={(e) => {
              setClearWeight(false);
              setWeightText(e.target.value);
            }}
          />
        </div>

        <div className="space-y-1 text-caption text-ink-secondary">
          <div className="flex items-center justify-between">
            <span className="font-medium">单连接重试</span>
            <Button
              variant="ghost"
              size="xs"
              disabled={
                controlsDisabled || (entry.requestRetry === null && !retryText)
              }
              data-testid="admin-account-clear-retry-btn"
              onClick={() => {
                setRetryText("");
                setClearRetry(true);
              }}
            >
              清空
            </Button>
          </div>
          <Input
            uiSize="sm"
            type="number"
            aria-label="账号单连接重试"
            data-testid="admin-account-field-request-retry"
            disabled={controlsDisabled}
            placeholder={clearRetry ? "将恢复默认" : "未设置（默认）"}
            value={retryText}
            onChange={(e) => {
              setClearRetry(false);
              setRetryText(e.target.value);
            }}
          />
        </div>

        <div className="flex items-center justify-between rounded-sm border border-line bg-subtle/35 px-3 py-2 text-caption text-ink-secondary">
          <div>
            <div className="font-medium text-ink">WebSockets</div>
            <div className="text-ink-muted">
              {websocketsVal === null
                ? "默认未指定"
                : websocketsVal
                  ? "已开启"
                  : "已关闭"}
            </div>
          </div>
          <Switch
            aria-label="切换账号 WebSockets"
            data-testid="admin-account-field-websockets"
            disabled={controlsDisabled}
            checked={websocketsVal === true}
            onCheckedChange={(next) => setWebsocketsVal(next)}
          />
        </div>

        <label className="space-y-1 text-caption text-ink-secondary sm:col-span-2">
          <span className="font-medium">备注</span>
          <Input
            uiSize="sm"
            aria-label="账号备注"
            data-testid="admin-account-field-note"
            disabled={controlsDisabled}
            placeholder="填写非敏感标识或分组说明…"
            value={noteText}
            onChange={(e) => setNoteText(e.target.value)}
          />
        </label>
      </div>

      {invalidError ? (
        <p className="text-caption text-danger-ink">{invalidError}</p>
      ) : null}

      <StickyDiffBar
        riskLevel="L2"
        diffs={diffs}
        disabled={controlsDisabled || Boolean(invalidError)}
        busy={mutating}
        onReset={resetDraft}
        onSubmit={() => {
          void onSubmitPatch(entry.name, patch);
        }}
        testId="admin-account-diff-bar"
      />
    </section>
  );
}

function AdminAccountInspectorPanel({
  accountKey,
  showEmail = false,
}: {
  readonly accountKey: string;
  readonly showEmail?: boolean;
}) {
  const authFiles = useAdminStore((s) => s.snapshot.authFiles);
  const readOnlyLock = useAdminStore((s) => s.snapshot.readOnlyLock);
  const mutating = useAdminStore((s) => s.mutating);
  const authFileModelsByName = useAdminStore((s) => s.authFileModelsByName);
  const loadAuthFileModels = useAdminStore((s) => s.loadAuthFileModels);
  const patchAuthFileFields = useAdminStore((s) => s.patchAuthFileFields);
  const refreshAuthFile = useAdminStore((s) => s.refreshAuthFile);
  const resetQuota = useAdminStore((s) => s.resetQuota);

  const [inspectorTab, setInspectorTab] = useState<"diagnosis" | "raw">(
    "diagnosis",
  );
  const [nowMs, setNowMs] = useState(() => Date.now());

  const entry = useMemo(
    () => authFiles.find((f) => (f.name || f.id) === accountKey) ?? null,
    [accountKey, authFiles],
  );

  const hasRetry = Boolean(entry?.nextRetryAfter);
  useEffect(() => {
    if (!hasRetry) return;
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [hasRetry]);

  const cooldowns = useMemo(
    () => (entry ? extractCooldownItems(entry.cooldowns) : []),
    [entry],
  );
  const modelsCache = entry?.name ? authFileModelsByName[entry.name] : undefined;

  if (!entry) {
    return (
      <div className="rounded-md border border-line bg-surface p-4 text-meta text-ink-muted">
        该账号已不在当前列表中。
      </div>
    );
  }

  return (
    <Tabs
      value={inspectorTab}
      onValueChange={(v) => setInspectorTab(v as "diagnosis" | "raw")}
    >
      <TabsList className="w-full justify-start">
        <TabsTrigger
          value="diagnosis"
          data-testid="admin-account-tab-diagnosis"
        >
          账号详情
        </TabsTrigger>
        <TabsTrigger value="raw" data-testid="admin-account-tab-raw">
          原始配置（已隐藏密钥）
        </TabsTrigger>
      </TabsList>

      <TabsContent value="diagnosis" className="space-y-5">
        {/* Status & Status Message */}
        <div className="space-y-2 rounded-md border border-line bg-surface p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge tone={statusBadgeForAuthFile(entry).tone}>
                {statusBadgeForAuthFile(entry).label}
              </Badge>
              {entry.runtimeOnly ? (
                <Badge tone="active">仅运行时内存</Badge>
              ) : null}
              {entry.supportsQuota ? (
                <Badge tone="outline">
                  配额源：{entry.quotaProvider || "支持"}
                </Badge>
              ) : null}
            </div>
            <span className="text-caption text-ink-muted metric-num">
              文件大小：{formatByteSize(entry.size)}
            </span>
          </div>
          {entry.statusMessage ? (
            <p className="break-words rounded-sm bg-subtle/60 px-3 py-2 text-meta text-ink-secondary">
              {entry.statusMessage}
            </p>
          ) : null}
        </div>

        {/* Quick Maintenance Actions */}
        <section
          data-testid="admin-account-ops-card"
          className="space-y-2.5 rounded-md border border-line bg-surface p-3.5"
        >
          <div className="flex items-center justify-between gap-2">
            <h4 className="text-meta font-semibold text-ink">账号维护操作</h4>
            <AdminReadOnlyLockButton compact />
          </div>
          <div className="flex flex-wrap gap-2">
            <Button
              variant="secondary"
              size="sm"
              disabled={readOnlyLock || mutating || !entry.name}
              data-testid="admin-account-refresh-oauth-btn"
              onClick={() =>
                void refreshAuthFile({
                  name: entry.name,
                  authIndex: entry.authIndex,
                  all: false,
                })
              }
            >
              <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
              刷新 OAuth 凭证
            </Button>

            <Button
              variant="outline"
              size="sm"
              disabled={readOnlyLock || mutating || !entry.authIndex}
              data-testid="admin-account-reset-core-quota-btn"
              onClick={() => void resetQuota(entry.authIndex, "")}
            >
              <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
              重置核心配额
            </Button>

            {entry.quotaProvider?.trim() ? (
              <Button
                variant="outline"
                size="sm"
                disabled={readOnlyLock || mutating || !entry.authIndex}
                data-testid="admin-account-reset-plugin-quota-btn"
                onClick={() =>
                  void resetQuota(entry.authIndex, entry.quotaProvider)
                }
              >
                <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                重置扩展配额
              </Button>
            ) : null}
          </div>
          {readOnlyLock ? (
            <p className="text-caption text-ink-muted">
              当前处于只读保护状态，点击右上角「解锁编辑」后可执行维护操作。
            </p>
          ) : null}
        </section>

        {/* Editable Fields with StickyDiffBar */}
        <AccountFieldsEditor
          key={`${entry.name}-${entry.priority ?? "n"}-${entry.note}-${entry.weight ?? "n"}-${String(entry.websockets)}-${entry.requestRetry ?? "n"}`}
          entry={entry}
          readOnlyLock={readOnlyLock}
          mutating={mutating}
          onSubmitPatch={patchAuthFileFields}
        />

        {/* Recent Requests Mini Trend */}
        <section className="space-y-2">
          <div className="flex items-center justify-between">
            <h4 className="text-meta font-semibold text-ink-secondary">
              近期请求分布
            </h4>
            <span className="text-caption text-ink-muted metric-num">
              累计成功 {entry.success} · 失败 {entry.failed}
            </span>
          </div>
          <div className="flex items-center justify-between rounded-md border border-line bg-surface px-3.5 py-3">
            <RecentRequestsMiniBars items={entry.recentRequests} />
            {entry.nextRetryAfter ? (
              <Badge tone="warn">
                下次重试：{formatAdminCountdown(entry.nextRetryAfter, nowMs)}
              </Badge>
            ) : null}
          </div>
        </section>

        {/* Cooldowns */}
        <section className="space-y-2">
          <h4 className="text-meta font-semibold text-ink-secondary">
            模型级冷却状态 ({cooldowns.length})
          </h4>
          {cooldowns.length === 0 ? (
            <div className="rounded-md border border-line bg-surface px-3.5 py-2.5 text-meta text-ink-muted">
              当前账号无活跃冷却项
            </div>
          ) : (
            <div className="divide-y divide-line rounded-md border border-line bg-surface">
              {cooldowns.map((cd) => (
                <div
                  key={cd.key}
                  className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-meta"
                >
                  <div className="min-w-0">
                    <MonoText className="font-semibold text-ink">
                      {cd.model}
                    </MonoText>
                    {cd.reason || cd.scope ? (
                      <div className="text-caption text-ink-secondary">
                        {[cd.reason, cd.scope].filter(Boolean).join(" · ")}
                      </div>
                    ) : null}
                  </div>
                  <div className="flex items-center gap-1.5 metric-num">
                    {cd.status ? (
                      <Badge tone="danger">状态 {cd.status}</Badge>
                    ) : null}
                    {cd.retryAt ? (
                      <Badge tone="warn">
                        {formatAdminCountdown(cd.retryAt, nowMs)}
                      </Badge>
                    ) : null}
                  </div>
                </div>
              ))}
            </div>
          )}
        </section>

        {/* ID Token Summary */}
        {entry.idTokenSummary ? (
          <section className="space-y-2">
            <h4 className="text-meta font-semibold text-ink-secondary">
              ID Token 订阅摘要
            </h4>
            <dl className="divide-y divide-line rounded-md border border-line bg-surface px-3.5">
              <AdminKvRow label="订阅档位">
                {entry.idTokenSummary.planType || "—"}
              </AdminKvRow>
              <AdminKvRow label="ChatGPT 账户标识" mono>
                {entry.idTokenSummary.chatgptAccountId || "—"}
              </AdminKvRow>
              <AdminKvRow label="订阅生效时间">
                {formatAdminTimestamp(entry.idTokenSummary.subscriptionStart)}
              </AdminKvRow>
              <AdminKvRow label="订阅到期时间">
                {formatAdminTimestamp(entry.idTokenSummary.subscriptionUntil)}
              </AdminKvRow>
            </dl>
          </section>
        ) : null}

        {/* Passive Quota & Model Quotas */}
        {(entry.quota && Object.keys(entry.quota).length > 0) ||
        Object.keys(entry.modelQuotas ?? {}).length > 0 ? (
          <section className="space-y-2">
            <h4 className="text-meta font-semibold text-ink-secondary">
              被动配额观测信号
            </h4>
            <div className="space-y-2 rounded-md border border-line bg-surface p-3.5 text-meta">
              {entry.quota && Object.keys(entry.quota).length > 0 ? (
                <div>
                  <div className="text-caption font-medium text-ink-muted">
                    账户级信号
                  </div>
                  <MonoText className="mt-1 block break-all text-caption text-ink">
                    {JSON.stringify(entry.quota)}
                  </MonoText>
                </div>
              ) : null}
              {Object.entries(entry.modelQuotas ?? {}).map(
                ([modelKey, qVal]) => (
                  <div
                    key={modelKey}
                    className="border-t border-line-hairline pt-2 first:border-t-0 first:pt-0"
                  >
                    <div className="font-medium text-ink">
                      <MonoText className="text-caption">{modelKey}</MonoText>
                    </div>
                    <MonoText className="mt-0.5 block break-all text-caption text-ink-secondary">
                      {JSON.stringify(qVal)}
                    </MonoText>
                  </div>
                ),
              )}
            </div>
          </section>
        ) : null}

        {/* On-demand Live Models Fetch */}
        <section className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <h4 className="text-meta font-semibold text-ink-secondary">
              可用模型列表
            </h4>
            <Button
              variant="outline"
              size="xs"
              disabled={!entry.name || modelsCache?.loading}
              data-testid="admin-load-auth-models-btn"
              onClick={() => {
                if (entry.name) {
                  void loadAuthFileModels(entry.name, true);
                }
              }}
            >
              <RefreshCw
                className={cn(
                  "h-3 w-3",
                  modelsCache?.loading && "animate-spin",
                )}
                aria-hidden="true"
              />
              {modelsCache?.data ? "重新查询模型" : "查询可用模型"}
            </Button>
          </div>

          {modelsCache?.error ? (
            <Notice tone="danger">{modelsCache.error}</Notice>
          ) : modelsCache?.data ? (
            modelsCache.data.models.length === 0 ? (
              <div className="rounded-md border border-line bg-surface px-3.5 py-2.5 text-meta text-ink-muted">
                该授权账号暂未声明可用模型。
              </div>
            ) : (
              <div
                data-testid="admin-auth-models-list"
                className="grid gap-1.5 rounded-md border border-line bg-surface p-3 sm:grid-cols-2"
              >
                {modelsCache.data.models.map((m) => (
                  <div
                    key={m.id}
                    className="flex items-center justify-between gap-2 rounded-sm border border-line bg-subtle/40 px-2.5 py-1.5"
                  >
                    <div className="min-w-0">
                      <MonoText className="block truncate text-caption font-medium text-ink">
                        {m.id}
                      </MonoText>
                      {m.displayName && m.displayName !== m.id ? (
                        <div className="truncate text-caption text-ink-muted">
                          {m.displayName}
                        </div>
                      ) : null}
                    </div>
                    {m.ownedBy ? <Badge tone="outline">{m.ownedBy}</Badge> : null}
                  </div>
                ))}
              </div>
            )
          ) : (
            <div className="flex items-center gap-2 rounded-md border border-line bg-surface px-3.5 py-2.5 text-meta text-ink-muted">
              <Cpu className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              点击右上角「查询可用模型」向服务端查询此凭证支持的模型。
            </div>
          )}
        </section>

        {/* Metadata */}
        <section className="space-y-2">
          <h4 className="text-meta font-semibold text-ink-secondary">
            基础信息
          </h4>
          <dl className="divide-y divide-line rounded-md border border-line bg-surface px-3.5">
            <AdminKvRow label="账号/邮箱">
              {maskEmailForDisplay(entry.email, entry.accountMasked, showEmail)}
            </AdminKvRow>
            <AdminKvRow label="优先级 / 权重">
              {entry.priority ?? "默认"} / {entry.weight ?? "默认"}
            </AdminKvRow>
            <AdminKvRow label="单连接重试 / WebSockets">
              {entry.requestRetry ?? "默认"} /{" "}
              {entry.websockets === null
                ? "默认"
                : entry.websockets
                  ? "开启"
                  : "关闭"}
            </AdminKvRow>
            <AdminKvRow label="创建时间">
              {formatAdminTimestamp(entry.createdAt)}
            </AdminKvRow>
            <AdminKvRow label="最后更新">
              {formatAdminTimestamp(entry.updatedAt || entry.modTime)}
            </AdminKvRow>
            {entry.note ? (
              <AdminKvRow label="备注">{entry.note}</AdminKvRow>
            ) : null}
          </dl>
        </section>
      </TabsContent>

      <TabsContent value="raw">
        <MaskedJsonViewer
          json={entry.maskedRawJson}
          redactedCount={entry.redactedFieldCount}
          testId="admin-account-masked-json"
          bannerTestId="admin-account-redaction-banner"
        />
      </TabsContent>
    </Tabs>
  );
}

export function AdminAccountsSection({ isVisible }: { isVisible: boolean }) {
  const authFiles = useAdminStore((s) => s.snapshot.authFiles);
  const readOnlyLock = useAdminStore((s) => s.snapshot.readOnlyLock);
  const sectionErrors = useAdminStore((s) => s.snapshot.sectionErrors);
  const isRefreshing = useAdminStore((s) => s.isRefreshing);
  const mutating = useAdminStore((s) => s.mutating);
  const setAuthFileStatus = useAdminStore((s) => s.setAuthFileStatus);
  const refreshAuthFile = useAdminStore((s) => s.refreshAuthFile);

  const inspectTarget = useNavigationStore((s) => s.adminInspectAccountName);
  const clearAdminInspectAccount = useNavigationStore(
    (s) => s.clearAdminInspectAccount,
  );

  const [searchQuery, setSearchQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<AccountStatusFilter>("all");
  const [showEmail, setShowEmail] = useState(false);
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [dockMounted, setDockMounted] = useState(() => hasOmniInspectorDock());
  const [nowMs, setNowMs] = useState(() => Date.now());

  const inspectorOpen = useInspectorStore((s) => s.open);
  const inspectorTop = useInspectorStore(
    (s) => s.stack[s.stack.length - 1] ?? null,
  );
  const openedDockKeyRef = useRef<string | null>(null);
  const showEmailRef = useRef(showEmail);
  showEmailRef.current = showEmail;

  useEffect(() => {
    setDockMounted(hasOmniInspectorDock());
    return registerInspectorEntityRenderer("admin-account", (id) => (
      <AdminAccountInspectorPanel
        accountKey={id}
        showEmail={showEmailRef.current}
      />
    ));
  }, []);

  const openAccountInspector = (entry: AuthFileEntry) => {
    const rowKey = entry.name || entry.id;
    setSelectedKey(rowKey);
    if (hasOmniInspectorDock()) {
      setDockMounted(true);
      openedDockKeyRef.current = rowKey;
      const subtitle = [
        formatProviderDisplayName(
          entry.provider || entry.type,
          entry.provider,
        ),
        entry.accountType,
        entry.authIndex ? `索引 ${entry.authIndex}` : "",
      ]
        .filter(Boolean)
        .join(" · ");
      useInspectorStore.getState().openWithEntry({
        level: "entity",
        entityKind: "admin-account",
        id: rowKey,
        title: rowKey,
        subtitle,
      });
    }
  };

  useEffect(() => {
    if (!openedDockKeyRef.current) {
      return;
    }
    const live = useInspectorStore.getState();
    const liveTop = live.stack[live.stack.length - 1] ?? null;
    const stillOpen =
      live.open &&
      liveTop?.level === "entity" &&
      liveTop.entityKind === "admin-account" &&
      liveTop.id === openedDockKeyRef.current;
    if (!stillOpen) {
      openedDockKeyRef.current = null;
      setSelectedKey(null);
    }
  }, [inspectorOpen, inspectorTop]);

  const hasFutureRetry = useMemo(
    () => authFiles.some((f) => Boolean(f.nextRetryAfter)),
    [authFiles],
  );

  useEffect(() => {
    if (!isVisible || !hasFutureRetry) {
      return;
    }
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 1000);
    return () => window.clearInterval(timer);
  }, [hasFutureRetry, isVisible]);

  // Deep-link / QuotaDetail jump support (`openAdmin("accounts", accountName)`).
  useEffect(() => {
    if (!inspectTarget) {
      return;
    }
    if (authFiles.length === 0) {
      if (!isRefreshing) {
        setSearchQuery(inspectTarget);
        clearAdminInspectAccount();
      }
      return;
    }
    const matched = authFiles.find((f) =>
      matchesAdminAccountTarget(f, inspectTarget),
    );
    if (matched) {
      setStatusFilter("all");
      openAccountInspector(matched);
      clearAdminInspectAccount();
      return;
    }
    setSearchQuery(inspectTarget);
    setStatusFilter("all");
    clearAdminInspectAccount();
  }, [authFiles, clearAdminInspectAccount, inspectTarget, isRefreshing]);

  const counts = useMemo(() => {
    const map = {
      all: authFiles.length,
      active: 0,
      cooling: 0,
      disabled: 0,
      unavailable: 0,
    };
    for (const entry of authFiles) {
      map[classifyAdminAuthFile(entry)] += 1;
    }
    return map;
  }, [authFiles]);

  const filterOptions: readonly SegmentedOption<AccountStatusFilter>[] = useMemo(
    () => [
      { value: "all", label: "全部", count: counts.all },
      { value: "active", label: "活跃", count: counts.active },
      { value: "cooling", label: "冷却中", count: counts.cooling },
      { value: "disabled", label: "已禁用", count: counts.disabled },
      { value: "unavailable", label: "不可用", count: counts.unavailable },
    ],
    [counts],
  );

  const filteredEntries = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return authFiles.filter((entry) => {
      if (statusFilter !== "all" && classifyAdminAuthFile(entry) !== statusFilter) {
        return false;
      }
      if (!q) {
        return true;
      }
      return [
        entry.name,
        entry.id,
        entry.authIndex,
        entry.label,
        entry.provider,
        formatProviderDisplayName(entry.provider, ""),
        entry.type,
        entry.accountType,
        entry.status,
        entry.statusMessage,
        entry.email,
        entry.accountMasked,
        entry.projectId,
        entry.source,
        entry.note,
      ].some((field) => field?.toLowerCase().includes(q));
    });
  }, [authFiles, searchQuery, statusFilter]);

  const selectedEntry = useMemo(
    () =>
      selectedKey
        ? (authFiles.find((f) => (f.name || f.id) === selectedKey) ?? null)
        : null,
    [authFiles, selectedKey],
  );

  return (
    <div className="space-y-4" data-testid="admin-accounts-section">
      <SectionErrorBanner
        sectionErrors={sectionErrors}
        keys={["accounts"]}
      />

      {/* Filter & Privacy Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative w-56 sm:w-64">
            <Search
              className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted"
              aria-hidden="true"
            />
            <Input
              uiSize="sm"
              type="search"
              aria-label="搜索授权账号"
              placeholder="搜索文件名、平台、状态或备注…"
              data-testid="admin-accounts-search"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              className="pl-7 pr-7"
            />
            {searchQuery ? (
              <button
                type="button"
                aria-label="清空账号搜索"
                onClick={() => setSearchQuery("")}
                className="absolute top-1/2 right-1.5 inline-flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-xs text-ink-muted hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                <X className="h-3 w-3" aria-hidden="true" />
              </button>
            ) : null}
          </div>

          <SegmentedControl
            ariaLabel="账号状态筛选"
            layoutId="admin-accounts-status-filter"
            options={filterOptions}
            value={statusFilter}
            onValueChange={setStatusFilter}
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {readOnlyLock ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <span className="inline-flex">
                  <Button
                    variant="outline"
                    size="sm"
                    disabled
                    data-testid="admin-accounts-refresh-all-oauth-btn"
                  >
                    <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                    全部刷新 OAuth
                  </Button>
                </span>
              </TooltipTrigger>
              <TooltipContent>
                只读保护中，请先点击「解锁编辑」
              </TooltipContent>
            </Tooltip>
          ) : (
            <Button
              variant="outline"
              size="sm"
              disabled={mutating || authFiles.length === 0}
              data-testid="admin-accounts-refresh-all-oauth-btn"
              onClick={() => void refreshAuthFile({ all: true })}
            >
              <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
              全部刷新 OAuth
            </Button>
          )}

          <label className="inline-flex select-none items-center gap-2 rounded-sm border border-line bg-surface px-2.5 py-1 text-meta text-ink-secondary shadow-raised">
            {showEmail ? (
              <Eye className="h-3.5 w-3.5 text-accent-strong" aria-hidden="true" />
            ) : (
              <EyeOff className="h-3.5 w-3.5 text-ink-muted" aria-hidden="true" />
            )}
            <span>{showEmail ? "邮箱已显示" : "邮箱已遮挡"}</span>
            <Switch
              aria-label="切换邮箱显示或遮挡"
              data-testid="admin-accounts-email-toggle"
              checked={showEmail}
              onCheckedChange={setShowEmail}
            />
          </label>
        </div>
      </div>

      {/* High-density Auth Files Table */}
      {authFiles.length === 0 ? (
        <div className="rounded-md border border-line bg-surface">
          <EmptyState
            icon={<Inbox className="h-5 w-5" />}
            title="暂无授权账号文件"
            description="服务端尚未返回授权账号记录，可点击上方刷新重新获取。"
          />
        </div>
      ) : filteredEntries.length === 0 ? (
        <div className="rounded-md border border-line bg-surface">
          <EmptyState
            icon={<FilterX className="h-5 w-5" />}
            title="没有匹配的授权账号"
            description="调整搜索词或切换状态分类即可查看其余账号。"
            action={
              <Button
                variant="secondary"
                size="sm"
                onClick={() => {
                  setSearchQuery("");
                  setStatusFilter("all");
                }}
              >
                重置筛选条件
              </Button>
            }
          />
        </div>
      ) : (
        <div
          data-testid="admin-accounts-table"
          className="overflow-x-auto rounded-md border border-line bg-surface shadow-raised"
        >
          <table className="w-full min-w-[68rem] border-collapse text-left text-control">
            <thead>
              <tr className="border-b border-line bg-sunken text-caption font-semibold text-ink-secondary">
                <th className="px-3.5 py-2.5">授权文件 / 标识</th>
                <th className="px-3 py-2.5">平台 / 类型</th>
                <th className="px-3 py-2.5">运行状态</th>
                <th className="px-3 py-2.5">快捷启停</th>
                <th className="px-3 py-2.5">账号 / 邮箱</th>
                <th className="px-3 py-2.5">冷却 / 下次重试</th>
                <th className="px-3 py-2.5 text-right">成功 / 失败</th>
                <th className="px-3 py-2.5 text-right">优先级 / 权重</th>
                <th className="px-3 py-2.5">最近刷新</th>
                <th className="px-3.5 py-2.5">来源</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {filteredEntries.map((entry) => {
                const rowKey = entry.name || entry.id;
                const badge = statusBadgeForAuthFile(entry);
                const cooldownCount = extractCooldownItems(
                  entry.cooldowns,
                ).length;
                const selected = selectedKey === rowKey;
                const maskedIdentity = maskEmailForDisplay(
                  entry.email,
                  entry.accountMasked,
                  showEmail,
                );

                return (
                  <tr
                    key={rowKey}
                    data-testid={`admin-account-row-${rowKey}`}
                    onClick={() => openAccountInspector(entry)}
                    className={cn(
                      "transition-colors duration-[var(--dur-instant)] hover:bg-hover/55",
                      selected && "bg-subtle",
                    )}
                  >
                    <td className="px-3.5 py-2.5">
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          openAccountInspector(entry);
                        }}
                        className="flex max-w-[15rem] items-center gap-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                      >
                        <ProviderIcon
                          provider={entry.provider || entry.type}
                          size="sm"
                        />
                        <div className="min-w-0">
                          <div
                            className="truncate font-semibold text-ink"
                            title={entry.name || entry.id}
                          >
                            {entry.name || entry.id}
                          </div>
                          <div className="truncate text-caption text-ink-muted">
                            {entry.label || (entry.authIndex ? `索引 ${entry.authIndex}` : entry.id)}
                          </div>
                        </div>
                      </button>
                    </td>

                    <td className="px-3 py-2.5">
                      <div className="font-medium text-ink">
                        {formatProviderDisplayName(
                          entry.provider || entry.type,
                          entry.provider || "未知",
                        )}
                      </div>
                      <div className="text-caption text-ink-muted">
                        {[entry.type, entry.accountType].filter(Boolean).join(" · ") || "—"}
                      </div>
                    </td>

                    <td className="max-w-[13rem] px-3 py-2.5">
                      <Badge tone={badge.tone}>{badge.label}</Badge>
                      {entry.statusMessage ? (
                        <div
                          className="mt-0.5 truncate text-caption text-ink-secondary"
                          title={entry.statusMessage}
                        >
                          {entry.statusMessage}
                        </div>
                      ) : null}
                    </td>

                    <td
                      className="px-3 py-2.5"
                      onClick={(e) => e.stopPropagation()}
                    >
                      {readOnlyLock ? (
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <span className="inline-flex">
                              <Switch
                                aria-label={`${entry.disabled ? "启用" : "禁用"}账号 ${rowKey}`}
                                data-testid={`admin-account-status-switch-${rowKey}`}
                                checked={!entry.disabled}
                                disabled
                              />
                            </span>
                          </TooltipTrigger>
                          <TooltipContent>
                            只读保护中，请先点击「解锁编辑」
                          </TooltipContent>
                        </Tooltip>
                      ) : (
                        <Switch
                          aria-label={`${entry.disabled ? "启用" : "禁用"}账号 ${rowKey}`}
                          data-testid={`admin-account-status-switch-${rowKey}`}
                          checked={!entry.disabled}
                          disabled={mutating || !entry.name}
                          onCheckedChange={(nextEnabled) => {
                            void setAuthFileStatus(
                              entry.name,
                              entry.authIndex,
                              !nextEnabled,
                            );
                          }}
                        />
                      )}
                    </td>

                    <td className="max-w-[12rem] px-3 py-2.5">
                      <div
                        data-testid={`admin-account-identity-${rowKey}`}
                        className="truncate text-meta text-ink"
                        title={maskedIdentity}
                      >
                        {maskedIdentity}
                      </div>
                      {entry.projectId ? (
                        <div className="truncate text-caption text-ink-muted">
                          项目：{entry.projectId}
                        </div>
                      ) : null}
                    </td>

                    <td className="px-3 py-2.5 metric-num">
                      <div className="flex flex-wrap items-center gap-1.5">
                        {cooldownCount > 0 ? (
                          <Badge tone="warn">{cooldownCount} 项冷却</Badge>
                        ) : (
                          <span className="text-caption text-ink-faint">无冷却</span>
                        )}
                        {entry.nextRetryAfter ? (
                          <span className="inline-flex items-center gap-1 text-caption text-warn-ink">
                            <Clock className="h-3 w-3" aria-hidden="true" />
                            {formatAdminCountdown(entry.nextRetryAfter, nowMs)}
                          </span>
                        ) : null}
                      </div>
                    </td>

                    <td className="px-3 py-2.5 text-right metric-num">
                      <span className="font-medium text-ok-ink">
                        {entry.success}
                      </span>
                      <span className="mx-1 text-ink-faint">/</span>
                      <span
                        className={cn(
                          "font-medium",
                          entry.failed > 0 ? "text-danger-ink" : "text-ink-muted",
                        )}
                      >
                        {entry.failed}
                      </span>
                    </td>

                    <td className="px-3 py-2.5 text-right text-meta text-ink-secondary metric-num">
                      {entry.priority ?? "—"} / {entry.weight ?? "—"}
                    </td>

                    <td className="px-3 py-2.5 text-caption text-ink-secondary metric-num">
                      {formatAdminTimestamp(
                        entry.lastRefresh || entry.updatedAt || entry.modTime,
                      )}
                    </td>

                    <td className="px-3.5 py-2.5">
                      <div className="flex flex-wrap items-center gap-1">
                        <Badge tone="outline">{entry.source || "file"}</Badge>
                        {entry.runtimeOnly ? (
                          <Badge tone="active">仅内存</Badge>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {/* Fallback Slide-out Account Detail Sheet (when standalone without AppShell dock) */}
      <Sheet
        open={Boolean(selectedEntry && isVisible && !dockMounted)}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) {
            setSelectedKey(null);
          }
        }}
      >
        <SheetContent
          data-testid="admin-account-inspector"
          className="md:w-[min(94vw,560px)]"
          title={
            selectedEntry ? (
              <span className="inline-flex min-w-0 items-center gap-2">
                <ProviderIcon
                  provider={selectedEntry.provider || selectedEntry.type}
                  size="md"
                />
                <span className="truncate">
                  {selectedEntry.name || selectedEntry.id}
                </span>
              </span>
            ) : (
              "账号详情"
            )
          }
          description={
            selectedEntry
              ? [
                  formatProviderDisplayName(
                    selectedEntry.provider || selectedEntry.type,
                    selectedEntry.provider,
                  ),
                  selectedEntry.accountType,
                  selectedEntry.authIndex ? `索引 ${selectedEntry.authIndex}` : "",
                ]
                  .filter(Boolean)
                  .join(" · ")
              : undefined
          }
          closeLabel="关闭账号详情"
        >
          {selectedEntry ? (
            <AdminAccountInspectorPanel
              accountKey={selectedEntry.name || selectedEntry.id}
              showEmail={showEmail}
            />
          ) : null}
        </SheetContent>
      </Sheet>
    </div>
  );
}
