# M1 Message file links

Branch `feat/message-file-links`. Specs: files.md (Links and UI), console-api.md (Links in messages and attachments), messaging.md (Attachments), worker-protocol.md (Attachments), and data-model.md (Attachments).

## Scope

Markdown links naming project files open a drawer over the conversation. Message links resolve against the sending session. Attachment links resolve against the uploaded file's source directory when recorded, falling back to the sender's working directory. Inbox, thread, session message, request detail, and attachment renderers share the file-link hook.

The drawer renders markdown with heading anchors, previews other supported file types, navigates neighboring files with Back, and offers Open in Files and Close. Opening, navigating, and closing preserve the message's location and scroll. Unresolved links become text with a not-found title. External URLs and existing code-span Files links retain their behavior; unsafe schemes remain text.

## Decisions

Migration 0027 adds nullable attachment `source_path` on SQLite and Postgres. The daemon records the absolute path supplied by the CLI or MCP sender before resolving symlinks, and passes it in the file part's `Atc-Source-Path` header. Uploads without the header remain compatible. Broadcast copies retain the path. Owner views expose it; machine upload responses and recipient desired state omit it.

The owner-only resolver accepts an attachment ID to select its recorded source directory and sending lane. A source path never expands the file browser's registered roots or bypasses its checks. Links within a drawer use the current file's directory in its resolved root; absolute links go through the resolver. Heading IDs remove punctuation, lowercase text, replace spaces with hyphens, and suffix duplicates.

## Tests

Node tests cover path candidates, anchors, unsafe schemes, safe text construction, and heading IDs. Go coverage verifies source storage and broadcast copies, attachment-relative resolution, owner-only metadata, invalid source paths, and the real CLI upload path. Browser coverage exercises the drawer on desk and phone: rendered markdown, anchor positioning, navigation and Back, missing files, attachment-relative links, Close and Escape, and preserved message scroll. Browser waits use conditions.

The 260 Node tests, affected Go packages on Postgres, new storage and route cases on SQLite, and golangci-lint pass. The full Go suite passes except the known local `TestInstallScriptShellcheck` failure: mise rejects its configuration as untrusted under a temporary HOME.

The full browser suite passes on Postgres, including the desk and phone regression. Drawer screenshots were captured after animations finished.

## Review fixes

V12a omits optional source paths containing any Unicode control character, invalid UTF-8, or more than 2,048 bytes in both atcd and the link writer before multipart headers exist. The console drops overlong legacy metadata to NULL without rejecting the uploaded file; valid absolute paths at the boundary remain recorded. Wire-level tests cover CR/LF header injection, every ASCII/C1 control character, Unicode paths, invalid UTF-8, and the size boundary. Raw legacy-upload tests cover the console independently of the writer.

Markdown heading DOM IDs now use `user-content-` while ordinary fragments still locate them. Resolver and preview 401 responses keep the link retryable and prompt sign-in; 404 still marks it missing. Node tests cover both authentication paths and duplicate heading slugs. Targeted protocol and messaging suites pass with the race detector.

Message review verification: the drawer browser regression passes on desktop and phone with unprefixed fragments resolving to prefixed heading IDs. The full Node suite passes all 270 tests, and lint reports zero issues.

Final V12a verification: the full browser suite and all 270 Node tests pass. Full SQLite and Postgres race runs pass changed packages and fail only the known local shellcheck shim check. Lint and committed-tree hygiene pass.
