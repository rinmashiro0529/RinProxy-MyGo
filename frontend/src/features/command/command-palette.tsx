import * as DialogPrimitive from "@radix-ui/react-dialog";
import {
  Activity,
  ChevronRight,
  FileText,
  Gauge,
  GitBranch,
  History,
  Keyboard,
  KeyRound,
  Lock,
  LockOpen,
  MessageSquarePlus,
  MessageSquareText,
  Palette,
  PanelLeft,
  RefreshCw,
  Search,
  Server,
  ServerCog,
  Settings,
  Wrench,
} from "lucide-react";
import {
  type KeyboardEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useState,
} from "react";
import { ProviderIcon } from "@/components/provider-icon";
import { Input } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { formatFriendlyModelName } from "@/features/chat/model-picker";
import {
  cycleThemeMode,
  openChatConversation,
  openSettingsSection,
  startNewConversation,
  syncAllQuotas,
  THEME_MODE_LABELS,
  toggleAdminReadOnlyLock,
} from "@/features/command/app-actions";
import { fuzzyFilter } from "@/lib/fuzzy";
import { shortcutLabel } from "@/lib/shortcuts";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import { useChatStore } from "@/stores/chat-store";
import {
  SETTINGS_SECTION_LABELS,
  type SettingsSection,
  useNavigationStore,
} from "@/stores/navigation-store";

type CommandGroupId = "recent" | "actions" | "conversations" | "models";

interface CommandItem {
  readonly id: string;
  readonly group: Exclude<CommandGroupId, "recent">;
  readonly label: string;
  readonly hint?: string;
  readonly keywords: readonly string[];
  readonly icon: ReactNode;
  readonly shortcut?: string;
  readonly skipRecent?: boolean;
  readonly run: () => void;
}

const GROUP_LABELS: Readonly<Record<CommandGroupId, string>> = {
  recent: "最近使用",
  actions: "操作",
  conversations: "对话",
  models: "模型",
};

const GROUP_ORDER: readonly CommandGroupId[] = [
  "recent",
  "actions",
  "conversations",
  "models",
];
const RECENT_COMMAND_LIMIT = 5;
const RECENT_CONVERSATION_LIMIT = 6;
const MODEL_LIMIT = 12;
const SEARCH_DEBOUNCE_MS = 150;

const SETTINGS_SECTIONS = Object.keys(SETTINGS_SECTION_LABELS) as SettingsSection[];

const ICON_CLASS = "h-4 w-4 shrink-0 text-ink-muted";

/** Session-only recent command ids (never written to Web Storage). */
let recentCommandIds: string[] = [];

function recordRecentCommand(id: string): void {
  recentCommandIds = [id, ...recentCommandIds.filter((existing) => existing !== id)].slice(
    0,
    RECENT_COMMAND_LIMIT,
  );
}

export function getRecentCommandIds(): readonly string[] {
  return recentCommandIds;
}

export function resetCommandPaletteHistoryForTest(): void {
  recentCommandIds = [];
}

