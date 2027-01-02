import { useEffect, useRef, useState } from "react";
import { Check, Copy } from "lucide-react";
import type { TFunction } from "i18next";

/** Copies text to the clipboard and says for a moment whether it worked. */
export function CopyButton({
  text,
  name,
  t,
}: {
  text: string;
  /** What is copied, for the accessible name. */
  name: string;
  t: TFunction;
}) {
  const [state, setState] = useState<"" | "copied" | "copy_failed">("");
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  async function copy() {
    let result: "copied" | "copy_failed" = "copied";
    try {
      // Undefined on plain HTTP, where browsers offer no clipboard access.
      await navigator.clipboard.writeText(text);
    } catch {
      result = "copy_failed";
    }
    setState(result);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(
      () => setState(""),
      result === "copied" ? 2000 : 6000,
    );
  }

  return (
    <span className="copyButton">
      <span role="status">{state && t(state)}</span>
      <button
        type="button"
        className="quiet"
        aria-label={t("copy_named", { name })}
        title={t("copy_named", { name })}
        onClick={(e) => {
          // Inside a <summary> the click must not toggle the section.
          e.preventDefault();
          void copy();
        }}
      >
        {state === "copied" ? <Check size={14} /> : <Copy size={14} />}
      </button>
    </span>
  );
}
