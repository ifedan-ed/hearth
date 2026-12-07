# A throwaway Active Directory domain controller for the interop test
# (internal/httpapi kerberos_interop_test.go, -tags kerberos_interop):
# Samba's AD DC speaks Active Directory's own Kerberos, PAC included, and
# its samba-tool does what setspn and ktpass do on Windows. The same
# image's kinit, curl and python3-gssapi are a computer joined to the
# domain. Never a live domain.
FROM debian:trixie-slim
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends samba samba-ad-dc samba-ad-provision krb5-user curl ca-certificates python3-gssapi \
 && rm -rf /var/lib/apt/lists/*
COPY dc.sh /usr/local/bin/dc.sh
ENTRYPOINT ["/usr/local/bin/dc.sh"]
