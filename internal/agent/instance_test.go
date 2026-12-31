package agent

import (
	"context"
	"testing"
)

// Background work keeps references to instances. One that was removed meanwhile must stay removed.
func TestForgottenInstanceCannotBeOccupied(t *testing.T) {
	agent := &Agent{instances: map[string]*instance{}}
	item, err := agent.hold(context.Background(), "i1")
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan *instance)
	go func() {
		next, _ := agent.hold(context.Background(), "i1")
		waited <- next
	}()
	agent.forget(item)
	item.free()
	if item.attempt() || item.acquire(context.Background()) == nil {
		t.Fatal("a removed instance was occupied")
	}
	if next := <-waited; next == nil || next == item || next.attempt() {
		t.Fatal("a waiting operation did not continue with a new instance")
	}
}
