package runner

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// MaestroFilter is the --filter regexp (jarvis-server's `scripts/e2e ios|android --filter`) for a
// mobile change's verify: the Maestro flows that cover the changed screens, as the mobile repo's
// .maestro/COVERAGE.md (coverage, its text) maps them, the flows the change edits, and smoke (flow
// slugs, e.g. nav-tabs). Only docs, assets, notices, app.json and tests are smoke-only; "" means
// the whole suite: any other change (a component, an unmapped screen, a subflow, App.tsx,
// modules/, plugins/, dependencies, COVERAGE.md itself), no COVERAGE.md, or nothing changed.
// The regression run plays the whole suite either way (#186).
func MaestroFilter(coverage string, changed []string, smoke []string) string {
	rows := coverageRows(coverage)
	if len(rows) == 0 || len(changed) == 0 {
		return ""
	}
	flows := slices.Clone(smoke)
	for _, p := range changed {
		base := path.Base(p)
		switch {
		case p == ".maestro/COVERAGE.md":
			return "" // the map itself changed: the head's copy cannot pick the flows that check it
		case strings.Contains(p, "__tests__/") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
			p == "jest.setup.js":
			// tests change no screen
		case p == "app.json" || path.Ext(p) == ".md" || strings.HasPrefix(p, "docs/") ||
			strings.HasPrefix(base, "NOTICE") || strings.HasPrefix(base, "LICENSE") ||
			strings.HasPrefix(p, "assets/") || strings.HasPrefix(p, "screenshots/") ||
			(!strings.Contains(p, "/") && path.Ext(p) == ".png"):
			// known not to change what the flows see: smoke covers it
		case strings.HasPrefix(p, ".maestro/subflows/"):
			return ""
		case strings.HasPrefix(p, ".maestro/"):
			dir, f := path.Split(p)
			if dir != ".maestro/" || path.Ext(f) != ".yaml" {
				return ""
			}
			flows = append(flows, strings.TrimSuffix(f, ".yaml"))
		case strings.HasPrefix(p, "src/screens/"):
			fs, ok := screenFlows(rows, strings.TrimPrefix(p, "src/screens/"))
			if !ok {
				return ""
			}
			flows = append(flows, fs...)
		default:
			return "" // app root, native modules, plugins, dependencies, anything else
		}
	}
	if len(flows) == 0 {
		return ""
	}
	slices.Sort(flows)
	flows = slices.Compact(flows)
	for i, f := range flows {
		flows[i] = regexp.QuoteMeta(f)
	}
	return "^(" + strings.Join(flows, "|") + ")$"
}

// coverageRow is one row of COVERAGE.md's screen table.
type coverageRow struct{ screen, status, flows string }

// coverageRows reads the `| Screen (src/screens/) | Status | Flow / reason |` table.
func coverageRows(md string) []coverageRow {
	var rows []coverageRow
	for _, line := range strings.Split(md, "\n") {
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 3 || !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		r := coverageRow{strings.TrimSpace(cells[0]), strings.TrimSpace(cells[1]), cells[2]}
		if r.status == "Status" || strings.HasPrefix(r.status, "-") {
			continue
		}
		rows = append(rows, r)
	}
	return rows
}

var yamlFlow = regexp.MustCompile(`[\w./-]+\.yaml`)

// screenFlows are the top-level flows of the rows naming the screen file rel ("Settings/X.tsx");
// ok is false when no row names it.
func screenFlows(rows []coverageRow, rel string) (flows []string, ok bool) {
	dir, file := path.Split(rel)
	if dir == "" || strings.Count(dir, "/") != 1 {
		return nil, false
	}
	name := regexp.MustCompile(`\b` + regexp.QuoteMeta(strings.TrimSuffix(file, path.Ext(file))) + `\b`)
	for _, r := range rows {
		screens, _, _ := strings.Cut(r.screen, ":")
		if !strings.HasPrefix(screens, dir) || !name.MatchString(strings.TrimPrefix(screens, dir)) {
			continue
		}
		ok = true
		if r.status != "flow" {
			continue
		}
		for _, f := range yamlFlow.FindAllString(r.flows, -1) {
			if !strings.Contains(f, "/") {
				flows = append(flows, strings.TrimSuffix(f, ".yaml"))
			}
		}
	}
	return flows, ok
}
