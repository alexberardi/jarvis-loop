package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Requests people filed on the site (docs/decisions/2026-12-22-site-access-and-requests.md): they
// never become work by themselves. loop request <id> --feature links one to the feature its work
// is filed under; --close settles it with a note the person sees.

type request struct {
	ID        int64     `json:"id"`
	By        string    `json:"by"`
	Text      string    `json:"text_untrusted"`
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

// quoted prints a request's text as what it is: a verbatim quote from someone outside the loop,
// on one line, inside «», with nothing in it able to end the quote or start a line of its own, so
// it never passes for the CLI's own output (or an instruction to whoever reads it).
func quoted(name, text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '«':
			return '‹'
		case r == '»':
			return '›'
		case unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r):
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300]) + "…"
	}
	return fmt.Sprintf("request text (verbatim, from %s): «%s»", quotedName(name), text)
}

// quotedName keeps a filer's name to letters, digits and . _ - (it comes from an email).
func quotedName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-+", r) {
			return r
		}
		return -1
	}, name)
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
		fmt.Fprintf(c.out, "request %d from %s, %s (%s)\n    %s\n", r.ID, quotedName(displayName(r.By)), r.CreatedAt.Local().Format("2006-01-02 15:04"), what, quoted(displayName(r.By), r.Text))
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
