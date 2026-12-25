package pipeline

import "testing"

func TestAutoSuite(t *testing.T) {
	for _, c := range []struct {
		tests []string
		want  string
	}{
		{[]string{".maestro/schedules.yaml"}, SuiteMobile},
		{[]string{"jarvis-node-mobile/.maestro/a.yaml", "mobile: Schedules"}, SuiteMobile},
		{[]string{"e2e/web/tests/inbox.spec.ts", "web: login › x"}, SuiteWeb},
		{[]string{".maestro/a.yaml", "e2e/web/tests/inbox.spec.ts"}, SuiteAll},
	} {
		if got := AutoSuite(c.tests); got != c.want {
			t.Errorf("AutoSuite(%q) = %s, want %s", c.tests, got, c.want)
		}
	}
}
