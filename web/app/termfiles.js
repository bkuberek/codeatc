// The files of the terminal page (terminal.md, "Files from the browser"), apart from the DOM so that node can test
// them: which picked, pasted or dropped files may go, why the buttons are off, and what the page says while a file
// delivery goes up, is fetched by the machine's atcd and typed at the prompt.
(function (root) {
  'use strict';

  // The rules of message attachments (messaging.md, "Attachments").
  var MAX_FILES = 5, MAX_BYTES = 10 * 1048576;
  // What Add file offers: the attachment types, by type and by name.
  var ACCEPT = 'image/*,text/plain,text/markdown,text/html,application/pdf,.txt,.md,.markdown,.html,.htm,.log,.pdf,.heic';
  // The page reads the delivery every POLL_MS until it settles, for at most DEADLINE_MS: its 2 minutes of expiry and
  // the time of a last fetch.
  var POLL_MS = 1000, DEADLINE_MS = 135000;
  // The feature of an atcd that takes files (worker-protocol.md, "Open a session and negotiate").
  var FEATURE = 'terminal_files';

  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : many); }

  // check says whether the files may go together: 1 to MAX_FILES files, each 1 byte to 10 MiB. It answers the files
  // as a list, or the reason they may not go.
  function check(picked) {
    var files = Array.prototype.slice.call(picked || []);
    if (!files.length) return { files: [], error: '' };
    if (files.length > MAX_FILES) return { files: [], error: 'Send at most ' + MAX_FILES + ' files at a time.' };
    for (var i = 0; i < files.length; i++) {
      var name = files[i].name || 'The pasted image';
      if (!files[i].size) return { files: [], error: name + ' is empty.' };
      if (files[i].size > MAX_BYTES) return { files: [], error: name + ' is larger than 10 MiB.' };
    }
    return { files: files, error: '' };
  }

  // reason says why the page cannot send files to the machine now, or '' when it can: the machine is unreachable, or
  // its atcd does not name terminal_files (its manifest's features, as the Terminals panel reads them).
  function reason(machine) {
    if (!machine) return 'Reading the machine…';
    if (machine.status !== 'reachable') return (machine.name || 'The machine') + ' is ' + (machine.status || 'unreachable') + '.';
    var features = (machine.manifest && machine.manifest.features) || [];
    if (features.indexOf(FEATURE) < 0) return 'The atcd on ' + (machine.name || 'this machine') + ' cannot take files: upgrade it.';
    return '';
  }

  // hasFiles says whether a clipboard or a drag carries files, which go up, and not only text, which stays text.
  function hasFiles(transfer) {
    if (!transfer) return false;
    if (transfer.files && transfer.files.length) return true;
    var types = transfer.types || [];
    for (var i = 0; i < types.length; i++) if (types[i] === 'Files') return true;
    return false;
  }

  function uploading(done, total) { return 'Uploading ' + (done + 1) + ' of ' + total + '…'; }
  function typing(machine) { return 'Typing on ' + (machine || 'the machine') + '…'; }

  var FAILURES = {
    expired: 'The machine did not take the files in time. Check that it is awake, and try again.',
    fetch_failed: 'atcd could not fetch the files from the console. Try again.',
    no_pane: 'The pane is gone: the session or the shell has ended.',
    type_failed: 'atcd could not type into the pane. Try again.',
  };

  // outcome is what the page says of a delivery it read: null while it waits, else the text and whether it worked.
  function outcome(delivery) {
    if (!delivery) return null;
    if (delivery.state === 'delivered') {
      return { ok: true, text: 'Typed ' + plural(delivery.file_count, 'path', 'paths') + '. Add a message and press Enter.' };
    }
    if (delivery.state === 'failed') return { ok: false, text: FAILURES[delivery.code] || 'The files were not typed. Try again.' };
    if (delivery.expired) return { ok: false, text: FAILURES.expired };
    return null;
  }

  // timedOut is the outcome of a delivery the page stopped waiting for.
  function timedOut() { return { ok: false, text: FAILURES.expired }; }

  var F = {
    MAX_FILES: MAX_FILES, MAX_BYTES: MAX_BYTES, ACCEPT: ACCEPT, POLL_MS: POLL_MS, DEADLINE_MS: DEADLINE_MS, FEATURE: FEATURE,
    check: check, reason: reason, hasFiles: hasFiles, uploading: uploading, typing: typing, outcome: outcome, timedOut: timedOut,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = F; else root.LabTermFiles = F;
})(typeof window !== 'undefined' ? window : globalThis);
