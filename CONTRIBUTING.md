# Contributing to Hearth

Hearth is a suite of apps that a family, a team or a school runs on its
own server: files, mail, calendars, notes, chat and more, in one web app.
New apps are written into Hearth and proposed here on GitHub. The
maintainer reviews each one, and merging it is the approval; from then on
it is part of every Hearth. There is no store and no plug-ins: Hearth
never loads code while it runs.

Bug reports, corrections to the manual and small fixes are just as
welcome. For those, skip to [Proposing a change](#proposing-a-change).

## What fits

- One clear job that people in a family, a team or a school have. If it
  takes three sentences to say what it is for, it is probably two apps.
- Something ordinary people can use without reading about it first.
- Everything stays on the server. No tracking, no statistics sent
  anywhere, and no request to an outside service unless the person or the
  administrator has set that service up.
- It uses what Hearth has: its accounts, groups and teams, its files, its
  notifications, its look.

What does not fit, however well it is made:

- an app with its own accounts, sign-in or user list;
- one that needs a paid service or a particular company to work;
- advertising, or anything that measures people;
- a way to load or run other people's code inside Hearth;
- a second way to do what an app here already does. Improve that app
  instead;
- something only one organisation needs.

## Talk about it first

Open an issue with "Idea for an app" before you write much. Say who it is
for and what they do with it; a sketch on paper is fine. The answer may be
yes, yes but smaller, or no, and all three are cheaper before the code
than after it. A small fix needs no issue.

## Running Hearth on your computer

[Building from source](docs/manual/reference/building.md) has the steps,
from an empty folder to Hearth open in your browser. You need Linux (or
WSL on Windows), Docker, Go and Node.js.

## Writing an app

1. Follow [Your first app](docs/manual/reference/first-app.md) once. It
   builds a small app with everything an app here has, and every command
   in it works as written.
2. Read [Adding a module](docs/manual/reference/modules.md) for what else
   an app can have: a section on Home, settings, entries in Files.
3. Look at an app close to yours. Deck is a good one to read:
   `internal/deck`, `internal/httpapi/deck.go` and
   `web/src/screens/deck`.

How the code is written:

- Comments say what a package, a type or a function is for, and why it is
  the way it is.
- Small packages with one job, clear names, no code that nothing uses.
- Screens are built from the parts in `web/src/ui` and take their colours
  and sizes from `web/src/styles.css`.
- Words on the screen are labels, not explanations. The manual explains.
- A new library needs a good reason, a licence that fits, and a pinned
  version. Ask in the issue.

## Proposing a change

1. Fork [ifedan-ed/hearth](https://github.com/ifedan-ed/hearth) and make a
   branch from `main`. The files for installing Hearth are in the same
   repository, in `deploy` (the Compose example is `deploy/compose`);
   [Installing](docs/manual/admin/install.md) explains them.
2. One app or one fix in a proposal. Keep it up to date by rebasing on
   `main`, not by merging `main` into it.
3. Write commit messages that say what changed and why. Leave out lines
   that tools add about themselves. Use any tool you like, but you answer
   for every line you propose, and you should be able to explain it.
4. Open the pull request. Its form has the list below.

What it must have:

- Rights checked on the server. The screen may hide a button; the server
  refuses. Tests show that a stranger and a guest are refused.
- Tests: Go tests of the rules, and a browser test of the app at computer
  and phone size.
- Pictures of every new screen, on a computer and a phone, in light and
  dark.
- A page in the manual (`docs/manual/user`), written for the people who
  use it.
- Migrations that are safe while the version before yours still runs. A
  new table always is; changing or removing something that exists takes
  two releases.
- Only sample data in tests and pictures: no real people, addresses or
  servers.

## Your work and the licence

Hearth is under the [GNU AGPL, version 3 or later](LICENSE). By proposing
a change you agree that it is published under that licence. You keep your
copyright; there is nothing to sign. Propose only your own work, or work
whose licence allows it here, and say where it came from in the pull
request and in [NOTICE](NOTICE).

## What happens to your proposal

1. The maintainer reads it here, and asks for changes here. There is one
   maintainer, so it may take a while; there is no promised time. The
   tests do not start by themselves on a pull request. You can run them
   in your fork
   ([how](docs/manual/reference/testing.md#in-a-fork-on-github)).
2. Hearth's main repository is on the maintainer's own server, and this
   one on GitHub is a copy of it, made again after each change. So a
   proposal is not merged with GitHub's button. The maintainer brings your
   commits into the main repository, with your name and address on them,
   runs all the tests and merges them there. Small things, such as a
   migration's number, may be changed on the way.
3. The next copy here contains your work. The copy is one commit per
   update, made by a program, so your name is not in the list of commits
   on GitHub and the pull request shows as closed, not merged. The
   maintainer says in it which update has your work.
4. To be named in public, add yourself to
   [CONTRIBUTORS.md](CONTRIBUTORS.md) in your proposal. It is up to you.

A proposal is turned down when it does not fit (above), when the rights
are checked only on the screen, when tests or the manual page are missing
and do not come, when its author cannot explain it, or when it would need
more care than one maintainer can give it for years. A no comes with its
reason. The licence lets you keep your version and run it yourself.

## Security problems

Do not open an issue for a way into Hearth or to somebody else's data.
Use Security > Report a vulnerability on GitHub, which only the
maintainer can read.
