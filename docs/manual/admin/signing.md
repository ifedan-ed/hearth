# Signing

Administration > Signing holds the organisation's settings for signing
requests: what signers agree to before they sign electronically, archive
timestamps, how long Hearth keeps its records of requests, and an
optional remote signing service. People send PDFs for signing from the
PDF workspace; see [Asking others to sign](../user/pdf.md#asking-others-to-sign).

## Changing the disclosure

Signers read the disclosure and choose Agree, Decline or Ask for paper
instead before they sign. Hearth starts with a disclosure that covers
signing electronically instead of on paper, withdrawing, what a signer
needs and how they get their copy.

1. Open Administration > Signing.
2. Edit the text under Disclosure (up to 8,000 characters).
3. Click Save.

> Note: Have the disclosure checked against the rules that apply to your
> organisation before you change it.

## Choosing archive timestamps

Archive timestamps keeps a completed document's signatures verifiable
after the signing certificates expire:

- Every completed document: each completed document and its signing
  record get an archive timestamp, renewed before it ages.
- None: documents keep their signatures and timestamps, without the
  archive timestamp.

Archive timestamps need a timestamp authority, set with
[PDF_TSA_URL](configuration.md#pdf_tsa_url). Without one, the section
says "No timestamp authority is set up."

## Keeping records of requests

Hearth keeps its own record of each signing request. Under Keep, choose
how long, from 30 days to For ever:

- Completed requests (10 years by default).
- Declined, cancelled or expired (1 year by default).
- Identity evidence: the codes sent to signers, where they went and the
  attempts, counted from when the request closes (90 days by default).

A [legal hold](retention.md#legal-holds) keeps a request whatever these
say. The signed PDFs themselves are files and follow the owner's files.

## Connecting a remote signing service

A remote signing service (a trust service provider that speaks the Cloud
Signature Consortium API) can sign with certificates it holds for your
people.

1. Under Remote signing service, type the CSC API address, the Client
   ID and the Client secret the provider gave you.
2. Click Save.
3. Click Check the service. Hearth shows the service's name, the
   version of the API and the credentials it offers, each with its
   issuer and expiry date.

The client secret is stored sealed with the master key.