function useActionCatalog(
  onExpandSettings: () => void,
  onExpandConsoleSubPages: () => void,
): {
  coreActions: CommandItem[];
  consoleSubActions: CommandItem[];
  settingsActions: CommandItem[];
  expandConsoleItem: CommandItem;
  expandSettingsItem: CommandItem;
} {
  const themeMode = useNavigationStore((s) => s.themeMode);
  const chatSidebarOpen = useNavigationStore((s) => s.chatSidebarOpen);
  const readOnlyLock = useAdminStore((s) => s.snapshot.readOnlyLock);
  const setWorkspace = useNavigationStore((s) => s.setWorkspace);
  const setNexusCabin = useNavigationStore((s) => s.setNexusCabin);
  const openUsageAndLogs = useNavigationStore((s) => s.openUsageAndLogs);
  const openLocalProxy = useNavigationStore((s) => s.openLocalProxy);
  const openServerManage = useNavigationStore((s) => s.openServerManage);
  const toggleChatSidebar = useNavigationStore((s) => s.toggleChatSidebar);
  const setShortcutsHelpOpen = useNavigationStore((s) => s.setShortcutsHelpOpen);
  const setCommandPaletteOpen = useNavigationStore((s) => s.setCommandPaletteOpen);

  return useMemo(() => {
    const coreActions: CommandItem[] = [
      {
        id: "action:new-conversation",
        group: "actions",
        label: "新建对话",
        keywords: ["new chat", "conversation", "xinjian", "duihua"],
        icon: <MessageSquarePlus className={ICON_CLASS} aria-hidden="true" />,
        shortcut: shortcutLabel("newConversation"),
        run: startNewConversation,
      },
      {
        id: "action:sync-quotas",
        group: "actions",
        label: "同步额度",
        keywords: ["sync quota refresh", "刷新", "edu"],
        icon: <RefreshCw className={ICON_CLASS} aria-hidden="true" />,
        run: syncAllQuotas,
      },
      {
        id: "action:go-chat",
        group: "actions",
        label: "前往对话",
        keywords: ["go chat", "workspace", "对话", "qianwang"],
        icon: <MessageSquareText className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          setWorkspace("chat");
        },
      },
      {
        id: "action:go-quotas",
        group: "actions",
        label: "前往额度与账号",
        keywords: ["go quotas", "accounts", "额度与账号", "额度", "账号", "qianwang"],
        icon: <Gauge className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          setNexusCabin("pool");
        },
      },
      {
        id: "action:go-usage",
        group: "actions",
        label: "前往用量与日志",
        keywords: ["go usage", "logs", "用量与日志", "用量", "统计", "费用", "日志", "qianwang"],
        icon: <Activity className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openUsageAndLogs("overview");
        },
      },
      {
        id: "action:go-local-proxy",
        group: "actions",
        label: "前往本机代理",
        keywords: ["local proxy", "routing", "本机代理", "路由", "代理", "qianwang"],
        icon: <GitBranch className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openLocalProxy("quickstart");
        },
      },
      {
        id: "action:go-server-manage",
        group: "actions",
        label: "前往服务管理",
        keywords: ["server manage", "cpa", "服务管理", "控制台", "qianwang"],
        icon: <Server className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openServerManage("overview");
        },
      },
      {
        id: "action:admin-toggle-lock",
        group: "actions",
        label: "切换编辑保护锁",
        hint: readOnlyLock ? "当前：只读保护中" : "当前：已允许编辑",
        keywords: ["readonly", "lock", "编辑保护锁", "只读保护"],
        icon: readOnlyLock ? (
          <Lock className={ICON_CLASS} aria-hidden="true" />
        ) : (
          <LockOpen className={ICON_CLASS} aria-hidden="true" />
        ),
        run: toggleAdminReadOnlyLock,
      },
      {
        id: "action:toggle-sidebar",
        group: "actions",
        label: "展开/收起侧栏",
        hint: chatSidebarOpen ? "当前：已展开" : "当前：已收起",
        keywords: ["sidebar", "toggle", "展开侧栏", "收起侧栏", "侧边栏", "对话列表"],
        icon: <PanelLeft className={ICON_CLASS} aria-hidden="true" />,
        shortcut: shortcutLabel("toggleChatSidebar"),
        run: () => {
          toggleChatSidebar();
          setCommandPaletteOpen(false);
        },
      },
      {
        id: "action:cycle-theme",
        group: "actions",
        label: "切换主题",
        hint: `当前：${THEME_MODE_LABELS[themeMode]}`,
        keywords: ["theme dark light", "外观", "深色", "浅色"],
        icon: <Palette className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          cycleThemeMode();
          setCommandPaletteOpen(false);
        },
      },
      {
        id: "action:shortcuts-help",
        group: "actions",
        label: "查看快捷键",
        keywords: ["shortcuts keyboard help", "快捷键"],
        icon: <Keyboard className={ICON_CLASS} aria-hidden="true" />,
        shortcut: shortcutLabel("shortcutsHelp"),
        run: () => {
          setCommandPaletteOpen(false);
          setShortcutsHelpOpen(true);
        },
      },
    ];

    const consoleSubActions: CommandItem[] = [
      {
        id: "action:sub:logs",
        group: "actions",
        label: "查看服务日志",
        hint: "用量与日志",
        keywords: ["logs", "服务日志", "用量与日志", "rizhi"],
        icon: <FileText className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openUsageAndLogs("logs");
        },
      },
      {
        id: "action:sub:routing",
        group: "actions",
        label: "管理本机路由规则",
        hint: "本机代理",
        keywords: ["routing", "路由规则", "本机代理", "luyou"],
        icon: <GitBranch className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openLocalProxy("routing");
        },
      },
      {
        id: "action:sub:mcp",
        group: "actions",
        label: "管理本地 MCP 工具",
        hint: "本机代理",
        keywords: ["mcp", "tools", "本地工具", "本机代理"],
        icon: <Wrench className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openLocalProxy("mcp");
        },
      },
      {
        id: "action:sub:providers",
        group: "actions",
        label: "管理模型渠道",
        hint: "服务管理",
        keywords: ["providers", "模型渠道", "服务管理", "qudao"],
        icon: <Server className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openServerManage("providers");
        },
      },
      {
        id: "action:sub:client-keys",
        group: "actions",
        label: "管理客户端调用密钥",
        hint: "服务管理",
        keywords: ["client keys", "api keys", "客户端调用密钥", "对话调用密钥", "服务管理"],
        icon: <KeyRound className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openServerManage("client-keys");
        },
      },
      {
        id: "action:sub:config",
        group: "actions",
        label: "修改服务端运行设置",
        hint: "服务管理",
        keywords: ["config", "服务端运行配置", "服务管理"],
        icon: <ServerCog className={ICON_CLASS} aria-hidden="true" />,
        run: () => {
          setCommandPaletteOpen(false);
          openServerManage("config");
        },
      },
    ];

    const settingsActions: CommandItem[] = SETTINGS_SECTIONS.map<CommandItem>((section) => ({
      id: `action:settings:${section}`,
      group: "actions",
      label: `打开设置：${SETTINGS_SECTION_LABELS[section]}`,
      keywords: ["settings", "设置", section, SETTINGS_SECTION_LABELS[section]],
      icon: <Settings className={ICON_CLASS} aria-hidden="true" />,
      shortcut: section === "connection" ? shortcutLabel("openSettings") : undefined,
      run: () => openSettingsSection(section),
    }));

    const expandConsoleItem: CommandItem = {
      id: "action:expand-admin",
      group: "actions",
      label: "打开控制台子页…",
      hint: "展开 6 个子页",
      keywords: [],
      icon: <ServerCog className={ICON_CLASS} aria-hidden="true" />,
      skipRecent: true,
      run: onExpandConsoleSubPages,
    };

    const expandSettingsItem: CommandItem = {
      id: "action:expand-settings",
      group: "actions",
      label: "打开设置…",
      hint: "展开 7 个分区",
      keywords: [],
      icon: <Settings className={ICON_CLASS} aria-hidden="true" />,
      shortcut: shortcutLabel("openSettings"),
      skipRecent: true,
      run: onExpandSettings,
    };

    return {
      coreActions,
      consoleSubActions,
      settingsActions,
      expandConsoleItem,
      expandSettingsItem,
    };
  }, [
    chatSidebarOpen,
    onExpandConsoleSubPages,
    onExpandSettings,
    openLocalProxy,
    openServerManage,
    openUsageAndLogs,
    readOnlyLock,
    setCommandPaletteOpen,
    setNexusCabin,
    setShortcutsHelpOpen,
    setWorkspace,
    themeMode,
    toggleChatSidebar,
  ]);
}

