package subagent

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type mockSubAgent struct {
	name    string
	started atomic.Bool
	stopped atomic.Bool
}

func (m *mockSubAgent) Name() string { return m.name }
func (m *mockSubAgent) Start(ctx context.Context) error {
	m.started.Store(true)
	<-ctx.Done()
	return nil
}
func (m *mockSubAgent) Stop() error {
	m.stopped.Store(true)
	return nil
}
func (m *mockSubAgent) Status() SubAgentStatus {
	return SubAgentStatus{Name: m.name, Running: m.started.Load() && !m.stopped.Load()}
}

func TestManager_RegisterAndStart(t *testing.T) {
	mgr := NewAgentManager(NewEventBus())
	agent := &mockSubAgent{name: "test-agent"}
	mgr.Register(agent)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr.StartAll(ctx)
	time.Sleep(50 * time.Millisecond)

	statuses := mgr.Statuses()
	if len(statuses) != 1 {
		t.Fatalf("expected 1 status, got %d", len(statuses))
	}
	if !agent.started.Load() {
		t.Error("agent should be started")
	}

	mgr.StopAll()
	time.Sleep(50 * time.Millisecond)
}

func TestManager_GetEventBus(t *testing.T) {
	bus := NewEventBus()
	mgr := NewAgentManager(bus)
	if mgr.Bus() != bus {
		t.Error("expected same bus")
	}
}
