import { useEffect, useRef, useState } from "react";
import { ArrowLeft, Pause, Play, RefreshCw, RotateCcw } from "lucide-react";
import type { components } from "./api/schema";
import { ApiError, request } from "./api/client";
import i18n from "./locale";

type Stream = components["schemas"]["PollingStream"];
type Run = components["schemas"]["PollingRun"];
type EventRecord = components["schemas"]["EventRecord"];
type Usage = {
  connectionName: string;
  kind: string;
  requests: number;
  failures: number;
  rateLimited: number;
  averageMs: number;
};

const runners = ["Administrator", "Operator", "Editor"];

/** Polling management, event history and API usage. */
export function EventSources({
  lang,
  role,
  back,
}: {
  lang: string;
  role: string;
  back: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const admin = role === "Administrator";
  const canPoll = runners.includes(role);
  const [streams, setStreams] = useState<Stream[]>([]);
  const [events, setEvents] = useState<EventRecord[]>([]);
  const [usage, setUsage] = useState<Usage[]>([]);
  const [runs, setRuns] = useState<{ stream: string; items: Run[] } | null>(
    null,
  );
  const openStreamRef = useRef<string | null>(null);
  useEffect(() => {
    openStreamRef.current = runs?.stream ?? null;
  }, [runs?.stream]);
  const [reset, setReset] = useState<string | null>(null);
  const [resetTo, setResetTo] = useState("");
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [disabled, setDisabled] = useState(false);
  const when = (value?: string) =>
    value ? new Date(value).toLocaleString(lang) : "—";

  async function load() {
    const activeStream = openStreamRef.current;
    const [s, e, u, r] = await Promise.all([
      request<{ items: Stream[] }>("polling-streams"),
      request<{ items: EventRecord[] }>("events"),
      request<{ items: Usage[] }>("api-usage?hours=24"),
      activeStream
        ? request<{ items: Run[] }>(`polling-streams/${activeStream}/runs`).catch(
            () => null,
          )
        : Promise.resolve(null),
    ]);
    setStreams(s.items);
    setEvents(e.items);
    setUsage(u.items);
    if (activeStream && openStreamRef.current === activeStream && r) {
      setRuns({ stream: activeStream, items: r.items });
    }
  }
  async function run(job: () => Promise<void>, done?: string) {
    setBusy(true);
    setError("");
    setMessage("");
    try {
      await job();
      if (done) setMessage(t(done));
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      if (code === "polling_disabled") setDisabled(true);
      else setError(i18n.exists(code) ? code : "failed");
    } finally {
      setBusy(false);
    }
  }
  useEffect(() => {
    void run(load);
    // Refresh while the page is open so next/last poll times stay current.
    const timer = window.setInterval(() => void load().catch(() => {}), 15000);
    return () => window.clearInterval(timer);
  }, []);

  const action = (stream: string, verb: string, done: string) =>
    run(async () => {
      await request(`polling-streams/${stream}/${verb}`, "POST");
      await load();
    }, done);

  return (
    <div className="eventSourcesPage">
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <h1>{t("event_sources")}</h1>
      <p className="sub">{t("event_sources_sub")}</p>
      {disabled && <p className="notice">{t("polling_disabled")}</p>}
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      {message && (
        <p role="status" className="notice">
          {message}
        </p>
      )}
      <section className="panel">
        <div className="connectionHeader">
          <h2>{t("polling_streams")}</h2>
          <button
            className="secondary"
            disabled={busy}
            onClick={() => void run(load)}
          >
            <RefreshCw size={14} />
            {t("refresh")}
          </button>
        </div>
        {streams.length === 0 ? (
          <p className={busy ? "hint" : "empty"}>{t(busy ? "working" : "no_streams")}</p>
        ) : (
          <div className="tableWrap">
            <table>
              <thead>
                <tr>
                  <th>{t("connection")}</th>
                  <th>JQL</th>
                  <th>{t("interval")}</th>
                  <th>{t("connection_status")}</th>
                  <th>{t("last_poll")}</th>
                  <th>{t("next_poll")}</th>
                  <th>{t("events_detected")}</th>
                  <th>{t("api_requests")}</th>
                  <th>{t("failures")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {streams.map((s) => (
                  <tr key={s.id}>
                    <td>{s.connectionName}</td>
                    <td>
                      <code>{s.jql}</code>
                    </td>
                    <td>{t("seconds", { count: s.interval })}</td>
                    <td>
                      <span className={"status " + s.status}>
                        {t("stream_" + s.status)}
                      </span>
                      {s.lastError && (
                        <small className="hint"> {s.lastError}</small>
                      )}
                    </td>
                    <td>{when(s.lastPollAt)}</td>
                    <td>{s.status === "paused" ? "—" : when(s.nextPollAt)}</td>
                    <td>{s.eventsDetected}</td>
                    <td>{s.apiRequests}</td>
                    <td>
                      {s.failedRequests}
                      {s.consecutiveFailures > 0 &&
                        ` (${s.consecutiveFailures})`}
                    </td>
                    <td className="rowActions">
                      {canPoll && s.status !== "paused" && (
                        <button
                          className="secondary"
                          disabled={busy}
                          onClick={() =>
                            void action(s.id, "poll", "poll_scheduled")
                          }
                        >
                          {t("poll_now")}
                        </button>
                      )}
                      <button
                        className="secondary"
                        disabled={busy}
                        onClick={() =>
                          void run(async () =>
                            setRuns({
                              stream: s.id,
                              items: (
                                await request<{ items: Run[] }>(
                                  `polling-streams/${s.id}/runs`,
                                )
                              ).items,
                            }),
                          )
                        }
                      >
                        {t("view_runs")}
                      </button>
                      {admin && (
                        <>
                          <button
                            className="secondary icon"
                            aria-label={t(
                              s.status === "paused" ? "enable" : "disable",
                            )}
                            disabled={busy}
                            onClick={() =>
                              void action(
                                s.id,
                                s.status === "paused" ? "enable" : "disable",
                                s.status === "paused"
                                  ? "stream_enabled"
                                  : "stream_disabled",
                              )
                            }
                          >
                            {s.status === "paused" ? (
                              <Play size={14} />
                            ) : (
                              <Pause size={14} />
                            )}
                          </button>
                          <button
                            className="secondary icon"
                            aria-label={t("reset_checkpoint")}
                            disabled={busy}
                            onClick={() => {
                              setReset(s.id);
                              setResetTo("");
                            }}
                          >
                            <RotateCcw size={14} />
                          </button>
                        </>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {reset && (
          <form
            className="notice warning"
            onSubmit={(e) => {
              e.preventDefault();
              void run(async () => {
                await request(`polling-streams/${reset}/reset`, "POST", {
                  checkpoint: new Date(resetTo).toISOString(),
                  confirm: true,
                });
                setReset(null);
                await load();
              }, "checkpoint_reset_done");
            }}
          >
            <p>{t("reset_warning")}</p>
            <label>
              {t("reset_to")}
              <input
                type="datetime-local"
                required
                value={resetTo}
                onChange={(e) => setResetTo(e.target.value)}
              />
            </label>
            <div className="actions">
              <button
                type="button"
                className="secondary"
                onClick={() => setReset(null)}
              >
                {t("back")}
              </button>
              <button className="primary" disabled={busy}>
                {t("confirm_reset")}
              </button>
            </div>
          </form>
        )}
        {runs && (
          <>
            <h3>{t("recent_runs")}</h3>
            <div className="tableWrap">
              <table>
                <thead>
                  <tr>
                    <th>{t("started")}</th>
                    <th>{t("window")}</th>
                    <th>{t("connection_status")}</th>
                    <th>{t("issues")}</th>
                    <th>{t("events_detected")}</th>
                    <th>{t("api_requests")}</th>
                  </tr>
                </thead>
                <tbody>
                  {runs.items.map((r) => (
                    <tr key={r.startedAt + r.status}>
                      <td>{when(r.startedAt)}</td>
                      <td>
                        {when(r.windowStart)} – {when(r.windowEnd)}
                      </td>
                      <td>
                        {t("run_" + r.status)}
                        {r.error && ` (${r.error})`}
                      </td>
                      <td>{r.issues}</td>
                      <td>{r.events}</td>
                      <td>{r.requests}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
      </section>
      <div className="columns runColumns">
        <section className="panel">
          <h2>{t("event_history")}</h2>
          {events.length === 0 && <p className="empty">{t("no_events")}</p>}
          <ol className="nodeResults">
            {events.map((e) => (
              <li key={e.id}>
                <div>
                  <strong>
                    {e.resourceKey} ·{" "}
                    {t("option_" + e.type.replace(/\./g, "_"), {
                      defaultValue: e.type,
                    })}
                  </strong>
                  <span className="badge">
                    {e.source} · {when(e.receivedAt)}
                  </span>
                </div>
                {e.changes.length > 0 && (
                  <small>
                    {t("changed_fields")}:{" "}
                    {e.changes.map((c) => c.fieldId).join(", ")}
                  </small>
                )}
                <small className="hint">
                  {e.origin === "brightflow" && (
                    <span className="badge">{t("origin_brightflow")} · </span>
                  )}
                  {t("deliveries", { count: e.deliveries })}
                  {e.suppressed > 0 &&
                    ` · ${t("suppressed", { count: e.suppressed })}`}
                </small>
              </li>
            ))}
          </ol>
        </section>
        <section className="panel">
          <h2>{t("api_usage")}</h2>
          <p className="hint">{t("api_usage_note")}</p>
          {usage.length === 0 ? (
            <p className="empty">{t("no_usage")}</p>
          ) : (
            <div className="tableWrap">
              <table>
                <thead>
                  <tr>
                    <th>{t("connection")}</th>
                    <th>{t("kind")}</th>
                    <th>{t("api_requests")}</th>
                    <th>{t("failures")}</th>
                    <th>{t("rate_limited")}</th>
                    <th>{t("average_ms")}</th>
                  </tr>
                </thead>
                <tbody>
                  {usage.map((u) => (
                    <tr key={u.connectionName + u.kind}>
                      <td>{u.connectionName}</td>
                      <td>{t("usage_" + u.kind)}</td>
                      <td>{u.requests}</td>
                      <td>{u.failures}</td>
                      <td>{u.rateLimited}</td>
                      <td>{u.averageMs}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
