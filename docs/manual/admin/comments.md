# Comment moderation

Comments under Spaces' pages, news posts and wiki pages can be checked
by a model before they are posted, in the way a spam filter is tuned.
Moderation is off until you turn it on. Each space's managers can also
turn it on or off for their own space (the space's Settings, Comments).

## How a comment is checked

The model you choose reads the comment's text and gives it a score from
0 to 1 in five categories: abuse (harassment, insults, threats, hate),
spam, sexual content, violence, and self-harm. For each category you set
two thresholds:

- Allow below: a comment scoring under this in every category is posted
  at once.
- Block from: a comment scoring this or more in any category is refused,
  with a short reason, and nothing of it is kept.
- In between, the comment is held for review. Its author and the space's
  managers see it, marked Held for review; nobody else does, and the
  people it mentions are told only when it is approved.

Edits are checked as new comments are. The default thresholds hold
self-harm early and never refuse it outright, so a person reaches
someone.

## Setting it up

1. Open Administration, then Spaces, and go to Comment moderation.
2. Turn on Moderate comments.
3. Choose the Model: Default chat model uses the Copilot's default model
   ([Copilot and LiteLLM](copilot.md)), or choose another chat model
   LiteLLM offers. Models served by Together are not offered.
4. Choose what happens If the model is down: Hold for review, or Post.
5. Adjust the thresholds and select Save.

The model reads the comment as it was typed, with its Markdown marks and
the addresses behind its links. Approvals shows it to the reviewer the
same way.

The model is reached only through your LiteLLM proxy. The comment's text
is sent to it and to nothing else, and only the scores of a held comment
are kept, for the reviewer.

## Reviewing held comments

A space's managers see held comments on the page itself and in Spaces,
Approvals, with Approve and Reject. Administrators see every held
comment under Administration, Spaces, Comment moderation. Approving shows
the comment to everyone who can see the page; rejecting deletes it. Each
review is recorded in the [audit log](audit.md), without the comment's
text.
