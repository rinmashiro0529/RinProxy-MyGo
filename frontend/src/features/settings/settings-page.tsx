import {
  Brain,
  Globe,
  type LucideIcon,
  MonitorSmartphone,
  Palette,
  Plug,
  Sparkles,
  Wrench,
} from "lucide-react";
import { motion } from "motion/react";
import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { DocumentPage } from "@/layouts/page-templates";
import { PILL_TRANSITION } from "@/lib/motion-tokens";
import { cn } from "@/lib/utils";
import {
  SETTINGS_SECTION_LABELS,
  type SettingsSection,
  useNavigationStore,
} from "@/stores/navigation-store";
import { AdvancedSection } from "./advanced-section";
import { AppearanceSection } from "./appearance-section";
import { ConnectionSection } from "./connection-section";
import { DesktopSection } from "./desktop-section";
import { InferenceSection } from "./inference-section";
import { LibrarySection, type LibraryUnsavedDraftSnapshot } from "./library-section";
import { WebSection } from "./web-section";

const SECTION_ORDER: readonly SettingsSection[] = [
  "connection",
  "inference",
  "web",
  "appearance",
  "library",
  "desktop",
  "advanced",
];

const SECTION_ICONS: Readonly<Record<SettingsSection, LucideIcon>> = {
  connection: Plug,
  inference: Brain,
  web: Globe,
  appearance: Palette,
  library: Sparkles,
  desktop: MonitorSmartphone,
  advanced: Wrench,
};

export interface SettingsPageProps {
  readonly embedded?: boolean;
}

type UnsavedGuardIntent =
  | { readonly kind: "switch-section"; readonly target: SettingsSection }
  | { readonly kind: "close-modal" };

