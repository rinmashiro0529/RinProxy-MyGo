import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Kbd } from "@/components/ui/kbd";
import { SHORTCUTS } from "@/lib/shortcuts";
import { useNavigationStore } from "@/stores/navigation-store";

/** `Ctrl+/` keyboard shortcut reference, generated from the shortcut registry. */
export function ShortcutsHelp() {
  const open = useNavigationStore((s) => s.shortcutsHelpOpen);
  const setOpen = useNavigationStore((s) => s.setShortcutsHelpOpen);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent
        data-testid="shortcuts-help"
        title="键盘快捷键"
        description="输入法组字期间不会触发任何快捷键。"
      >
        <ul className="divide-y divide-line">
          {SHORTCUTS.map((shortcut) => (
            <li
              key={shortcut.id}
              className="flex items-center justify-between gap-3 py-2 text-control"
            >
              <span className="text-ink">{shortcut.description}</span>
              <span className="flex items-center gap-1">
                {shortcut.keys.map((key) => (
                  <Kbd key={key}>{key}</Kbd>
                ))}
              </span>
            </li>
          ))}
        </ul>
      </DialogContent>
    </Dialog>
  );
}
