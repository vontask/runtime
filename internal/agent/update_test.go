package agent

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestValveWaitsForWorkAndHoldsBackMore(t *testing.T) {
	var valve valve

	if !valve.enter(t.Context()) || valve.shut() {
		t.Fatal("the valve did not wait for the work that had begun")
	}

	limited, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)

	defer cancel()

	if valve.enter(limited) || !errors.Is(limited.Err(), context.DeadlineExceeded) {
		t.Fatal("new work began while the valve was shut")
	}

	valve.leave()

	if !valve.shut() {
		t.Fatal("the valve still waits after the work has ended")
	}

	entered := make(chan bool)

	go func() { entered <- valve.enter(t.Context()) }()

	valve.open()

	if !<-entered {
		t.Fatal("waiting work did not begin after the valve opened")
	}
}
