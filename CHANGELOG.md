# Unreleased

* Added universal macOS binaries of `nac-relay` and `extract-key` to releases
  (`macoun-mac-tools-<tag>.tar.gz`). The bridge stays source only.
* Added bubble and screen effects in both directions, through the
  `com.beeper.imessage.effect` content key, on text and attachments. With a
  caption the effect rides on the attachment and the caption follows plain.
  Not on SMS. See [docs/effects.md](docs/effects.md).
* Fixed members of an iMessage group who never post not appearing in the
  Matrix room. Every live group message now joins the members on Apple's
  roster.
* Fixed an iMessage group created before its members were known staying named
  "Group Chat". Unnamed groups are named after their members, locally only,
  and the name follows roster and contact changes.
* Fixed group ghosts being removed from a room whose stored roster was unknown.
* Fixed starting a chat through the provisioning API with a bare phone number
  or email (no `tel:` or `mailto:`) failing with IDS error 6001.
* Fixed a contact's avatar being set again in every shared room whenever an
  external CardDAV server (seen with Google) served the same photo in a
  different encoding.
* Fixed a contact who shares an iMessage name and photo switching to them
  and back on every bridge restart. The cached shared profiles are now
  applied after the first contact sync.
* Added iMessage formatting and mentions on incoming messages: bold, italic,
  underline and strikethrough arrive as HTML, and a mention becomes a Matrix
  mention of that person.
* Added mentions on messages and edits sent from Matrix: a mention of a
  bridged contact becomes an iMessage mention. Not on SMS.
* Fixed bold, italic, underline and strikethrough from Matrix being sent to
  iMessage as plain text.
* Added a per-chat sending address. A DM replies from the address the other
  person last wrote to, and to the address they wrote from, so their phone
  keeps one thread. Groups and SMS keep `preferred_handle`. Exposed as a state
  event, a provisioning endpoint and the `send-from` command; see
  [docs/send-handle.md](docs/send-handle.md).
* Fixed the first chat with a new contact sometimes having no room name, which
  made clients list its members, bridge bot included, like a group.
* Fixed the bridge crashing when the Rust side logged a message with an empty
  text.
* Fixed incoming messages waiting out the startup sync being lost when the
  bridge restarted before handling them. They are kept, encrypted, in the new
  `macoun_inbound_journal` table and replayed on the next start.
* Fixed a startup CloudKit sync that never returns holding incoming messages
  until a restart. On an install that has synced before, they flow again
  after 10 minutes.
* Fixed an image converted for iMessage and sent with a caption showing the
  original image again on Matrix.
* Fixed messages labelled (edited) when only the bridge changed them: a
  converted image, a split caption, a link preview or a late attachment.
* Fixed resolving a number or email that is not on iMessage through the
  provisioning API answering 500. It now answers 404, and a lookup that
  failed stays an error.
* Fixed clients hiding formatting the bridge sends, and offering edit and
  unsend on messages Apple refuses. The room features now declare bold,
  italic, underline, strikethrough and mentions, five edits within 15
  minutes, and unsend within 2 minutes.
* Fixed a video, voice message or file sent from Matrix with a caption turning
  into a still picture in Matrix clients once its caption was split off.

# v0.1.0 (2026-11-26)

First public release, forked from the corten-matrix source archive of
2026-11-01. The [release notes](https://github.com/312-dev/macoun-matrix/releases/tag/v0.1.0)
list what differs from that snapshot.
