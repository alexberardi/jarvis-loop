package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Requests people filed on the site (docs/decisions/2026-12-22-site-access-and-requests.md): they
// never become work by themselves. loop request <id> --feature links one to the feature its work
// is filed under; --close settles it with a note the person sees.

type request struct {
	ID        int64     `json:"id"`
	By        string    `json:"by"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	Feature   string    `json:"feature"`
	CloseNote string    `json:"close_note"`
	Status    string    `json:"status"`
}

// displayName is a filer as the site shows them: an email's part before the @, a token's name.
func displayName(by string) string {
	if i := strings.IndexByte(by, '@'); i >= 0 {
		return by[:i]
	}
	if _, name, ok := strings.Cut(by, ":"); ok {
		return name
	}
	return by
}

func cmdRequests(c *client, _ []string, _ map[string][]string) error {
	var list []request
	if _, err := c.json("GET", "/requests", nil, &list); err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(c.out, "no open requests")
		return nil
	}
	for _, r := range list {
		what := "new"
		if r.Feature != "" {
			what = "feature " + r.Feature + ", " + strings.ToLower(r.Status)
		}
		fmt.Fprintf(c.out, "request %d from %s, %s (%s): %s\n", r.ID, displayName(r.By), r.CreatedAt.Local().Format("2006-01-02 15:04"), what, oneLine(r.Text))
	}
	return nil
}

func cmdRequest(c *client, pos []string, f map[string][]string) error {
	n, err := strconv.ParseInt(pos[0], 10, 64)
	if err != nil || n <= 0 {
		return usageError(fmt.Sprintf("%q is not a request id", pos[0]))
	}
	id := strconv.FormatInt(n, 10)
	_, feature := f["feature"]
	_, closing := f["close"]
	if feature == closing {
		return usageError("request <id> takes one of --feature NAME or --close \"<note>\"")
	}
	var r request
	if feature {
		if _, err := c.json("POST", "/requests/"+id+"/feature", map[string]string{"feature": last(f, "feature")}, &r); err != nil {
			return err
		}
		if r.Feature == "" {
			fmt.Fprintf(c.out, "request %d is in no feature (%s)\n", r.ID, r.Status)
		} else {
			fmt.Fprintf(c.out, "request %d follows feature %s (%s); file its work with --feature %s\n", r.ID, r.Feature, r.Status, r.Feature)
		}
		return nil
	}
	if _, err := c.json("POST", "/requests/"+id+"/close", map[string]string{"note": last(f, "close")}, &r); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "request %d closed\n", r.ID)
	return nil
}
