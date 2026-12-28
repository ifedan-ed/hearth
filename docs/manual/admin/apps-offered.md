# Choosing the apps

You decide which of Hearth's apps your server offers. An app that is off
is gone for everybody, and nothing in it is deleted.

![Administration, Apps.](../images/admin-offered.png)

## Turning an app off

1. Open Administration > Apps.
2. Turn off the app's switch.
3. Read what else is turned off and what stops, and select Turn off.

The change works at once and needs no restart. Where Hearth runs as
several processes, the others follow within five seconds. A page that is
already open keeps showing the app until it is loaded again, but the
server refuses it straight away.

Turn the switch on to bring the app back, with everything that was in it.

Files cannot be turned off: every other app keeps its files there.

## Turning apps off in the server settings

Name the apps in [APPS_OFF](configuration.md#apps_off) and restart
Hearth:

```yaml
    environment:
      APPS_OFF: deck,forms
```

The server settings win. Administration > Apps then shows these apps
read-only, with the setting's name. The same goes for an app with a
setting of its own, such as [PHOTOS](configuration.md#photos). An app the
server has not set up, such as Passwords without Vaultwarden, shows Not
set up with the settings it needs.

Administration > Apps works the same switches as Administration > Copilot
and Administration > Office, so either page can be used for those two.

## What happens to an app that is off

- It is gone from the launcher, Home, search, the New menu in Files,
  Settings and the phone apps.
- Its addresses say that the app is turned off on this server, and the
  API refuses them for everybody, administrators included.
- Its section in Administration stays, so you can set it up before you
  turn it on.
- Links and pages sent to people outside say that the page is not
  available. They work again when the app is on.
- Nobody is told anything by it: no notifications, reminders or mail. What
  would have been sent meanwhile is not sent later.
- Work in the background goes on where it keeps the app's data whole, and
  backups include the app as before.
- The Copilot no longer uses it.

> Warning: People lose the app at once, also while they are working in it.
> Tell them first.

Every change is in the [audit log](audit.md) as App turned off or App
turned on.

## Apps that need another

Some apps cannot run without another. When you turn off the app they
need, they are turned off with it, and come back with it as they were.

| App | Needs |
| --- | --- |
| Tasks | Calendar |
| Appointments | Calendar |
| Forms | Tables |

## What off means for each app

| App | Id | What stops, and what goes on |
| --- | --- | --- |
| Mail | `mail` | New mail is no longer announced. It still arrives at the mail server, and mail already scheduled is still sent. |
| Talk | `talk` | Chats and their calls. A call going on lasts until people leave it. Hearth Talk on phones no longer connects. Meeting links from Calendar and Appointments go on, on LiveKit, BigBlueButton or any other service you have set up. |
| Calendar | `calendar` | Calendars stop syncing with phones and other programs. No reminders and no invitations by mail; answer links and published calendars say they are not available. |
| Meetings | `meetings` | The list of coming and past meetings, and Meet now. Meeting links from Calendar and Appointments go on. Who came to a meeting is still kept for a year, for its organiser to see if you turn Meetings on again. |
| Contacts | `contacts` | Contacts stop syncing. Mail and Calendar still suggest the people in it. |
| Tasks | `tasks` | Lists that hold only tasks stop syncing. No reminders. |
| Copilot | `copilot` | The panel, its chats and drafted replies. The assistant inside Office has its own switch. |
| Library and reader | `reader` | Books are only downloaded from Files. Look up and reading aloud stay for PDFs. |
| Saved pages | `saved` | The view in Files and its settings. People's own ArchiveBox and their connection to it stay. |
| Photos | `photos` | Pictures stay in Files, without the Timeline view of a folder. People keep their own Immich connection. |
| Notes | `notes` | Pages stay in Files as Markdown files, attachments beside them. |
| References | `references` | No new citations. The ones already in documents stay. |
| Deck | `deck` | No reminders for cards, and no cards in Calendar and Tasks. |
| Appointments | `appointments` | Booking pages and polls say they are not available. Appointments already booked stay in Calendar, without reminders. |
| Tables | `tables` | Lists inside spaces stay. |
| Forms | `forms` | Forms already sent say they are not available. |
| Teams | `teams` | What is shared with a team stays shared. Its members cannot be changed. |
| Office | `office` | Documents are only downloaded from Files, and no longer converted to PDF. Documents open at that moment can still be saved. |
| Spaces | `spaces` | Published spaces say they are not available. |
| PDF and signing | `pdf` | PDFs open in the plain viewer. Signing links already sent say they are not available. You are told how many requests still wait for a signature, and their senders get a notification. |
| Passwords | `passwords` | Hearth's own pages. Bitwarden's apps, where they reach your Vaultwarden, go on. |

> Note: Senders of open signing requests are told only when signing is
> turned off in Administration, not when APPS_OFF does it.

> Note: Apps are switched for the whole server. They cannot be switched
> for one person or one group.
