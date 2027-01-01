# Search and text recognition

Hearth keeps one content index of the text of everything each person can
read: their files, what is shared with them, spaces' libraries and
pages, Notes, tables, mail, calendar events, tasks and contacts. The
header's search and the Copilot both use it.

The index has two finders:

- Word search runs in Postgres and needs nothing extra.
- Search by meaning finds the same thing said in other words. It needs
  an embedding model through LiteLLM and a Qdrant vector store.

Text recognition reads scans and pictures so their words can be found
too.

## What is indexed

- Word, Excel, PowerPoint, OpenDocument, PDF, HTML, text, Markdown and
  code files are read on the server. PDFs are read page by page. Office
  files over 40 MB are not read, and of a larger plain-text file only the
  first 8 MB.
- Folders encrypted at rest are indexed: the text is in Hearth's
  database, where it is protected like the rest of the metadata.
- Folders encrypted end to end are never indexed.
- External storage is not indexed.
- Drafts in spaces and changes waiting for approval are not indexed.
- Subscribed calendars are not indexed. Events marked private are found
  by their owner only.

Permissions are checked at every search, against what the person may
read at that moment. A share that is withdrawn stops matching at once.

While a backlog is being read (after an import, or Read every file
again), a search finds what is ready and the search page says Still
indexing under the results.

Changes are indexed a few seconds after a save. Files that existed
before the index was turned on are read by a backfill that pauses while
the server is busy and goes faster at night (`JOBS_NIGHT_HOURS`).

## Configuring the search index

Go to Administration > Search index.

![Administration, Search index.](../images/admin-search-index.png)

- Search contents by words: the index on or off. Off, nothing is found
  by its contents, and the search page says so; file
  and folder names, Notes, Mail and the other kinds are still searched.
- Search contents by meaning: Off, or an embedding model LiteLLM offers.
  The number of parts to embed is shown before you choose, so you can
  judge the cost. Off, contents are still found by their words. Turning
  it off deletes the vectors, so choosing a model again embeds every
  part again.
- Pages per PDF for search by meaning: the first 200 pages by default.
  Choose 1 to 20,000. With a model selected, changing this rebuilds
  affected documents in the background. More pages use more model calls
  and storage. This applies to both the header and Copilot. Word search
  still covers all indexed pages, even with meaning off.
- Least similarity: below this, a part is not a match by meaning, so a
  question about something nobody holds finds nothing. Hearth fills it
  in for models it has calibrated. Word matches are never cut off.
- Backlog by day and Backlog at night: how fast the backfill goes.
- Text recognition in files and Text recognition in mail,
  each with how many scans and pictures are not read yet. They are
  separate, so mail can be read without everything in Files. With
  Recognition by day and Recognition at night:
  the pace of reading scans and pictures.
- Personal ranking: among results that match equally well, what each
  person works with comes first. Only that person's own searches read
  their ranking. Turning it off deletes it for everyone.
- Counts: what is indexed, with meaning, queued and failed. With text
  recognition off (or not available on this server), the scans and
  pictures that wait for it are counted under Text recognition off, not
  as Waiting: nothing reads them until recognition is turned on.
- Not indexed: the documents that could not be read, with the reason,
  and Read again for one.
- Leftovers cleared: when the vectors of documents that are gone were
  last removed, and of how many documents. Hearth does this by itself
  once a night, and within the hour when Qdrant was down as a document
  was deleted; the vectors of models no longer used go with them.
- Read every file again: reads every file again. Unchanged files keep
  their text, so it is cheap where little changed.

Click Save after changing a setting.

## Enabling search by meaning

