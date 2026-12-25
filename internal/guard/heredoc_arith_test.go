package guard

import "testing"

// #151: a quoted here-document's body is data, so (( in it is no reason to refuse; a << that may
// be a shift inside (( )) still is.
func TestParseScriptArithmeticAndHeredocs(t *testing.T) {
	for _, s := range []string{
		"python3 - <<'E'\nprint(len((1,2)))\nE",
		"cat > .loop/scratch/fix.py <<'E'\nx = f((a))\nE",
		"cat > .loop/scratch/r.json <<\"EOF\"\n{\"s\": \"((x))\"}\nEOF",
	} {
		if _, err := parseScript(s); err != nil {
			t.Errorf("parseScript(%q) = %v, want ok", s, err)
		}
	}
	for _, s := range []string{
		"echo $((1<<2))",
		"(( x = 1 << 2 ))",
		"((\n x << 2 ))",
		"cat <<E\n$((1<<2))\nE",
		"(( x = 1 << 2 )); cat <<'E'\nhi\nE",
		"(( x = 1 <<'E' ))\n((\nE",
	} {
		if _, err := parseScript(s); err == nil {
			t.Errorf("parseScript(%q) = ok, want refused", s)
		}
	}
}