/** Unified settings center: left section navigation synced with `navigation-store.settingsSection`. */
export function SettingsPage({ embedded = false }: SettingsPageProps = {}) {
  const section = useNavigationStore((s) => s.settingsSection);
  const openSettings = useNavigationStore((s) => s.openSettings);
  const setSettingsCloseGuard = useNavigationStore(
    (s) => s.setSettingsCloseGuard,
  );
  const setSettingsModalOpen = useNavigationStore(
    (s) => s.setSettingsModalOpen,
  );

  const [libraryDirty, setLibraryDirty] = useState(false);
  const [libraryResetKey, setLibraryResetKey] = useState(0);
  const [unsavedIntent, setUnsavedIntent] = useState<UnsavedGuardIntent | null>(
    null,
  );
  const libraryUnsavedRef = useRef<LibraryUnsavedDraftSnapshot | null>(null);

  useEffect(() => {
    setSettingsCloseGuard(() => {
      if (section === "library" && libraryDirty) {
        setUnsavedIntent({ kind: "close-modal" });
        return false;
      }
      return true;
    });
    return () => {
      setSettingsCloseGuard(null);
    };
  }, [libraryDirty, section, setSettingsCloseGuard]);

  const handleSelectSection = useCallback(
    (next: SettingsSection) => {
      if (next === section) {
        return;
      }
      if (section === "library" && libraryDirty) {
        setUnsavedIntent({ kind: "switch-section", target: next });
        return;
      }
      openSettings(next);
    },
    [libraryDirty, openSettings, section],
  );

  const handleConfirmDiscard = () => {
    const intent = unsavedIntent;
    libraryUnsavedRef.current = null;
    setLibraryDirty(false);
    setLibraryResetKey((k) => k + 1);
    setUnsavedIntent(null);
    if (!intent) {
      return;
    }
    if (intent.kind === "close-modal") {
      setSettingsModalOpen(false);
      return;
    }
    openSettings(intent.target);
  };

  const renderSection = (): ReactNode => {
    switch (section) {
      case "connection":
        return <ConnectionSection />;
      case "inference":
        return <InferenceSection />;
      case "web":
        return <WebSection />;
      case "appearance":
        return <AppearanceSection />;
      case "library":
        return (
          <LibrarySection
            key={libraryResetKey}
            onDirtyChange={setLibraryDirty}
            unsavedSnapshotRef={libraryUnsavedRef}
          />
        );
      case "desktop":
        return <DesktopSection />;
      case "advanced":
        return <AdvancedSection />;
    }
  };

  const renderNavItems = () =>
    SECTION_ORDER.map((id) => {
      const Icon = SECTION_ICONS[id];
      const active = id === section;
      return (
        <button
          key={id}
          type="button"
          aria-current={active ? "page" : undefined}
          data-testid={`settings-nav-${id}`}
          onClick={() => handleSelectSection(id)}
          className={cn(
            "group/snav relative flex shrink-0 select-none items-center rounded-sm px-2.5 py-2 text-left text-control transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
            active
              ? "font-medium text-ink"
              : "text-ink-secondary hover:bg-subtle/80 hover:text-ink",
          )}
        >
          {active ? (
            <motion.span
              layoutId="settings-section-nav-pill"
              transition={PILL_TRANSITION}
              aria-hidden="true"
              className="pointer-events-none absolute inset-0 rounded-sm bg-surface shadow-raised dark:bg-elevated"
            />
          ) : null}
          <span className="relative z-10 flex items-center gap-2">
            <Icon
              className={cn(
                "h-4 w-4 shrink-0 transition-colors duration-[var(--dur-fast)]",
                active
                  ? "text-accent-strong"
                  : "text-ink-muted group-hover/snav:text-ink",
              )}
              aria-hidden="true"
            />
            <span>{SETTINGS_SECTION_LABELS[id]}</span>
          </span>
        </button>
      );
    });

  const isCloseModalIntent = unsavedIntent?.kind === "close-modal";

  const unsavedDialog = (
    <Dialog
      open={unsavedIntent !== null}
      onOpenChange={(open) => {
        if (!open) {
          setUnsavedIntent(null);
        }
      }}
    >
      <DialogContent
        data-testid="settings-unsaved-dialog"
        title="放弃未保存的修改？"
        description={
          isCloseModalIntent
            ? "「记忆与技能」中仍有未保存的内容，关闭设置将丢弃本次修改。"
            : "「记忆与技能」中仍有未保存的内容，切换分区将丢弃本次修改。"
        }
      >
        <div className="space-y-4 text-control">
          <p className="text-ink-secondary">
            如果希望保留刚编辑的规则、记忆或技能模板，请先留在当前页点击「保存」。
          </p>
          <div className="flex items-center justify-end gap-2">
            <Button
              variant="outline"
              size="sm"
              data-testid="settings-unsaved-stay-btn"
              onClick={() => setUnsavedIntent(null)}
            >
              继续编辑
            </Button>
            <Button
              variant="danger"
              size="sm"
              data-testid="settings-unsaved-discard-btn"
              onClick={handleConfirmDiscard}
            >
              {isCloseModalIntent ? "放弃修改并关闭" : "放弃修改并切换"}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );

  if (embedded) {
    return (
      <>
        <div
          data-testid="settings-page"
          data-embedded="true"
          className="grid h-full min-h-0 grid-cols-[12.5rem_minmax(0,1fr)]"
        >
          <nav
            aria-label="设置分区"
            className="flex min-h-0 flex-col gap-1 overflow-y-auto border-r border-line bg-rail p-3"
          >
            {renderNavItems()}
          </nav>
          <div
            className="min-h-0 overflow-y-auto bg-surface p-6 [scrollbar-gutter:stable]"
            data-settings-section={section}
          >
            {renderSection()}
          </div>
        </div>
        {unsavedDialog}
      </>
    );
  }

  return (
    <DocumentPage
      data-testid="settings-page"
      title={section === "connection" ? "设置" : `设置 · ${SETTINGS_SECTION_LABELS[section]}`}
      contentClassName="max-w-4xl"
    >
      <div className="flex flex-col gap-6 md:flex-row md:items-start">
        <nav
          aria-label="设置分区"
          className="flex shrink-0 gap-1 overflow-x-auto pb-1 md:sticky md:top-0 md:w-44 md:flex-col md:overflow-visible md:pb-0"
        >
          {renderNavItems()}
        </nav>
        <div className="min-w-0 flex-1" data-settings-section={section}>
          {renderSection()}
        </div>
      </div>

      {unsavedDialog}
    </DocumentPage>
  );
}
