-- Requests (docs/decisions/2026-12-22-site-access-and-requests.md): what a person asked Jarvis to
-- do on the site. A request never becomes an item by itself; the user links it to a feature or
-- closes it. by is the email of an Access sign-in, or the actor of a token.
CREATE TABLE requests (
    id         INTEGER PRIMARY KEY,
    by         TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    feature    TEXT    NOT NULL DEFAULT '',
    closed_at  INTEGER,
    close_note TEXT    NOT NULL DEFAULT ''
);
