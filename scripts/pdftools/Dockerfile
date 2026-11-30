# The PDF fidelity harness's independent tools (scripts/test-pdf-fidelity.sh,
# internal/pdfops/fidelity): qpdf for validity (--check) and, through
# pikepdf, a structural reading of each file (content stream bytes per page,
# fonts, annotations, bookmarks, attachments, metadata, tags, layers,
# fields); poppler's pdftoppm as the second renderer that cross-checks
# PDFium. None of these share code with PdfCraft or PDFium, so the engine
# is never graded by itself. Test-only; never deployed. The harness runs it
# with no network and the files mounted read-only.
FROM debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2
RUN apt-get update -qq \
 && apt-get install -y -qq --no-install-recommends qpdf poppler-utils python3 python3-pikepdf >/dev/null \
 && rm -rf /var/lib/apt/lists/*
COPY inspect.py /opt/inspect.py
