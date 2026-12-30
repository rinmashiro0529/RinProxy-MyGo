import {
  ArrowRight,
  Code2,
  Languages,
  ListChecks,
  PenLine,
  SlidersHorizontal,
  Sparkles,
} from "lucide-react";
import { useMemo, useState } from "react";
import type { ChatLibrary } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { requestFillSkillCommand } from "@/stores/chat-draft-store";
import {
  BUILTIN_DEFAULT_SKILLS,
  normalizeSkillCommand,
  useChatStore,
} from "@/stores/chat-store";

export interface SkillCard {
  command: string;
  title: string;
  template: string;
}

const BUILTIN_SKILL_META: Readonly<
  Record<string, { readonly icon: typeof Languages; readonly summary: string }>
> = {
  translate: {
    icon: Languages,
    summary: "中英双语自然互译，保留语境与术语",
  },
  summarize: {
    icon: ListChecks,
    summary: "提炼长文核心结论、数字与关键要点",
  },
  polish: {
    icon: PenLine,
    summary: "优化措辞与句式节奏，让表达更清晰自然",
  },
  explain: {
    icon: Code2,
    summary: "拆解代码逻辑、运行机制与潜在问题",
  },
};

/** Enabled library skills first, then built-ins the library has not disabled or overridden. */
export function resolveSkillCards(library: ChatLibrary, limit = 4): SkillCard[] {
  const cards: SkillCard[] = [];
  const seen = new Set<string>();
  const disabled = new Set<string>();
  for (const skill of library.skills ?? []) {
    const command = normalizeSkillCommand(skill.command);
    if (!command) {
      continue;
    }
    if (!skill.enabled) {
      disabled.add(command);
      continue;
    }
    const template = skill.template.trim();
    if (seen.has(command) || !template) {
      continue;
    }
    seen.add(command);
    cards.push({ command, title: skill.name.trim() || command, template });
  }
  for (const builtin of BUILTIN_DEFAULT_SKILLS) {
    if (!seen.has(builtin.command) && !disabled.has(builtin.command)) {
      seen.add(builtin.command);
      cards.push({ command: builtin.command, title: builtin.title, template: builtin.template });
    }
  }
  return cards.slice(0, limit);
}

/** Claude Desktop style warm serif greeting above the centered floating composer. */
export function ChatEmptyStateHeader() {
  return (
    <div
      data-testid="chat-empty-state"
      className="mx-auto mt-auto w-full max-w-[44rem] px-4 pb-5 pt-10 text-center"
    >
      <h2 className="font-serif text-display font-normal tracking-tight text-ink [text-wrap:balance]">
        今天想聊点什么？
      </h2>
    </div>
  );
}

