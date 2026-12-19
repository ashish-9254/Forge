package server

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	trackerpb "tracker/gen/go/tracker"
)

func TestResolveTaskKey(t *testing.T) {
	sc := newScene(t)
	task := newTask(t, sc, nil)
	key := keyOf(task)

	got, err := sc.srv.ResolveTaskKey(mentorOf(sc.riya), &trackerpb.ResolveTaskKeyRequest{Key: " " + strings.ToLower(key) + " "})
	if err != nil || got.GetId() != taskID(task) || got.GetKey() != key || got.GetTitle() != "Draw the map" ||
		got.GetState() != trackerpb.TaskState_TASK_STATE_BACKLOG {
		t.Fatalf("unexpected result %v, %v", got, err)
	}

	_, hidden := sc.srv.ResolveTaskKey(mentorOf(sc.sana), &trackerpb.ResolveTaskKeyRequest{Key: key})
	_, missing := sc.srv.ResolveTaskKey(mentorOf(sc.riya), &trackerpb.ResolveTaskKeyRequest{Key: sc.key + "-99"})
	wantCode(t, hidden, codes.NotFound)
	wantCode(t, missing, codes.NotFound)
	if status.Convert(hidden).Message() != status.Convert(missing).Message() {
		t.Fatal("a task you cannot see must look exactly like one that does not exist")
	}
	_, err = sc.srv.ResolveTaskKey(mentorOf(sc.riya), &trackerpb.ResolveTaskKeyRequest{Key: taskID(task)})
	wantCode(t, err, codes.InvalidArgument) // an id, not a key
	writeOnly := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	_, err = sc.srv.ResolveTaskKey(writeOnly, &trackerpb.ResolveTaskKeyRequest{Key: key})
	wantCode(t, err, codes.PermissionDenied)
}
