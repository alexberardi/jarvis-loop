package runner

import (
	"os"
	"testing"
)

// MaestroFilter picks the flows of the changed screens plus smoke; anything it cannot place runs
// the whole suite ("", #186).
func TestMaestroFilter(t *testing.T) {
	b, err := os.ReadFile("testdata/maestro-coverage.md")
	if err != nil {
		t.Fatal(err)
	}
	cov := string(b)
	smoke := []string{"nav-tabs"}
	for _, c := range []struct {
		name    string
		changed []string
		want    string
	}{
		{"app.json and a notice only: smoke", []string{"app.json", "NOTICE.md"}, `^(nav-tabs)$`},
		{"a screen with its own flow", []string{"src/screens/Settings/SignalAutomationsScreen.tsx"}, `^(nav-tabs|signal-automations)$`},
		{"a screen named among others in a row", []string{"src/screens/Memories/MemoriesEditScreen.tsx"}, `^(memories|nav-tabs)$`},
		{"a screen with many rows", []string{"src/screens/Household/PeopleScreen.tsx"}, `^(household-edit|household-member-view|household-members|nav-tabs)$`},
		{"a changed flow runs too", []string{"app.json", ".maestro/inbox.yaml"}, `^(inbox|nav-tabs)$`},
		{"a screen's test only: smoke", []string{"src/screens/Settings/__tests__/x.test.tsx", "src/screens/Home/HomeScreen.test.tsx"}, `^(nav-tabs)$`},
		{"a screen with no flow: smoke", []string{"src/screens/Store/StoreBrowseScreen.tsx"}, `^(nav-tabs)$`},
		{"a component: everything", []string{"src/screens/Settings/SignalAutomationsScreen.tsx", "src/components/x.tsx"}, ""},
		{"an unmapped screen: everything", []string{"src/screens/Nope/NopeScreen.tsx"}, ""},
		{"a file inside a screen folder that is no screen: everything", []string{"src/screens/Settings/helpers.ts"}, ""},
		{"no near-name match (DevicesScreen is not DeviceEditScreen's)", []string{"src/screens/Devices/DeviceEditScreen.tsx"}, `^(devices|nav-tabs)$`},
		{"a subflow: everything", []string{".maestro/subflows/login-as.yaml"}, ""},
		{"native or dependency changes: everything", []string{"package.json"}, ""},
		{"ios: everything", []string{"ios/Podfile"}, ""},
		{"nothing changed: everything", nil, ""},
		{"docs: smoke", []string{"docs/x.md"}, `^(nav-tabs)$`},
		{"an asset: smoke", []string{"assets/icon.png"}, `^(nav-tabs)$`},
		{"NOTICE: smoke", []string{"NOTICE"}, `^(nav-tabs)$`},
		{"the app root: everything", []string{"App.tsx"}, ""},
		{"the entry: everything", []string{"index.ts"}, ""},
		{"a config plugin: everything", []string{"plugins/withGradleMemory.js"}, ""},
		{"a native module: everything", []string{"modules/jarvis-wav-recorder/index.ts"}, ""},
		{"a target: everything", []string{"targets/x/y.swift"}, ""},
		{"metro config: everything", []string{"metro.config.js"}, ""},
		{"COVERAGE.md itself: everything", []string{"app.json", ".maestro/COVERAGE.md"}, ""},
		{"another .maestro file: everything", []string{".maestro/scripts/seed.js"}, ""},
	} {
		if got := MaestroFilter(cov, c.changed, smoke); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := MaestroFilter("", []string{"app.json"}, smoke); got != "" {
		t.Errorf("no COVERAGE.md: %q, want the whole suite", got)
	}
	if got := MaestroFilter(cov, []string{"app.json"}, nil); got != "" {
		t.Errorf("no smoke flow and nothing to run: %q, want the whole suite", got)
	}
}
