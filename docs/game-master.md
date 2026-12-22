# Game master's guide

How to run the game day to day once the server is installed ([installation.md](installation.md)) and operated ([operations.md](operations.md)): what turns by itself, what stops and when, a monthly routine, and the traps. Every page named here is in the web admin; the details are in [web.md](web.md) and its pages under [web/](web/).

## Clocks

- **The game day** switches at midnight, server time (`TZ`): daily tasks, daily challenges, the login calendar, the Vortex of the day.
- **The game week** switches on Monday at midnight, server time: featured gates, featured event and its Bazaar, Frontier Hunter investigation.
- **The Colosseum season** is the month: it switches on the 1st at midnight, server time.

The dashboard shows the next switchovers. **Calendar** shows the coming weeks source by source, and "view the game at…" shows everything active at a given instant ([web/missions.md](web/missions.md)).

## What turns by itself

| What | Rhythm | Where to change it |
|---|---|---|
| Featured gates | every week, in the order of the rotation | Gates ([web/gates.md](web/gates.md)) |
| Featured event and its Bazaar | every week: week `s` features the event `(s − first week) mod n` of the pool | Events ([web/events.md](web/events.md#event-rotation)) |
| Daily tasks | every game day, three tasks drawn | read-only ([web/challenges.md](web/challenges.md#daily-tasks-and-challenges)) |
| Frontier Hunter | weekly ranking, rewards to claim; with a list of events in turn (extension X30), the event changes on Monday | Challenges ([web/challenges.md](web/challenges.md#events-in-turn-extension-x30)) |
| Colosseum | monthly season | read-only |
| Gift campaigns repeated every week or month | at their time, as long as the web admin runs | Gifts ([web/gifts.md](web/gifts.md#recurring-campaigns-extension-x28)) |
| Comeback gift | at the first login after N days of absence | Gifts › Comeback gift ([web/gifts.md](web/gifts.md#comeback-gift-extension-x29)) |
| Arena bots | at Arena searches, in the share you set | Challenges › Arena ([web/challenges.md](web/challenges.md#arena-bots-extension-x27)) |
| Scheduled changes | at their date, then back at the return date if you gave one | Overlay › Scheduled ([web/overlay.md](web/overlay.md#scheduled-changes-extension-x31)) |

## What stops, and when

These do not start again by themselves. The home page flags in **To do** those that need an action, and lists under **Coming up** the dates of the next 14 days:

- **The login calendar** stops at its last cell, unless its repeat mode makes it start again (extension X26). The home page counts the players who reached the last day.
- **A gift campaign** goes out once, unless it repeats. A failed occurrence stops its series until it is resumed.
- **Next week's featured gates** need their tile image in the content. Without it, the tile stays empty. "To do" names them before Monday.
- **The Frontier Hunter event** stays the same until you name another one (extension X7), unless you give a list of events in turn (extension X30).
- **An event dungeon** opens and closes through a window of `rules.json`. During its week, a featured event keeps its dungeons open even when such a window closes them or their area (extension X35); the event rotation closes none ([web/events.md](web/events.md#event-rotation)).
- **A scheduled change** that the server could not write: a file changed by hand since, or a change it would now reject (extension X31). The home page shows it for 14 days with its reason; nothing was written.

## When a change is seen

- **Live**: some overlay files are read again when they change: tuning, capture, starter pack, comeback gift, Arena bots, and others. The overlay page says, for each file, whether it is applied.
- **At restart**: the others show "pending restart" on the dashboard, for example the event rotation, the Bazaar and the calendar days. Restart from the overlay page (`BF_WEB_RESTART=true`) or with `docker compose restart bfserver` ([web/overlay.md](web/overlay.md)).
- **At the next launch of the game**: what the client reads in `Initialize`, such as banners, windows and icons ([web/events.md](web/events.md#when-the-game-sees-it)).
- Every editor has "Validate as a dry run": the server's verdict without writing anything.
- **At a date**: a dry run the server accepts offers "Schedule this change for later…". The server writes it at that date on your behalf, and can put the files back at a second date (extension X31). A change of a file read at startup still waits for a restart, unless you tick the restart just after (owner, `BF_WEB_RESTART=true`). Prepare a seasonal event and its end on the same day: both changes are kept and run in turn.

## Monthly routine

1. **Home page**: **To do** from the top, then **Coming up**.
2. **Calendar**: the next four weeks. Is there a featured event every week? Does each next gate have its image?
3. **Login calendar**: how many players reached the end? Write the next month's calendar, or let it start again.
4. **Gifts**: the scheduled and recurring campaigns. Plan the month's gift or the compensation for a downtime (templates).
5. **Scheduled changes** (Overlay › Scheduled): what the server will write this month, and nothing failed.
6. **Missing files** (System › Operations): files the phones asked for and did not find. Add them to the content, then reload ([web/challenges.md](web/challenges.md#missing-files)).
7. **Backups**: last backup and restore test ([web/backups.md](web/backups.md)).
8. **Audit log**: what the other admins changed.

## Traps

- **Images live in the phone's cache.** A new image is shown at the next visit. A replaced image may never be shown, because the phone keeps its old copy (extension X25 repairs the ones it can). Give a new image a new name rather than replacing one.
- **The weeks shift.** Adding or removing an event from the rotation moves every coming week. The rotation page shows the weeks that change before you write.
- **Without the web admin**, the scheduler does not run. A scheduled campaign or overlay change waits for the next startup with the admin.
- **A file changed by hand stops a scheduled change of it.** The scheduled change was checked on the content of its day: change the file through a scheduled change too, or schedule again after your edit.
- **The client keeps its own tables.** Changing a table the client keeps, such as the Frontier Gate rewards, does not change what it shows. Each module page says which tables are the server's alone.
- **The game day is the server's.** `TZ` decides when a day and a week switch. Change it only between two seasons, and announce it.
- **Sensitive mode.** A campaign to all players asks for the password again. Use the preview ("Count the players") before sending.
- **Back up before a large change** (new rotation, import of a layer). The overlay keeps a version of each file it replaces.
