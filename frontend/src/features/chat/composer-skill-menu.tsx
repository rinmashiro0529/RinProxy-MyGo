import { useEffect, useRef } from "react";
import { cn } from "@/lib/utils";

export interface ComposerSkill {
  readonly command: string;
  readonly title: string;
}

export function skillOptionDomId(menuId: string, command: string): string {
  return `${menuId}-opt-${command}`;
}

/**
 * `/` skill listbox above the composer. Focus stays in the textarea; the active row is
 * announced via the textarea's `aria-activedescendant` (keys handled by the composer).
 */
export function ComposerSkillMenu({
  id,
  skills,
  activeIndex,
  onActiveIndexChange,
  onPick,
}: {
  id: string;
  skills: readonly ComposerSkill[];
  activeIndex: number;
  onActiveIndexChange: (index: number) => void;
  onPick: (skill: ComposerSkill) => void;
}) {
  const listRef = useRef<HTMLUListElement | null>(null);

  useEffect(() => {
    const el = listRef.current?.querySelector<HTMLElement>(
      `[data-skill-index="${activeIndex}"]`,
    );
    el?.scrollIntoView?.({ block: "nearest" });
  }, [activeIndex]);

  return (
    <ul
      ref={listRef}
      id={id}
      role="listbox"
      aria-label="技能"
      data-state="open"
      data-testid="chat-skill-suggestions"
      className="absolute inset-x-0 bottom-full z-20 mb-2 max-h-64 overflow-y-auto overscroll-contain rounded-md border border-line bg-elevated p-1 shadow-overlay"
    >
      {skills.map((skill, index) => (
        <li
          key={skill.command}
          id={skillOptionDomId(id, skill.command)}
          data-skill-index={index}
          role="option"
          aria-selected={index === activeIndex}
          data-testid={`chat-skill-option-${skill.command}`}
          onMouseDown={(e) => e.preventDefault()}
          onMouseEnter={() => onActiveIndexChange(index)}
          onClick={() => onPick(skill)}
          className={cn(
            "flex items-baseline gap-2 rounded-xs px-2 py-1.5 text-control",
            index === activeIndex ? "bg-hover text-ink" : "text-ink-secondary",
          )}
        >
          <span className="font-medium text-ink">/{skill.command}</span>
          <span className="truncate text-meta text-ink-muted">{skill.title}</span>
        </li>
      ))}
    </ul>
  );
}