/** Conversation titles only: FTS ids come from Core via pure query; sidebar search state stays untouched. */
function useConversationItems(
  query: string,
  ftsMatchedIds: readonly string[],
): { visible: CommandItem[]; allById: ReadonlyMap<string, CommandItem> } {
  const summaries = useChatStore((s) => s.summaries);

  return useMemo(() => {
    const trimmed = query.trim();
    const toItem = (id: string, title: string): CommandItem => ({
      id: `conversation:${id}`,
      group: "conversations",
      label: title || "未命名对话",
      keywords: [],
      icon: <MessageSquareText className={ICON_CLASS} aria-hidden="true" />,
      run: () => openChatConversation(id),
    });

    const allById = new Map<string, CommandItem>();
    for (const s of summaries) {
      const item = toItem(s.id, s.title);
      allById.set(item.id, item);
    }

    if (!trimmed) {
      return {
        visible: summaries
          .slice(0, RECENT_CONVERSATION_LIMIT)
          .map((s) => allById.get(`conversation:${s.id}`)!),
        allById,
      };
    }

    const byTitle = fuzzyFilter(summaries, trimmed, (s) => [s.title]);
    const seen = new Set<string>();
    const ordered = [
      ...byTitle,
      ...ftsMatchedIds
        .map((id) => summaries.find((s) => s.id === id))
        .filter((s): s is NonNullable<typeof s> => Boolean(s)),
    ].filter((s) => (seen.has(s.id) ? false : (seen.add(s.id), true)));

    return {
      visible: ordered.map((s) => allById.get(`conversation:${s.id}`)!),
      allById,
    };
  }, [query, summaries, ftsMatchedIds]);
}

