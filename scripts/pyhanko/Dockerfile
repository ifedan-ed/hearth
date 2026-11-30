# pyHanko, the independent verifier of Hearth's signed PDFs in the tests
# (internal/pdfengine/pdftest): signatures, timestamps and PAdES long-term
# validation checked by someone else's code. Test-only; never deployed.
FROM python:3.13-slim@sha256:e48f59cdba69a3cbd9ed2cf0f348d90d45a8d350d98134cf1070bc106ee9ed90
RUN pip install --no-cache-dir "pyHanko[opentype,image-support]==0.29.1" "pyhanko-cli==0.1.2"
ENTRYPOINT ["pyhanko"]
