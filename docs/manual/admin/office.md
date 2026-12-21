# Office

Word, Excel and PowerPoint files, and their OpenDocument equivalents,
open in Hearth Office: an office engine that runs as a container of its
own next to Hearth. Hearth Office also turns office files into PDF for
the PDF tools (Convert to PDF).

Browsers load the editor from the engine's address. The engine never
receives documents from the browser: it fetches and saves them through
Hearth's server, which checks every request against the person's access
at that moment.

> Note: Without Hearth Office, office files can still be stored, shared
> and downloaded, but not edited.

This page covers:

- installing the engine container;
- connecting Hearth to the engine;
- the settings in Administration > Office;
- fonts, and spelling and grammar;
- updating the engine.

## Installing the engine container

Add the engine to the compose file. The image is published by digest;
use the one named in `deploy/office/Dockerfile` of the Hearth version
you run, so the engine and Hearth match.

```yaml
  hearth-office:
    image: ghcr.io/ifedan-ed/hearth-office@sha256:<digest from deploy/office/Dockerfile>
    restart: unless-stopped
    environment:
      WOPI_ENABLED: "true"
      EXAMPLE_ENABLED: "false"
      ADMINPANEL_ENABLED: "false"
      # The engine reaches Hearth on the private Docker network.
      ALLOW_PRIVATE_IP_ADDRESS: "true"
      JWT_SECRET: ${OFFICE_JWT_SECRET}
      # Hearth's own address: the only site that may show the editor.
      HEARTH_FRAME_ANCESTORS: ${PUBLIC_URL}
    volumes:
      - ./data/office/themes:/var/www/euro-office/documentserver/web-apps/apps/common/main/resources/themes:ro
      - ./data/office/fonts:/usr/share/fonts/truetype/hearth:ro
      - office-engine-db:/var/lib/postgresql
      - office-engine-files:/var/lib/euro-office/documentserver/App_Data/cache/files
    ports:
      - 127.0.0.1:8085:80
    healthcheck:
      test: ["CMD", "curl", "-fsS", "http://127.0.0.1/healthcheck"]
      interval: 30s
      retries: 5
      start_period: 120s
    mem_limit: 4g
```

`HEARTH_FRAME_ANCESTORS` is Hearth's address as people's browsers see it
(`PUBLIC_URL`). The engine lets only that site show the editor in a
frame. When Hearth's address changes, change this with it and start the
engine again; every browser then fetches the editor once more.

> Warning: Do not add a `Content-Security-Policy` header for the engine
> in your proxy. Browsers keep the editor's pages for a year with the
> headers they came with; after an address change they would keep
> refusing the editor.

The two volumes keep converted documents across engine updates, so a
document's first open after an update does not wait for a new
conversion. The engine keeps no other state; it is not part of the
backup.

On the Hearth containers, set:

```yaml
      OFFICE_SHARED_DIR: /data/office
      OFFICE_JWT_SECRET: ${OFFICE_JWT_SECRET}
    volumes:
      - ./data/office:/data/office
```

- `OFFICE_SHARED_DIR` is the folder Hearth shares with the engine. Hearth
  writes the editor's colour themes there (made from your theming, picked
  up within five minutes) and the extra fonts you upload. It must belong
  to the container user, 65532.
- `OFFICE_JWT_SECRET` is the engine's `JWT_SECRET`, the same value, at
  least 32 characters (`openssl rand -hex 32`). Hearth signs Convert to
  PDF's requests with it.

> Note: Without `OFFICE_JWT_SECRET`, Office still edits but does not
> convert to PDF.

### Configuring the proxy for the engine

