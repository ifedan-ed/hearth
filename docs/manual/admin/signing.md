# Signing

Administration > Signing holds the settings for requests to sign: the
disclosure signers agree to, archive timestamps, how long Hearth keeps
its records, a remote signing service, and the wording of the signing
mails.

## Changing the signing mails

Hearth mails signers when they are asked to sign, when they are
reminded, and when a request is completed, declined, cancelled or
expires. It mails the person who sent the request when everyone has
signed, when someone declines, and when someone asks to sign on paper.

Every mail has the server's name and colour from Theming in its header
and button, the document and who sent it, the sender's message, the date
to sign by, a button, and the same text as plain text for mail programs
that show no HTML.

1. Go to Administration > Signing, under Mail wording.
2. Choose the Mail to change.
3. Type its Subject and its Heading (the first line of the mail). An
   empty field keeps Hearth's own wording, shown greyed in the field.
4. Check the preview below, made with sample names.
5. Click Save.

The wording can use these placeholders:

| Placeholder      | Is replaced with                          |
|------------------|-------------------------------------------|
| {sender}         | the name of the person who sent the request |
| {sender_email}   | their email address                       |
| {signer}         | the signer's name                         |
| {document}       | the request's name                        |
| {due}            | the date the request closes, if it has one |
| {instance}       | the server's name from Theming            |

> Note: The wording is plain text. A placeholder not in the list is
> refused when you save, and nothing typed in the wording or in a
> document's name can add a link or formatting to the mail.
