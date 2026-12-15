import { useEffect, useState } from "react";
import { Bell } from "lucide-react";
import i18n from "./locale";
import { request } from "./api/client";
import type { components } from "./api/schema";

type Settings = components["schemas"]["WorkspaceNotifications"];

/** Administrator setting for failure email digests (ADR 0024). */
export function FailureAlerts({ lang }: { lang: string }) {
  const t = i18n.getFixedT(lang);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);

  useEffect(() => {
    request<Settings>("workspace/notifications")
      .then(setSettings)
      .catch(() => setError(true));
  }, []);

  async function toggle(failureEmail: boolean) {
    setBusy(true);
    setError(false);
    try {
      setSettings(
        await request<Settings>("workspace/notifications", "PUT", {
          failureEmail,
        }),
      );
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }

  if (!settings) {
    return error ? (
      <section className="panel">
        <p role="alert">{t("failed")}</p>
      </section>
    ) : null;
  }
  const on = settings.failureEmail;
  return (
    <section className="panel" data-testid="failure-alerts">
      <h2>
        <Bell size={16} /> {t("failure_alerts")}
      </h2>
      <label className={`toggleCard${on ? " on" : ""}`}>
        <input
          type="checkbox"
          className="check"
          checked={on}
          disabled={busy}
          onChange={(e) => void toggle(e.target.checked)}
        />
        <span>
          <strong>{t("failure_alerts_email")}</strong>
          <span className="hint">{t("failure_alerts_help")}</span>
        </span>
      </label>
      {!settings.emailAvailable && (
        <p className="hint" role="note">
          {t("failure_alerts_unavailable")}
        </p>
      )}
      {settings.lastSentAt && (
        <p className="hint">
          {t("failure_alerts_last", {
            time: new Date(settings.lastSentAt).toLocaleString(lang),
          })}
        </p>
      )}
      {error && <p role="alert">{t("failed")}</p>}
    </section>
  );
}
