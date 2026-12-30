import { useVirtualizer } from "@tanstack/react-virtual";
import {
  ArrowDownToLine,
  FileWarning,
  Pause,
  Play,
  RefreshCw,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import {
  AdminKvRow,
  formatAdminTimestamp,
  formatByteSize,
  MonoText,
  SectionErrorBanner,
} from "./admin-shared";

type LogLevelFilter = "all" | "ERROR" | "WARN" | "INFO" | "DEBUG";

const LEVEL_OPTIONS: readonly SegmentedOption<LogLevelFilter>[] = [
  { value: "all", label: "全部" },
  { value: "ERROR", label: "ERROR" },
  { value: "WARN", label: "WARN" },
  { value: "INFO", label: "INFO" },
  { value: "DEBUG", label: "DEBUG" },
];

function detectLogLevel(line: string): Exclude<LogLevelFilter, "all"> | "OTHER" {
  const upper = line.toUpperCase();
  if (
    /\b(ERROR|FATAL|PANIC)\b/.test(upper) ||
    /\s5\d\d\s/.test(upper)
  ) {
    return "ERROR";
  }
  if (/\b(WARN|WARNING)\b/.test(upper) || /\s4\d\d\s/.test(upper)) {
    return "WARN";
  }
  if (/\b(DEBUG|TRACE)\b/.test(upper)) {
    return "DEBUG";
  }
  if (/\bINFO\b/.test(upper)) {
    return "INFO";
  }
  return "OTHER";
}

function levelBadgeTone(
  level: ReturnType<typeof detectLogLevel>,
): "danger" | "warn" | "ok" | "outline" | "neutral" {
  switch (level) {
    case "ERROR":
      return "danger";
    case "WARN":
      return "warn";
    case "INFO":
      return "ok";
    case "DEBUG":
      return "outline";
    default:
      return "neutral";
  }
}

type SelectedDiagnosisTarget =
  | { readonly kind: "file"; readonly key: string }
  | { readonly kind: "request"; readonly key: string };

export function AdminLogsSection({ isVisible }: { isVisible: boolean }) {
  const errorLogs = useAdminStore((s) => s.snapshot.errorLogs);
  const readOnlyLock = useAdminStore((s) => s.snapshot.readOnlyLock);
  const sectionErrors = useAdminStore((s) => s.snapshot.sectionErrors);
  const mutating = useAdminStore((s) => s.mutating);
  const logsState = useAdminStore((s) => s.logsState);
  const loadLogs = useAdminStore((s) => s.loadLogs);
  const setLogsPaused = useAdminStore((s) => s.setLogsPaused);
  const clearLogsView = useAdminStore((s) => s.clearLogsView);
  const clearRemoteLogs = useAdminStore((s) => s.clearRemoteLogs);
  const errorLogDiagnosisByName = useAdminStore(
    (s) => s.errorLogDiagnosisByName,
  );
  const requestLogDiagnosisById = useAdminStore(
    (s) => s.requestLogDiagnosisById,
  );
  const loadErrorLog = useAdminStore((s) => s.loadErrorLog);
  const loadRequestLog = useAdminStore((s) => s.loadRequestLog);

  const [activeTab, setActiveTab] = useState<"main" | "errors">("main");
  const [autoPoll, setAutoPoll] = useState(false);
  const [keyword, setKeyword] = useState("");
  const [levelFilter, setLevelFilter] = useState<LogLevelFilter>("all");
  const [requestIdInput, setRequestIdInput] = useState("");
  const [selectedDiagnosis, setSelectedDiagnosis] =
    useState<SelectedDiagnosisTarget | null>(null);

  const logScrollRef = useRef<HTMLDivElement | null>(null);

  // Auto-polling runs strictly while Admin -> Logs -> Main tab is visible and unpaused.
  useEffect(() => {
    if (
      !isVisible ||
      activeTab !== "main" ||
      !autoPoll ||
      logsState.paused
    ) {
      return;
    }
    const timer = window.setInterval(() => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") {
        return;
      }
      void loadLogs();
    }, 3000);
    return () => window.clearInterval(timer);
  }, [activeTab, autoPoll, isVisible, loadLogs, logsState.paused]);

  const filteredLines = useMemo(() => {
    const q = keyword.trim().toLowerCase();
    return logsState.lines
      .map((line, index) => ({
        lineNumber: index + 1,
        text: line,
        level: detectLogLevel(line),
      }))
      .filter((item) => {
        if (levelFilter !== "all" && item.level !== levelFilter) {
          return false;
        }
        if (q && !item.text.toLowerCase().includes(q)) {
          return false;
        }
        return true;
      });
  }, [keyword, levelFilter, logsState.lines]);

  const rowVirtualizer = useVirtualizer({
    count: filteredLines.length,
    getScrollElement: () => logScrollRef.current,
    estimateSize: () => 32,
    overscan: 12,
    initialRect: { width: 960, height: 420 },
  });

  const virtualRows = rowVirtualizer.getVirtualItems();

  const activeDiagnosisEntry =
    selectedDiagnosis?.kind === "file"
      ? errorLogDiagnosisByName[selectedDiagnosis.key]
      : selectedDiagnosis?.kind === "request"
        ? requestLogDiagnosisById[selectedDiagnosis.key]
        : undefined;

  const handleLookupRequestId = () => {
    const trimmed = requestIdInput.trim();
    if (!trimmed) return;
    setSelectedDiagnosis({ kind: "request", key: trimmed });
    void loadRequestLog(trimmed, true);
  };

  return (
    <div className="space-y-4" data-testid="admin-logs-section">
      <SectionErrorBanner sectionErrors={sectionErrors} keys={["errorLogs"]} />

      <Tabs
        value={activeTab}
        onValueChange={(v) => setActiveTab(v as "main" | "errors")}
      >
        <TabsList>
          <TabsTrigger value="main" data-testid="admin-logs-tab-main">
            主日志流 ({logsState.lines.length})
          </TabsTrigger>
          <TabsTrigger value="errors" data-testid="admin-logs-tab-errors">
            错误请求档案 ({errorLogs.length})
          </TabsTrigger>
        </TabsList>

        <TabsContent value="main" data-testid="admin-logs-main" className="space-y-3">
          {/* Stream Controls Toolbar */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <SegmentedControl
                ariaLabel="日志级别筛选"
                layoutId="admin-logs-level-filter"
                options={LEVEL_OPTIONS}
                value={levelFilter}
                onValueChange={(next) => {
                  setLevelFilter(next);
                  rowVirtualizer.scrollToIndex(0);
                }}
              />

              <div className="relative w-52 sm:w-64">
                <Search
                  className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted"
                  aria-hidden="true"
                />
                <Input
                  uiSize="sm"
                  type="search"
                  aria-label="筛选日志关键字"
                  placeholder="过滤路径、状态码或时间…"
                  data-testid="admin-logs-filter-input"
                  value={keyword}
                  onChange={(e) => {
                    setKeyword(e.target.value);
                    rowVirtualizer.scrollToIndex(0);
                  }}
                  className="pl-7 pr-7"
                />
                {keyword ? (
                  <button
                    type="button"
                    aria-label="清空日志关键字"
                    onClick={() => setKeyword("")}
                    className="absolute top-1/2 right-1.5 inline-flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-xs text-ink-muted hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                  >
                    <X className="h-3 w-3" aria-hidden="true" />
                  </button>
                ) : null}
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              <Button
                variant="secondary"
                size="xs"
                disabled={logsState.loading}
                data-testid="admin-logs-pull-btn"
                onClick={() => void loadLogs()}
              >
                <RefreshCw
                  className={cn("h-3 w-3", logsState.loading && "animate-spin")}
                  aria-hidden="true"
                />
                拉取最新
              </Button>

              <Button
                variant={autoPoll && !logsState.paused ? "primary" : "outline"}
                size="xs"
                data-testid="admin-logs-poll-toggle"
                onClick={() => {
                  if (!autoPoll) {
                    setAutoPoll(true);
                    setLogsPaused(false);
                  } else {
                    const nextPaused = !logsState.paused;
                    setLogsPaused(nextPaused);
                    if (nextPaused) {
                      setAutoPoll(false);
                    }
                  }
                }}
              >
                {autoPoll && !logsState.paused ? (
                  <>
                    <Pause className="h-3 w-3" aria-hidden="true" />
                    暂停轮询
                  </>
                ) : (
                  <>
                    <Play className="h-3 w-3" aria-hidden="true" />
                    开启自动轮询
                  </>
                )}
              </Button>

              <Button
                variant="outline"
                size="xs"
                disabled={filteredLines.length === 0}
                onClick={() => {
                  if (filteredLines.length > 0) {
                    rowVirtualizer.scrollToIndex(filteredLines.length - 1);
                  }
                }}
              >
                <ArrowDownToLine className="h-3 w-3" aria-hidden="true" />
                跳到底部
              </Button>

              <Button
                variant="ghost"
                size="xs"
                disabled={logsState.lines.length === 0}
                data-testid="admin-logs-clear-btn"
                onClick={clearLogsView}
              >
                <Trash2 className="h-3 w-3" aria-hidden="true" />
                清空视图
              </Button>

              {readOnlyLock ? (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span className="inline-flex">
                      <Button
                        variant="danger-outline"
                        size="xs"
                        disabled
                        data-testid="admin-logs-clear-remote-btn"
                      >
                        <Trash2 className="h-3 w-3" aria-hidden="true" />
                        清空远端日志
                      </Button>
                    </span>
                  </TooltipTrigger>
                  <TooltipContent>
                    只读保护中，请先点击「解锁编辑」
                  </TooltipContent>
                </Tooltip>
              ) : (
                <Button
                  variant="danger-outline"
                  size="xs"
                  disabled={mutating}
                  data-testid="admin-logs-clear-remote-btn"
                  onClick={() => void clearRemoteLogs()}
                >
                  <Trash2 className="h-3 w-3" aria-hidden="true" />
                  清空远端日志
                </Button>
              )}
            </div>
          </div>

          {logsState.cursorReset ? (
            <Notice
              tone="warn"
              data-testid="admin-logs-cursor-reset"
              title="检测到服务端日志文件已轮转"
            >
              服务端旧日志文件已归档，当前视图已自动切换到最新日志流。
            </Notice>
          ) : null}

          {logsState.error ? (
            <Notice tone="danger">{logsState.error}</Notice>
          ) : null}

          {/* Virtualized Log Stream Viewport */}
          <div className="overflow-hidden rounded-md border border-line bg-sunken shadow-raised">
            <div className="flex items-center justify-between border-b border-line bg-surface px-3.5 py-2 text-caption text-ink-muted metric-num">
              <span>
                缓冲区 {logsState.lines.length} 行 · 过滤匹配 {filteredLines.length} 行
                {logsState.lineCount > 0
                  ? ` · 最近批次服务端返回 ${logsState.lineCount} 行`
                  : ""}
              </span>
              <span>
                日志正文已自动隐藏敏感参数与私有路径
              </span>
            </div>

            <div
              ref={logScrollRef}
              data-testid="admin-logs-viewport"
              className="relative h-[26rem] overflow-y-auto"
            >
              {filteredLines.length === 0 ? (
                <div className="flex h-full items-center justify-center px-4 text-meta text-ink-muted">
                  {logsState.loading
                    ? "正在拉取服务端日志…"
                    : logsState.lines.length === 0
                      ? "当前视图暂无日志记录，点击「拉取最新」即可从服务端获取。"
                      : "当前筛选条件下没有匹配的日志行。"}
                </div>
              ) : (
                <div
                  style={{
                    height: `${rowVirtualizer.getTotalSize()}px`,
                    width: "100%",
                    position: "relative",
                  }}
                >
                  {virtualRows.map((virtualRow) => {
                    const item = filteredLines[virtualRow.index];
                    if (!item) return null;
                    return (
                      <div
                        key={item.lineNumber}
                        data-log-line={item.lineNumber}
                        style={{
                          position: "absolute",
                          top: 0,
                          left: 0,
                          width: "100%",
                          height: `${virtualRow.size}px`,
                          transform: `translateY(${virtualRow.start}px)`,
                        }}
                        className={cn(
                          "grid grid-cols-[3.5rem_4.5rem_1fr] items-center gap-2 border-b border-line-hairline px-3.5 text-caption hover:bg-hover/45",
                          item.level === "ERROR" && "bg-danger-bg/35",
                        )}
                      >
                        <span className="text-right text-ink-faint metric-num">
                          #{item.lineNumber}
                        </span>
                        <span>
                          <Badge tone={levelBadgeTone(item.level)}>
                            {item.level}
                          </Badge>
                        </span>
                        <MonoText
                          className="truncate text-caption text-ink"
                          title={item.text}
                        >
                          {item.text}
                        </MonoText>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
        </TabsContent>

        <TabsContent
          value="errors"
          data-testid="admin-logs-errors"
          className="space-y-4"
        >
          {/* Request ID Direct Lookup */}
          <Card>
            <CardHeader className="py-3">
              <div>
                <CardTitle className="text-body">按请求 ID 查询详情</CardTitle>
                <CardDescription>
                  输入请求 ID 查看该次请求的脱敏请求头与状态摘要（不包含原始正文内容）
                </CardDescription>
              </div>
            </CardHeader>
            <CardContent className="py-3">
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  handleLookupRequestId();
                }}
                className="flex flex-wrap items-center gap-2"
              >
                <div className="min-w-[16rem] flex-1">
                  <Input
                    uiSize="sm"
                    aria-label="输入请求 ID 查询错误记录"
                    placeholder="输入请求 ID（例如 req-20261130-01）…"
                    data-testid="admin-request-id-input"
                    value={requestIdInput}
                    onChange={(e) => setRequestIdInput(e.target.value)}
                  />
                </div>
                <Button
                  type="submit"
                  variant="primary"
                  size="sm"
                  disabled={!requestIdInput.trim()}
                  data-testid="admin-request-id-btn"
                >
                  <Search className="h-3.5 w-3.5" aria-hidden="true" />
                  按 ID 查询
                </Button>
              </form>
            </CardContent>
          </Card>

          {/* Master-Detail: Error Log Files + Structured Diagnosis Panel */}
          <div className="grid gap-4 lg:grid-cols-[20rem_1fr]">
            <Card className="overflow-hidden">
              <CardHeader className="py-3">
                <CardTitle className="text-body">
                  错误请求归档 ({errorLogs.length})
                </CardTitle>
              </CardHeader>
              <CardContent className="max-h-[26rem] overflow-y-auto p-0">
                {errorLogs.length === 0 ? (
                  <EmptyState
                    icon={<FileWarning className="h-5 w-5" />}
                    title="暂无错误日志文件"
                    description="服务端暂未记录错误请求日志。"
                  />
                ) : (
                  <div className="divide-y divide-line">
                    {errorLogs.map((file) => {
                      const isSelected =
                        selectedDiagnosis?.kind === "file" &&
                        selectedDiagnosis.key === file.name;
                      return (
                        <button
                          key={file.name}
                          type="button"
                          data-testid={`admin-error-log-item-${file.name}`}
                          onClick={() => {
                            setSelectedDiagnosis({
                              kind: "file",
                              key: file.name,
                            });
                            void loadErrorLog(file.name);
                          }}
                          className={cn(
                            "flex w-full flex-col gap-1 px-4 py-2.5 text-left transition-colors duration-[var(--dur-instant)] hover:bg-hover/55 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus-ring",
                            isSelected && "bg-subtle",
                          )}
                        >
                          <MonoText className="truncate text-caption font-semibold text-ink">
                            {file.name}
                          </MonoText>
                          <div className="flex items-center justify-between text-caption text-ink-muted metric-num">
                            <span>{formatByteSize(file.size)}</span>
                            <span>{formatAdminTimestamp(file.modified)}</span>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </CardContent>
            </Card>

            <Card data-testid="admin-error-diagnosis-panel">
              <CardHeader className="py-3.5">
                <div>
                  <CardTitle className="text-body">
                    {selectedDiagnosis
                      ? `错误详情 · ${selectedDiagnosis.key}`
                      : "错误请求详情"}
                  </CardTitle>
                  <CardDescription>
                    仅展示公开元数据、脱敏请求头与响应状态，不包含原始请求与响应正文
                  </CardDescription>
                </div>
                {activeDiagnosisEntry?.data?.status ? (
                  <Badge
                    tone={
                      activeDiagnosisEntry.data.status >= 400 ? "danger" : "ok"
                    }
                  >
                    状态 {activeDiagnosisEntry.data.status}
                    {activeDiagnosisEntry.data.errorSummary
                      ? ` · ${activeDiagnosisEntry.data.errorSummary}`
                      : ""}
                  </Badge>
                ) : null}
              </CardHeader>

              <CardContent className="space-y-4 py-3.5">
                {!selectedDiagnosis ? (
                  <p className="text-meta text-ink-muted">
                    从左侧选择一条错误日志，或在上方输入请求 ID 查看脱敏详情。
                  </p>
                ) : activeDiagnosisEntry?.loading &&
                  !activeDiagnosisEntry.data ? (
                  <p className="text-meta text-ink-secondary">
                    正在读取错误详情…
                  </p>
                ) : activeDiagnosisEntry?.error ? (
                  <Notice tone="danger">{activeDiagnosisEntry.error}</Notice>
                ) : activeDiagnosisEntry?.data ? (
                  <>
                    {activeDiagnosisEntry.data.truncated ? (
                      <Notice
                        tone="warn"
                        data-testid="admin-diagnosis-truncated"
                        title="日志内容已截断"
                      >
                        该错误记录超过 2 MB 安全读取上限，仅展示头部摘要内容。
                      </Notice>
                    ) : null}

                    <div className="space-y-2">
                      <h4 className="text-meta font-semibold text-ink-secondary">
                        请求基础信息
                      </h4>
                      {Object.keys(activeDiagnosisEntry.data.requestInfo)
                        .length === 0 ? (
                        <p className="text-caption text-ink-muted">
                          暂无请求基础信息。
                        </p>
                      ) : (
                        <dl className="divide-y divide-line rounded-md border border-line bg-canvas px-3.5">
                          {Object.entries(
                            activeDiagnosisEntry.data.requestInfo,
                          ).map(([k, v]) => (
                            <AdminKvRow key={k} label={k} mono>
                              {v}
                            </AdminKvRow>
                          ))}
                        </dl>
                      )}
                    </div>

                    <div className="space-y-2">
                      <h4 className="text-meta font-semibold text-ink-secondary">
                        脱敏请求头
                      </h4>
                      {Object.keys(activeDiagnosisEntry.data.headers).length ===
                      0 ? (
                        <p className="text-caption text-ink-muted">
                          未记录请求头字段。
                        </p>
                      ) : (
                        <dl className="divide-y divide-line rounded-md border border-line bg-canvas px-3.5">
                          {Object.entries(
                            activeDiagnosisEntry.data.headers,
                          ).map(([k, v]) => (
                            <AdminKvRow
                              key={k}
                              label={<MonoText className="text-caption">{k}</MonoText>}
                              mono
                            >
                              {v}
                            </AdminKvRow>
                          ))}
                        </dl>
                      )}
                    </div>
                  </>
                ) : null}
              </CardContent>
            </Card>
          </div>
        </TabsContent>
      </Tabs>
    </div>
  );
}
