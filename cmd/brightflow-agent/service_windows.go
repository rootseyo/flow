package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/runner"
	"golang.org/x/sys/windows/svc"
)

const serviceName = "BrightFlowAgent"

type service struct{ run func(context.Context) error }

// runAsService runs the agent under the Windows service control manager when
// it was started as a service, and reports whether it did.
func runAsService(run func(context.Context) error) bool {
	inService, err := svc.IsWindowsService()
	if err != nil || !inService {
		return false
	}
	if err := svc.Run(serviceName, service{run}); err != nil {
		slog.Error("Agent service failed", "error", err)
	}
	return true
}

func (s service) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.run(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			// A clean stop after revocation must not trigger the recovery
			// actions; any other failure should.
			if err == nil || errors.Is(err, runner.ErrRejected) {
				if err != nil {
					slog.Error("Agent stopped", "error", err)
				}
				return false, 0
			}
			slog.Error("Agent stopped", "error", err)
			return true, 1
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				status <- request.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		}
	}
}
