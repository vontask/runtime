package main

import (
	"context"
	"fmt"

	"golang.org/x/sys/windows/svc"
)

// service answers the service manager, which ends a program that does not.
type service struct {
	work func(context.Context) error

	// failure is what ended the work, for main to report.
	failure error
}

// Execute implements svc.Handler.
func (service *service) Execute(_ []string, requests <-chan svc.ChangeRequest, states chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())

	defer cancel()

	ended := make(chan error, 1)

	go func() { ended <- service.work(ctx) }()

	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}

	states <- current

	for {
		select {
		case service.failure = <-ended:
			if service.failure != nil {
				return true, 1
			}

			return false, 0
		case request := <-requests:
			if request.Cmd == svc.Stop || request.Cmd == svc.Shutdown {
				current = svc.Status{State: svc.StopPending, WaitHint: 120_000}

				cancel()
			}

			states <- current
		}
	}
}

func serve(work func(context.Context) error) error {
	managed, err := svc.IsWindowsService()

	if err != nil {
		return fmt.Errorf("ask the service manager: %w", err)
	}

	if !managed {
		return attend(work)
	}

	handler := &service{work: work}

	if err := svc.Run("", handler); err != nil {
		return fmt.Errorf("run as a service: %w", err)
	}

	return handler.failure
}
