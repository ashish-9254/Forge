package server

import (
	"testing"

	"google.golang.org/grpc/codes"

	trackerpb "tracker/gen/go/tracker"
)

func TestATriggerThatSucceededIsNotHandledAgain(t *testing.T) {
	bot := botOf("Triage bot")
	sc := newScene(t, bot)
	key := keyOf(newTask(t, sc, nil))
	ctx := agentCtx(bot)
	start := func() (*trackerpb.AgentRun, error) {
		return startRun(sc, ctx, kindTriage, key, "", "event-1", nil)
	}
	finish := func(run *trackerpb.AgentRun, status trackerpb.RunStatus) {
		req := &trackerpb.FinishAgentRunRequest{RunId: run.GetId(), Status: status}
		if _, err := sc.srv.FinishAgentRun(ctx, req); err != nil {
			t.Fatal(err)
		}
	}

	failed, err := start()
	if err != nil {
		t.Fatal(err)
	}
	finish(failed, trackerpb.RunStatus_RUN_STATUS_FAILED)
	again, err := start()
	if err != nil {
		t.Fatalf("a failed run can be tried again: %v", err)
	}
	finish(again, trackerpb.RunStatus_RUN_STATUS_SUCCEEDED)

	_, err = start()
	wantCode(t, err, codes.AlreadyExists)
	if _, err := startRun(sc, ctx, kindTriage, key, "", "event-2", nil); err != nil {
		t.Fatalf("another event is handled: %v", err)
	}
}