Give the engine its own address through your proxy, such as
`office.example.org`, with WebSockets passed through (co-editing uses
them). Add these sites to the [Hearth Caddyfile](install.md#configuring-caddy),
keeping its log filter and `hearth-private` snippet.

```
http://office.example.org {
	import hearth-private
	redir https://office.example.org/ 303
}

office.example.org {
	import hearth-private
	encode zstd gzip
	reverse_proxy 127.0.0.1:8085
}
```

## Connecting Hearth to the engine

Hearth needs three addresses: the engine's for browsers, the engine's for
Hearth's server, and Hearth's own for the engine. Set them once after the
first start. To set the addresses and turn Office on, run:

```sh
docker compose exec -T hearth /hearth office set \
  --hearth-office-url https://office.example.org \
  --hearth-office-internal-url http://hearth-office \
  --wopi-url http://hearth:8080 \
  --wopi-allow 172.31.184.0/24
```

`--wopi-allow` lists the networks the engine's requests may come from:
the Docker network both containers are on. Requests from anywhere else
are refused.

To check whether Office is on, the addresses and whether the engine
answers, run:

```sh
docker compose exec -T hearth /hearth office show
```

## Configuring Office in Administration

Go to Administration > Office.

![Administration, Office.](../images/admin-office.png)

- Office: on or off for everyone.
- Hearth Office: address for browsers, Hearth Office: address for
  Hearth's server, Hearth's address for the engine and Allowed engine
  networks: the same values `hearth office set` takes.
- Format of new documents: Office Open XML (.docx, .xlsx, .pptx) or
  OpenDocument (.odt, .ods, .odp), for the documents people make from
  Files' New menu.
- File types: the extensions that open in Office.
- Who may use Office: Everyone, or members of the groups you tick.
- Secure view: a watermark text, and which documents open in secure view
  (All documents, Read only, Shared with someone, Public links, Links
  that hide download, chosen groups or tags). In secure view the engine
  refuses printing, downloading and copying out, and draws the
  watermark.
- Prepare the editor in the background: on by default. While Files lists
  office documents, the browser fetches the editor when the page is
  idle, so the first open finds it in the browser's cache. It is never done on
  a phone, on mobile data or with data saver on.
- Templates: upload documents people can start from in Files' New menu.
- Fonts: upload extra fonts.

> Note: The secure view watermark deters; a technical visitor could
> remove it from their own screen.

### Enabling the editor's assistant

The editor's assistant (AI Tools in the editor) is switched on in
Administration > Copilot, with the Copilot ([Copilot and
models](copilot.md)). The engine needs a key to reach it. On the Hearth
containers, set:

```yaml
      OFFICE_ENGINE_KEY: ${OFFICE_ENGINE_KEY}
```

`OFFICE_ENGINE_KEY` (at least 32 characters) is the key the engine
presents to Hearth's assistant gateway. Give the same value to the engine
in its AI settings (`aiSettings` in its `NODE_CONFIG`, provider address
`http://hearth:8080/api/v1/office/ai`); `deploy/docker-compose.yml` in the
repository has the complete block. Empty: no assistant in the editor.

## Adding fonts

Documents look right only when the fonts they name are there.

- Calibri and Cambria documents use Carlito and Caladea, which have the
  same widths and are in the engine's image.
- Microsoft's core fonts for the web (Times New Roman, Arial, Georgia,
  Verdana, Courier New and the rest) may not be passed on, so they are
  not in the image. If your licence allows it, put them in
  `data/office/corefonts` and mount that folder into the engine at
  `/usr/share/fonts/truetype/msttcorefonts` (read-only). Point
  `PDF_SERVER_FONTS_DIR` at the same folder on the Hearth containers, so
  the PDF editor can use them too
  ([configuration](configuration.md#pdf_server_fonts_dir)).
- Any other font: upload it in Administration > Office, Fonts.

Hearth Office picks up uploaded fonts when it restarts. To restart it,
run:

```sh
docker compose restart hearth-office
```

## Enabling spelling and grammar

The editor's spelling and grammar check (Review tab) uses a LanguageTool
server of your own. It needs no internet access: put it on an internal
network that only Hearth can reach.

```yaml
  hearth-languagetool:
    image: erikvl87/languagetool:6.8
    restart: unless-stopped
    environment:
      Java_Xms: 256m
      Java_Xmx: 1g
    networks:
      - proofing
    mem_limit: 1536m

networks:
  proofing:
    internal: true
```

Add the `proofing` network to the `hearth` container and set:

```yaml
      LANGUAGETOOL_URL: http://hearth-languagetool:8010
```

The editor reaches LanguageTool only through Hearth, and nothing is
kept.

## Updating the engine

1. Take the digest from the new Hearth version's
   `deploy/office/Dockerfile`.
2. Change it in your compose file.
3. Run `docker compose up -d hearth-office`.

> Note: People with a document open lose their connection while the
> engine restarts. Update at a quiet time.
