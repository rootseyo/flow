package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	maxStreams      = 32
	streamPoll      = 300 * time.Millisecond
	streamHeartbeat = 15 * time.Second
	streamLifetime  = 10 * time.Minute
	streamWrite     = 10 * time.Second
)

// events streams execution snapshots as Server-Sent Events. It sends the
// current state immediately, then each change, and ends after a terminal state.
// Polling keeps the stream correct when the worker runs in another process.
func (h workflowRoutes) events(w http.ResponseWriter, r *http.Request) {
	select {
	case h.streams <- struct{}{}:
		defer func() { <-h.streams }()
	default:
		w.Header().Set("Retry-After", "5")
		problem(w, 429, "try_later")
		return
	}
	workspace, id := actor(r).WorkspaceID, chi.URLParam(r, "id")
	current, err := h.service.Execution(r.Context(), workspace, id)
	if err != nil {
		replyWorkflow(w, r, 200, nil, err, "execution_not_found")
		return
	}
	control := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	send := func(format string, args ...any) bool {
		if control.SetWriteDeadline(time.Now().Add(streamWrite)) != nil {
			// Without per-write deadlines the server write timeout would cut the stream.
			return false
		}
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return control.Flush() == nil
	}
	emit := func(execution workflow.Execution) bool {
		data, err := json.Marshal(execution)
		return err == nil && send("event: execution\ndata: %s\n\n", data)
	}
	if !emit(current) || terminal(current) {
		return
	}
	poll := time.NewTicker(streamPoll)
	defer poll.Stop()
	heartbeat := time.NewTicker(streamHeartbeat)
	defer heartbeat.Stop()
	deadline := time.NewTimer(streamLifetime)
	defer deadline.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			// The browser reconnects and receives a fresh snapshot.
			return
		case <-heartbeat.C:
			if !send(": keep-alive\n\n") {
				return
			}
		case <-poll.C:
			next, err := h.service.Execution(r.Context(), workspace, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return
			}
			if err != nil {
				continue
			}
			if next.Status == current.Status && next.WaitingFor == current.WaitingFor && len(next.Nodes) == len(current.Nodes) {
				continue
			}
			current = next
			if !emit(current) || terminal(current) {
				return
			}
		}
	}
}

func terminal(e workflow.Execution) bool { return e.Status == "succeeded" || e.Status == "failed" }
