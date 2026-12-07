#!/bin/sh
# Provisions the test domain and runs its DC in the foreground.
#   REALM=SAMDOM.TEST DOMAIN=SAMDOM SERVICE_HOST=hearth.samdom.test USERS="alice:Pw-1"
# Hearth's service account svc-hearth gets the SPN HTTP/$SERVICE_HOST
# (samba-tool spn add: setspn -S) and its keytab is exported to
# /srv/http.keytab (samba-tool domain exportkeytab: ktpass /out).
# /srv/ready says the DC is provisioned; its KDC answers soon after.
set -eu
rm -f /etc/samba/smb.conf
# The share ACLs' extended attributes in a tdb file, not the container's
# filesystem (security.* attributes need CAP_SYS_ADMIN).
samba-tool domain provision --realm="$REALM" --domain="$DOMAIN" --server-role=dc --dns-backend=NONE \
  --option="vfs objects = dfs_samba4 acl_xattr xattr_tdb" --option="xattr_tdb:file = /var/lib/samba/xattr.tdb" \
  --adminpass="Admin-$(head -c 12 /dev/urandom | base64 | tr -d '/+=')-9a" --use-rfc2307 >/dev/null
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
    kdc = 127.0.0.1
  }
[domain_realm]
  $SERVICE_HOST = $REALM
CONF
for u in $USERS; do
  samba-tool user create "${u%%:*}" "${u#*:}" >/dev/null
done
samba-tool user create svc-hearth --random-password >/dev/null
samba-tool spn add "HTTP/$SERVICE_HOST" svc-hearth >/dev/null
mkdir -p /srv
samba-tool domain exportkeytab /srv/http.keytab --principal="HTTP/$SERVICE_HOST" >/dev/null
chmod 644 /srv/http.keytab
touch /srv/ready
exec samba --foreground --no-process-group
