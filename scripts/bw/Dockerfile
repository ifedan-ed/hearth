# Bitwarden's own command-line client, for scripts/test-passwords.sh: the
# test that Hearth's protocol code (web/src/screens/passwords/bw) writes
# what Bitwarden reads and reads what Bitwarden writes. Test only; never
# deployed.
FROM node:22.22.2-bookworm-slim
RUN npm install -g @bitwarden/cli@2026.10.1 && npm cache clean --force
ENV BITWARDENCLI_APPDATA_DIR=/tmp/bw
ENTRYPOINT ["bw"]