function useModelItems(query: string): {
  visible: CommandItem[];
  allById: ReadonlyMap<string, CommandItem>;
} {
  const inferenceState = useChatStore((s) => s.inferenceState);
  const selectModel = useChatStore((s) => s.selectModel);
  const setCommandPaletteOpen = useNavigationStore((s) => s.setCommandPaletteOpen);

  return useMemo(() => {
    const allById = new Map<string, CommandItem>();
    if (!inferenceState.bound) {
      return { visible: [], allById };
    }
    const effort = inferenceState.effort || "automatic";
    const items = inferenceState.models.map<CommandItem>((model) => {
      const friendlyName = formatFriendlyModelName(model.id) || model.id;
      const isCurrent = model.id === inferenceState.modelId;
      const hasDistinctId = friendlyName !== model.id;
      const hint = hasDistinctId
        ? isCurrent
          ? `${model.id} · 当前模型`
          : model.id
        : isCurrent
          ? "当前模型"
          : model.owned_by || undefined;
      const item: CommandItem = {
        id: `model:${model.id}`,
        group: "models",
        label: friendlyName,
        hint,
        keywords: [model.id, friendlyName, model.owned_by ?? "", "model 模型"],
        icon: <ProviderIcon provider={model.owned_by} modelId={model.id} size="xs" />,
        run: () => {
          setCommandPaletteOpen(false);
          void selectModel(model.id, effort);
        },
      };
      allById.set(item.id, item);
      return item;
    });
    return {
      visible: fuzzyFilter(items, query, (item) => [item.label, ...item.keywords]).slice(
        0,
        MODEL_LIMIT,
      ),
      allById,
    };
  }, [inferenceState, query, selectModel, setCommandPaletteOpen]);
}

