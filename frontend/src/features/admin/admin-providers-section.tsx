import {
  GitBranch,
  Inbox,
  KeyRound,
  Plus,
  Route,
  Search,
  Shield,
  ShieldAlert,
  SlidersHorizontal,
  Trash2,
  X,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import type {
  ModelRouteHit,
  ProviderCloakPatch,
  ProviderEntry,
  ProviderModel,
  ProviderPatch,
} from "@/bindings/system";
import { ProviderIcon } from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Disclosure } from "@/components/ui/disclosure";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  registerInspectorEntityRenderer,
  useInspectorStore,
} from "@/features/inspector/inspector-store";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import {
  AdminKvRow,
  AdminReadOnlyLockButton,
  type DiffPreviewItem,
  formatConfigValue,
  formatPoolLabel,
  hasOmniInspectorDock,
  MaskedJsonViewer,
  MonoText,
  PROVIDER_POOL_ORDER,
  type ProviderPoolId,
  RecentRequestsMiniBars,
  SectionErrorBanner,
  StickyDiffBar,
} from "./admin-shared";

export type AdminProvidersViewMode = "all" | "channels" | "client-keys";

type ProvidersTabId =
  | "all"
  | ProviderPoolId
  | "client-keys"
  | "oauth-rules";

interface SelectedProviderRef {
  readonly pool: string;
  readonly index: number;
}

function encodeProviderEntityId(pool: string, index: number): string {
  return `${pool}::${index}`;
}

function parseProviderEntityId(id: string): SelectedProviderRef | null {
  const sepIdx = id.lastIndexOf("::");
  if (sepIdx <= 0) return null;
  const pool = id.slice(0, sepIdx);
  const index = Number(id.slice(sepIdx + 2));
  if (!Number.isInteger(index) || index < 0) return null;
  return { pool, index };
}

function parseIntField(raw: string): {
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
  const n = Number(trimmed);
  if (!Number.isSafeInteger(n)) {
    return { valid: false, empty: false, value: null };
  }
  return { valid: true, empty: false, value: n };
}

function equalStringArray(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((v, idx) => v === b[idx]);
}

function equalModelsArray(
  a: readonly ProviderModel[],
  b: readonly ProviderModel[],
): boolean {
  if (a.length !== b.length) return false;
  return a.every(
    (m, idx) => m.name === b[idx]?.name && m.alias === b[idx]?.alias,
  );
}

