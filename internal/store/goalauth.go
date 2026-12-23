package store

import (
	"context"
	"strings"
)

// Who may change a goal (docs/decisions/2026-12-23-goals-and-scenarios.md): approving its
// scenarios, editing, adding or removing one, and dropping it are the user's alone, through their
// own token. A runner, the orchestrator, the orchestrator acting for the user and a Slack action
// are all refused here, in the store, whatever route reached it. Agents write scenarios only as a
// plan turn's draft (ApplyGoalDraft), which an approved goal refuses.

// CodeNotUser refuses a goal change by anyone but the user's token.
const CodeNotUser = "not_user"

// goalUser refuses actor unless it is the user's own token, not acting through someone else.
func goalUser(ctx context.Context, actor string) error {
	if !strings.HasPrefix(actor, "user:") || ViaFrom(ctx) != "" {
		return errf(CodeNotUser, "only the user changes a goal's scenarios (%s cannot)", actor)
	}
	return nil
}
