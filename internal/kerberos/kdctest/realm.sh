#!/bin/sh
# Makes the test realm and runs its KDC in the foreground. The realm, the
# KDC's port (on the host's network, beside the test's Hearth), the
# service's host and the users come from the environment the test sets.
#   REALM=TEST.HEARTH KDC_PORT=<free port> SERVICE_HOST=localhost USERS="alice:pw bob:pw"
# The service's keytab is written to /srv/http.keytab; /srv/ready says the
# KDC is up.
set -eu
cat > /etc/krb5.conf <<CONF
[libdefaults]
  default_realm = $REALM
  dns_lookup_kdc = false
  dns_lookup_realm = false
  rdns = false
  dns_canonicalize_hostname = false
  qualify_shortname = ""
  udp_preference_limit = 1
[realms]
  $REALM = {
    kdc = 127.0.0.1:$KDC_PORT
  }
[domain_realm]
  $SERVICE_HOST = $REALM
CONF
mkdir -p /etc/krb5kdc /var/lib/krb5kdc /srv
cat > /etc/krb5kdc/kdc.conf <<CONF
[kdcdefaults]
  kdc_ports = $KDC_PORT
  kdc_tcp_ports = $KDC_PORT
[realms]
  $REALM = {
    database_name = /var/lib/krb5kdc/principal
    key_stash_file = /etc/krb5kdc/stash
    supported_enctypes = aes256-cts-hmac-sha1-96:normal aes128-cts-hmac-sha1-96:normal
    max_life = 10h
  }
CONF
kdb5_util create -s -r "$REALM" -P "$(head -c 24 /dev/urandom | base64)" >/dev/null
for u in $USERS; do
  kadmin.local -q "addprinc -pw ${u#*:} ${u%%:*}" >/dev/null
done
kadmin.local -q "addprinc -randkey HTTP/$SERVICE_HOST" >/dev/null
kadmin.local -q "ktadd -k /srv/http.keytab HTTP/$SERVICE_HOST" >/dev/null
chmod 644 /srv/http.keytab
touch /srv/ready
exec krb5kdc -n -r "$REALM"
