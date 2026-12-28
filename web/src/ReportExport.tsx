import { useState, type FormEvent } from "react";
import { Download } from "lucide-react";
import i18n from "./locale";
import { ApiError } from "./api/client";
import { download } from "./workflow/workflowFile";

const day = (date: Date) =>
  `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, "0")}-${String(date.getDate()).padStart(2, "0")}`;

/** Approval and execution report for auditors, for Administrators (ADR 0031). */
export function ReportExport({ lang }: { lang: string }) {
  const t = i18n.getFixedT(lang);
  const [from, setFrom] = useState(() => {
    const now = new Date();
    return day(new Date(now.getFullYear(), now.getMonth(), 1));
  });
  const [to, setTo] = useState(() => day(new Date()));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const query = new URLSearchParams({ from, to, lang });
      const response = await fetch("/api/v1/reports/approvals?" + query);
      if (!response.ok) {
        const problem = await response.json().catch(() => ({}));
        throw new ApiError(problem.error || "failed");
      }
      // As a blob, because reading it as text would drop the byte order mark.
      download(`brightflow-report-${from}-${to}.csv`, await response.blob(), "text/csv");
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="panel approvalPanel" data-testid="report-export">
      <h2>{t("report_title")}</h2>
      <p className="hint">{t("report_help")}</p>
      <form className="reportForm" onSubmit={(e) => void submit(e)}>
        <label>
          {t("report_from")}
          <input
            type="date"
            required
            value={from}
            max={to}
            onChange={(e) => setFrom(e.target.value)}
          />
        </label>
        <label>
          {t("report_to")}
          <input
            type="date"
            required
            value={to}
            min={from}
            onChange={(e) => setTo(e.target.value)}
          />
        </label>
        <button className="primary" disabled={busy}>
          <Download size={16} />
          {t("report_download")}
        </button>
      </form>
      <p className="hint">{t("report_limits")}</p>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
    </section>
  );
}