1. Make an API key both containers can read:

   ```sh
   (umask 077 && openssl rand -hex 32 > secrets/qdrant-key)
   sudo chown 65532:65532 secrets/qdrant-key
   ```

   Run Qdrant beside Hearth with it:

   ```yaml
     hearth-qdrant:
       image: qdrant/qdrant:v1.20.2
       restart: unless-stopped
       command:
         - bash
         - -c
         - export QDRANT__SERVICE__API_KEY="$$(cat /run/secrets/qdrant-key)" && exec ./entrypoint.sh
       environment:
         QDRANT__TELEMETRY_DISABLED: "true"
       volumes:
         - ./data/qdrant:/qdrant/storage
         - ./secrets/qdrant-key:/run/secrets/qdrant-key:ro
       mem_limit: 1g
   ```

2. Tell Hearth where it is (both settings, or neither):

   ```yaml
   QDRANT_URL: http://hearth-qdrant:6333
   QDRANT_API_KEY_FILE: /run/hearth/qdrant-key
   ```

   Mount the key into the Hearth containers:

   ```yaml
       volumes:
         - ./secrets/qdrant-key:/run/hearth/qdrant-key:ro
   ```

3. Set up LiteLLM ([Copilot and models](copilot.md)) with at least one
   embedding model. Until then Search contents by meaning offers only
   Off, and search works by words.
4. In Administration > Search index, choose the model under Search
   contents by meaning and click Save.

> Note: Qdrant's data can be rebuilt from Hearth's database, so it need
> not be in the backup. After a change of model, everything is embedded
> again in the background.

## Enabling text recognition

Text recognition (OCR) reads the words in scans and pictures. The image
ships the helper and its models. To turn it on, set:

```yaml
OCR_HELPER: /usr/local/bin/hearth-ocr
OCR_MODELS_DIR: /usr/local/share/hearth-ocr/models
```

It reads English, with columns in reading order. Two models come with it:
a small one, and a tiny one that is faster and less accurate. When the
container is busy (memory at `OCR_TINY_MEMORY_PERCENT` or processors at
`OCR_TINY_CPU_PERCENT` of its limits), pages are read with the tiny
model, and read again with the small one later when there is room.

In the background, pages are read one at a time at the lowest processor
priority, a few a minute by day and faster at night, and never while the
server is busy. The words are added to the index; the file itself is not
changed.

What reads the pages is `OCR_PROVIDER`, one setting for all text
recognition: the helper above (`local`, the default), Google Cloud
Vision (`google-vision`, with `GOOGLE_VISION_API_KEY_FILE`), or Mistral
OCR through your LiteLLM proxy (`mistral`, text only). For example:

```yaml
OCR_PROVIDER: google-vision
GOOGLE_VISION_API_KEY_FILE: /run/hearth/google-vision-api-key
```

See [Configuration](configuration.md#ocr_provider) for what each one
can do.

> Note: Without `OCR_HELPER`, scans are not read and Recognise text is
> not offered.

### Limiting Recognise text

Recognise text in the PDF workspace is the other use: it writes a text
layer into a PDF when someone asks, as a background job, and tells them
when it is done. These settings limit it:

| Setting | Default | Meaning |
| --- | --- | --- |
| `OCR_WORKERS` | 2 | Recognise text jobs at once (the index's reading has one of its own) |
| `OCR_THREADS` | 2 | cores one reading may use |
| `OCR_TIMEOUT_SECONDS` | 300 | one reading's time limit |
| `OCR_MEMORY_MB` | 2048 | one reading's memory limit; a page takes about 1 GB with the small model, 0.5 GB with the tiny one |

## Managing the index from the command line

To show the settings, the counts and the queue, run:

```sh
docker compose exec -T hearth /hearth index show
```

To change the settings, run `hearth index set` with the flags you want
to change, for example:

```sh
docker compose exec -T hearth /hearth index set --on --embed-model <model>
```

A flag you leave out keeps its value:

- `--on` or `--off`: the index on or off;
- `--embed-model <model>` (as LiteLLM names it), with `--min-score X` to
  set the least similarity yourself, or `--no-embed` for word search
  only;
- `--rate-day N` and `--rate-night N`: the backlog's pace.
