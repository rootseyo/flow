import { useEffect, useState } from "react";
import { ShieldCheck } from "lucide-react";
import i18n from "./locale";
import { request } from "./api/client";
import type { components } from "./api/schema";

type Policies = components["schemas"]["WorkspacePolicies"];

/** Administrator rules for what members may publish (ADR 0030). */
export function WorkspacePolicies({ lang }: { lang: string }) {
  const t = i18n.getFixedT(lang);
  const [policies, setPolicies] = useState<Policies | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);

  useEffect(() => {
    request<Policies>("workspace/policies")
      .then(setPolicies)
      .catch(() => setError(true));
  }, []);

  async function toggle(agentTasksAdminOnly: boolean) {
    setBusy(true);
    setError(false);
    try {
      setPolicies(
        await request<Policies>("workspace/policies", "PUT", {
          agentTasksAdminOnly,
        }),
      );
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }

  if (!policies) {
    return error ? (
      <section className="panel">
        <p role="alert">{t("failed")}</p>
      </section>
    ) : null;
  }
  const on = policies.agentTasksAdminOnly;
  return (
    <section className="panel" data-testid="workspace-policies">
      <h2>
        <ShieldCheck size={16} /> {t("workspace_policies")}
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
          <strong>{t("agent_tasks_admin_only")}</strong>
          <span className="hint">{t("agent_tasks_admin_only_help")}</span>
        </span>
      </label>
      {on && (
        <p className="hint" role="note">
          {t("agent_tasks_admin_only_active")}
        </p>
      )}
      {error && <p role="alert">{t("failed")}</p>}
    </section>
  );
}