function ProviderChannelEditor({
  entry,
  readOnlyLock,
  mutating,
  onDeleted,
}: {
  entry: ProviderEntry;
  readOnlyLock: boolean;
  mutating: boolean;
  onDeleted: () => void;
}) {
  const patchProviderFields = useAdminStore((s) => s.patchProviderFields);
  const replaceProviderApiKey = useAdminStore((s) => s.replaceProviderApiKey);
  const replaceProviderProxyUrl = useAdminStore(
    (s) => s.replaceProviderProxyUrl,
  );
  const deleteProvider = useAdminStore((s) => s.deleteProvider);

  const capSet = useMemo(
    () => new Set(entry.patchCapabilities),
    [entry.patchCapabilities],
  );

  const initialCloakMode =
    typeof entry.cloakSummary?.mode === "string" ? entry.cloakSummary.mode : "";
  const initialCloakStrict =
    typeof entry.cloakSummary?.["strict-mode"] === "boolean"
      ? entry.cloakSummary["strict-mode"]
      : null;
  const initialCloakCacheUser =
    typeof entry.cloakSummary?.["cache-user-id"] === "boolean"
      ? entry.cloakSummary["cache-user-id"]
      : null;

  const [nameText, setNameText] = useState(entry.name ?? "");
  const [priorityText, setPriorityText] = useState(String(entry.priority ?? 0));
  const [weightText, setWeightText] = useState(
    entry.weight !== null ? String(entry.weight) : "",
  );
  const [clearWeight, setClearWeight] = useState(false);
  const [prefixText, setPrefixText] = useState(entry.prefix ?? "");
  const [baseUrlText, setBaseUrlText] = useState(entry.baseUrl ?? "");
  const [disabledVal, setDisabledVal] = useState(entry.disabled);
  const [disableCoolingVal, setDisableCoolingVal] = useState<boolean | null>(
    entry.disableCooling,
  );
  const [clearDisableCooling, setClearDisableCooling] = useState(false);
  const [requestRetryText, setRequestRetryText] = useState(
    entry.requestRetry !== null ? String(entry.requestRetry) : "",
  );
  const [websocketsVal, setWebsocketsVal] = useState(entry.websockets);
  const [alphaSearchVal, setAlphaSearchVal] = useState(entry.alphaSearch);
  const [promptCacheKeyVal, setPromptCacheKeyVal] = useState(
    entry.supportPromptCacheKey,
  );
  const [fingerprintText, setFingerprintText] = useState(
    entry.fingerprintProfile ?? "",
  );
  const [rebuildMidSysVal, setRebuildMidSysVal] = useState<boolean | null>(
    entry.rebuildMidSystemMessage,
  );
  const [excludedList, setExcludedList] = useState<string[]>(() => [
    ...(entry.excludedModels ?? []),
  ]);
  const [newExcludedInput, setNewExcludedInput] = useState("");
  const [modelsList, setModelsList] = useState<ProviderModel[]>(() =>
    (entry.models ?? []).map((m) => ({ name: m.name, alias: m.alias })),
  );
  const [newModelName, setNewModelName] = useState("");
  const [newModelAlias, setNewModelAlias] = useState("");
  const [cloakMode, setCloakMode] = useState(initialCloakMode);
  const [cloakStrict, setCloakStrict] = useState<boolean | null>(
    initialCloakStrict,
  );
  const [cloakCacheUser, setCloakCacheUser] = useState<boolean | null>(
    initialCloakCacheUser,
  );

  const resetDraft = () => {
    setNameText(entry.name ?? "");
    setPriorityText(String(entry.priority ?? 0));
    setWeightText(entry.weight !== null ? String(entry.weight) : "");
    setClearWeight(false);
    setPrefixText(entry.prefix ?? "");
    setBaseUrlText(entry.baseUrl ?? "");
    setDisabledVal(entry.disabled);
    setDisableCoolingVal(entry.disableCooling);
    setClearDisableCooling(false);
    setRequestRetryText(
      entry.requestRetry !== null ? String(entry.requestRetry) : "",
    );
    setWebsocketsVal(entry.websockets);
    setAlphaSearchVal(entry.alphaSearch);
    setPromptCacheKeyVal(entry.supportPromptCacheKey);
    setFingerprintText(entry.fingerprintProfile ?? "");
    setRebuildMidSysVal(entry.rebuildMidSystemMessage);
    setExcludedList([...(entry.excludedModels ?? [])]);
    setNewExcludedInput("");
    setModelsList(
      (entry.models ?? []).map((m) => ({ name: m.name, alias: m.alias })),
    );
    setNewModelName("");
    setNewModelAlias("");
    setCloakMode(initialCloakMode);
    setCloakStrict(initialCloakStrict);
    setCloakCacheUser(initialCloakCacheUser);
  };

  const lockOrBusy = readOnlyLock || mutating;
  const fieldDisabled = (field: string) => lockOrBusy || !capSet.has(field);

  const { patch, diffs, validationError, needsL3Confirm } = useMemo(() => {
    const nextPatch: ProviderPatch = {};
    const nextDiffs: DiffPreviewItem[] = [];
    let err: string | null = null;

    if (capSet.has("name") && nameText !== (entry.name ?? "")) {
      if (!nameText.trim()) {
        err = "渠道名称不能为空";
      } else {
        nextPatch.name = nameText.trim();
        nextDiffs.push({
          field: "name",
          before: entry.name || "空",
          after: nameText.trim(),
        });
      }
    }

    if (capSet.has("priority")) {
      const pri = parseIntField(priorityText);
      if (!pri.valid) {
        err = err ?? "优先级须为整数";
      } else if (!pri.empty && pri.value !== entry.priority) {
        nextPatch.priority = pri.value!;
        nextDiffs.push({
          field: "priority",
          before: String(entry.priority),
          after: String(pri.value),
        });
      }
    }

    if (capSet.has("weight")) {
      const wgt = parseIntField(weightText);
      if (!wgt.valid) {
        err = err ?? "权重须为整数";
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
    }

    if (capSet.has("prefix") && prefixText.trim() !== (entry.prefix ?? "")) {
      nextPatch.prefix = prefixText.trim();
      nextDiffs.push({
        field: "prefix",
        before: entry.prefix || "无前缀",
        after: prefixText.trim() || "无前缀",
      });
    }

    if (
      capSet.has("base-url") &&
      baseUrlText.trim() !== (entry.baseUrl ?? "")
    ) {
      const trimmedBase = baseUrlText.trim();
      if (
        !trimmedBase &&
        ["openai-compatibility", "codex", "xai"].includes(entry.ref.pool)
      ) {
        err = err ?? `${formatPoolLabel(entry.ref.pool)} 渠道不允许清空上游地址`;
      } else {
        nextPatch["base-url"] = trimmedBase;
        nextDiffs.push({
          field: "base-url",
          before: entry.baseUrl || "默认端点",
          after: trimmedBase || "默认端点",
        });
      }
    }

    if (capSet.has("disabled") && disabledVal !== entry.disabled) {
      nextPatch.disabled = disabledVal;
      nextDiffs.push({
        field: "disabled",
        before: entry.disabled ? "已禁用" : "启用中",
        after: disabledVal ? "已禁用" : "启用中",
      });
    }

    if (capSet.has("disable-cooling")) {
      if (clearDisableCooling && entry.disableCooling !== null) {
        nextPatch.clearDisableCooling = true;
        nextDiffs.push({
          field: "disable-cooling",
          before: entry.disableCooling ? "已开启" : "已关闭",
          after: "默认（清空）",
        });
      } else if (
        !clearDisableCooling &&
        disableCoolingVal !== null &&
        disableCoolingVal !== entry.disableCooling
      ) {
        nextPatch["disable-cooling"] = disableCoolingVal;
        nextDiffs.push({
          field: "disable-cooling",
          before:
            entry.disableCooling === null
              ? "默认"
              : entry.disableCooling
                ? "已开启"
                : "已关闭",
          after: disableCoolingVal ? "已开启" : "已关闭",
        });
      }
    }

    if (capSet.has("request-retry")) {
      const rty = parseIntField(requestRetryText);
      if (!rty.valid) {
        err = err ?? "重试次数须为整数";
      } else if (!rty.empty && rty.value !== entry.requestRetry) {
        nextPatch["request-retry"] = rty.value!;
        nextDiffs.push({
          field: "request-retry",
          before:
            entry.requestRetry !== null ? String(entry.requestRetry) : "默认",
          after: String(rty.value),
        });
      }
    }

    if (capSet.has("websockets") && websocketsVal !== entry.websockets) {
      nextPatch.websockets = websocketsVal;
      nextDiffs.push({
        field: "websockets",
        before: entry.websockets ? "开启" : "关闭",
        after: websocketsVal ? "开启" : "关闭",
      });
    }

    if (capSet.has("alpha-search") && alphaSearchVal !== entry.alphaSearch) {
      nextPatch["alpha-search"] = alphaSearchVal;
      nextDiffs.push({
        field: "alpha-search",
        before: entry.alphaSearch ? "开启" : "关闭",
        after: alphaSearchVal ? "开启" : "关闭",
      });
    }

    if (
      capSet.has("support-prompt-cache-key") &&
      promptCacheKeyVal !== entry.supportPromptCacheKey
    ) {
      nextPatch["support-prompt-cache-key"] = promptCacheKeyVal;
      nextDiffs.push({
        field: "support-prompt-cache-key",
        before: entry.supportPromptCacheKey ? "开启" : "关闭",
        after: promptCacheKeyVal ? "开启" : "关闭",
      });
    }

    if (
      capSet.has("fingerprint-profile") &&
      fingerprintText.trim() !== (entry.fingerprintProfile ?? "")
    ) {
      nextPatch["fingerprint-profile"] = fingerprintText.trim();
      nextDiffs.push({
        field: "fingerprint-profile",
        before: entry.fingerprintProfile || "默认",
        after: fingerprintText.trim() || "默认",
      });
    }

    if (
      capSet.has("rebuild-mid-system-message") &&
      rebuildMidSysVal !== null &&
      rebuildMidSysVal !== entry.rebuildMidSystemMessage
    ) {
      nextPatch["rebuild-mid-system-message"] = rebuildMidSysVal;
      nextDiffs.push({
        field: "rebuild-mid-system-message",
        before:
          entry.rebuildMidSystemMessage === null
            ? "默认"
            : entry.rebuildMidSystemMessage
              ? "开启"
              : "关闭",
        after: rebuildMidSysVal ? "开启" : "关闭",
      });
    }

    if (
      capSet.has("excluded-models") &&
      !equalStringArray(excludedList, entry.excludedModels ?? [])
    ) {
      nextPatch["excluded-models"] = excludedList;
      nextDiffs.push({
        field: "excluded-models",
        before: `${entry.excludedModels?.length ?? 0} 项`,
        after: `${excludedList.length} 项`,
      });
    }

    if (
      capSet.has("models") &&
      !equalModelsArray(modelsList, entry.models ?? [])
    ) {
      nextPatch.models = modelsList;
      nextDiffs.push({
        field: "models",
        before: `${entry.models?.length ?? 0} 项模型`,
        after: `${modelsList.length} 项模型`,
      });
    }

    if (capSet.has("cloak")) {
      const cloakPatch: ProviderCloakPatch = {};
      const cloakParts: string[] = [];
      if (cloakMode.trim() !== initialCloakMode) {
        cloakPatch.mode = cloakMode.trim();
        cloakParts.push(`mode=${cloakMode.trim() || "空"}`);
      }
      if (cloakStrict !== null && cloakStrict !== initialCloakStrict) {
        cloakPatch["strict-mode"] = cloakStrict;
        cloakParts.push(`strict=${String(cloakStrict)}`);
      }
      if (cloakCacheUser !== null && cloakCacheUser !== initialCloakCacheUser) {
        cloakPatch["cache-user-id"] = cloakCacheUser;
        cloakParts.push(`cacheUser=${String(cloakCacheUser)}`);
      }
      if (cloakParts.length > 0) {
        nextPatch.cloak = cloakPatch;
        nextDiffs.push({
          field: "cloak",
          before: initialCloakMode || "原策略",
          after: cloakParts.join(", "),
        });
      }
    }

    return {
      patch: nextPatch,
      diffs: nextDiffs,
      validationError: err,
      needsL3Confirm: nextPatch["base-url"] !== undefined,
    };
  }, [
    alphaSearchVal,
    baseUrlText,
    capSet,
    clearDisableCooling,
    clearWeight,
    cloakCacheUser,
    cloakMode,
    cloakStrict,
    disableCoolingVal,
    disabledVal,
    entry,
    excludedList,
    fingerprintText,
    initialCloakCacheUser,
    initialCloakMode,
    initialCloakStrict,
    modelsList,
    nameText,
    prefixText,
    priorityText,
    promptCacheKeyVal,
    rebuildMidSysVal,
    requestRetryText,
    websocketsVal,
    weightText,
  ]);

  const supportsKeyPatch =
    capSet.has("api-key") || capSet.has("api-key-entries");
  const multiCompatBlocked =
    entry.ref.pool === "openai-compatibility" && entry.keyCount > 1;
  const supportsProxyPatch = capSet.has("proxy-url");

  const handleAddExcluded = () => {
    const trimmed = newExcludedInput.trim();
    if (!trimmed) return;
    if (!excludedList.includes(trimmed)) {
      setExcludedList((prev) => [...prev, trimmed]);
    }
    setNewExcludedInput("");
  };

  const handleAddModel = () => {
    const cleanName = newModelName.trim();
    const cleanAlias = newModelAlias.trim();
    if (!cleanName) return;
    setModelsList((prev) => [...prev, { name: cleanName, alias: cleanAlias }]);
    setNewModelName("");
    setNewModelAlias("");
  };

  return (
    <div className="space-y-5">
      {/* Compact Read-only Runtime Summary */}
      <dl className="divide-y divide-line rounded-md border border-line bg-surface px-3.5">
        <AdminKvRow label="状态">
          <Badge tone={entry.disabled ? "neutral" : "ok"}>
            {entry.disabled ? "已禁用" : "启用中"}
          </Badge>
        </AdminKvRow>
        <AdminKvRow label="上游地址" mono>
          {entry.baseUrl || "默认端点"}
        </AdminKvRow>
        <AdminKvRow label="代理主机" mono>
          {entry.proxyHostMasked || "继承全局/直连"}
        </AdminKvRow>
        <AdminKvRow label="密钥数量 / 尾号">
          {entry.keyCount} 把 {entry.keyHint ? `(${entry.keyHint})` : ""}
        </AdminKvRow>
        {entry.headerKeys.length > 0 ? (
          <AdminKvRow label="自定义请求头键（值已隐藏）">
            <span className="inline-flex flex-wrap justify-end gap-1">
              {entry.headerKeys.map((hk) => (
                <Badge key={hk} tone="outline">
                  {hk}
                </Badge>
              ))}
            </span>
          </AdminKvRow>
        ) : null}
      </dl>

      {/* Core Channel Parameters */}
      <section
        data-testid="admin-provider-patch-editor"
        className="space-y-4 rounded-md border border-line bg-surface p-3.5"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <SlidersHorizontal
              className="h-3.5 w-3.5 text-accent-strong"
              aria-hidden="true"
            />
            <h4 className="text-meta font-semibold text-ink">渠道参数设置</h4>
          </div>
          <AdminReadOnlyLockButton compact />
        </div>

        <p className="text-caption text-ink-muted">
          仅提交已修改的参数，不触碰现有密钥；修改上游地址时将弹出系统安全确认。
        </p>

        {/* Primary Scalar Inputs */}
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="space-y-1 text-caption text-ink-secondary">
            <span className="font-medium">渠道名称</span>
            <Input
              uiSize="sm"
              aria-label="渠道名称"
              data-testid="admin-provider-field-name"
              disabled={fieldDisabled("name")}
              value={nameText}
              onChange={(e) => setNameText(e.target.value)}
            />
          </label>

          <label className="space-y-1 text-caption text-ink-secondary">
            <span className="font-medium">路由前缀</span>
            <Input
              uiSize="sm"
              aria-label="渠道路由前缀"
              data-testid="admin-provider-field-prefix"
              disabled={fieldDisabled("prefix")}
              placeholder="留空表示无前缀"
              value={prefixText}
              onChange={(e) => setPrefixText(e.target.value)}
            />
          </label>

          <label className="space-y-1 text-caption text-ink-secondary sm:col-span-2">
            <span className="font-medium">上游端点（修改需安全确认）</span>
            <Input
              uiSize="sm"
              aria-label="渠道上游地址"
              data-testid="admin-provider-field-base-url"
              disabled={fieldDisabled("base-url")}
              placeholder="https://api.example.com/v1"
              value={baseUrlText}
              onChange={(e) => setBaseUrlText(e.target.value)}
            />
          </label>

          <label className="space-y-1 text-caption text-ink-secondary">
            <span className="font-medium">优先级</span>
            <Input
              uiSize="sm"
              type="number"
              aria-label="渠道优先级"
              data-testid="admin-provider-field-priority"
              disabled={fieldDisabled("priority")}
              value={priorityText}
              onChange={(e) => setPriorityText(e.target.value)}
            />
          </label>

          <div className="space-y-1 text-caption text-ink-secondary">
            <div className="flex items-center justify-between gap-1">
              <span className="font-medium">权重</span>
              {capSet.has("weight") ? (
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={
                    fieldDisabled("weight") ||
                    (entry.weight === null && !weightText)
                  }
                  data-testid="admin-provider-clear-weight-btn"
                  onClick={() => {
                    setWeightText("");
                    setClearWeight(true);
                  }}
                >
                  清空
                </Button>
              ) : null}
            </div>
            <Input
              uiSize="sm"
              type="number"
              aria-label="渠道权重"
              data-testid="admin-provider-field-weight"
              disabled={fieldDisabled("weight")}
              placeholder={clearWeight ? "将恢复默认" : "默认"}
              value={weightText}
              onChange={(e) => {
                setClearWeight(false);
                setWeightText(e.target.value);
              }}
            />
          </div>

          <label className="space-y-1 text-caption text-ink-secondary sm:col-span-2">
            <span className="font-medium">重试次数</span>
            <Input
              uiSize="sm"
              type="number"
              aria-label="渠道重试次数"
              data-testid="admin-provider-field-request-retry"
              disabled={fieldDisabled("request-retry")}
              placeholder="默认"
              value={requestRetryText}
              onChange={(e) => setRequestRetryText(e.target.value)}
            />
          </label>
        </div>

        {/* Core Boolean Switches */}
        <div className="grid gap-2 sm:grid-cols-2">
          <div className="flex items-center justify-between gap-2 rounded-sm border border-line bg-subtle/35 px-3 py-2 text-caption">
            <span className="font-medium text-ink">禁用此渠道</span>
            <Switch
              aria-label="切换渠道禁用状态"
              data-testid="admin-provider-field-disabled"
              disabled={fieldDisabled("disabled")}
              checked={disabledVal}
              onCheckedChange={setDisabledVal}
            />
          </div>

          <div className="flex items-center justify-between gap-2 rounded-sm border border-line bg-subtle/35 px-3 py-2 text-caption">
            <div className="flex items-center gap-1.5 font-medium text-ink">
              <span>禁用冷却</span>
              {capSet.has("disable-cooling") ? (
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={
                    fieldDisabled("disable-cooling") ||
                    (entry.disableCooling === null &&
                      disableCoolingVal === null)
                  }
                  data-testid="admin-provider-clear-cooling-btn"
                  onClick={() => {
                    setDisableCoolingVal(null);
                    setClearDisableCooling(true);
                  }}
                >
                  清空
                </Button>
              ) : null}
            </div>
            <Switch
              aria-label="切换禁用冷却"
              data-testid="admin-provider-field-disable-cooling"
              disabled={fieldDisabled("disable-cooling")}
              checked={disableCoolingVal === true}
              onCheckedChange={(next) => {
                setClearDisableCooling(false);
                setDisableCoolingVal(next);
              }}
            />
          </div>
        </div>

        {/* Excluded Models Tag Editor */}
        <div className="space-y-2 rounded-sm border border-line bg-canvas p-3">
          <span className="text-caption font-semibold text-ink">
            排除模型 ({excludedList.length})
          </span>
          {excludedList.length === 0 ? (
            <p className="text-caption text-ink-faint">未配置排除模型规则。</p>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {excludedList.map((pat) => (
                <Badge key={pat} tone="warn">
                  <MonoText>{pat}</MonoText>
                  {capSet.has("excluded-models") && !lockOrBusy ? (
                    <button
                      type="button"
                      aria-label={`移除排除模型 ${pat}`}
                      onClick={() =>
                        setExcludedList((prev) =>
                          prev.filter((item) => item !== pat),
                        )
                      }
                      className="ml-0.5 inline-flex h-3.5 w-3.5 items-center justify-center rounded-xs hover:bg-warn-line/35"
                    >
                      <X className="h-2.5 w-2.5" aria-hidden="true" />
                    </button>
                  ) : null}
                </Badge>
              ))}
            </div>
          )}
          <div className="flex items-center gap-2">
            <Input
              uiSize="sm"
              aria-label="新增排除模型匹配规则"
              data-testid="admin-provider-new-excluded-input"
              disabled={fieldDisabled("excluded-models")}
              placeholder="输入模型名或通配符（如 gpt-4-preview-*）"
              value={newExcludedInput}
              onChange={(e) => setNewExcludedInput(e.target.value)}
            />
            <Button
              variant="outline"
              size="sm"
              disabled={
                fieldDisabled("excluded-models") || !newExcludedInput.trim()
              }
              data-testid="admin-provider-add-excluded-btn"
              onClick={handleAddExcluded}
            >
              <Plus className="h-3.5 w-3.5" aria-hidden="true" />
              添加
            </Button>
          </div>
        </div>

        {/* Declared Models List Editor */}
        <div className="space-y-2 rounded-sm border border-line bg-canvas p-3">
          <span className="text-caption font-semibold text-ink">
            声明模型列表 ({modelsList.length})
          </span>
          {modelsList.length === 0 ? (
            <p className="text-caption text-ink-faint">
              未显式声明模型列表（按厂商默认规则转发）。
            </p>
          ) : (
            <div className="space-y-1.5">
              {modelsList.map((m, idx) => (
                <div
                  key={`${m.name}-${m.alias}-${idx}`}
                  className="flex items-center justify-between gap-2 rounded-xs bg-well px-2.5 py-1.5 text-caption"
                >
                  <div className="min-w-0 truncate">
                    <MonoText className="font-semibold text-ink">
                      {m.name}
                    </MonoText>
                    {m.alias ? (
                      <span className="ml-1.5 text-ink-muted">
                        → 别名 <MonoText>{m.alias}</MonoText>
                      </span>
                    ) : null}
                  </div>
                  <Button
                    variant="ghost"
                    size="xs"
                    aria-label={`移除声明模型 ${m.name}`}
                    disabled={fieldDisabled("models")}
                    onClick={() =>
                      setModelsList((prev) =>
                        prev.filter((_, itemIdx) => itemIdx !== idx),
                      )
                    }
                  >
                    <X className="h-3 w-3" aria-hidden="true" />
                    移除
                  </Button>
                </div>
              ))}
            </div>
          )}
          <div className="grid gap-2 sm:grid-cols-[1fr_1fr_auto]">
            <Input
              uiSize="sm"
              aria-label="新增声明模型名称"
              data-testid="admin-provider-new-model-name"
              disabled={fieldDisabled("models")}
              placeholder="上游模型 ID（必填）"
              value={newModelName}
              onChange={(e) => setNewModelName(e.target.value)}
            />
            <Input
              uiSize="sm"
              aria-label="新增声明模型别名"
              data-testid="admin-provider-new-model-alias"
              disabled={fieldDisabled("models")}
              placeholder="对外别名（可选）"
              value={newModelAlias}
              onChange={(e) => setNewModelAlias(e.target.value)}
            />
            <Button
              variant="outline"
              size="sm"
              disabled={fieldDisabled("models") || !newModelName.trim()}
              data-testid="admin-provider-add-model-btn"
              onClick={handleAddModel}
            >
              <Plus className="h-3.5 w-3.5" aria-hidden="true" />
              添加模型
            </Button>
          </div>
        </div>
      </section>

      {/* Collapsible Advanced Protocol Parameters */}
      <Disclosure
        title="高级协议参数"
        subtitle="指纹配置、WebSockets、Prompt Cache Key、消息重组与 Cloak 策略"
        data-testid="admin-provider-advanced-disclosure"
      >
        <div className="space-y-3.5">
          <label className="block space-y-1 text-caption text-ink-secondary">
            <span className="font-medium">指纹配置 (fingerprint-profile)</span>
            <Input
              uiSize="sm"
              aria-label="渠道指纹配置"
              data-testid="admin-provider-field-fingerprint"
              disabled={fieldDisabled("fingerprint-profile")}
              placeholder="默认"
              value={fingerprintText}
              onChange={(e) => setFingerprintText(e.target.value)}
            />
          </label>

          <div className="grid gap-2 sm:grid-cols-2">
            <div className="flex items-center justify-between gap-2 rounded-sm bg-surface px-3 py-2 text-caption">
              <span className="font-medium text-ink">WebSockets</span>
              <Switch
                aria-label="切换渠道 WebSockets"
                data-testid="admin-provider-field-websockets"
                disabled={fieldDisabled("websockets")}
                checked={websocketsVal}
                onCheckedChange={setWebsocketsVal}
              />
            </div>

            <div className="flex items-center justify-between gap-2 rounded-sm bg-surface px-3 py-2 text-caption">
              <span className="font-medium text-ink">Alpha Search</span>
              <Switch
                aria-label="切换 Alpha Search"
                data-testid="admin-provider-field-alpha-search"
                disabled={fieldDisabled("alpha-search")}
                checked={alphaSearchVal}
                onCheckedChange={setAlphaSearchVal}
              />
            </div>

            <div className="flex items-center justify-between gap-2 rounded-sm bg-surface px-3 py-2 text-caption">
              <span className="font-medium text-ink">Prompt Cache Key</span>
              <Switch
                aria-label="切换 Prompt Cache Key 支持"
                data-testid="admin-provider-field-prompt-cache-key"
                disabled={fieldDisabled("support-prompt-cache-key")}
                checked={promptCacheKeyVal}
                onCheckedChange={setPromptCacheKeyVal}
              />
            </div>

            <div className="flex items-center justify-between gap-2 rounded-sm bg-surface px-3 py-2 text-caption">
              <span className="font-medium text-ink">重组中间 System 消息</span>
              <Switch
                aria-label="切换重组中间 System 消息"
                data-testid="admin-provider-field-rebuild-mid-system"
                disabled={fieldDisabled("rebuild-mid-system-message")}
                checked={rebuildMidSysVal === true}
                onCheckedChange={(next) => setRebuildMidSysVal(next)}
              />
            </div>
          </div>

          <div className="space-y-2 rounded-sm bg-surface p-3">
            <span className="text-caption font-semibold text-ink">
              Cloak 伪装策略
            </span>
            <div className="grid gap-2 sm:grid-cols-3">
              <Input
                uiSize="sm"
                aria-label="Cloak 模式"
                data-testid="admin-provider-cloak-mode"
                disabled={fieldDisabled("cloak")}
                placeholder="mode（如 strict）"
                value={cloakMode}
                onChange={(e) => setCloakMode(e.target.value)}
              />
              <div className="flex items-center justify-between rounded-xs bg-well px-2.5 py-1.5 text-caption">
                <span>strict-mode</span>
                <Switch
                  aria-label="切换 Cloak strict-mode"
                  data-testid="admin-provider-cloak-strict"
                  disabled={fieldDisabled("cloak")}
                  checked={cloakStrict === true}
                  onCheckedChange={(next) => setCloakStrict(next)}
                />
              </div>
              <div className="flex items-center justify-between rounded-xs bg-well px-2.5 py-1.5 text-caption">
                <span>cache-user-id</span>
                <Switch
                  aria-label="切换 Cloak cache-user-id"
                  data-testid="admin-provider-cloak-cache-user"
                  disabled={fieldDisabled("cloak")}
                  checked={cloakCacheUser === true}
                  onCheckedChange={(next) => setCloakCacheUser(next)}
                />
              </div>
            </div>
          </div>

          {entry.cloakSummary && Object.keys(entry.cloakSummary).length > 0 ? (
            <dl className="divide-y divide-line rounded-sm bg-surface px-3">
              {Object.entries(entry.cloakSummary).map(([k, v]) => (
                <AdminKvRow key={k} label={k}>
                  {formatConfigValue(v)}
                </AdminKvRow>
              ))}
            </dl>
          ) : null}
        </div>
      </Disclosure>

      {validationError ? (
        <p className="text-caption text-danger-ink">{validationError}</p>
      ) : null}

      <StickyDiffBar
        riskLevel={needsL3Confirm ? "L3" : "L2"}
        diffs={diffs}
        disabled={lockOrBusy || Boolean(validationError)}
        busy={mutating}
        onReset={resetDraft}
        onSubmit={() => {
          void patchProviderFields(entry.ref, patch);
        }}
        testId="admin-provider-diff-bar"
      />

      {/* Independent Credentials & Danger Zone */}
      <section
        data-testid="admin-provider-credentials-zone"
        className="space-y-3 rounded-md border border-danger-line/60 bg-surface p-3.5"
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <ShieldAlert
              className="h-4 w-4 text-danger-ink"
              aria-hidden="true"
            />
            <h4 className="text-meta font-semibold text-ink">
              密钥配置与删除操作
            </h4>
          </div>
          <Badge tone="warn">需安全确认</Badge>
        </div>

        <p className="text-caption text-ink-muted">
          密钥与代理地址均通过系统安全窗口独立录入并立即保存，不经过界面缓存。
        </p>

        <div className="space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-sm border border-line bg-subtle/35 px-3 py-2.5">
            <div className="space-y-0.5">
              <div className="text-control font-medium text-ink">
                上游 API Key
              </div>
              {multiCompatBlocked ? (
                <div
                  data-testid="admin-provider-multikey-guard"
                  className="text-caption text-warn-ink"
                >
                  多密钥渠道暂不支持单密钥覆盖
                </div>
              ) : !supportsKeyPatch ? (
                <div className="text-caption text-ink-muted">
                  当前渠道类型不支持在线更换密钥
                </div>
              ) : (
                <div className="text-caption text-ink-muted">
                  当前：{entry.keyCount} 把密钥{" "}
                  {entry.keyHint ? `(${entry.keyHint})` : ""}
                </div>
              )}
            </div>
            <Button
              variant="secondary"
              size="sm"
              disabled={lockOrBusy || !supportsKeyPatch || multiCompatBlocked}
              data-testid="admin-provider-replace-key-btn"
              onClick={() => void replaceProviderApiKey(entry.ref)}
            >
              <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
              更换 API Key
            </Button>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 rounded-sm border border-line bg-subtle/35 px-3 py-2.5">
            <div className="space-y-0.5">
              <div className="text-control font-medium text-ink">
                渠道独立代理地址
              </div>
              {!supportsProxyPatch ? (
                <div className="text-caption text-ink-muted">
                  当前渠道类型不支持在线修改代理
                </div>
              ) : (
                <div className="text-caption text-ink-muted">
                  当前：{entry.proxyHostMasked || "继承全局/直连"}
                </div>
              )}
            </div>
            <Button
              variant="secondary"
              size="sm"
              disabled={lockOrBusy || !supportsProxyPatch}
              data-testid="admin-provider-replace-proxy-btn"
              onClick={() => void replaceProviderProxyUrl(entry.ref)}
            >
              更换代理地址
            </Button>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 rounded-sm border border-danger-line bg-danger-bg/40 px-3 py-2.5">
            <div className="space-y-0.5">
              <div className="text-control font-medium text-danger-ink">
                移除此上游渠道
              </div>
              <div className="text-caption text-ink-secondary">
                删除后不可恢复：{formatPoolLabel(entry.ref.pool)} #
                {entry.ref.index}
              </div>
            </div>
            <Button
              variant="danger-outline"
              size="sm"
              disabled={lockOrBusy}
              data-testid="admin-provider-delete-btn"
              onClick={() => {
                void deleteProvider(entry.ref).then((out) => {
                  if (out) {
                    onDeleted();
                  }
                });
              }}
            >
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
              删除此渠道
            </Button>
          </div>
        </div>
      </section>
    </div>
  );
}

function AdminProviderInspectorPanel({
  entityId,
  onDeleted,
}: {
  readonly entityId: string;
  readonly onDeleted: () => void;
}) {
  const snapshot = useAdminStore((s) => s.snapshot);
  const mutating = useAdminStore((s) => s.mutating);
  const [inspectorTab, setInspectorTab] = useState<"detail" | "raw">("detail");

  const ref = useMemo(() => parseProviderEntityId(entityId), [entityId]);
  const provider = useMemo(() => {
    if (!ref) return null;
    const poolEntries = snapshot.providers[ref.pool] ?? [];
    return (
      poolEntries.find((p) => p.ref.index === ref.index) ??
      poolEntries[ref.index] ??
      null
    );
  }, [ref, snapshot.providers]);

  if (!provider) {
    return (
      <div className="rounded-md border border-line bg-surface p-4 text-meta text-ink-muted">
        该渠道已不在当前列表中。
      </div>
    );
  }

  return (
    <Tabs
      value={inspectorTab}
      onValueChange={(v) => setInspectorTab(v as "detail" | "raw")}
    >
      <TabsList className="w-full justify-start">
        <TabsTrigger value="detail">渠道与路由编辑</TabsTrigger>
        <TabsTrigger value="raw" data-testid="admin-provider-tab-raw">
          原始配置（已隐藏密钥）
        </TabsTrigger>
      </TabsList>

      <TabsContent value="detail">
        <ProviderChannelEditor
          key={`${provider.ref.pool}-${provider.ref.index}-${snapshot.seq}`}
          entry={provider}
          readOnlyLock={snapshot.readOnlyLock}
          mutating={mutating}
          onDeleted={onDeleted}
        />
      </TabsContent>

      <TabsContent value="raw">
        <MaskedJsonViewer
          json={provider.maskedRawJson}
          testId="admin-provider-masked-json"
        />
      </TabsContent>
    </Tabs>
  );
}

function ClientKeysPanel({
  showHeaderLock,
}: {
  readonly showHeaderLock: boolean;
}) {
  const snapshot = useAdminStore((s) => s.snapshot);
  const mutating = useAdminStore((s) => s.mutating);
  const addClientApiKey = useAdminStore((s) => s.addClientApiKey);
  const replaceClientApiKey = useAdminStore((s) => s.replaceClientApiKey);
  const deleteClientApiKey = useAdminStore((s) => s.deleteClientApiKey);
  const readOnlyLock = snapshot.readOnlyLock;

  return (
    <div className="space-y-4" data-testid="admin-client-keys-panel">
      {showHeaderLock ? (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line bg-surface px-4 py-3">
          <p className="text-meta text-ink-secondary">
            该密钥用于本应用对话以及第三方工具直连 CPA 服务，密钥明文仅通过系统安全窗口录入。
          </p>
          <AdminReadOnlyLockButton />
        </div>
      ) : null}

      <Notice
        tone="warn"
        data-testid="admin-client-keys-warning"
        title="修改客户端调用密钥后，当前对话需重新选择模型凭证"
      >
        新增、更换或删除客户端调用密钥后，系统会自动刷新凭证状态；操作完成后请在对话页重新确认所选模型。
      </Notice>

      <Card>
        <CardHeader className="py-3.5">
          <div className="flex items-center gap-2">
            <KeyRound
              className="h-4 w-4 text-accent-strong"
              aria-hidden="true"
            />
            <div>
              <CardTitle className="text-body">
                客户端调用密钥（仅显示尾号）
              </CardTitle>
              <CardDescription>
                用于本应用对话及客户端直连 CPA 服务的访问密钥清单
              </CardDescription>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Badge tone="outline">共 {snapshot.apiKeys?.count ?? 0} 把</Badge>
            <Button
              variant="primary"
              size="sm"
              disabled={readOnlyLock || mutating}
              data-testid="admin-client-key-add-btn"
              onClick={() => void addClientApiKey()}
            >
              <Plus className="h-3.5 w-3.5" aria-hidden="true" />
              新增调用密钥
            </Button>
          </div>
        </CardHeader>
        <CardContent className="py-3.5">
          {!snapshot.apiKeys || snapshot.apiKeys.keys.length === 0 ? (
            <p className="text-meta text-ink-muted">
              当前未配置客户端调用密钥。
            </p>
          ) : (
            <div className="grid gap-2.5 sm:grid-cols-2">
              {snapshot.apiKeys.keys.map((k) => (
                <div
                  key={k.index}
                  data-testid={`admin-client-key-row-${k.index}`}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-sm border border-line bg-subtle/40 px-3 py-2.5"
                >
                  <div className="flex items-center gap-2">
                    <span className="text-meta text-ink-secondary metric-num">
                      #{k.index}
                    </span>
                    <MonoText className="text-caption font-semibold text-ink">
                      {k.hint || "••••"}
                    </MonoText>
                    <Badge tone={k.configured ? "ok" : "neutral"}>
                      {k.configured ? "有效" : "空"}
                    </Badge>
                  </div>

                  <div className="flex items-center gap-1.5">
                    <Button
                      variant="outline"
                      size="xs"
                      disabled={readOnlyLock || mutating}
                      data-testid={`admin-client-key-replace-${k.index}`}
                      onClick={() => void replaceClientApiKey(k.index)}
                    >
                      更换密钥
                    </Button>
                    <Button
                      variant="danger-outline"
                      size="xs"
                      disabled={readOnlyLock || mutating}
                      data-testid={`admin-client-key-delete-${k.index}`}
                      onClick={() => void deleteClientApiKey(k.index)}
                    >
                      删除密钥
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="py-3.5">
          <div>
            <CardTitle className="text-body">上游 API Key 用量统计</CardTitle>
            <CardDescription>
              按厂商、上游地址与密钥尾号统计请求成败与近期趋势
            </CardDescription>
          </div>
          <Badge tone="outline">{snapshot.apiKeyUsage.length} 条记录</Badge>
        </CardHeader>
        <CardContent className="p-0">
          {snapshot.apiKeyUsage.length === 0 ? (
            <p className="px-5 py-4 text-meta text-ink-muted">
              暂无 API Key 用量统计记录。
            </p>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[44rem] border-collapse text-left text-control">
                <thead>
                  <tr className="border-b border-line bg-sunken text-caption font-semibold text-ink-secondary">
                    <th className="px-4 py-2.5">厂商渠道</th>
                    <th className="px-3 py-2.5">上游地址</th>
                    <th className="px-3 py-2.5">密钥尾号</th>
                    <th className="px-3 py-2.5 text-right">成功 / 失败</th>
                    <th className="px-4 py-2.5">近期请求</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {snapshot.apiKeyUsage.map((row, idx) => (
                    <tr key={`${row.provider}-${row.keyHint}-${idx}`}>
                      <td className="px-4 py-2.5 font-medium text-ink">
                        {row.provider}
                      </td>
                      <td className="max-w-[16rem] truncate px-3 py-2.5 text-caption text-ink-secondary">
                        {row.baseUrl ? (
                          <MonoText>{row.baseUrl}</MonoText>
                        ) : (
                          "默认端点"
                        )}
                      </td>
                      <td className="px-3 py-2.5">
                        <MonoText className="text-caption font-semibold text-ink">
                          {row.keyHint || "••••"}
                        </MonoText>
                      </td>
                      <td className="px-3 py-2.5 text-right metric-num">
                        <span className="font-medium text-ok-ink">
                          {row.success}
                        </span>{" "}
                        /{" "}
                        <span
                          className={cn(
                            row.failed > 0
                              ? "font-medium text-danger-ink"
                              : "text-ink-muted",
                          )}
                        >
                          {row.failed}
                        </span>
                      </td>
                      <td className="px-4 py-2.5">
                        <RecentRequestsMiniBars items={row.recentRequests} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

export function AdminProvidersSection({
  isVisible,
  viewMode = "all",
}: {
  isVisible: boolean;
  viewMode?: AdminProvidersViewMode;
}) {
  const snapshot = useAdminStore((s) => s.snapshot);

  const [routeQuery, setRouteQuery] = useState("");
  const [activeTab, setActiveTab] = useState<ProvidersTabId>("all");
  const [selectedRef, setSelectedRef] = useState<SelectedProviderRef | null>(
    null,
  );
  const [dockMounted, setDockMounted] = useState(() => hasOmniInspectorDock());

  const inspectorOpen = useInspectorStore((s) => s.open);
  const inspectorTop = useInspectorStore(
    (s) => s.stack[s.stack.length - 1] ?? null,
  );
  const openedDockIdRef = useRef<string | null>(null);

  useEffect(() => {
    setDockMounted(hasOmniInspectorDock());
    return registerInspectorEntityRenderer("admin-provider", (id) => (
      <AdminProviderInspectorPanel
        entityId={id}
        onDeleted={() => useInspectorStore.getState().closeInspector()}
      />
    ));
  }, []);

  useEffect(() => {
    if (!openedDockIdRef.current) {
      return;
    }
    const live = useInspectorStore.getState();
    const liveTop = live.stack[live.stack.length - 1] ?? null;
    const stillOpen =
      live.open &&
      liveTop?.level === "entity" &&
      liveTop.entityKind === "admin-provider" &&
      liveTop.id === openedDockIdRef.current;
    if (!stillOpen) {
      openedDockIdRef.current = null;
      setSelectedRef(null);
    }
  }, [inspectorOpen, inspectorTop]);

  const effectiveTab: ProvidersTabId =
    viewMode === "channels" && activeTab === "client-keys" ? "all" : activeTab;

  const allProviderRows = useMemo(() => {
    const rows: Array<{ pool: string; entry: ProviderEntry }> = [];
    for (const pool of PROVIDER_POOL_ORDER) {
      for (const entry of snapshot.providers[pool] ?? []) {
        rows.push({ pool, entry });
      }
    }
    for (const [pool, list] of Object.entries(snapshot.providers)) {
      if ((PROVIDER_POOL_ORDER as readonly string[]).includes(pool)) continue;
      for (const entry of list ?? []) {
        rows.push({ pool, entry });
      }
    }
    return rows;
  }, [snapshot.providers]);

  const declaredRouteKeys = useMemo(
    () => Object.keys(snapshot.modelRoutes).sort((a, b) => a.localeCompare(b)),
    [snapshot.modelRoutes],
  );

  const routeSearchResults = useMemo(() => {
    const q = routeQuery.trim().toLowerCase();
    if (!q) {
      return [];
    }
    const matchedGroups: Array<{
      routeKey: string;
      exact: boolean;
      hits: ModelRouteHit[];
    }> = [];
    for (const key of declaredRouteKeys) {
      const lower = key.toLowerCase();
      if (lower.includes(q)) {
        matchedGroups.push({
          routeKey: key,
          exact: lower === q,
          hits: snapshot.modelRoutes[key] ?? [],
        });
      }
    }
    matchedGroups.sort((a, b) => {
      if (a.exact !== b.exact) return a.exact ? -1 : 1;
      return a.routeKey.localeCompare(b.routeKey);
    });
    return matchedGroups;
  }, [declaredRouteKeys, routeQuery, snapshot.modelRoutes]);

  const visibleProviderRows = useMemo(() => {
    if (effectiveTab === "all") {
      return allProviderRows;
    }
    if (effectiveTab === "client-keys" || effectiveTab === "oauth-rules") {
      return [];
    }
    return (snapshot.providers[effectiveTab] ?? []).map((entry) => ({
      pool: effectiveTab,
      entry,
    }));
  }, [allProviderRows, effectiveTab, snapshot.providers]);

  const selectedProvider = useMemo(() => {
    if (!selectedRef) return null;
    const poolEntries = snapshot.providers[selectedRef.pool] ?? [];
    return (
      poolEntries.find((p) => p.ref.index === selectedRef.index) ??
      poolEntries[selectedRef.index] ??
      null
    );
  }, [selectedRef, snapshot.providers]);

  const openProviderInspector = (pool: string, index: number) => {
    const poolEntries = snapshot.providers[pool] ?? [];
    const target =
      poolEntries.find((p) => p.ref.index === index) ?? poolEntries[index];
    setSelectedRef({ pool, index });
    if (hasOmniInspectorDock()) {
      setDockMounted(true);
      const entityId = encodeProviderEntityId(pool, index);
      openedDockIdRef.current = entityId;
      const title =
        target?.name || `${formatPoolLabel(pool)} #${index}`;
      useInspectorStore.getState().openWithEntry({
        level: "entity",
        entityKind: "admin-provider",
        id: entityId,
        title,
        subtitle: `${formatPoolLabel(pool)} · #${index}`,
      });
    }
  };

  if (viewMode === "client-keys") {
    return (
      <div className="space-y-4" data-testid="admin-providers-section">
        <SectionErrorBanner
          sectionErrors={snapshot.sectionErrors}
          keys={["apiKeys", "apiKeyUsage"]}
        />
        <ClientKeysPanel showHeaderLock />
      </div>
    );
  }

  const isPoolTab =
    effectiveTab !== "client-keys" && effectiveTab !== "oauth-rules";

  return (
    <div className="space-y-5" data-testid="admin-providers-section">
      <SectionErrorBanner
        sectionErrors={snapshot.sectionErrors}
        keys={[
          ...PROVIDER_POOL_ORDER,
          ...(viewMode === "all" ? ["apiKeys", "apiKeyUsage"] : []),
          "oauthRules",
        ]}
      />

      {/* Reverse Model Route Lookup Bar */}
      <Card
        data-testid="admin-model-route-lookup"
        className="border-line-strong bg-surface"
      >
        <CardHeader className="py-3.5">
          <div className="flex items-start gap-2.5">
            <span className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-sm border border-line bg-subtle text-ink">
              <Route className="h-4 w-4" aria-hidden="true" />
            </span>
            <div>
              <CardTitle className="text-body">模型路由查询</CardTitle>
              <CardDescription>
                输入模型名、别名或前缀，快速定位已声明承接该模型的上游渠道
              </CardDescription>
            </div>
          </div>
          <Badge tone="neutral">{declaredRouteKeys.length} 个声明模型</Badge>
        </CardHeader>
        <CardContent className="space-y-3 py-3.5">
          <div className="relative">
            <Search
              className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-ink-muted"
              aria-hidden="true"
            />
            <Input
              type="search"
              aria-label="按模型名查询路由"
              placeholder="输入模型名、别名或前缀（例如 claude-sonnet-4、gpt-5）…"
              data-testid="admin-model-route-input"
              value={routeQuery}
              onChange={(e) => setRouteQuery(e.target.value)}
              className="pl-9 pr-8"
            />
            {routeQuery ? (
              <button
                type="button"
                aria-label="清空模型查询输入"
                onClick={() => setRouteQuery("")}
                className="absolute top-1/2 right-2 inline-flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-xs text-ink-muted hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            ) : null}
          </div>

          {!routeQuery.trim() ? (
            declaredRouteKeys.length > 0 ? (
              <div className="flex flex-wrap items-center gap-1.5 text-caption">
                <span className="text-ink-muted">快速检索：</span>
                {declaredRouteKeys.slice(0, 8).map((key) => (
                  <button
                    key={key}
                    type="button"
                    onClick={() => setRouteQuery(key)}
                    className="rounded-xs border border-line bg-subtle/60 px-2 py-0.5 text-caption text-ink-secondary transition-colors duration-[var(--dur-instant)] hover:bg-hover hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                  >
                    <MonoText>{key}</MonoText>
                  </button>
                ))}
              </div>
            ) : (
              <p className="text-meta text-ink-muted">
                当前配置中暂无显式声明的模型路由条目。
              </p>
            )
          ) : routeSearchResults.length === 0 ? (
            <div
              data-testid="admin-model-route-empty"
              className="rounded-sm border border-line bg-subtle/40 px-3.5 py-2.5 text-meta text-ink-secondary"
            >
              未在配置声明模型中找到匹配「{routeQuery.trim()}」的路由项。
            </div>
          ) : (
            <div
              data-testid="admin-model-route-results"
              className="divide-y divide-line rounded-md border border-line bg-canvas"
            >
              {routeSearchResults.map(({ routeKey, exact, hits }) => (
                <div key={routeKey} className="space-y-2 p-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <MonoText className="text-control font-semibold text-ink">
                        {routeKey}
                      </MonoText>
                      {exact ? <Badge tone="ok">精确命中</Badge> : null}
                    </div>
                    <span className="text-caption text-ink-muted metric-num">
                      承接渠道 {hits.length} 条
                    </span>
                  </div>
                  <div className="grid gap-2 sm:grid-cols-2">
                    {hits.map((hit, idx) => (
                      <button
                        key={`${hit.ref.pool}-${hit.ref.index}-${idx}`}
                        type="button"
                        onClick={() =>
                          openProviderInspector(hit.ref.pool, hit.ref.index)
                        }
                        className="flex items-center justify-between gap-2 rounded-sm border border-line bg-surface px-3 py-2 text-left transition-colors duration-[var(--dur-instant)] hover:bg-hover/55 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                      >
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <Badge tone="outline">
                              {formatPoolLabel(hit.ref.pool)} #{hit.ref.index}
                            </Badge>
                            {hit.ref.matchName ? (
                              <span className="truncate text-meta font-medium text-ink">
                                {hit.ref.matchName}
                              </span>
                            ) : null}
                          </div>
                          <div className="mt-1 text-caption text-ink-muted metric-num">
                            模型：{hit.model}
                            {hit.alias ? ` → 别名 ${hit.alias}` : ""} · 优先级{" "}
                            {hit.priority} · 权重 {hit.weight ?? "默认"}
                          </div>
                        </div>
                        <div className="flex shrink-0 flex-col items-end gap-1">
                          {hit.disabled ? (
                            <Badge tone="neutral">已禁用</Badge>
                          ) : hit.excluded ? (
                            <Badge tone="warn">已排除</Badge>
                          ) : (
                            <Badge tone="ok">承接中</Badge>
                          )}
                        </div>
                      </button>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Vendor Filter & OAuth Rules Tabs */}
      <Tabs
        value={effectiveTab}
        onValueChange={(v) => setActiveTab(v as ProvidersTabId)}
      >
        <div className="overflow-x-auto pb-1">
          <TabsList data-testid="admin-providers-tabs">
            <TabsTrigger value="all">
              全部 ({allProviderRows.length})
            </TabsTrigger>
            {PROVIDER_POOL_ORDER.map((pool) => (
              <TabsTrigger key={pool} value={pool}>
                {formatPoolLabel(pool)} ({snapshot.providers[pool]?.length ?? 0})
              </TabsTrigger>
            ))}
            {viewMode === "all" ? (
              <TabsTrigger
                value="client-keys"
                data-testid="admin-providers-tab-client-keys"
              >
                客户端密钥 ({snapshot.apiKeys?.count ?? 0})
              </TabsTrigger>
            ) : null}
            <TabsTrigger
              value="oauth-rules"
              data-testid="admin-providers-tab-oauth"
            >
              OAuth 规则
            </TabsTrigger>
          </TabsList>
        </div>

        {isPoolTab ? (
          <div className="mt-3">
            {visibleProviderRows.length === 0 ? (
              <div className="rounded-md border border-line bg-surface">
                <EmptyState
                  icon={<Inbox className="h-5 w-5" />}
                  title="当前厂商暂无模型渠道"
                  description="该厂商暂未配置上游渠道条目。"
                />
              </div>
            ) : (
              <div
                data-testid="admin-providers-table"
                className="overflow-x-auto rounded-md border border-line bg-surface shadow-raised"
              >
                <table className="w-full min-w-[58rem] border-collapse text-left text-control">
                  <thead>
                    <tr className="border-b border-line bg-sunken text-caption font-semibold text-ink-secondary">
                      <th className="px-3.5 py-2.5">渠道名称</th>
                      <th className="px-3 py-2.5">前缀 / 上游地址</th>
                      <th className="px-3 py-2.5">代理主机</th>
                      <th className="px-3 py-2.5 text-right">优先级 / 权重</th>
                      <th className="px-3 py-2.5 text-right">模型 / 排除</th>
                      <th className="px-3 py-2.5">自定义请求头</th>
                      <th className="px-3.5 py-2.5">密钥状态</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {visibleProviderRows.map(({ pool, entry }) => {
                      const rowId = `${pool}-${entry.ref.index}`;
                      const isSelected =
                        selectedRef?.pool === pool &&
                        selectedRef.index === entry.ref.index;
                      return (
                        <tr
                          key={rowId}
                          data-testid={`admin-provider-row-${rowId}`}
                          onClick={() =>
                            openProviderInspector(pool, entry.ref.index)
                          }
                          className={cn(
                            "transition-colors duration-[var(--dur-instant)] hover:bg-hover/55",
                            isSelected && "bg-subtle",
                          )}
                        >
                          <td className="px-3.5 py-2.5">
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                openProviderInspector(pool, entry.ref.index);
                              }}
                              className="flex items-center gap-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                            >
                              <ProviderIcon provider={pool} size="sm" />
                              <div>
                                <div className="flex items-center gap-1.5 font-semibold text-ink">
                                  <span>
                                    {entry.name ||
                                      `${formatPoolLabel(pool)} #${entry.ref.index}`}
                                  </span>
                                  {entry.disabled ? (
                                    <Badge tone="neutral">已禁用</Badge>
                                  ) : null}
                                </div>
                                <div className="text-caption text-ink-muted">
                                  {formatPoolLabel(pool)} · #{entry.ref.index}
                                </div>
                              </div>
                            </button>
                          </td>

                          <td className="max-w-[15rem] px-3 py-2.5">
                            {entry.prefix ? (
                              <Badge tone="active">前缀 {entry.prefix}/</Badge>
                            ) : (
                              <span className="text-caption text-ink-faint">
                                无前缀
                              </span>
                            )}
                            <div
                              className="mt-0.5 truncate text-caption text-ink-secondary"
                              title={entry.baseUrl || "默认官方端点"}
                            >
                              {entry.baseUrl ? (
                                <MonoText>{entry.baseUrl}</MonoText>
                              ) : (
                                "默认官方端点"
                              )}
                            </div>
                          </td>

                          <td className="px-3 py-2.5 text-caption text-ink-secondary">
                            {entry.proxyHostMasked ? (
                              <MonoText>{entry.proxyHostMasked}</MonoText>
                            ) : (
                              <span className="text-ink-faint">
                                继承全局/直连
                              </span>
                            )}
                          </td>

                          <td className="px-3 py-2.5 text-right text-meta text-ink metric-num">
                            {entry.priority} / {entry.weight ?? "默认"}
                          </td>

                          <td className="px-3 py-2.5 text-right metric-num">
                            <span className="font-medium text-ink">
                              {entry.models.length}
                            </span>
                            <span className="mx-1 text-ink-faint">/</span>
                            <span
                              className={cn(
                                entry.excludedModels.length > 0
                                  ? "font-medium text-warn-ink"
                                  : "text-ink-muted",
                              )}
                            >
                              {entry.excludedModels.length}
                            </span>
                          </td>

                          <td className="max-w-[11rem] px-3 py-2.5">
                            {entry.headerKeys.length === 0 ? (
                              <span className="text-caption text-ink-faint">
                                无
                              </span>
                            ) : (
                              <div className="flex flex-wrap gap-1">
                                {entry.headerKeys.slice(0, 3).map((hk) => (
                                  <Badge key={hk} tone="outline">
                                    {hk}
                                  </Badge>
                                ))}
                                {entry.headerKeys.length > 3 ? (
                                  <Badge tone="neutral">
                                    +{entry.headerKeys.length - 3}
                                  </Badge>
                                ) : null}
                              </div>
                            )}
                          </td>

                          <td className="px-3.5 py-2.5 metric-num">
                            {entry.keyConfigured ? (
                              <div className="flex items-center gap-1.5">
                                <Badge tone="ok">{entry.keyCount} 把密钥</Badge>
                                {entry.keyHint ? (
                                  <MonoText className="text-caption text-ink-secondary">
                                    {entry.keyHint}
                                  </MonoText>
                                ) : null}
                              </div>
                            ) : entry.ref.hasAuthIndex ? (
                              <Badge tone="active">绑定账号授权</Badge>
                            ) : (
                              <Badge tone="warn">未配置密钥</Badge>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        ) : null}

        {viewMode === "all" ? (
          <TabsContent value="client-keys">
            <ClientKeysPanel showHeaderLock={false} />
          </TabsContent>
        ) : null}

        <TabsContent value="oauth-rules" data-testid="admin-oauth-rules-panel">
          <div className="grid gap-4 lg:grid-cols-3">
            <Card>
              <CardHeader className="py-3.5">
                <div className="flex items-center gap-2">
                  <Shield className="h-4 w-4 text-warn-ink" aria-hidden="true" />
                  <CardTitle className="text-body">OAuth 排除模型</CardTitle>
                </div>
              </CardHeader>
              <CardContent className="space-y-3 py-3.5">
                {Object.keys(snapshot.oauthRules?.excludedModels ?? {})
                  .length === 0 ? (
                  <p className="text-meta text-ink-muted">
                    未配置 OAuth 排除模型。
                  </p>
                ) : (
                  Object.entries(snapshot.oauthRules?.excludedModels ?? {}).map(
                    ([provider, patterns]) => (
                      <div key={provider} className="space-y-1.5">
                        <div className="text-meta font-semibold text-ink">
                          {provider}
                        </div>
                        <div className="flex flex-wrap gap-1">
                          {patterns.map((pat) => (
                            <Badge key={pat} tone="warn">
                              {pat}
                            </Badge>
                          ))}
                        </div>
                      </div>
                    ),
                  )
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="py-3.5">
                <div className="flex items-center gap-2">
                  <GitBranch
                    className="h-4 w-4 text-accent-strong"
                    aria-hidden="true"
                  />
                  <CardTitle className="text-body">OAuth 模型别名</CardTitle>
                </div>
              </CardHeader>
              <CardContent className="space-y-3 py-3.5">
                {Object.keys(snapshot.oauthRules?.modelAlias ?? {}).length ===
                0 ? (
                  <p className="text-meta text-ink-muted">
                    未配置 OAuth 模型别名。
                  </p>
                ) : (
                  Object.entries(snapshot.oauthRules?.modelAlias ?? {}).map(
                    ([provider, aliases]) => (
                      <div key={provider} className="space-y-1.5">
                        <div className="text-meta font-semibold text-ink">
                          {provider}
                        </div>
                        <div className="space-y-1">
                          {aliases.map((item, idx) => (
                            <div
                              key={`${item.name}-${item.alias}-${idx}`}
                              className="flex items-center justify-between gap-2 rounded-sm border border-line bg-subtle/40 px-2.5 py-1.5 text-caption"
                            >
                              <MonoText className="text-ink">
                                {item.name} → {item.alias}
                              </MonoText>
                              {item.fork ? (
                                <Badge tone="active">Fork</Badge>
                              ) : null}
                            </div>
                          ))}
                        </div>
                      </div>
                    ),
                  )
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="py-3.5">
                <CardTitle className="text-body">请求级错误处理规则</CardTitle>
              </CardHeader>
              <CardContent className="space-y-3 py-3.5">
                {Object.keys(snapshot.oauthRules?.requestScopedErrors ?? {})
                  .length === 0 ? (
                  <p className="text-meta text-ink-muted">
                    未配置请求级错误匹配规则。
                  </p>
                ) : (
                  Object.entries(
                    snapshot.oauthRules?.requestScopedErrors ?? {},
                  ).map(([provider, rules]) => (
                    <div key={provider} className="space-y-1.5">
                      <div className="text-meta font-semibold text-ink">
                        {provider}
                      </div>
                      <div className="space-y-1.5">
                        {rules.map((rule, idx) => (
                          <div
                            key={`${provider}-${rule.status}-${idx}`}
                            className="space-y-1 rounded-sm border border-line bg-subtle/40 px-2.5 py-2 text-caption"
                          >
                            <div className="flex items-center justify-between gap-2">
                              <Badge tone="danger">状态码 {rule.status}</Badge>
                              <Badge tone="outline">动作：{rule.action}</Badge>
                            </div>
                            {rule.match?.length > 0 ? (
                              <div className="text-ink-secondary">
                                包含：{rule.match.join(", ")}
                              </div>
                            ) : null}
                            {rule.matchRegexr?.length > 0 ? (
                              <div className="text-ink-secondary">
                                正则：{rule.matchRegexr.join(", ")}
                              </div>
                            ) : null}
                          </div>
                        ))}
                      </div>
                    </div>
                  ))
                )}
              </CardContent>
            </Card>
          </div>
        </TabsContent>
      </Tabs>

      {/* Fallback Slide-out Provider Detail Sheet (when standalone without AppShell dock) */}
      <Sheet
        open={Boolean(selectedProvider && isVisible && !dockMounted)}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) {
            setSelectedRef(null);
          }
        }}
      >
        <SheetContent
          data-testid="admin-provider-inspector"
          className="md:w-[min(94vw,600px)]"
          title={
            selectedProvider
              ? selectedProvider.name ||
                `${formatPoolLabel(selectedProvider.ref.pool)} #${selectedProvider.ref.index}`
              : "渠道详情"
          }
          description={
            selectedProvider
              ? `${formatPoolLabel(selectedProvider.ref.pool)} · #${selectedProvider.ref.index}`
              : undefined
          }
          closeLabel="关闭渠道详情"
        >
          {selectedProvider ? (
            <AdminProviderInspectorPanel
              entityId={encodeProviderEntityId(
                selectedProvider.ref.pool,
                selectedProvider.ref.index,
              )}
              onDeleted={() => setSelectedRef(null)}
            />
          ) : null}
        </SheetContent>
      </Sheet>
    </div>
  );
}
