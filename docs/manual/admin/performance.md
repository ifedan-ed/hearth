# Performance and sizing

What Hearth, Talk's calls and Hearth Office did in our own measurements,
to help you choose a server. The figures are from test machines and from
one running server, in November and December 2026. They are not
promises: your processors, disks and network give other figures.

Where a table has two figures, the second is the 95th percentile: 95 of
100 requests were faster.

## Choosing a server

Start with the requirements under
[Installing and updating](install.md#checking-the-requirements). Then
add for what people do most:

- Many people at once mostly cost processor time in Hearth and Postgres.
- Office costs processor time when documents are saved, and little while
  people type.
- Calls cost network more than processor. Every camera is sent on to
  everyone who sees it.
- Recording a call takes a processor core for each recording
  ([Calls in Talk](calls.md)).

## Many people at once

200 made-up people used one Hearth on a computer with 6 processor cores,
which other work shared. Each did something every second or so, which is
far busier than a person at a desk. They had 119,000 files and folders
between them.

| Action | Typical | 95th percentile |
| --- | --- | --- |
| Opening a folder | 7 ms | 33 ms |
| Opening a folder of 2,000 files | 72 ms | 170 ms |
| Opening a folder of 8,000 files | 258 ms | 535 ms |
| Opening a file | 5 ms | 24 ms |
| Searching by words and meaning | 31 ms | 76 ms |
| Reading a chat's messages in Talk | 3 ms | 16 ms |
| Sending a message in Talk | 4 ms | 17 ms |
| Opening the mail list | 4 ms | 16 ms |

The times are the server's answers, without the network. Hearth used 1.7
processor cores on average and 542 MB of memory, and Postgres 0.8 cores
and 691 MB.

With 500 such people this computer no longer kept up: about 200 requests
a second were answered where 450 were asked for, and opening a folder
typically took a second.

## Opening the apps

From the press until the content shows, in Chromium on a computer, with
150 ms added to every answer to stand for a distant server:

| App | First time | Again |
| --- | --- | --- |
| Files | 1.3 s | 40 ms |
| Notes | 1.4 s | 29 ms |
| Calendar | 0.6 s | 41 ms |
| Contacts | 0.7 s | 34 ms |
| Tasks | 1.0 s | 59 ms |
| Talk | 0.5 s | 39 ms |
| Library | 0.3 s | 21 ms |

The first time includes fetching the app's code.

## Uploading and downloading

One file through nginx with the settings in
[Installing and updating](install.md), over HTTP/2 on a line of 1 Gbit/s:

| Distance to the server | File | Upload | Download |
| --- | --- | --- | --- |
| 20 ms | 1 GB | 102 MB/s | 114 MB/s |
| 150 ms | 300 MB | 17 MB/s | 21 MB/s |

With nginx's request buffering off and its other settings left as they
come, the same upload at 20 ms fell to 9 MB/s.

## Calls in Talk

### Starting a call

Video calls between two people on a running server, each browser 104 ms
there and back from it. These are typical times after the first call. In
the first, the call's screen takes 0.5 to 0.8 s and the rest up to 0.3 s
more.

| From | Until | Time |
| --- | --- | --- |
| Answer | the call's screen shows | 0.03 s |
| Answer | you hear the caller | 0.9 s |
| Answer | you see the caller | 1.0 s |
| Answer | the caller sees you | 1.4 s |
| Mute | the other person hears nothing | 0.15 s |
| Turn camera on | the other person sees you | 0.4 s |
| Share screen | the other person sees it | 0.8 s |

End-to-end encryption made no difference to these times that we could
measure, and none to the processor.

### What a call server needs

LiveKit on a computer with 6 processor cores. Each person received the
pictures and sounds of up to nine others.

| Calls | Processor cores | Memory | Sent | Received |
| --- | --- | --- | --- | --- |
| 40 people in one call, every camera on | 0.6 | 503 MB | 202 Mbit/s | 62 Mbit/s |
| 40 people in one call, three cameras on | 0.7 | 368 MB | 67 Mbit/s | 12 Mbit/s |
| 15 calls of three, every camera on | 0.4 | 521 MB | 78 Mbit/s | 47 Mbit/s |

No packets were lost in the calls of 40. The network is what runs out
first: plan about 5 Mbit/s out for each person in a large call with every
camera on.

### On a poor line

A video call of two, one of them on a line that loses packets in both
directions. The figures are averages, for the person who had it worse:

| Packets lost | Voice filled in by the listener's browser | Picture still, of every 10 s |
| --- | --- | --- |
| 3 % | 1.8 % | 1.0 s |
| 10 % | 4.4 % | 2.8 s |
| 20 % | 6.8 % | 3.9 s |

The pictures were measured with LiveKit 1.14.1, the voice with 1.13.7.

Pictures also come less often on such a line: 15 to 17 a second at 3 %
and 9 or 10 at 20 %, instead of about 20.

## Hearth Office

### Opening a document

| Document | Time |
| --- | --- |
| A small Word document, from a click in Files, in a browser that has opened Office before, 100 ms from the server | 1.4 s |

The first document opened in a browser takes longer, as the editor is
downloaded once. Hearth prepares the editor in the background while
people look at a folder with documents, which leaves less than half a
megabyte to fetch.

The same small document on one computer with no network between, in a
browser that has opened the editor before, once with Hearth Office and
once with the ONLYOFFICE document server 10.0.0.1, which it descends from:

| | Hearth Office | ONLYOFFICE |
| --- | --- | --- |
| A new small document | 1.6 s | 1.9 s |
| The same document again | 2.0 s | 2.4 s |
| A document with pictures | 1.7 s | 2.3 s |

These are medians of three rounds in November 2026.

### People editing

The engine with 4 processor cores and 4 GB of memory, and simulated people
who each typed faster than a person steadily does:

| Editing at once | A change is saved | 95th percentile |
| --- | --- | --- |
| 20 people in one document | 10 ms | 21 ms |
| 40 people in one document | 15 ms | 39 ms |
| 80 people in one document | 24 ms | 58 ms |
| 80 documents, one person in each | 16 ms | 78 ms |
| 150 documents, one person in each | 161 ms | 375 ms |

Writing the file back is the heavy part: 1 to 2.5 seconds of one core for
a Word document or a presentation and about 5 for a workbook of 60,000
rows. From these figures we estimate that 100 to 150 people can edit at
the same time before saves begin to wait. People who only read cost
almost nothing. To serve more, give the engine more cores, and half a
gigabyte of memory with each.

## What was not measured

- Calls with real microphones and cameras, and calls in Safari.
- Hearth Office in Safari, on an iPhone or on a phone's own processor.
- More than 40 people in one call.
- Servers with other processors than ours.
