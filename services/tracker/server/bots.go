package server

import (
	"context"
	"errors"
	"slices"
	"strings"

	"tracker/auth"
	"tracker/domain"
	identitypb "tracker/gen/go/identity"
	"tracker/store"
)

// Agents are never project members. The calls that use the helpers below let an agent whose token
// carries agents:log read every project; every other call still treats it as an outsider, and it
// never sees internal items. The review job's token has no agents:log, so if it leaks from GitHub
// it still reads acceptance criteria and nothing else.

// SetTriageBot names the one agent that may write internal comments. Empty means none.
func (s *Server) SetTriageBot(id string) { s.triageBot = strings.ToLower(strings.TrimSpace(id)) }

// agentToken says whether a token has the shape of a working agent's: no platform roles, and
// agents:log among its scopes.
func agentToken(c auth.Caller) bool {
	return len(c.Roles) == 0 && slices.Contains(c.Scopes, "agents:log")
}

func (s *Server) isTriageBot(c auth.Caller) bool {
	return agentToken(c) && s.triageBot != "" && c.MemberID == s.triageBot
}

// isBot also asks the member cache, so a person with no roles is not mistaken for an agent.
func (s *Server) isBot(ctx context.Context, caller auth.Caller) (bool, error) {
	if !agentToken(caller) {
		return false, nil
	}
	people, err := s.members.Resolve(ctx, []string{caller.MemberID})
	if err != nil {
		return false, internal(ctx, "resolve caller", err)
	}
	return people[caller.MemberID].GetKind() == identitypb.MemberKind_MEMBER_KIND_BOT, nil
}

// seesAll says whether a list covers every project: for an Admin or an agent.
func (s *Server) seesAll(ctx context.Context, caller auth.Caller) (bool, error) {
	if caller.IsAdmin() {
		return true, nil
	}
	return s.isBot(ctx, caller)
}

func (s *Server) readableTask(ctx context.Context, caller auth.Caller, ref domain.TaskRef) (store.Task, error) {
	bot, err := s.isBot(ctx, caller)
	if err != nil {
		return store.Task{}, err
	}
	if bot {
		return s.taskByRef(ctx, ref)
	}
	return s.visibleTask(ctx, caller, ref)
}

func (s *Server) readableProject(ctx context.Context, caller auth.Caller, ref string) (store.Project, error) {
	bot, err := s.isBot(ctx, caller)
	if err != nil {
		return store.Project{}, err
	}
	if !bot {
		return s.visibleProject(ctx, caller, ref)
	}
	project, err := s.db.Store().FindProject(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return store.Project{}, errNoSuchProject
	}
	if err != nil {
		return store.Project{}, internal(ctx, "find project", err)
	}
	return project, nil
}
