# Calendar

Calendar keeps your events, invitations and the calendars others share
with you. The same calendars appear on your phone and in desktop
calendar apps, and changes made in one place show everywhere.

![Calendar in the week view](../images/calendar-week.png)

## Moving around

Choose Day, Week, Month or Agenda at the top. Today returns to the
current day; the arrows step to the next and previous day, week or
month. The small month in the navigation jumps to any day.

| Key | Action |
| --- | --- |
| t | Today |
| d, w, m | Day, Week, Month |
| a or l | Agenda |
| arrows, or j, k, n, p | Next and previous |
| c | New event |

Times are shown in your time zone. Hearth uses your device's zone
unless you pick another in Settings, Time zone ([Settings](settings.md)).

## Calendars

The navigation lists your Calendars, the ones Shared with you, and your
Subscriptions. Tick or untick a calendar to show or hide its events.

- To make a calendar, select the plus next to Calendars, give it a name
  and a colour, and select Create.
- To change one, select Actions (the three dots) next to it. The menu
  has Edit, Share, Publish, Import, Export and Delete. For a calendar
  someone shared with you, Delete reads Leave. Changing the name or
  colour of a shared calendar changes only how you see it.

### Sharing a calendar

1. Select Actions next to the calendar, then Share.
2. Under Share with a person, group or team, type a name and pick the
   person, group or team.
3. Choose Can view or Can edit for each.

The calendar then appears under Shared with you for them.

### Publishing a calendar

Publishing gives a calendar a public address. Anyone with the address
can see the events but not change them.

1. Select Actions next to the calendar, then Publish.
2. Select Publish. Hearth shows two addresses: Web page, to read in a
   browser, and Subscription (.ics), for calendar apps.
3. Copy the one you need and send it.

Select Stop publishing in the same dialog to end both addresses.

### Subscribing to a calendar

To follow a calendar from elsewhere, such as public holidays or a
team's schedule:

1. Select the plus next to Subscriptions.
2. Paste the Web address (it starts with webcal:// or https://).
3. Give it a Name and a Colour, and choose how often to Refresh, from
   Every 15 minutes to Once a week.
4. Select Subscribe.

Subscribed events are read only. Open one and select Copy to my
calendar to keep your own copy.

### Importing and exporting

Select Import at the foot of the navigation (or Import in a calendar's
Actions), choose an .ics file and the calendar to put the events Into.
Export in a calendar's Actions downloads it as one .ics file.

## Events

### Making an event

1. Select New event (or press c), or drag across the time grid to
   choose the time.
2. Type a Title.
3. Set Starts and Ends, or tick All day.
4. Add a Location and a Description if you want.
5. Choose the Calendar it goes in.
6. Select Save.

On a phone the editor opens as a page with Close, the title and Save at
the top. If you close it with changes not saved, Hearth asks first.

![The event editor](../images/calendar-event-editor.png)

### Repeating events

Under Repeat, choose how often the event repeats, Every how many days,
weeks, months or years, and on which days. Under Ends, choose Never, On
a date or After a number of times.

When you change or delete a repeating event, Hearth asks "This event
repeats. Which ones?": This event, This and following, or All events.

### Reminders

Under Reminders, select Add a reminder… and choose when. Each reminder
is a Notification in Hearth (and on your phone), or an Email.

### Time zones

Events are saved in your time zone unless you choose another under Time
zone. "Floating (the same clock time everywhere)" keeps an event at the
same clock time wherever you are, for things like a daily alarm.

### Show as

Show as sets whether the event makes you Busy or Free for people who
look at your free time.

### Moving an event

Drag an event to another time or day, or drag its lower edge to change
its length. On a touch screen, press and hold the event before you drag
it. To move it to another calendar, open it and change Calendar.

## Inviting people

1. In the event editor, type names or addresses under Attendees ("Name
   or email"). People in your organisation and your contacts are
   suggested.
2. Select Show busy times to see when everyone is free. The line "Free
   for everyone:" lists the times that suit all of them.
3. Select Save.

People with an account on Hearth get the invitation in their calendar.
Everyone else gets an email with the event attached and links to
accept, answer maybe or decline. When you change the event, they get an
update; when you remove someone or delete the event, they get a
cancellation. Answers come back to you and show next to each attendee.

Rooms and other resources set up in your organisation answer by
themselves: they accept when they are free and decline a clash.

## Answering invitations

Invitations waiting for your answer are listed under Invitations at the
top of the navigation. Open one: the bar at the top says who invited
you, with Accept, Maybe and Decline. For a repeating event you can answer for one
occurrence or for the whole series.

Invitations that arrive by email can also be answered from the card in
Mail ([Mail](mail.md#invitations-and-dates-in-mail)).

## Booking pages and polls

Appointments, in the launcher, holds booking pages and date polls.
Neither needs an account on the other side.

![Appointments with a booking page and its bookings](../images/calendar-appointments.png)

### Booking pages

A booking page lets people pick a free time with you, as with Calendly
or Microsoft Bookings.

1. In Appointments, under Booking pages, select New page.
2. Give it a Name. The Address is made from the name; change it if you
   like.
3. Choose the Lengths people may book, a Location and, for online
   meetings, a Video link to your meeting service.
4. Under Calendars, choose which calendars count as busy (Busy from) and
   where new bookings go (Bookings go to).
5. Set your Weekly hours, and under Dates any days with other hours.
6. Under Limits, set Buffer before and Buffer after, Minimum notice,
   Most a day, Days ahead and Start times every.
7. Add Questions to ask the person booking, and a Reminder.
8. Turn on Taking bookings and select Save.

Copy the Link and share it. The page shows times in the visitor's own
time zone. They get a confirmation email with the event attached and
links to change the time or cancel, and a reminder before the meeting.

Each booking is an event in your calendar with the visitor as an
attendee. Moving or deleting it in Calendar moves or cancels the
booking. Coming bookings are listed under Bookings, where Cancel booking
cancels one. If two people try to take the last free time at once, one
gets it and the other is told it is taken.

### Date polls

1. Under Polls, select New poll.
2. Give it a Name, a Location and a Description.
3. Add the times to choose from with Add time.
4. Select Save, then copy the Link and send it.

People answer yes, maybe or no with their name, and can change their
answers later. Open the poll to see everyone's answers under People.
When you have a time, select Schedule next to it and choose a calendar:
Hearth makes the event and invites everyone who gave an email address.

## Calendars in other apps

Your calendars work in the calendar apps of phones and computers
(Apple Calendar, Thunderbird, DAVx5 on Android and others). The phone
apps set this up for you; [Phone apps](phone-apps.md) has the steps.

For any other app, use:

- Server: `https://hearth.example.org` (your Hearth address). Apps that
  want the full address use `https://hearth.example.org/remote.php/dav/`.
- User name: your Hearth username.
- Password: an app password from Settings, App passwords, not your
  account password.
