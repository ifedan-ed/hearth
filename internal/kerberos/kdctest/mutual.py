#!/usr/bin/env python3
# The client half of HTTP Negotiate done by MIT's own GSS-API library, to
# check what curl does not: the server's mutual-authentication token.
#   mutual.py URL
# Asks for a ticket for HTTP@<the URL's host> with mutual authentication,
# POSTs the SPNEGO token, and feeds the answer's WWW-Authenticate token
# back to the library, which accepts it only if it is an AP-REP sealed
# with the ticket's session key that repeats the authenticator's time.
# Prints the status and "mutual: ok", or fails.
import base64, sys, urllib.request, urllib.parse
import gssapi

url = sys.argv[1]
host = urllib.parse.urlsplit(url).hostname
spnego = gssapi.OID.from_int_seq('1.3.6.1.5.5.2')
ctx = gssapi.SecurityContext(name=gssapi.Name('HTTP@' + host, gssapi.NameType.hostbased_service), mech=spnego,
                             flags=gssapi.RequirementFlag.mutual_authentication | gssapi.RequirementFlag.out_of_sequence_detection, usage='initiate')
token = ctx.step()
req = urllib.request.Request(url, method='POST', data=b'', headers={'Authorization': 'Negotiate ' + base64.b64encode(token).decode()})
with urllib.request.urlopen(req) as res:
    print('status:', res.status)
    answer = res.headers.get('WWW-Authenticate', '')
if not answer.startswith('Negotiate '):
    sys.exit('no mutual-authentication token in: ' + answer)
ctx.step(base64.b64decode(answer[len('Negotiate '):]))
if not ctx.complete:
    sys.exit('the context is not complete after the server\'s token')
print('mutual: ok')
