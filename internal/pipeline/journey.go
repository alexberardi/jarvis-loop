package pipeline

// The staging-journey suite (#251, docs/decisions/2026-12-28-staging-journey-suite.md): a merge
// whose PR paths touch setup, add-ons, sign-ins or settings queues a run of it, and its item's qa
// ping to the user waits until a run claimed after the merge is green.

// JourneyRules are the paths the journey covers, per repo, as hold rules are written (the glob and
// repo matching of MatchHoldRules; Name is the area).
var JourneyRules = []HoldRule{
	// Setup: the first-run wizard and pairing the agent.
	{Name: "setup", Repo: ServerRepo, Glob: "web/admin/src/components/setup/**"},
	{Name: "setup", Repo: ServerRepo, Glob: "web/admin/src/components/wizard/**"},
	{Name: "setup", Repo: ServerRepo, Glob: "internal/agent/firstrun/**"},
	{Name: "setup", Repo: ServerRepo, Glob: "internal/modules/cc/pairing*.go"},
	// Add-ons: the Pantry store and installing a package onto the agent.
	{Name: "add-ons", Repo: ServerRepo, Glob: "web/admin/src/components/addons/**"},
	{Name: "add-ons", Repo: ServerRepo, Glob: "web/admin/src/pages/AddonsPage*"},
	{Name: "add-ons", Repo: ServerRepo, Glob: "internal/modules/cc/packages*.go"},
	{Name: "add-ons", Repo: ServerRepo, Glob: "internal/modules/cc/pantry_*.go"},
	{Name: "add-ons", Repo: ServerRepo, Glob: "internal/modules/cc/testinstall*.go"},
	// The add-ons the journey installs.
	{Name: "add-ons", Repo: "alexberardi/jarvis-cmd-calendar", Glob: "**"},
	{Name: "add-ons", Repo: "alexberardi/jarvis-cmd-email", Glob: "**"},
	// Sign-ins: accounts, connectors and their OAuth.
	{Name: "sign-ins", Repo: ServerRepo, Glob: "internal/modules/cc/account_signins*.go"},
	{Name: "sign-ins", Repo: ServerRepo, Glob: "internal/modules/cc/connector*.go"},
	{Name: "sign-ins", Repo: ServerRepo, Glob: "internal/modules/cc/connectors/**"},
	{Name: "sign-ins", Repo: ServerRepo, Glob: "internal/modules/auth/**"},
	{Name: "sign-ins", Repo: ServerRepo, Glob: "web/admin/src/components/accounts/**"},
	{Name: "sign-ins", Repo: ServerRepo, Glob: "web/admin/src/components/connectors/**"},
	{Name: "sign-ins", Repo: ServerRepo, Glob: "web/admin/src/pages/ConnectorsPage*"},
	// Settings.
	{Name: "settings", Repo: ServerRepo, Glob: "web/admin/src/components/settings/**"},
	{Name: "settings", Repo: ServerRepo, Glob: "internal/platform/settings/**"},
	{Name: "settings", Repo: ServerRepo, Glob: "internal/agent/settings/**"},
	{Name: "settings", Repo: ServerRepo, Glob: "internal/modules/cc/*settings*.go"},
	// The journey itself.
	{Name: "journey", Repo: ServerRepo, Glob: "e2e/web/journey/**"},
	{Name: "journey", Repo: ServerRepo, Glob: "tools/journeyseed/**"},
}

// JourneyCovered says a merge of repo with these changed paths (the merged advance's
// changed_paths) is one the journey covers. Unreadable paths are not.
func JourneyCovered(repo string, changed []string) bool {
	if repo == "" || len(changed) == 0 {
		return false // ruleApplies gives an unknown repo every rule; here that would cover anything
	}
	paths, err := ParseChangedPaths(changed)
	return err == nil && len(MatchHoldRules(JourneyRules, repo, paths)) > 0
}
