package gogram_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/darxnet/gogram"
)

func TestInMemoryStorer_SetGetFinish(t *testing.T) {
	t.Parallel()

	s := gogram.NewMemoryStateStore()
	defer s.Close() //nolint:errcheck

	ctx := t.Context()

	if err := s.SetState(ctx, 1, 2, "a"); err != nil {
		t.Fatalf("SetState: %v", err)
	}

	state, err := s.GetState(ctx, 1, 2)
	if err != nil || state != "a" {
		t.Fatalf("GetState = %q, %v; want a, nil", state, err)
	}

	if err = s.Finish(ctx, 1, 2); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	if state, _ = s.GetState(ctx, 1, 2); state != "" {
		t.Fatalf("GetState after Finish = %q, want empty", state)
	}
}

func TestInMemoryStorer_TTLExpires(t *testing.T) {
	t.Parallel()

	const ttl = 20 * time.Millisecond

	s := gogram.NewMemoryStateStore(gogram.WithTTL(ttl))
	defer s.Close() //nolint:errcheck

	ctx := t.Context()

	if err := s.SetState(ctx, 1, 2, "a"); err != nil {
		t.Fatalf("SetState: %v", err)
	}

	time.Sleep(2 * ttl)

	if state, _ := s.GetState(ctx, 1, 2); state != "" {
		t.Fatalf("GetState after ttl = %q, want empty", state)
	}
}

// countingStorer counts GetState calls to verify FilterState memoization.
type countingStorer struct {
	gets  atomic.Int32
	state gogram.State
}

func (s *countingStorer) SetState(context.Context, int64, int64, gogram.State) error { return nil }

func (s *countingStorer) GetState(context.Context, int64, int64) (gogram.State, error) {
	s.gets.Add(1)
	return s.state, nil
}

func (s *countingStorer) Finish(context.Context, int64, int64) error { return nil }
func (s *countingStorer) Close() error                               { return nil }

func TestFilterState_MemoizesPerUpdate(t *testing.T) {
	t.Parallel()

	storer := &countingStorer{state: "c"}

	r := gogram.NewRouter()

	var handled gogram.State

	for _, state := range []gogram.State{"a", "b", "c"} {
		r.HandleOnMessage(func(*gogram.Context, *gogram.Message) error {
			handled = state
			return nil
		}, gogram.FilterState(state))
	}

	client, err := gogram.NewClient(testToken, gogram.WithStateStore(storer))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	update := &gogram.Update{Message: &gogram.Message{From: &gogram.User{ID: 7}, Chat: gogram.Chat{ID: 7}}}
	r.Process(gogram.NewTestContext(t.Context(), client, update))

	if handled != "c" {
		t.Fatalf("handled state = %q, want c", handled)
	}

	if gets := storer.gets.Load(); gets != 1 {
		t.Fatalf("GetState calls = %d, want 1 (memoized across 3 routes)", gets)
	}
}

func TestContext_FSM_SetInvalidatesMemo(t *testing.T) {
	t.Parallel()

	storer := &countingStorer{state: "a"}

	client, err := gogram.NewClient(testToken, gogram.WithStateStore(storer))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	update := &gogram.Update{Message: &gogram.Message{From: &gogram.User{ID: 7}, Chat: gogram.Chat{ID: 7}}}
	ctx := gogram.NewTestContext(t.Context(), client, update)

	filter := gogram.FilterState("a")

	filter(ctx)
	filter(ctx)

	if gets := storer.gets.Load(); gets != 1 {
		t.Fatalf("GetState calls = %d, want 1", gets)
	}

	fsm, ok := ctx.FSM()
	if !ok {
		t.Fatal("FSM: expected ok")
	}

	if err = fsm.Set(ctx, "b"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	filter(ctx)

	if gets := storer.gets.Load(); gets != 2 {
		t.Fatalf("GetState calls after Set = %d, want 2 (memo invalidated)", gets)
	}
}

// cancelAwareStorer fails every call whose context is done, like a store
// that passes ctx to its database driver (sqlstore).
type cancelAwareStorer struct {
	countingStorer
}

func (s *cancelAwareStorer) SetState(ctx context.Context, _, _ int64, state gogram.State) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.state = state

	return nil
}

func (s *cancelAwareStorer) GetState(ctx context.Context, userID, chatID int64) (gogram.State, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	return s.countingStorer.GetState(ctx, userID, chatID)
}

func (s *cancelAwareStorer) Finish(ctx context.Context, _, _ int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.state = ""

	return nil
}

// An update drained after Stop runs under a cancelled context. Its state
// must still route it and the Context state methods must still work, or a
// step of a conversation lands in the wrong handler during shutdown.
func TestFSM_WorksWhileStoppedRunDrains(t *testing.T) {
	t.Parallel()

	storer := &cancelAwareStorer{countingStorer{state: "awaiting-name"}}

	client, err := gogram.NewClient(testToken, gogram.WithStateStore(storer))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	var handled string

	r := gogram.NewRouter()
	r.HandleOnMessage(func(ctx *gogram.Context, _ *gogram.Message) error {
		handled = "name step"

		if err := ctx.SetState("awaiting-age"); err != nil {
			t.Errorf("SetState: %v", err)
		}

		if state, err := ctx.State(); err != nil || state != "awaiting-age" {
			t.Errorf("State: got %q, %v; want awaiting-age, nil", state, err)
		}

		if err := ctx.FinishState(); err != nil {
			t.Errorf("FinishState: %v", err)
		}

		return nil
	}, gogram.FilterState("awaiting-name"))
	r.HandleOnMessage(func(*gogram.Context, *gogram.Message) error {
		handled = "fallback"
		return nil
	})

	runCtx, cancel := context.WithCancel(t.Context())
	cancel()

	update := &gogram.Update{Message: &gogram.Message{From: &gogram.User{ID: 7}, Chat: gogram.Chat{ID: 7}}}
	r.Process(gogram.NewTestContext(runCtx, client, update))

	if handled != "name step" {
		t.Fatalf("handled by %q, want name step", handled)
	}

	if storer.state != "" {
		t.Fatalf("state after FinishState: got %q, want empty", storer.state)
	}
}

func TestWithStorer_Default(t *testing.T) {
	t.Parallel()

	storer := &countingStorer{state: "x"}

	client, err := gogram.NewClient(testToken, gogram.WithStateStore(storer))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	update := &gogram.Update{Message: &gogram.Message{From: &gogram.User{ID: 7}, Chat: gogram.Chat{ID: 7}}}
	ctx := gogram.NewTestContext(t.Context(), client, update)

	if !gogram.FilterState("x")(ctx) || gogram.FilterState("y")(ctx) {
		t.Fatal("FilterState must use the client's storer")
	}

	fsm, ok := ctx.FSM()
	if !ok || fsm.Set(ctx, "y") != nil {
		t.Fatal("FSM() must use the client's storer")
	}

	// Without WithStateStore an in-memory storer is the default.
	plain, err := gogram.NewClient(testToken)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx = gogram.NewTestContext(t.Context(), plain, update)

	fsm, ok = ctx.FSM()
	if !ok {
		t.Fatal("default storer expected")
	}

	if err = fsm.Set(ctx, "z"); err != nil {
		t.Fatal(err)
	}

	if !gogram.FilterState("z")(ctx) {
		t.Fatal("state must round-trip through the default storer")
	}
}
