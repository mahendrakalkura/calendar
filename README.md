# calendar

A TUI that shows calendar events across multiple Google accounts in a single merged table. It shows today and the next 30 days, as many as the screen holds, scrolling for the rest, deduplicates events that appear on more than one calendar, highlights the next upcoming event, and drops each event as soon as it ends. The table refreshes every minute. A background refresh fetches from Google every 5 minutes.

Every fetch from Google also accepts each unanswered invite in that window that has a meeting link, on behalf of the invited account. Invites without a meeting link stay unanswered and still show in the table. It changes only that account's own RSVP, skips events the account organizes, cancelled events, and events that have ended, and leaves accepted, tentative, and declined responses as they are.

## Setup

### 1. OAuth client

Create an OAuth client of type "Desktop app" in the Google Cloud console with the Calendar API enabled, download its JSON, and save it as `credentials.json` in the repo root:

```json
{
  "installed": {
    "client_id": "...",
    "client_secret": "...",
    "auth_uri": "https://accounts.google.com/o/oauth2/auth",
    "token_uri": "https://oauth2.googleapis.com/token",
    "redirect_uris": ["http://localhost"]
  }
}
```

### 2. accounts.json

Copy `accounts.example.json` to `accounts.json` and list one entry per calendar:

```json
{
  "accounts": [
    {
      "authuser": "0",
      "calendar_id": "primary",
      "name": "account-1",
      "priority": 0,
      "token_file": "tokens/token-account-1.json"
    },
    {
      "authuser": "1",
      "calendar_id": "primary",
      "name": "account-2",
      "priority": 1,
      "token_file": "tokens/token-account-2.json"
    }
  ]
}
```

- `authuser` - optional. The Google account index used to rewrite `meet.google.com` links so they open under the right session in a multi-account browser. Omit it if you do not need this.
- `calendar_id` - `primary`, or a specific calendar address.
- `name` - label for logs and re-auth prompts.
- `priority` - optional (default 0). When the same event appears on multiple calendars, the account with the higher `priority` number wins the dedup and its name appears in the Client column.
- `token_file` - where this account's OAuth token is stored (created on first run).

### 3. Authorize

On first run (or whenever a token is rejected at startup) the CLI starts a local-loopback OAuth flow, opens your browser, and writes the resulting token to that account's `token_file` under `tokens/`. These token files contain refresh tokens and are kept out of git via `.gitignore`.

The app asks for Calendar events write access, so it can accept invites, plus read-only Calendar access. A token saved before auto-accept holds read-only access only, so the first startup fetch that finds an unanswered invite opens the browser to authorize that account again.

## Caching

Results are cached in `events.json` with a 60-minute TTL, keyed by `calendar_id|week_start`.

- `make run` uses the cache when fresh.
- `make run force` bypasses the cache and refetches.
- A background force refresh rewrites `events.json` every 5 minutes.

## Usage

```bash
make run            # IST (default)
make run PST        # different timezone abbreviation
make run IST force  # refetch, bypass cache
```

- Type in the filter at the top to search every event. Each typed word must start a word of the event title, the account, the calendar address, or the account label, ignoring case and punctuation.
- Up and Down scroll the table, and Esc quits.
- The screen clock updates every minute.
- A background force refresh fetches from Google every 5 minutes.
- A rejected token during a refresh shows in the status line; restart the program to re-authorize.
