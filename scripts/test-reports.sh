#!/usr/bin/env bash
# The reports' drawing check (internal/reports/docx, its corpus in
# internal/reports/reportstest): every report written as .docx, drawn as
# PDF by LibreOffice and by Hearth Office's own converter, every word held
# inside the page's margins. The engines and containers are
# scripts/test-slides.sh's; PDFs and .docx kept in .work/reports-check.
. "$(dirname "$0")/lib/not-here.sh"
exec "$(dirname "$0")/test-slides.sh" --reports "$@"
