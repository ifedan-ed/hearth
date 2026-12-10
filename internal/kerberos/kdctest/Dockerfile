# A throwaway MIT Kerberos KDC for the tests (internal/kerberos/kdctest):
# the real KDC issues real tickets, and the same image's kinit and curl
# (built with GSS-API) are the browser on a domain-joined computer;
# mutual.py checks the server's mutual-authentication token with MIT's
# GSS-API library (python3-gssapi). Never a live realm.
FROM debian:trixie-slim
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends krb5-kdc krb5-admin-server krb5-user curl ca-certificates python3-gssapi \
 && rm -rf /var/lib/apt/lists/*
COPY realm.sh mutual.py /usr/local/bin/
ENTRYPOINT ["/usr/local/bin/realm.sh"]
