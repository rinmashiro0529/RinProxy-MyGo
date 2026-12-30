import {
  Globe,
  Pin,
  Plus,
  RotateCcw,
  Save,
  Sparkles,
  Trash2,
} from "lucide-react";
import { type MutableRefObject, useEffect, useRef, useState } from "react";
import type {
  ChatLibrary,
  ChatMemory,
  ChatSkill,
} from "@/bindings/system";
import { Button } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import {
  BUILTIN_DEFAULT_SKILLS,
  CHAT_SEARCH_PROVIDERS,
  normalizeSkillCommand,
  useChatStore,
} from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { toast } from "@/stores/toast-store";
import { SettingsCard } from "./settings-ui";

const NONE_SEARCH_PROVIDER = "__none__";

const PILL_CLASS =
  "inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-meta transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring";

export interface LibraryUnsavedDraftSnapshot {
  readonly draft: ChatLibrary;
  readonly newMemoryText: string;
  readonly newMemoryPinned: boolean;
  readonly newSkillCommand: string;
  readonly newSkillName: string;
  readonly newSkillTemplate: string;
}

export interface LibrarySectionProps {
  onDirtyChange?: (dirty: boolean) => void;
  unsavedSnapshotRef?: MutableRefObject<LibraryUnsavedDraftSnapshot | null>;
}

/** Copies every field so unedited memories and skills are saved back byte-for-byte. */
function cloneLibraryState(lib: ChatLibrary): ChatLibrary {
  return {
    globalRules: lib.globalRules,
    memoryEnabled: lib.memoryEnabled,
    searchProvider: lib.searchProvider,
    memories: (lib.memories ?? []).map((m) => ({ ...m })),
    skills: (lib.skills ?? []).map((s) => ({ ...s })),
  };
}

