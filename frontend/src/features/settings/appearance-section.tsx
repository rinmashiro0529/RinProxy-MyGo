import { ProviderIcon } from "@/components/provider-icon";
import { SegmentedControl, type SegmentedOption } from "@/components/ui/segmented-control";
import { cn } from "@/lib/utils";
import {
  type QuotaDisplayMode,
  type ThemePreference,
  useNavigationStore,
} from "@/stores/navigation-store";
import {
  type MessageFontSizePreference,
  type MessageStylePreference,
  usePreferencesStore,
} from "@/stores/preferences-store";
import { SettingRow, SettingsCard } from "./settings-ui";

const THEME_OPTIONS: readonly SegmentedOption<ThemePreference>[] = [
  { value: "system", label: "跟随系统" },
  { value: "light", label: "浅色" },
  { value: "dark", label: "深色" },
];

const QUOTA_MODE_OPTIONS: readonly SegmentedOption<QuotaDisplayMode>[] = [
  { value: "remaining", label: "剩余比例" },
  { value: "used", label: "已用比例" },
];

const MESSAGE_STYLE_OPTIONS: readonly SegmentedOption<MessageStylePreference>[] = [
  { value: "bubbles", label: "气泡" },
  { value: "flow", label: "文档流" },
];

type ReadingFont = "sans" | "serif";
const READING_FONT_OPTIONS: readonly SegmentedOption<ReadingFont>[] = [
  { value: "sans", label: "无衬线" },
  { value: "serif", label: "衬线" },
];

type FontSizeValue = "14" | "15" | "16";
const FONT_SIZE_OPTIONS: readonly SegmentedOption<FontSizeValue>[] = [
  { value: "14", label: "紧凑 (14)" },
  { value: "15", label: "标准 (15)" },
  { value: "16", label: "舒展 (16)" },
];

/** 设置 · 外观: every choice is persisted via `PreferencesService.save` (memory-only outside the host). */
export function AppearanceSection() {
  const themeMode = useNavigationStore((s) => s.themeMode);
  const resolvedTheme = useNavigationStore((s) => s.theme);
  const setThemeMode = useNavigationStore((s) => s.setThemeMode);
  const quotaDisplayMode = useNavigationStore((s) => s.quotaDisplayMode);
  const setQuotaDisplayMode = useNavigationStore((s) => s.setQuotaDisplayMode);

  const messageStyle = usePreferencesStore((s) => s.messageStyle);
  const readingSerif = usePreferencesStore((s) => s.readingSerif);
  const messageFontSize = usePreferencesStore((s) => s.messageFontSize);
  const update = usePreferencesStore((s) => s.update);

  const bubbles = messageStyle === "bubbles";

  return (
    <div className="space-y-5" data-testid="settings-appearance-section">
      <SettingsCard title="界面">
        <SettingRow
          label="主题"
          description="跟随系统时会随系统的浅色或深色外观自动切换。"
          control={
            <SegmentedControl
              ariaLabel="外观主题模式"
              layoutId="settings-theme-pill"
              options={THEME_OPTIONS}
              value={themeMode}
              onValueChange={setThemeMode}
            />
          }
        />
        <SettingRow
          label="额度显示"
          description="额度页和进度条的主读数。"
          control={
            <SegmentedControl
              ariaLabel="额度比例显示模式"
              layoutId="settings-quota-mode-pill"
              options={QUOTA_MODE_OPTIONS}
              value={quotaDisplayMode}
              onValueChange={setQuotaDisplayMode}
            />
          }
        />
      </SettingsCard>

      <SettingsCard
        title="对话阅读"
        description="文字大小、减少透明度和减少动态效果同时遵循系统辅助功能设置。"
      >
        <div className="divide-y divide-line-hairline">
          <SettingRow
            label="消息样式"
            description="气泡模式区分用户与助手层次，文档流模式适合沉浸式长文阅读。"
            control={
              <SegmentedControl
                ariaLabel="消息样式"
                layoutId="settings-message-style-pill"
                options={MESSAGE_STYLE_OPTIONS}
                value={messageStyle}
                onValueChange={(value) => update({ messageStyle: value })}
              />
            }
          />
          <SettingRow
            label="阅读字体"
            description="开启衬线阅读体后，对话正文将使用人文衬线字体排版。"
            control={
              <SegmentedControl
                ariaLabel="阅读字体"
                layoutId="settings-reading-font-pill"
                options={READING_FONT_OPTIONS}
                value={readingSerif ? "serif" : "sans"}
                onValueChange={(value) => update({ readingSerif: value === "serif" })}
              />
            }
          />
          <SettingRow
            label="消息字号"
            description="调整对话消息正文的基准字号。"
            control={
              <SegmentedControl
                ariaLabel="消息字号"
                layoutId="settings-font-size-pill"
                options={FONT_SIZE_OPTIONS}
                value={String(messageFontSize) as FontSizeValue}
                onValueChange={(value) =>
                  update({ messageFontSize: Number(value) as MessageFontSizePreference })
                }
              />
            }
          />
        </div>

        <div
          data-testid="appearance-typography-preview"
          data-theme={resolvedTheme}
          data-message-style={messageStyle}
          data-reading-serif={String(readingSerif)}
          data-font-size={String(messageFontSize)}
          className="mt-2 space-y-3 rounded-md border border-line bg-canvas p-4"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line-hairline pb-2 text-caption text-ink-muted">
            <span className="font-medium text-ink-secondary">对话排版实时预览</span>
            <span>
              {resolvedTheme === "dark" ? "深色" : "浅色"} · {bubbles ? "气泡" : "文档流"} ·{" "}
              {readingSerif ? "衬线" : "无衬线"} · {messageFontSize} 号字
            </span>
          </div>

          <div className={cn("flex", bubbles ? "justify-end" : "justify-start")}>
            <div
              data-reading-size={String(messageFontSize)}
              className={cn(
                "leading-relaxed text-ink transition-[font-size,padding,background-color] duration-[var(--dur-fast)]",
                readingSerif && "font-serif",
                bubbles
                  ? "max-w-[85%] rounded-lg bg-user-bubble px-3.5 py-2"
                  : "w-full border-l-2 border-line-strong py-0.5 pl-3",
              )}
            >
              帮我把这段更新说明改写得更温和自然一些。
            </div>
          </div>

          <div className="space-y-1.5">
            <div className="flex items-center gap-1.5">
              <ProviderIcon provider="anthropic" size="xs" />
              <span className="text-meta font-medium text-ink-secondary">Claude</span>
            </div>
            <div
              data-reading-size={String(messageFontSize)}
              className={cn(
                "text-reading leading-relaxed text-ink transition-[font-size] duration-[var(--dur-fast)]",
                readingSerif && "font-serif",
              )}
            >
              当然可以。建议先用一句话点明本次调整带来的实际体验变化，再分条列出细节说明，读起来会更从容清晰。
            </div>
          </div>
        </div>
      </SettingsCard>
    </div>
  );
}
