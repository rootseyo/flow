package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/report"
)

// reportWrite bounds one report, which may be longer than an ordinary answer.
const reportWrite = 5 * time.Minute

// startedWriter tells whether an error can still become an error answer.
type startedWriter struct {
	http.ResponseWriter
	started bool
}

func (w *startedWriter) Write(data []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(data)
}

// exportReport sends the approval and execution report as CSV (ADR 0031).
func (a *api) exportReport(w http.ResponseWriter, r *http.Request) {
	who, query := actor(r), r.URL.Query()
	period, err := report.ParsePeriod(query.Get("from"), query.Get("to"), who.Timezone)
	if errors.Is(err, report.ErrPeriod) {
		problem(w, 422, err.Error())
		return
	}
	service := report.New(a.store.DB)
	if err := service.Audit(r.Context(), who, period); err != nil {
		internal(w, r, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(reportWrite))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="brightflow-report-%s-%s.csv"`, period.From, period.To))
	out := &startedWriter{ResponseWriter: w}
	err = service.Write(r.Context(), out, who.WorkspaceID, period, query.Get("lang"))
	switch {
	case err == nil:
	case !out.started:
		w.Header().Del("Content-Disposition")
		internal(w, r, err)
	default:
		// A cut file must not look complete, so the connection breaks instead.
		slog.Error("Report export stopped", "error_type", fmt.Sprintf("%T", err))
		panic(http.ErrAbortHandler)
	}
}