function SystemPromptPill({
  existing,
  prompt,
  disabled,
}: {
  existing: boolean;
  prompt: string;
  disabled: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState("");
  const value = existing ? draft : prompt;

  const save = async () => {
    const store = useChatStore.getState();
    if (!existing) {
      setOpen(false);
      return;
    }
    const ok = await store.updateConversationSettings(draft, store.activeSummary?.webSearch ?? false);
    if (ok) {
      setOpen(false);
    }
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        if (next) {
          setDraft(prompt);
        }
        setOpen(next);
      }}
    >
      <PopoverTrigger asChild>
        <Button
          size="xs"
          variant="outline"
          disabled={disabled}
          data-testid="chat-new-system-prompt-btn"
          className="h-7 rounded-full bg-surface px-3"
        >
          <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
          系统设定
          {prompt.trim() ? (
            <span className="h-1.5 w-1.5 rounded-full bg-active-ink">
              <span className="sr-only">（已填写）</span>
            </span>
          ) : null}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="center" className="w-80 space-y-2.5">
        <label htmlFor="chat-new-system-prompt" className="block text-meta font-medium text-ink">
          本对话专属设定
        </label>
        <Textarea
          id="chat-new-system-prompt"
          data-testid="chat-new-system-prompt-input"
          aria-label="新对话系统设定"
          rows={4}
          value={value}
          onChange={(e) =>
            existing
              ? setDraft(e.target.value)
              : useChatStore.getState().setPendingNewSystemPrompt(e.target.value)
          }
          placeholder="例如：仅用精炼中文回答，代码示例使用 Go…"
          className="resize-none text-control"
        />
        <div className="flex justify-end">
          <Button
            size="xs"
            variant="primary"
            data-testid="chat-new-system-prompt-done"
            onClick={() => void save()}
          >
            {existing ? "保存" : "完成"}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

/**
 * Settings for the conversation about to start. Web search lives permanently inside the
 * floating Composer toolbar; a screen-reader-only switch keeps legacy programmatic hooks
 * synchronized without rendering a duplicate visual pill below the composer.
 */
function NewConversationSettings() {
  const activeSummary = useChatStore((s) => s.activeSummary);
  const pendingNewWebSearch = useChatStore((s) => s.pendingNewWebSearch);
  const pendingNewSystemPrompt = useChatStore((s) => s.pendingNewSystemPrompt);
  const knownPrompt = useChatStore((s) =>
    s.activeSummary ? s.knownSystemPrompts[s.activeSummary.id] : undefined,
  );
  const isUpdating = useChatStore((s) => s.isUpdatingSettings);

  const existing = activeSummary !== null;
  const webSearch = activeSummary ? activeSummary.webSearch : pendingNewWebSearch;
  const prompt = existing ? (knownPrompt ?? "") : pendingNewSystemPrompt;

  return (
    <div
      data-testid="chat-new-conversation-settings"
      className="flex flex-wrap items-center justify-center gap-2"
    >
      <span className="sr-only">
        <Switch
          aria-label="为新对话开启联网搜索"
          data-testid="chat-new-websearch-switch"
          tabIndex={-1}
          checked={webSearch}
          disabled={isUpdating}
          onCheckedChange={(next) => {
            const store = useChatStore.getState();
            if (!store.activeSummary) {
              store.setPendingNewWebSearch(next);
              return;
            }
            void store.setWebSearch(next);
          }}
        />
      </span>
      <SystemPromptPill
        existing={existing}
        prompt={prompt}
        disabled={isUpdating}
      />
    </div>
  );
}

/** Compact suggestion capsule cards and system-prompt pill below the centered composer. */
export function ChatEmptyStateExtras() {
  const library = useChatStore((s) => s.library);
  const cards = useMemo(() => resolveSkillCards(library), [library]);

  return (
    <div className="mx-auto mb-auto w-full max-w-[44rem] space-y-4 px-4 pb-10 pt-1">
      <NewConversationSettings />
      {cards.length > 0 ? (
        <div data-testid="chat-skill-cards" className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          {cards.map((card) => {
            const meta = BUILTIN_SKILL_META[card.command];
            const Icon = meta?.icon ?? Sparkles;
            const description = meta?.summary ?? card.template;
            return (
              <button
                key={card.command}
                type="button"
                data-testid={`chat-skill-card-${card.command}`}
                onClick={() => requestFillSkillCommand(card.command)}
                className="group flex min-w-0 items-center gap-3 rounded-md border border-line bg-surface px-3.5 py-2.5 text-left shadow-raised transition-[background-color,border-color,transform] duration-[var(--dur-fast)] hover:border-line-strong hover:bg-subtle active:scale-[0.99] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-sm bg-subtle text-ink-secondary transition-colors duration-[var(--dur-fast)] group-hover:bg-hover group-hover:text-ink">
                  <Icon className="h-4 w-4" aria-hidden="true" />
                </span>
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate text-control font-medium text-ink">{card.title}</span>
                  <span className="truncate text-caption text-ink-muted">{description}</span>
                </span>
                <ArrowRight
                  className="h-3.5 w-3.5 shrink-0 -translate-x-1 text-ink-muted opacity-0 transition-[opacity,transform] duration-[var(--dur-fast)] group-hover:translate-x-0 group-hover:opacity-100"
                  aria-hidden="true"
                />
              </button>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}