/** 设置 · 记忆与技能: global rules, fallback search provider, memories and `/` skills (C15 & LNK-08). */
export function LibrarySection({
  onDirtyChange,
  unsavedSnapshotRef,
}: LibrarySectionProps = {}) {
  const isSaving = useChatStore((s) => s.isSavingLibrary);
  const chatActionError = useChatStore((s) => s.chatActionError);
  const loadLibrary = useChatStore((s) => s.loadLibrary);
  const saveLibrary = useChatStore((s) => s.saveLibrary);

  const initialSnapshot = unsavedSnapshotRef?.current ?? null;

  const [draft, setDraft] = useState<ChatLibrary>(() =>
    cloneLibraryState(initialSnapshot ? initialSnapshot.draft : useChatStore.getState().library),
  );
  const dirtyRef = useRef(Boolean(initialSnapshot));
  const [dirty, setDirty] = useState(Boolean(initialSnapshot));
  const [localValidationError, setLocalValidationError] = useState<string | null>(null);

  const [newMemoryText, setNewMemoryText] = useState(
    () => initialSnapshot?.newMemoryText ?? "",
  );
  const [newMemoryPinned, setNewMemoryPinned] = useState(
    () => initialSnapshot?.newMemoryPinned ?? false,
  );
  const [newSkillCommand, setNewSkillCommand] = useState(
    () => initialSnapshot?.newSkillCommand ?? "",
  );
  const [newSkillName, setNewSkillName] = useState(
    () => initialSnapshot?.newSkillName ?? "",
  );
  const [newSkillTemplate, setNewSkillTemplate] = useState(
    () => initialSnapshot?.newSkillTemplate ?? "",
  );

  const markDirty = (next: boolean) => {
    dirtyRef.current = next;
    setDirty(next);
  };

  const pendingMemoryContent = newMemoryText.trim();
  const hasPendingMemory = pendingMemoryContent.length > 0;
  const pendingSkillCommand = normalizeSkillCommand(newSkillCommand);
  const pendingSkillTemplate = newSkillTemplate.trim();
  const hasCompletePendingSkill = Boolean(pendingSkillCommand && pendingSkillTemplate);
  const hasAnyPendingSkillInput = Boolean(
    newSkillCommand.trim() || newSkillName.trim() || pendingSkillTemplate,
  );
  const hasIncompletePendingSkill = hasAnyPendingSkillInput && !hasCompletePendingSkill;

  const effectiveDirty = dirty || hasPendingMemory || hasAnyPendingSkillInput;
  const canSave = dirty || hasPendingMemory || hasCompletePendingSkill;

  useEffect(() => {
    void loadLibrary().then((fresh) => {
      if (fresh && !dirtyRef.current) {
        setDraft(cloneLibraryState(fresh));
      }
    });
  }, [loadLibrary]);

  useEffect(() => {
    onDirtyChange?.(effectiveDirty);
    if (unsavedSnapshotRef) {
      unsavedSnapshotRef.current = effectiveDirty
        ? {
            draft: cloneLibraryState(draft),
            newMemoryText,
            newMemoryPinned,
            newSkillCommand,
            newSkillName,
            newSkillTemplate,
          }
        : null;
    }
  }, [
    draft,
    effectiveDirty,
    newMemoryPinned,
    newMemoryText,
    newSkillCommand,
    newSkillName,
    newSkillTemplate,
    onDirtyChange,
    unsavedSnapshotRef,
  ]);

  useEffect(() => {
    if (!effectiveDirty) {
      return;
    }
    const handleBeforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", handleBeforeUnload);
    return () => {
      window.removeEventListener("beforeunload", handleBeforeUnload);
    };
  }, [effectiveDirty]);

  // Supports synthetic `fireEvent.change(trigger, { target: { value } })` in headless tests alongside Radix Select.
  useEffect(() => {
    const el = document.getElementById("library-search-provider") as HTMLButtonElement | null;
    if (!el) {
      return;
    }
    const handleSyntheticChange = () => {
      const candidate = el.value;
      if (CHAT_SEARCH_PROVIDERS.some((p) => p.value === candidate)) {
        setLocalValidationError(null);
        markDirty(true);
        setDraft((prev) => ({ ...prev, searchProvider: candidate }));
      }
    };
    el.addEventListener("change", handleSyntheticChange);
    return () => {
      el.removeEventListener("change", handleSyntheticChange);
    };
  }, []);

  const updateDraft = (updater: (prev: ChatLibrary) => ChatLibrary) => {
    setLocalValidationError(null);
    markDirty(true);
    setDraft(updater);
  };

  const updateMemory = (idx: number, patch: Partial<ChatMemory>) =>
    updateDraft((prev) => ({
      ...prev,
      memories: prev.memories.map((item, i) => (i === idx ? { ...item, ...patch } : item)),
    }));

  const updateSkill = (idx: number, patch: Partial<ChatSkill>) =>
    updateDraft((prev) => ({
      ...prev,
      skills: prev.skills.map((item, i) => (i === idx ? { ...item, ...patch } : item)),
    }));

  const handleAddMemory = () => {
    if (!hasPendingMemory) {
      return;
    }
    const item: ChatMemory = {
      id: "",
      content: pendingMemoryContent,
      pinned: newMemoryPinned,
      enabled: true,
      createdAt: "",
    };
    updateDraft((prev) => ({ ...prev, memories: [...prev.memories, item] }));
    setNewMemoryText("");
    setNewMemoryPinned(false);
  };

  const handleAddSkill = () => {
    if (!hasCompletePendingSkill) {
      return;
    }
    const skill: ChatSkill = {
      id: "",
      command: pendingSkillCommand,
      name: newSkillName.trim() || pendingSkillCommand,
      template: pendingSkillTemplate,
      enabled: true,
    };
    updateDraft((prev) => ({ ...prev, skills: [...prev.skills, skill] }));
    setNewSkillCommand("");
    setNewSkillName("");
    setNewSkillTemplate("");
  };

  const handleSeedBuiltinSkills = () => {
    updateDraft((prev) => {
      const existing = new Set(prev.skills.map((s) => normalizeSkillCommand(s.command)));
      const additions: ChatSkill[] = BUILTIN_DEFAULT_SKILLS.filter(
        (b) => !existing.has(b.command),
      ).map((b) => ({
        id: b.command,
        command: b.command,
        name: b.title,
        template: b.template,
        enabled: true,
      }));
      return { ...prev, skills: [...prev.skills, ...additions] };
    });
  };

  const handleSave = async () => {
    if (!canSave) {
      return;
    }
    if (hasIncompletePendingSkill) {
      setLocalValidationError("新技能需要同时填写命令和提示词模板，请补全或清空后再保存");
      return;
    }
    setLocalValidationError(null);

    let nextDraft = cloneLibraryState(draft);
    if (hasPendingMemory) {
      nextDraft = {
        ...nextDraft,
        memories: [
          ...nextDraft.memories,
          {
            id: "",
            content: pendingMemoryContent,
            pinned: newMemoryPinned,
            enabled: true,
            createdAt: "",
          },
        ],
      };
    }
    if (hasCompletePendingSkill) {
      nextDraft = {
        ...nextDraft,
        skills: [
          ...nextDraft.skills,
          {
            id: "",
            command: pendingSkillCommand,
            name: newSkillName.trim() || pendingSkillCommand,
            template: pendingSkillTemplate,
            enabled: true,
          },
        ],
      };
    }

    const ok = await saveLibrary(nextDraft);
    if (ok) {
      setNewMemoryText("");
      setNewMemoryPinned(false);
      setNewSkillCommand("");
      setNewSkillName("");
      setNewSkillTemplate("");
      markDirty(false);
      if (unsavedSnapshotRef) {
        unsavedSnapshotRef.current = null;
      }
      setDraft(cloneLibraryState(useChatStore.getState().library));
      toast.success("记忆与技能已保存");
      return;
    }

    // Keep merged entries visible in the draft if Core rejected the save (e.g. duplicate command).
    if (hasPendingMemory || hasCompletePendingSkill) {
      setDraft(nextDraft);
      setNewMemoryText("");
      setNewMemoryPinned(false);
      setNewSkillCommand("");
      setNewSkillName("");
      setNewSkillTemplate("");
      markDirty(true);
    }
  };

  const handleRevert = () => {
    setLocalValidationError(null);
    setNewMemoryText("");
    setNewMemoryPinned(false);
    setNewSkillCommand("");
    setNewSkillName("");
    setNewSkillTemplate("");
    markDirty(false);
    if (unsavedSnapshotRef) {
      unsavedSnapshotRef.current = null;
    }
    setDraft(cloneLibraryState(useChatStore.getState().library));
  };

  const bannerError = localValidationError || chatActionError;

  return (
    <div data-testid="library-section" className="space-y-4 text-control">
      {bannerError ? (
        <div
          data-testid="library-error-banner"
          role="alert"
          className="rounded-sm border border-danger-line bg-danger-bg px-3 py-2 text-danger-ink"
        >
          {bannerError}
        </div>
      ) : null}

      <SettingsCard
        title="全局规则与搜索服务"
        description="全局规则对所有对话生效；联网模式、搜索链与密钥请在「联网搜索」分区管理"
        action={
          <Button
            size="xs"
            variant="outline"
            data-testid="library-open-web-settings-btn"
            onClick={() => useNavigationStore.getState().openSettings("web")}
          >
            <Globe className="h-3 w-3" aria-hidden="true" />
            前往联网搜索
          </Button>
        }
      >
        <div className="space-y-1.5">
          <label htmlFor="library-global-rules" className="block font-medium text-ink-secondary">
            全局规则
          </label>
          <Textarea
            id="library-global-rules"
            aria-label="全局对话规则"
            data-testid="library-global-rules-input"
            rows={3}
            value={draft.globalRules}
            onChange={(e) => {
              const globalRules = e.target.value;
              updateDraft((prev) => ({ ...prev, globalRules }));
            }}
            placeholder="例如：优先给出简洁准确的结论，代码块标注完整语言名称…"
          />
        </div>
        <div className="space-y-1.5">
          <label
            htmlFor="library-search-provider"
            className="block font-medium text-ink-secondary"
          >
            默认联网搜索服务
          </label>
          <Select
            value={draft.searchProvider || NONE_SEARCH_PROVIDER}
            onValueChange={(val) => {
              const searchProvider = val === NONE_SEARCH_PROVIDER ? "" : val;
              updateDraft((prev) => ({ ...prev, searchProvider }));
            }}
          >
            <SelectTrigger
              id="library-search-provider"
              aria-label="默认联网搜索服务"
              data-testid="library-search-provider-select"
              className="w-full"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {CHAT_SEARCH_PROVIDERS.map((p) => (
                <SelectItem
                  key={p.value || NONE_SEARCH_PROVIDER}
                  value={p.value || NONE_SEARCH_PROVIDER}
                >
                  {p.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <p className="text-caption text-ink-muted">
            当「联网搜索」未启用自定义搜索链时，使用此处指定的默认回退服务。
          </p>
        </div>
      </SettingsCard>

      <SettingsCard
        title="长期记忆"
        description="置顶记忆优先加入上下文，可单条启用或停用"
        action={
          <label className="inline-flex items-center gap-2 text-meta text-ink-secondary">
            启用记忆
            <Switch
              aria-label="启用长期记忆"
              data-testid="library-memory-enabled-switch"
              checked={draft.memoryEnabled}
              onCheckedChange={(memoryEnabled) =>
                updateDraft((prev) => ({ ...prev, memoryEnabled }))
              }
            />
          </label>
        }
      >
        <div data-testid="library-memories-list" className="space-y-2">
          {draft.memories.length === 0 ? (
            <div className="rounded-sm border border-dashed border-line px-3 py-3 text-center text-meta text-ink-muted">
              暂无长期记忆
            </div>
          ) : (
            draft.memories.map((mem, idx) => (
              <div
                key={mem.id || `new-mem-${idx}`}
                data-testid={`library-memory-row-${idx}`}
                className="space-y-2 rounded-md border border-line bg-sunken/70 p-3"
              >
                <Input
                  type="text"
                  aria-label={`记忆内容 ${idx + 1}`}
                  data-testid={`library-memory-content-${idx}`}
                  value={mem.content}
                  onChange={(e) => updateMemory(idx, { content: e.target.value })}
                />
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      aria-pressed={mem.pinned}
                      data-testid={`library-memory-pin-${idx}`}
                      onClick={() => updateMemory(idx, { pinned: !mem.pinned })}
                      className={cn(
                        PILL_CLASS,
                        mem.pinned
                          ? "border-line-strong bg-subtle font-medium text-ink"
                          : "border-line bg-surface text-ink-muted hover:text-ink",
                      )}
                    >
                      <Pin className="h-3 w-3" aria-hidden="true" />
                      {mem.pinned ? "已置顶" : "置顶"}
                    </button>
                    <label className="inline-flex items-center gap-1.5 text-meta text-ink-secondary">
                      <Switch
                        aria-label={`启用记忆 ${idx + 1}`}
                        data-testid={`library-memory-enabled-${idx}`}
                        checked={mem.enabled}
                        onCheckedChange={(enabled) => updateMemory(idx, { enabled })}
                      />
                      {mem.enabled ? "已启用" : "已停用"}
                    </label>
                  </div>
                  <IconButton
                    label={`删除记忆 ${idx + 1}`}
                    size="icon-sm"
                    data-testid={`library-memory-delete-${idx}`}
                    className="hover:bg-danger-bg hover:text-danger-ink"
                    onClick={() =>
                      updateDraft((prev) => ({
                        ...prev,
                        memories: prev.memories.filter((_, i) => i !== idx),
                      }))
                    }
                    icon={<Trash2 className="h-3.5 w-3.5" aria-hidden="true" />}
                  />
                </div>
              </div>
            ))
          )}
        </div>

        <div className="space-y-2 rounded-md border border-line bg-canvas/70 p-3">
          <Input
            type="text"
            aria-label="新增记忆内容"
            data-testid="library-new-memory-input"
            value={newMemoryText}
            onChange={(e) => {
              setLocalValidationError(null);
              setNewMemoryText(e.target.value);
            }}
            placeholder="输入需要记住的偏好或背景信息…"
          />
          <div className="flex items-center justify-between gap-2">
            <button
              type="button"
              aria-pressed={newMemoryPinned}
              data-testid="library-new-memory-pinned"
              onClick={() => setNewMemoryPinned((v) => !v)}
              className={cn(
                PILL_CLASS,
                newMemoryPinned
                  ? "border-line-strong bg-subtle font-medium text-ink"
                  : "border-line bg-surface text-ink-muted hover:text-ink",
              )}
            >
              <Pin className="h-3 w-3" aria-hidden="true" />
              {newMemoryPinned ? "置顶新增" : "普通优先级"}
            </button>
            <Button
              size="xs"
              variant="secondary"
              disabled={!hasPendingMemory}
              data-testid="library-add-memory-btn"
              onClick={handleAddMemory}
            >
              <Plus className="h-3 w-3" aria-hidden="true" />
              添加记忆
            </Button>
          </div>
        </div>
      </SettingsCard>

      <SettingsCard
        title="技能"
        description="在输入框键入 /命令 即可展开对应的提示词模板"
        action={
          <Button
            size="xs"
            variant="outline"
            onClick={handleSeedBuiltinSkills}
            data-testid="library-seed-builtin-skills-btn"
          >
            <Sparkles className="h-3 w-3" aria-hidden="true" />
            补齐内置技能
          </Button>
        }
      >
        <div data-testid="library-skills-list" className="space-y-2">
          {draft.skills.length === 0 ? (
            <div className="rounded-sm border border-dashed border-line px-3 py-3 text-center text-meta text-ink-muted">
              尚未自定义技能，默认提供 /translate、/summarize、/polish、/explain
            </div>
          ) : (
            draft.skills.map((skill, idx) => (
              <div
                key={skill.id || `new-skill-${idx}`}
                data-testid={`library-skill-row-${idx}`}
                className="space-y-2.5 rounded-md border border-line bg-sunken/70 p-3"
              >
                <div className="grid grid-cols-2 gap-2">
                  <label className="space-y-1">
                    <span className="block text-caption text-ink-muted">命令</span>
                    <Input
                      type="text"
                      aria-label={`技能命令 ${idx + 1}`}
                      data-testid={`library-skill-command-${idx}`}
                      value={skill.command}
                      onChange={(e) => updateSkill(idx, { command: e.target.value })}
                      className="metric-num"
                    />
                  </label>
                  <label className="space-y-1">
                    <span className="block text-caption text-ink-muted">显示名称</span>
                    <Input
                      type="text"
                      aria-label={`技能名称 ${idx + 1}`}
                      data-testid={`library-skill-name-${idx}`}
                      value={skill.name}
                      onChange={(e) => updateSkill(idx, { name: e.target.value })}
                    />
                  </label>
                </div>
                <label className="block space-y-1">
                  <span className="block text-caption text-ink-muted">提示词模板</span>
                  <Textarea
                    rows={2}
                    aria-label={`技能模板 ${idx + 1}`}
                    data-testid={`library-skill-template-${idx}`}
                    value={skill.template}
                    onChange={(e) => updateSkill(idx, { template: e.target.value })}
                    className="min-h-16 py-1.5 text-control"
                  />
                </label>
                <div className="flex items-center justify-between gap-2">
                  <label className="inline-flex items-center gap-1.5 text-meta text-ink-secondary">
                    <Switch
                      aria-label={`启用技能 ${skill.command || idx + 1}`}
                      data-testid={`library-skill-enabled-${idx}`}
                      checked={skill.enabled}
                      onCheckedChange={(enabled) => updateSkill(idx, { enabled })}
                    />
                    {skill.enabled ? "已启用" : "已停用"}
                  </label>
                  <IconButton
                    label={`删除技能 ${skill.command || idx + 1}`}
                    size="icon-sm"
                    data-testid={`library-skill-delete-${idx}`}
                    className="hover:bg-danger-bg hover:text-danger-ink"
                    onClick={() =>
                      updateDraft((prev) => ({
                        ...prev,
                        skills: prev.skills.filter((_, i) => i !== idx),
                      }))
                    }
                    icon={<Trash2 className="h-3.5 w-3.5" aria-hidden="true" />}
                  />
                </div>
              </div>
            ))
          )}
        </div>

        <div className="space-y-2.5 rounded-md border border-line bg-canvas/70 p-3">
          <div className="font-medium text-ink-secondary">新增技能</div>
          <div className="grid grid-cols-2 gap-2">
            <Input
              type="text"
              aria-label="新技能命令"
              data-testid="library-new-skill-command"
              value={newSkillCommand}
              onChange={(e) => {
                setLocalValidationError(null);
                setNewSkillCommand(e.target.value);
              }}
              placeholder="命令（如 audit）"
            />
            <Input
              type="text"
              aria-label="新技能名称"
              data-testid="library-new-skill-name"
              value={newSkillName}
              onChange={(e) => {
                setLocalValidationError(null);
                setNewSkillName(e.target.value);
              }}
              placeholder="显示名称（如 代码审查）"
            />
          </div>
          <Textarea
            rows={2}
            aria-label="新技能提示词模板"
            data-testid="library-new-skill-template"
            value={newSkillTemplate}
            onChange={(e) => {
              setLocalValidationError(null);
              setNewSkillTemplate(e.target.value);
            }}
            placeholder="输入展开后的提示词…"
            className="min-h-16 py-1.5 text-control"
          />
          <div className="flex justify-end">
            <Button
              size="xs"
              variant="secondary"
              disabled={!hasCompletePendingSkill}
              data-testid="library-add-skill-btn"
              onClick={handleAddSkill}
            >
              <Plus className="h-3 w-3" aria-hidden="true" />
              添加技能
            </Button>
          </div>
        </div>
      </SettingsCard>

      <div className="sticky bottom-0 flex items-center justify-end gap-2 border-t border-line bg-canvas/95 py-3 backdrop-blur-sm">
        {effectiveDirty ? (
          <span
            data-testid="library-unsaved-indicator"
            className="mr-auto text-meta text-ink-muted"
          >
            有未保存的修改
          </span>
        ) : null}
        <Button
          size="sm"
          variant="ghost"
          disabled={isSaving || !effectiveDirty}
          data-testid="library-revert-btn"
          onClick={handleRevert}
        >
          <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
          还原
        </Button>
        <Button
          size="sm"
          variant="primary"
          disabled={isSaving || !canSave}
          data-testid="library-save-btn"
          onClick={() => void handleSave()}
        >
          <Save className="h-3.5 w-3.5" aria-hidden="true" />
          保存
        </Button>
      </div>
    </div>
  );
}