function CommandPaletteBody() {
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const [consoleSubExpanded, setConsoleSubExpanded] = useState(false);
  const [settingsExpanded, setSettingsExpanded] = useState(false);
  const [ftsState, setFtsState] = useState<{ query: string; ids: string[] }>({
    query: "",
    ids: [],
  });
  const listboxId = useId();

  const chatHostAvailable = useChatStore((s) => s.chatHostAvailable);
  const trimmed = query.trim();

  const handleExpandConsoleSubPages = useCallback(() => {
    setConsoleSubExpanded(true);
  }, []);

  const handleExpandSettings = useCallback(() => {
    setSettingsExpanded(true);
  }, []);

  const {
    coreActions,
    consoleSubActions,
    settingsActions,
    expandConsoleItem,
    expandSettingsItem,
  } = useActionCatalog(handleExpandSettings, handleExpandConsoleSubPages);

  // Pure FTS lookup via Core: never touches `chat-store.searchQuery` or background sidebar filtering (LNK-02).
  useEffect(() => {
    if (!trimmed || !chatHostAvailable) {
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(() => {
      void useChatStore
        .getState()
        .queryConversationIdsOnly(trimmed)
        .then((ids) => {
          if (!cancelled) {
            setFtsState({ query: trimmed, ids });
          }
        })
        .catch(() => {
          if (!cancelled) {
            setFtsState({ query: trimmed, ids: [] });
          }
        });
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [trimmed, chatHostAvailable]);

  const effectiveFtsIds = ftsState.query === trimmed ? ftsState.ids : [];
  const conversations = useConversationItems(query, effectiveFtsIds);
  const models = useModelItems(query);

  const visibleActions = useMemo(() => {
    if (!trimmed) {
      const shortcutsHelp = coreActions[coreActions.length - 1]!;
      const leading = coreActions.slice(0, -1);
      const consoleSlice = consoleSubExpanded ? consoleSubActions : [expandConsoleItem];
      const settingsSlice = settingsExpanded
        ? settingsActions
        : [expandSettingsItem];
      return [...leading, ...consoleSlice, ...settingsSlice, shortcutsHelp];
    }
    const searchable = [...coreActions, ...consoleSubActions, ...settingsActions];
    return fuzzyFilter(searchable, query, (item) => [item.label, ...item.keywords]);
  }, [
    consoleSubActions,
    consoleSubExpanded,
    coreActions,
    expandConsoleItem,
    expandSettingsItem,
    query,
    settingsActions,
    settingsExpanded,
    trimmed,
  ]);

  const recentItems = useMemo(() => {
    if (trimmed || recentCommandIds.length === 0) {
      return [];
    }
    const actionMap = new Map<string, CommandItem>();
    for (const item of coreActions) actionMap.set(item.id, item);
    for (const item of consoleSubActions) actionMap.set(item.id, item);
    for (const item of settingsActions) actionMap.set(item.id, item);

    const resolved: CommandItem[] = [];
    for (const id of recentCommandIds) {
      const found =
        actionMap.get(id) ?? conversations.allById.get(id) ?? models.allById.get(id);
      if (found) {
        resolved.push(found);
      }
    }
    return resolved;
  }, [
    consoleSubActions,
    conversations.allById,
    coreActions,
    models.allById,
    settingsActions,
    trimmed,
  ]);

  const groups = useMemo(() => {
    const recentIdSet = new Set(recentItems.map((item) => item.id));
    const dedupeIfDefault = (items: CommandItem[]) =>
      trimmed ? items : items.filter((item) => !recentIdSet.has(item.id));

    return GROUP_ORDER.map((group) => ({
      group,
      items:
        group === "recent"
          ? recentItems
          : group === "actions"
            ? dedupeIfDefault(visibleActions)
            : group === "conversations"
              ? dedupeIfDefault(conversations.visible)
              : dedupeIfDefault(models.visible),
    })).filter((entry) => entry.items.length > 0);
  }, [conversations.visible, models.visible, recentItems, trimmed, visibleActions]);

  const flatItems = useMemo(() => groups.flatMap((g) => g.items), [groups]);
  const clampedIndex = Math.min(activeIndex, Math.max(flatItems.length - 1, 0));
  const activeItem = flatItems[clampedIndex];
  const optionId = (item: CommandItem) => `${listboxId}-${item.id}`;

  const executeItem = useCallback((item: CommandItem) => {
    if (!item.skipRecent) {
      recordRecentCommand(item.id);
    }
    item.run();
  }, []);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  useEffect(() => {
    if (!activeItem) return;
    const el = document.getElementById(optionId(activeItem));
    el?.scrollIntoView?.({ block: "nearest" });
  });

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.keyCode === 229) {
      return;
    }
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setActiveIndex((i) => (flatItems.length ? (i + 1) % flatItems.length : 0));
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex((i) =>
        flatItems.length ? (i - 1 + flatItems.length) % flatItems.length : 0,
      );
    } else if (event.key === "Enter") {
      event.preventDefault();
      if (activeItem) {
        executeItem(activeItem);
      }
    }
  };

  return (
    <>
      <div className="flex items-center gap-2.5 border-b border-line px-3.5">
        <Search className="h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
        <Input
          type="text"
          role="combobox"
          aria-label="搜索命令、对话或模型"
          aria-expanded={true}
          aria-controls={listboxId}
          aria-activedescendant={activeItem ? optionId(activeItem) : undefined}
          aria-autocomplete="list"
          autoComplete="off"
          spellCheck={false}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={handleKeyDown}
          placeholder="搜索操作、对话或模型…"
          data-testid="command-palette-input"
          className="h-12 border-0 bg-transparent px-0 text-body shadow-none hover:border-transparent focus-visible:border-transparent focus-visible:ring-0"
        />
        <Kbd>Esc</Kbd>
      </div>

      <div
        id={listboxId}
        role="listbox"
        aria-label="命令结果"
        className="max-h-96 overflow-y-auto p-1.5"
      >
        {groups.length === 0 ? (
          <div
            data-testid="command-palette-empty"
            className="px-3 py-8 text-center text-control text-ink-muted"
          >
            没有匹配的结果
          </div>
        ) : (
          groups.map(({ group, items }) => (
            <div key={group} role="group" aria-label={GROUP_LABELS[group]} className="py-1">
              <div
                className="flex items-center gap-1.5 px-2.5 pb-1 pt-1.5 text-caption font-medium text-ink-muted"
                aria-hidden="true"
              >
                {group === "recent" ? (
                  <History className="h-3 w-3 shrink-0" aria-hidden="true" />
                ) : null}
                <span>{GROUP_LABELS[group]}</span>
              </div>
              {items.map((item) => {
                const selected = item === activeItem;
                return (
                  <div
                    key={item.id}
                    id={optionId(item)}
                    role="option"
                    aria-selected={selected}
                    data-testid={`command-item-${item.id}`}
                    onMouseMove={() => {
                      const idx = flatItems.indexOf(item);
                      if (idx !== clampedIndex) setActiveIndex(idx);
                    }}
                    onClick={() => executeItem(item)}
                    className={cn(
                      "flex select-none items-center gap-2.5 rounded-sm px-2.5 py-2 text-control text-ink transition-colors duration-[var(--dur-instant)]",
                      selected && "bg-hover",
                    )}
                  >
                    {item.icon}
                    <span className="min-w-0 flex-1 truncate">{item.label}</span>
                    {item.hint ? (
                      <span className="shrink-0 text-meta text-ink-muted">{item.hint}</span>
                    ) : null}
                    {item.id === "action:expand-settings" ||
                    item.id === "action:expand-admin" ? (
                      <ChevronRight className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
                    ) : null}
                    {item.shortcut ? <Kbd>{item.shortcut}</Kbd> : null}
                  </div>
                );
              })}
            </div>
          ))
        )}
      </div>
    </>
  );
}

/** `Ctrl+K` command palette on Radix Dialog (no `cmdk`). */
export function CommandPalette() {
  const open = useNavigationStore((s) => s.commandPaletteOpen);
  const setOpen = useNavigationStore((s) => s.setCommandPaletteOpen);

  return (
    <DialogPrimitive.Root open={open} onOpenChange={setOpen}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ui-overlay-motion fixed inset-0 z-40 bg-scrim" />
        <DialogPrimitive.Content
          data-testid="command-palette"
          aria-describedby={undefined}
          className="ui-dialog-motion fixed left-1/2 top-[12vh] z-50 w-[min(92vw,36rem)] -translate-x-1/2 overflow-hidden rounded-xl border border-line-strong bg-elevated text-ink shadow-modal focus:outline-none"
        >
          <DialogPrimitive.Title className="sr-only">命令面板</DialogPrimitive.Title>
          {open ? <CommandPaletteBody /> : null}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
