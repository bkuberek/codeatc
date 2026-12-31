// The terminal page (terminal.md, "Attach relay"): xterm.js on a WebSocket to the console, which relays to a tmux
// client on the machine. In control it fits the visible viewport (above a phone's keyboard) and tells tmux its
// size; read-only it takes the size of the tmux window, with a font that fits the columns to the screen. It
// reconnects to the same process after a restart of the console, after 1 second and doubling to at most 10. Closing
// the tab detaches; the session runs on. Copying: what tmux copies (a mouse selection, with tmux's mouse mode on)
// arrives as an OSC 52 sequence and goes to the clipboard; Copy copies the terminal's own selection (Shift-drag, or
// Option-drag on a Mac) or the last text tmux copied; History shows the pane's scrollback as plain text a phone can
// scroll and select. In control, a finger dragged up or down on the screen scrolls: tmux draws on the alternate
// screen, so the history is tmux's, and the drag becomes mouse-wheel input for it.
(function (root) {
  'use strict';
  var U = root.LabUtil, UI = root.LabUI, API = root.LabAPI, SIZE = root.LabTermSize, FILES = root.LabTermFiles, COMPOSE = root.LabTermCompose;
  var h = U.h;

  var CLOSE_DETACHED = 1000, CLOSE_SIGNED_OUT = 4401, CLOSE_ENDED = 4409, CLOSE_UNREACHABLE = 4504;
  var RETRY_FIRST = 1000, RETRY_MAX = 10000;
  var HISTORY_LINES = 2000;
  // A finger scrolls one wheel step for each WHEEL_STEP_ROWS rows it moves (tmux scrolls 5 lines a step, so a
  // little faster than the finger, for want of momentum), and is a tap until it moves TAP_SLOP px.
  var WHEEL_STEP_ROWS = 3, TAP_SLOP = 8;
  // At most WHEEL_MAX_BATCH wheel steps go in one write, and a batch waits for the last one's redraw for at most
  // WHEEL_WAIT_MS. A touch held longer than LONG_PRESS_MS is not a tap.
  var WHEEL_MAX_BATCH = 6, WHEEL_WAIT_MS = 250, WHEEL_FRAME_MS = 16, LONG_PRESS_MS = 500;
  // The compose line's Enter waits ENTER_DELAY_MS behind its text (protocol.PaneEnterDelay).
  var ENTER_DELAY_MS = 700;
  var FONT_FAMILY = '"JetBrains Mono Variable", ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace';
  // The font may wait this long to load before the terminal measures its cells; past it the fallback is measured.
  var FONT_WAIT_MS = 1500;

  // screenTheme is xterm.js's theme from the screen's tokens of the style sheets (app.css: --screen-bg, --screen-ink
  // and --ansi-0 to --ansi-15), the one place the colours of a screen are written. A screen is Night in both themes.
  var ANSI_NAMES = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white', 'brightBlack', 'brightRed',
    'brightGreen', 'brightYellow', 'brightBlue', 'brightMagenta', 'brightCyan', 'brightWhite'];
  function screenTheme() {
    var css = getComputedStyle(document.documentElement);
    function v(name, fallback) { return css.getPropertyValue(name).trim() || fallback; }
    var theme = { background: v('--screen-bg', '#070b14'), foreground: v('--screen-ink', '#e8edf7') };
    theme.cursor = v('--beacon-400', '#ffb547');
    theme.cursorAccent = theme.background;
    theme.selectionBackground = 'rgba(122, 162, 255, 0.35)';
    ANSI_NAMES.forEach(function (name, i) { var c = v('--ansi-' + i, ''); if (c) theme[name] = c; });
    return theme;
  }

  // fontReady settles when the terminal font has loaded, or after FONT_WAIT_MS, whichever comes first.
  function fontReady() {
    if (!document.fonts || !document.fonts.load) return Promise.resolve();
    return Promise.race([
      document.fonts.load('14px "JetBrains Mono Variable"').catch(function () {}),
      new Promise(function (resolve) { setTimeout(resolve, FONT_WAIT_MS); }),
    ]);
  }

  // cellRatio measures the width of a cell of the terminal font as a share of its size.
  function cellRatio() {
    try {
      var ctx = document.createElement('canvas').getContext('2d');
      ctx.font = '100px ' + FONT_FAMILY;
      var ratio = ctx.measureText('M').width / 100;
      if (ratio > 0.3 && ratio < 1) return ratio;
    } catch (e) { /* no canvas: the usual ratio */ }
    return SIZE.DEFAULT_RATIO;
  }

  // The keys a phone's keyboard lacks, as the bytes a terminal sends for them.
  var KEYS = [
    ['Esc', '\x1b'], ['Tab', '\t'], ['^C', '\x03'], ['^D', '\x04'], ['^Z', '\x1a'], ['^L', '\x0c'],
    ['↑', '\x1b[A'], ['↓', '\x1b[B'], ['←', '\x1b[D'], ['→', '\x1b[C'], ['⌫', '\x7f'], ['Enter', '\r'],
  ];

  function start() {
    var terminalID = new URLSearchParams(root.location.search).get('terminal');
    var shell;
    var lane = new URLSearchParams(root.location.search).get('lane') || '';
    var host = document.getElementById('terminal-app');
    var title = h('span', { class: 'term-title', text: 'Terminal' });
    var status = h('span', { class: 'term-status', text: 'Connecting…' });
    var modeButton = UI.action('button', { class: 'btn small', type: 'button', text: 'Read-only' });
    var reconnectButton = UI.action('button', { class: 'btn small hidden', type: 'button', text: 'Reconnect' });
    var copyButton = UI.action('button', { class: 'btn small', type: 'button', text: 'Copy', title: 'Copy the selection, or the text tmux copied last' });
    var clearButton = UI.action('button', { class: 'btn small', type: 'button', text: 'Clear input', onclick: function () {
      if (readOnly || !session) { say('Take control before clearing input.', 'bad'); return; }
      clearButton.disabled = true;
      API.clearInput(session.lane_id, session.kind === 'observed' && confirmed).then(function (r) {
        say(UI.clearInputMessage(r));
      }, function (e) { say(UI.messageOf(e), 'bad'); }).finally(function () { clearButton.disabled = false; });
    } });
    var selectButton = h('button', { class: 'btn small', type: 'button', text: 'History', title: "Scroll and select the session's history as text" });
    var termEl = h('div', { class: 'term-screen' });
    var keysEl = h('div', { class: 'keys term-keys' });
    // The links name the session as the address did; once the session is read they are written with its handle.
    var backLink = UI.action('a', { class: 'btn small', href: '/#/sessions/' + encodeURIComponent(lane), text: 'Back' });
    var paneLink = UI.action('a', { class: 'btn small', href: '/#/sessions/' + encodeURIComponent(lane) + '/pane', text: 'Pane' });
    host.appendChild(h('div', { class: 'term-bar' },
      backLink, title, h('span', { class: 'grow' }), status,
      selectButton, modeButton, reconnectButton,
      paneLink));
    host.appendChild(termEl);
    host.appendChild(keysEl);

    if (terminalID) { paneLink.classList.add('hidden'); clearButton.classList.add('hidden'); }
    if (!lane && !terminalID) { status.textContent = 'No session named.'; return; }

    var session = null;
    var readOnly = false;
    var confirmed = false;
    var socket = null;
    var delay = RETRY_FIRST;
    var timer = null;
    var wanted = true;
    var everOpened = false;
    var encoder = new TextEncoder();
    // paneSize is the size of the tmux window, as atcd last told a read-only attach.
    var paneSize = null;
    var ratio = cellRatio();
    var defaultFont = root.matchMedia('(pointer: coarse)').matches ? 13 : 14;

    var term = new root.Terminal({
      cursorBlink: true, scrollback: 5000, fontSize: defaultFont, fontFamily: FONT_FAMILY,
      macOptionClickForcesSelection: true,
      theme: screenTheme(),
    });
    var fit = new root.FitAddon.FitAddon();
    term.loadAddon(fit);
    term.open(termEl);
    root.LabTermLinks.install(term, termEl, function (url, target, features) { return root.open(url, target, features); });
    // The WebGL renderer draws a full-screen redraw (tmux scrolling its history) far faster than the DOM one, which
    // matters most on a phone. Without WebGL, or when the GPU drops the context, the DOM renderer carries on.
    if (root.WebglAddon) {
      try {
        var webgl = new root.WebglAddon.WebglAddon();
        webgl.onContextLoss(function () { webgl.dispose(); });
        term.loadAddon(webgl);
      } catch (e) { /* no WebGL: the DOM renderer stays */ }
    }
    // On a touch screen the typing goes through a compose line, not xterm.js's hidden input. A phone's keyboard
    // (autocomplete, predictive text, composition) edits a word in place, which that input turns into repeated text;
    // in a plain text box it works as anywhere else, and Enter or Send delivers the result. xterm.js's input is never
    // focused there (inputmode none, read-only), so a drag or a long press cannot raise the keyboard: the keyboard is
    // up exactly while the compose line has the focus, and a tap on the screen gives it the focus.
    var touchScreen = root.matchMedia('(pointer: coarse)').matches;
    var composeInput = null, composeEl = null;
    if (touchScreen) {
      if (term.textarea) { term.textarea.setAttribute('inputmode', 'none'); term.textarea.readOnly = true; }
      composeInput = h('textarea', {
        class: 'term-compose-input', rows: 1, placeholder: 'Type here, Enter sends', 'aria-label': 'Type to the session',
        enterkeyhint: 'send', autocapitalize: 'sentences', autocomplete: 'on', spellcheck: 'true',
      });
      var sendButton = h('button', { class: 'btn small primary', type: 'button', text: 'Send', 'aria-label': 'Send, with Enter' });
      // Pressing Send must not take the focus from the line, which would drop the keyboard.
      sendButton.addEventListener('pointerdown', function (e) { e.preventDefault(); });
      sendButton.addEventListener('click', submitCompose);
      composeEl = h('div', { class: 'term-compose' }, composeInput, sendButton);
      host.insertBefore(composeEl, keysEl);
      composeInput.addEventListener('keydown', function (e) {
        if (e.isComposing) return;
        if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); submitCompose(); return; }
        // On an empty line Backspace reaches the program, so a word can be taken back after it was sent.
        if (e.key === 'Backspace' && composeInput.value === '') { e.preventDefault(); send(encoder.encode('\x7f')); }
      });
      // A phone's Enter may come only as an input of a line break.
      composeInput.addEventListener('beforeinput', function (e) {
        if (e.inputType === 'insertLineBreak' || e.inputType === 'insertParagraph') { e.preventDefault(); submitCompose(); }
      });
      composeInput.addEventListener('input', fitCompose);
      composeInput.addEventListener('focus', layoutSoon);
      composeInput.addEventListener('blur', layoutSoon);
    }
    // submitCompose sends the line as the terminal would paste it (bracketed when the program asked for that), then
    // Enter after ENTER_DELAY_MS, as atcd does (protocol.PaneEnterDelay): an Enter right behind a paste is part of
    // the paste to Claude Code, a new line and not a submit. An empty line sends Enter alone. Lines go out in order,
    // and a phone that reports one press of its Send key twice (a keydown and a line break) sends it once.
    // Nothing is typed while the socket is not open (it dropped and the page is reconnecting): the line stays, and the
    // page says why. A line whose turn comes after the socket dropped goes back into the compose line, and the Enter
    // of a text goes only on the socket the text went on, never on the next one, which would submit whatever the
    // program holds. The notes are toasts: a phone hides the status in the top bar.
    var composeQueue = Promise.resolve(), enterDueAt = 0;
    function attached() { return !!socket && socket.readyState === 1 && !readOnly; }
    var NOT_SENT = 'Not connected: the line was not sent. Send it again once the terminal is attached.';
    var keptText = '';
    function keepLine(text) {
      var r = COMPOSE.restoreLine(composeInput.value, keptText, text);
      composeInput.value = r.value;
      keptText = r.kept;
      fitCompose();
      UI.toast(NOT_SENT, 'error');
    }
    function submitCompose() {
      if (!composeInput || readOnly) return;
      var text = composeInput.value;
      if (!text && Date.now() < enterDueAt) return;
      if (!attached()) { UI.toast(NOT_SENT, 'error'); return; }
      composeInput.value = '';
      keptText = '';
      fitCompose();
      if (text) enterDueAt = Date.now() + ENTER_DELAY_MS;
      composeQueue = composeQueue.then(function () {
        if (!attached()) { if (text) keepLine(text); return null; }
        if (!text) { send(encoder.encode('\r')); return null; }
        var typedOn = socket;
        term.paste(text);
        return new Promise(function (done) {
          root.setTimeout(function () {
            if (socket === typedOn && attached()) send(encoder.encode('\r'));
            else UI.toast('The connection dropped after the line was typed, before its Enter. Check the screen, then press Enter.', 'error');
            done();
          }, ENTER_DELAY_MS);
        });
      });
    }
    // fitCompose grows the line with what it holds, up to four rows.
    function fitCompose() {
      if (!composeInput) return;
      composeInput.style.height = 'auto';
      composeInput.style.height = Math.min(composeInput.scrollHeight, 96) + 'px';
    }
    // focusTyping puts the focus where typing goes after a button: the terminal on a desk; on a phone it leaves the
    // keyboard as it is.
    function focusTyping() { if (!touchScreen && !readOnly) term.focus(); }
    // raiseKeyboard is what a tap on the screen does on a phone: the compose line takes the focus, again if it had it
    // already (a keyboard closed with Back comes back only on a new focus).
    function raiseKeyboard() {
      if (!composeInput || readOnly) return;
      keepDownUntil = 0;
      if (document.activeElement === composeInput) composeInput.blur();
      composeInput.focus();
    }

    // A read-only terminal does not size the tmux window: it takes the window's size, so tmux has no dotted fill to
    // draw, with a font that fits the window's columns to the screen's width (and a screen that pans when they cannot).
    function sizeToPane() {
      var style = root.getComputedStyle(termEl);
      var width = termEl.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
      var font = SIZE.paneFont(width, paneSize.cols, ratio, defaultFont);
      var changed = term.cols !== paneSize.cols || term.rows !== paneSize.rows || term.options.fontSize !== font.size;
      termEl.classList.add('term-fixed');
      if (term.options.fontSize !== font.size) term.options.fontSize = font.size;
      if (term.cols !== paneSize.cols || term.rows !== paneSize.rows) term.resize(paneSize.cols, paneSize.rows);
      // The prompt is at the bottom of the window: a window taller than the screen opens scrolled there.
      if (changed) termEl.scrollTop = termEl.scrollHeight;
    }
    // sizeScreen sizes the terminal to its place: the tmux window's size when read-only, else what the screen leaves
    // of the visible viewport, with the cursor row in view.
    function sizeScreen() {
      if (readOnly && paneSize) { sizeToPane(); return; }
      termEl.classList.remove('term-fixed');
      if (term.options.fontSize !== defaultFont) term.options.fontSize = defaultFont;
      try { fit.fit(); } catch (e) { /* not laid out yet */ }
      term.scrollToBottom();
    }
    // layoutPage sets the page to the visible viewport. A keyboard that resizes only the visual viewport leaves the
    // layout viewport (and the page's CSS height) as it was, so the page follows the visual one, with the header on
    // top and the key bar above the keyboard.
    var fullHeight = new SIZE.FullHeight();
    function layoutPage() {
      fullHeight.see(root.visualViewport);
      var box = SIZE.pageBox(root.visualViewport);
      if (box) {
        host.style.height = box.height + 'px';
        host.style.transform = box.top ? 'translateY(' + box.top + 'px)' : '';
      }
      sizeScreen();
    }
    var layoutFrame = 0;
    function layoutSoon() {
      if (layoutFrame) return;
      layoutFrame = root.requestAnimationFrame(function () { layoutFrame = 0; layoutPage(); });
    }
    layoutPage();
    if (root.ResizeObserver) new root.ResizeObserver(layoutSoon).observe(termEl); else root.addEventListener('resize', layoutSoon);
    if (root.visualViewport) {
      root.visualViewport.addEventListener('resize', layoutSoon);
      root.visualViewport.addEventListener('scroll', layoutSoon);
    }

    function say(text, cls) { status.textContent = text; status.className = 'term-status ' + (cls || ''); }
    var sayTimer = null;
    // flash shows a note for a moment, then puts back what the status said.
    function flash(text, cls) {
      var before = [status.textContent, status.className];
      root.clearTimeout(sayTimer);
      say(text, cls);
      sayTimer = root.setTimeout(function () { status.textContent = before[0]; status.className = before[1]; }, 2000);
    }

    // lastCopied is the text tmux last copied (OSC 52), for Copy when the browser refused to write it at once: a
    // browser may write the clipboard only in answer to a tap or a key.
    var lastCopied = '';
    function writeClipboard(text) {
      if (!text) return Promise.reject(new Error('nothing to copy'));
      if (root.navigator.clipboard && root.navigator.clipboard.writeText) return root.navigator.clipboard.writeText(text);
      return new Promise(function (resolve, reject) {
        var area = h('textarea', { class: 'term-clip' });
        area.value = text;
        document.body.appendChild(area);
        area.select();
        var ok = false;
        try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
        area.remove();
        if (ok) resolve(); else reject(new Error('copy refused'));
      });
    }
    function copy(text) {
      writeClipboard(text).then(function () { flash('Copied', 'ok'); }, function () { flash('Tap Copy to copy', 'bad'); });
    }
    // decodeBase64 reads the UTF-8 text of an OSC 52 payload.
    function decodeBase64(b64) {
      var bin = root.atob(b64);
      var bytes = new Uint8Array(bin.length);
      for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      return new TextDecoder().decode(bytes);
    }
    // OSC 52 is how tmux (set-clipboard on or external, for a terminal like xterm-256color) hands its copy to the
    // terminal: "52;<selection>;<base64>". A query ("?") gets no answer, so the session cannot read the clipboard.
    term.parser.registerOscHandler(52, function (data) {
      var at = data.indexOf(';');
      var b64 = at < 0 ? '' : data.slice(at + 1);
      if (!b64 || b64 === '?') return true;
      try { lastCopied = decodeBase64(b64); } catch (e) { return true; }
      copy(lastCopied);
      return true;
    });
    copyButton.addEventListener('click', function () {
      var text = term.getSelection() || lastCopied;
      if (!text) { flash('Select text first (Shift-drag, or Select)', 'bad'); return; }
      copy(text);
    });
    // Ctrl+Shift+C copies the terminal's selection where Ctrl+C is the interrupt (Cmd+C on a Mac copies already).
    term.attachCustomKeyEventHandler(function (e) {
      if (e.type === 'keydown' && e.ctrlKey && e.shiftKey && !e.metaKey && (e.key === 'C' || e.key === 'c')) {
        if (term.getSelection()) copy(term.getSelection());
        return false;
      }
      return true;
    });

    // The program's mouse encoding: tmux asks for SGR (mode 1006) when its mouse mode is on. The handlers only watch;
    // returning false lets xterm.js apply the mode as usual.
    var sgrMouse = false;
    function watchMode(set) {
      return function (params) {
        for (var i = 0; i < params.length; i++) if (params[i] === 1006) sgrMouse = set;
        return false;
      };
    }
    term.parser.registerCsiHandler({ prefix: '?', final: 'h' }, watchMode(true));
    term.parser.registerCsiHandler({ prefix: '?', final: 'l' }, watchMode(false));
    // wheel sends one wheel step, up or down, at a cell: as the program's mouse report when it tracks the mouse
    // (tmux then scrolls its history), as arrow keys on the alternate screen of a program that does not, and else
    // it scrolls xterm.js's own scrollback.
    function wheelBytes(up, col, row) {
      var button = up ? 64 : 65;
      if (sgrMouse) return encoder.encode('\x1b[<' + button + ';' + col + ';' + row + 'M');
      return new Uint8Array([27, 91, 77, 32 + button, Math.min(255, 32 + col), Math.min(255, 32 + row)]);
    }
    // Wheel steps are batched: a finger moves many times a frame, and tmux redraws the whole screen for each step it
    // reads. Steps add up in pendingSteps and go at most once a frame (16 ms), as one write, and not while the previous batch
    // has had no redraw back yet (up to WHEEL_WAIT_MS), so the screen keeps up with the finger instead of a queue
    // of redraws trailing behind it.
    var pendingSteps = 0, pendingCell = null, wheelFrame = 0, inFlightAt = 0;
    function wheel(up, col, row) {
      pendingSteps += up ? 1 : -1;
      pendingCell = { col: col, row: row };
      scheduleWheel();
    }
    function scheduleWheel() {
      if (wheelFrame || !pendingSteps) return;
      wheelFrame = root.setTimeout(flushWheel, WHEEL_FRAME_MS);
    }
    function flushWheel() {
      wheelFrame = 0;
      if (!pendingSteps) return;
      if (inFlightAt && Date.now() - inFlightAt < WHEEL_WAIT_MS) { scheduleWheel(); return; }
      var up = pendingSteps > 0, n = Math.min(Math.abs(pendingSteps), WHEEL_MAX_BATCH);
      pendingSteps -= up ? n : -n;
      if (term.modes.mouseTrackingMode !== 'none') {
        var one = wheelBytes(up, pendingCell.col, pendingCell.row), batch = new Uint8Array(one.length * n);
        for (var i = 0; i < n; i++) batch.set(one, i * one.length);
        send(batch);
        inFlightAt = Date.now();
      } else if (term.buffer.active.type === 'alternate') {
        var arrow = up ? '\x1b[A' : '\x1b[B', keys = '';
        for (var j = 0; j < n; j++) keys += arrow;
        send(encoder.encode(keys));
        inFlightAt = Date.now();
      } else {
        term.scrollLines(up ? -n : n);
      }
      scheduleWheel();
    }
    // A vertical drag on the screen scrolls, in control; a tap still focuses the terminal, and a read-only screen
    // keeps the page's own panning.
    var touch = null;
    function cellAt(t) {
      var box = term.element.getBoundingClientRect();
      var col = Math.floor((t.clientX - box.left) / (box.width / term.cols)) + 1;
      var row = Math.floor((t.clientY - box.top) / (box.height / term.rows)) + 1;
      return { col: Math.max(1, Math.min(term.cols, col)), row: Math.max(1, Math.min(term.rows, row)) };
    }
    termEl.addEventListener('touchstart', function (e) {
      if (readOnly || e.touches.length !== 1) { touch = null; return; }
      var t = e.touches[0];
      // Whether the keyboard was up: a drag that began with it down must leave it down.
      touch = { x: t.clientX, y: t.clientY, lastY: t.clientY, scrolling: false, at: Date.now(), hadFocus: keyboardUp() };
    }, { passive: true, capture: true });
    termEl.addEventListener('touchmove', function (e) {
      if (!touch || readOnly || e.touches.length !== 1) return;
      var t = e.touches[0];
      if (!touch.scrolling) {
        var dx = Math.abs(t.clientX - touch.x), dy = Math.abs(t.clientY - touch.y);
        if (dy < TAP_SLOP || dy < dx) return;
        touch.scrolling = true;
        // A scroll that began with the keyboard down keeps it down from its first move, not only when it ends.
        if (!touch.hadFocus) keepKeyboardDown();
      }
      e.preventDefault();
      e.stopPropagation();
      var step = (term.element.clientHeight / term.rows) * WHEEL_STEP_ROWS;
      var cell = cellAt(t);
      // A finger moving down pulls older lines into view, as on any phone: that is the wheel going up.
      while (t.clientY - touch.lastY >= step) { wheel(true, cell.col, cell.row); touch.lastY += step; }
      while (touch.lastY - t.clientY >= step) { wheel(false, cell.col, cell.row); touch.lastY -= step; }
    }, { passive: false, capture: true });
    // keepKeyboardDown undoes the focus a browser gives the terminal's input when a drag ends (the tap it synthesizes
    // on release, or a touch that landed on xterm.js's hidden textarea), for a moment after a scroll that began with
    // the keyboard down. A tap that is not a drag still focuses it and raises the keyboard.
    var keepDownUntil = 0;
    // keyboardUp says whether the keyboard is up: the input that raises it has the focus and, on a phone, the
    // keyboard covers the screen. A compose line that kept the focus after Back closed the keyboard does not count,
    // and a scroll blurs it, so nothing but a tap brings the keyboard back.
    function keyboardUp() {
      var input = composeInput || term.textarea;
      if (document.activeElement !== input) return false;
      return !touchScreen || SIZE.keyboardShown(root.visualViewport, fullHeight.see(root.visualViewport));
    }
    function keepKeyboardDown() {
      keepDownUntil = Date.now() + 600;
      var input = composeInput || term.textarea;
      if (document.activeElement === input) input.blur();
      root.setTimeout(function () { if (document.activeElement === input) input.blur(); }, 0);
    }
    [term.textarea, composeInput].forEach(function (input) {
      if (input) input.addEventListener('focus', function () { if (Date.now() < keepDownUntil) input.blur(); });
    });
    termEl.addEventListener('touchend', function (e) {
      if (touch && touch.scrolling) {
        e.preventDefault();
        e.stopPropagation();
        if (!touch.hadFocus) keepKeyboardDown();
      } else if (touch && touchScreen && Date.now() - touch.at < LONG_PRESS_MS) {
        // A tap: the one touch that raises the keyboard.
        e.preventDefault();
        raiseKeyboard();
      } else if (touch && !touch.hadFocus) {
        keepKeyboardDown();
      }
      touch = null;
    }, { passive: false, capture: true });
    // A long press would open the browser's menu, and xterm.js answers it by focusing its input under the finger.
    termEl.addEventListener('contextmenu', function (e) {
      if (!touchScreen) return;
      e.preventDefault();
      e.stopPropagation();
    }, { capture: true });
    termEl.addEventListener('touchcancel', function () {
      if (touch && touch.scrolling && !touch.hadFocus) keepKeyboardDown();
      touch = null;
    }, { passive: true, capture: true });

    // screenText is the terminal's buffer as plain text: the scrollback it holds and the screen, without the empty
    // lines below the last one written.
    function screenText() {
      var buf = term.buffer.active, lines = [];
      for (var i = 0; i < buf.length; i++) {
        var line = buf.getLine(i);
        lines.push(line ? line.translateToString(true) : '');
      }
      while (lines.length && lines[lines.length - 1] === '') lines.pop();
      return lines.join('\n');
    }
    // Select shows the screen as text in a sheet, where a phone's long press selects and copies as anywhere else.
    selectButton.addEventListener('click', function () {
      var area = h('textarea', { class: 'term-select-text', readonly: 'readonly', spellcheck: 'false', 'aria-label': 'Terminal text' });
      area.value = screenText();
      // The pane's scrollback replaces the screen when it comes: tmux holds the history, not xterm.js.
      (terminalID ? API.terminalHistory(terminalID, HISTORY_LINES) : API.paneScrollback(lane, HISTORY_LINES)).then(function (r) {
        var text = r && typeof r.lines === 'string' ? r.lines.replace(/\s+$/, '') : '';
        if (text) { area.value = text; area.scrollTop = area.scrollHeight; }
      }, function () { /* the screen is still there */ });
      var sheet;
      function close() { sheet.remove(); focusTyping(); }
      sheet = h('div', { class: 'term-select', role: 'dialog', 'aria-label': 'Select terminal text' },
        h('div', { class: 'term-select-bar' },
          h('span', { class: 'term-title', text: 'History' }), h('span', { class: 'grow' }),
          UI.action('button', { class: 'btn small', type: 'button', text: 'Copy all', onclick: function () { copy(area.value); } }),
          UI.action('button', { class: 'btn small', type: 'button', text: 'Close', onclick: close })),
        area);
      sheet.addEventListener('keydown', function (e) { if (e.key === 'Escape') close(); });
      host.appendChild(sheet);
      area.scrollTop = area.scrollHeight;
    });

    function send(bytes) {
      if (socket && socket.readyState === 1 && !readOnly) socket.send(bytes);
    }
    term.onData(function (data) { send(encoder.encode(data)); });
    term.onBinary(function (data) {
      var bytes = new Uint8Array(data.length);
      for (var i = 0; i < data.length; i++) bytes[i] = data.charCodeAt(i) & 255;
      send(bytes);
    });
    term.onResize(function (size) {
      // A read-only terminal has the window's size, which is not the browser's to change.
      if (!readOnly && socket && socket.readyState === 1) socket.send(JSON.stringify({ type: 'resize', cols: size.cols, rows: size.rows }));
    });
    KEYS.forEach(function (k) {
      var key = h('button', { class: 'btn small', type: 'button', text: k[0], onclick: function () { send(encoder.encode(k[1])); focusTyping(); } });
      // A key must not take the focus from the compose line, which would drop the keyboard.
      key.addEventListener('pointerdown', function (e) { if (touchScreen) e.preventDefault(); });
      keysEl.appendChild(key);
    });
    // Copy comes after Enter, before Paste, at the foot of the page. It stays there read-only, where the other keys hide.
    copyButton.addEventListener('pointerdown', function (e) { if (touchScreen) e.preventDefault(); });
    keysEl.appendChild(copyButton);
    // Paste, after Copy, reads the clipboard (the browser may ask once) and pastes it as the terminal would, bracketed when the
    // program asked for that.
    keysEl.appendChild(UI.action('button', { class: 'btn small', type: 'button', text: 'Paste', onclick: function () {
      if (!root.navigator.clipboard || !root.navigator.clipboard.readText) { flash('This browser cannot paste here', 'bad'); return; }
      root.navigator.clipboard.readText().then(function (text) {
        if (!text) return;
        // On a phone the text goes into the compose line, to be read or edited before it is sent.
        if (composeInput) { composeInput.setRangeText(text, composeInput.selectionStart, composeInput.selectionEnd, 'end'); fitCompose(); composeInput.focus(); return; }
        term.paste(text); term.focus();
      }, function () { flash('Paste was not allowed', 'bad'); });
    } }));

    // --- files (terminal.md, "Files from the browser") ---
    // Add photo, Add file, a pasted image or files dropped on the screen go up as a file delivery: the page uploads
    // them, the machine's atcd fetches them and types their paths at the prompt, and the page follows it there.
    var machineView = null, sending = false, noteTimer = null;
    var photoInput = h('input', { type: 'file', accept: 'image/*', multiple: true, class: 'hidden', 'aria-hidden': 'true', tabindex: '-1' });
    var fileInput = h('input', { type: 'file', accept: FILES.ACCEPT, multiple: true, class: 'hidden', 'aria-hidden': 'true', tabindex: '-1' });
    var photoButton = UI.action('button', { class: 'btn small', type: 'button', text: 'Add photo' });
    var fileButton = UI.action('button', { class: 'btn small', type: 'button', text: 'Add file' });
    var filesNote = h('div', { class: 'term-files hidden', role: 'status', 'aria-live': 'polite' });
    host.appendChild(photoInput);
    host.appendChild(fileInput);
    host.insertBefore(filesNote, composeEl || keysEl);
    // They come last in the key bar, after Paste.
    keysEl.appendChild(photoButton);
    keysEl.appendChild(fileButton);
    [photoButton, fileButton].forEach(function (b) {
      b.addEventListener('pointerdown', function (e) { if (touchScreen) e.preventDefault(); });
    });
    photoButton.addEventListener('click', function () { photoInput.click(); });
    fileButton.addEventListener('click', function () { fileInput.click(); });
    [photoInput, fileInput].forEach(function (input) {
      input.addEventListener('change', function () { var picked = input.files; sendFiles(picked); input.value = ''; });
    });
    // drawFiles turns the buttons off, with the reason as their title, while files cannot go.
    function drawFiles() {
      var why = FILES.reason(machineView);
      [photoButton, fileButton].forEach(function (b) {
        b.disabled = !!why || sending;
        b.title = why || (sending ? 'Sending files…' : b === photoButton ? 'Send a photo: its path is typed at the prompt' : 'Send a file: its path is typed at the prompt');
      });
    }
    function loadMachine(id) {
      API.machine(id).then(function (m) { machineView = m; drawFiles(); }, function () { drawFiles(); });
    }
    // note shows how far a delivery got above the key bar; a success goes after a while, a failure stays until the next.
    function note(text, cls, fade) {
      root.clearTimeout(noteTimer);
      filesNote.textContent = text;
      filesNote.className = 'term-files ' + (cls || '');
      if (fade) noteTimer = root.setTimeout(function () { filesNote.classList.add('hidden'); layoutSoon(); }, fade);
      layoutSoon();
    }
    function sendFiles(picked) {
      if (readOnly || sending) return;
      var checked = FILES.check(picked);
      if (checked.error) { note(checked.error, 'bad'); return; }
      if (!checked.files.length) return;
      var why = FILES.reason(machineView);
      if (why) { note(why, 'bad'); return; }
      sending = true;
      drawFiles();
      var id = U.ulid(), ids = [];
      var uploads = checked.files.reduce(function (p, f, i) {
        return p.then(function () {
          note(FILES.uploading(i, checked.files.length));
          return API.uploadAttachment(f).then(function (r) { ids.push(r.attachments[0].id); });
        });
      }, Promise.resolve());
      uploads.then(function () {
        var body = { id: id, attachments: ids };
        if (session && session.kind === 'observed' && confirmed) body.confirm = 'observed';
        return terminalID ? API.terminalFiles(terminalID, body) : API.sessionFiles(lane, body);
      }).then(function (r) {
        note(FILES.typing(r.delivery.machine));
        return follow(id, Date.now() + FILES.DEADLINE_MS);
      }).then(function (done) {
        note(done.text, done.ok ? 'ok' : 'bad', done.ok ? 8000 : 0);
      }, function (e) {
        note(UI.messageOf(e), 'bad');
      }).then(function () { sending = false; drawFiles(); });
    }
    // follow reads the delivery every second until atcd typed the paths or failed, or the page stops waiting.
    function follow(id, deadline) {
      return new Promise(function (resolve) { root.setTimeout(resolve, FILES.POLL_MS); }).then(function () {
        return API.fileDelivery(id);
      }).then(function (r) {
        var done = FILES.outcome(r.delivery);
        if (done) return done;
        return Date.now() > deadline ? FILES.timedOut() : follow(id, deadline);
      }, function (e) {
        if (Date.now() > deadline) throw e;
        return follow(id, deadline);
      });
    }
    // A paste that holds files sends them; a paste of text stays text, for xterm.js or the compose line.
    document.addEventListener('paste', function (e) {
      if (readOnly || !FILES.hasFiles(e.clipboardData) || !e.clipboardData.files.length) return;
      e.preventDefault();
      e.stopPropagation();
      sendFiles(e.clipboardData.files);
    }, true);
    // Files dragged over the screen are dropped there; anywhere else on the page a drop does nothing, rather than the
    // browser leaving the page for the file.
    function dragging(e) { return FILES.hasFiles(e.dataTransfer); }
    termEl.addEventListener('dragover', function (e) {
      if (!dragging(e)) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = readOnly ? 'none' : 'copy';
      if (!readOnly) termEl.classList.add('term-drop');
    });
    termEl.addEventListener('dragleave', function () { termEl.classList.remove('term-drop'); });
    termEl.addEventListener('drop', function (e) {
      if (!dragging(e)) return;
      e.preventDefault();
      e.stopPropagation();
      termEl.classList.remove('term-drop');
      if (!readOnly) sendFiles(e.dataTransfer.files);
    });
    ['dragover', 'drop'].forEach(function (type) {
      document.addEventListener(type, function (e) { if (dragging(e)) e.preventDefault(); });
    });
    drawFiles();

    function drawMode() {
      UI.setAction(modeButton, readOnly ? 'Take control' : 'Read-only');
      // Read-only, the key bar keeps Copy alone: nothing else of it can reach the program.
      Array.prototype.forEach.call(keysEl.children, function (b) { if (b !== copyButton) b.classList.toggle('hidden', readOnly); });
      if (composeEl) composeEl.classList.toggle('hidden', readOnly);
      filesNote.classList.toggle('hidden', readOnly || !filesNote.textContent);
      // A read-only terminal takes no typing, so a tap on it must not raise the keyboard; on a phone xterm.js's input
      // never takes typing (the compose line does).
      if (term.textarea) term.textarea.readOnly = readOnly || touchScreen;
      layoutPage();
    }

    // why says what stopped an attach that never opened: the console refuses before it upgrades, and a browser does
    // not show the refusal of an upgrade.
    function shellEnded(reason) {
      wanted = false;
      root.clearTimeout(timer);
      say(reason === 'exited' || !reason ? 'The shell exited.' : 'Terminal closed (' + reason + ').', 'bad');
      modeButton.classList.add('hidden');
      reconnectButton.textContent = 'New terminal';
      reconnectButton.classList.remove('icon-btn');
      reconnectButton.setAttribute('aria-label', 'New terminal');
      reconnectButton.setAttribute('title', 'New terminal');
      reconnectButton.classList.remove('hidden');
    }

    function why() {
      if (terminalID) return API.terminal(terminalID).then(function (r) {
        if (r.terminal.state === 'closed') { shellEnded(r.terminal.close_reason); return ''; }
        return r.terminal.state === 'pending' ? 'Opening shell.' : 'Could not attach to the shell.';
      }, UI.messageOf);
      return API.sessionDetail(lane).then(function (r) {
        var s = r.session;
        if (s.state === 'ended') return 'The session has ended.';
        if (!s.tmux_target) return 'This session has no terminal pane to attach to.';
        if (s.unreachable) return 'The machine is unreachable.';
        return 'The console refused the attach. It may have too many viewers of this session open.';
      }, function (e) { return UI.messageOf(e); });
    }

    // onFrame reads a text frame of the attach socket: the size of the tmux window, which a read-only terminal follows.
    function onFrame(text) {
      var frame;
      try { frame = JSON.parse(text); } catch (e) { return; }
      if (!frame || frame.type !== 'size' || !(frame.cols >= 2) || !(frame.rows >= 2)) return;
      paneSize = { cols: frame.cols, rows: frame.rows };
      if (readOnly) layoutSoon();
    }

    function connect() {
      root.clearTimeout(timer);
      if (!wanted) return;
      var params = { cols: term.cols, rows: term.rows, read_only: readOnly ? 1 : 0 };
      if (session && session.kind === 'observed' && !readOnly && confirmed) params.confirm = 'observed';
      var opened = false;
      say('Connecting…');
      socket = new root.WebSocket(terminalID ? API.terminalURL(terminalID, params) : API.attachURL(lane, params), [API.ATTACH_PROTOCOL]);
      socket.binaryType = 'arraybuffer';
      var mine = socket;
      mine.onopen = function () {
        opened = true; everOpened = true; delay = RETRY_FIRST; keptText = '';
        reconnectButton.classList.add('hidden');
        say(readOnly ? 'Read-only' : 'Attached', 'ok');
        focusTyping();
      };
      mine.onmessage = function (e) {
        if (typeof e.data === 'string') { onFrame(e.data); return; }
        term.write(new Uint8Array(e.data));
        if (inFlightAt) { inFlightAt = 0; scheduleWheel(); }
      };
      mine.onclose = function (e) {
        if (mine !== socket) return;
        socket = null;
        if (!wanted) return;
        // The owner signed out, or the sign-in expired: a reconnect would be refused, so go sign in.
        if (e.code === CLOSE_SIGNED_OUT) { root.location.assign('/sign-in'); return; }
        if (terminalID && e.code === CLOSE_ENDED) { shellEnded(); return; }
        if (e.code === CLOSE_ENDED) { say('The session ended.', 'bad'); reconnectButton.classList.remove('hidden'); return; }
        if (e.code === CLOSE_DETACHED && opened) { say('Detached.'); reconnectButton.classList.remove('hidden'); return; }
        var next = delay;
        delay = Math.min(delay * 2, RETRY_MAX);
        if (!opened) {
          why().then(function (text) {
            if (!wanted || socket) return;
            say(text + ' Trying again in ' + Math.round(next / 1000) + ' s.', 'bad');
          });
        } else {
          say((e.code === CLOSE_UNREACHABLE ? 'The machine did not answer.' : 'Connection lost.') + ' Reconnecting…', 'bad');
        }
        timer = root.setTimeout(connect, next);
      };
    }

    function reconnectNow() {
      delay = RETRY_FIRST;
      if (socket) { var old = socket; socket = null; old.close(); }
      connect();
    }
    reconnectButton.addEventListener('click', function () {
      if (!shell || wanted) { reconnectNow(); return; }
      reconnectButton.disabled = true;
      API.openTerminal(shell.machine_id).then(function (r) {
        root.location.href = '/terminal?terminal=' + encodeURIComponent(r.terminal.id);
      }, function (e) { reconnectButton.disabled = false; say(UI.messageOf(e), 'bad'); });
    });

    modeButton.addEventListener('click', function () {
      if (!readOnly) { readOnly = true; paneSize = null; drawMode(); reconnectNow(); return; }
      if (session && session.kind === 'observed' && !confirmed) {
        UI.form({
          title: 'Take control of ' + U.sessionName(session),
          danger: true, submit: 'Take control',
          intro: 'This session was not started by the console. What you type goes to its Claude Code or Codex.',
          confirmText: { label: 'Type the machine name (' + session.machine_name + ') to confirm', expect: session.machine_name },
          onSubmit: function () { return true; },
        }).then(function (ok) { if (ok) { confirmed = true; readOnly = false; drawMode(); reconnectNow(); } });
        return;
      }
      readOnly = false; drawMode(); reconnectNow();
    });

    document.addEventListener('visibilitychange', function () {
      if (document.visibilityState === 'visible' && wanted && !socket && everOpened) reconnectNow();
    });
    root.addEventListener('pagehide', function () { wanted = false; if (socket) socket.close(1000); });

    if (terminalID) {
      API.terminal(terminalID).then(function (r) {
        shell = r.terminal;
        backLink.setAttribute('href', '/#/machines/' + encodeURIComponent(shell.machine_id));
        loadMachine(shell.machine_id);
        document.title = title.textContent = shell.machine + ' · shell';
        if (shell.state === 'closed') { shellEnded(shell.close_reason); return; }
        readOnly = new URLSearchParams(root.location.search).get('ro') === '1';
        drawMode();
        whenOpen(shell);
      }, function (e) { say(UI.messageOf(e), 'bad'); });
      return;
    }

    // whenOpen attaches once the shell is open: an attach to a pending terminal is refused (409 terminal_pending),
    // and a browser shows every refused upgrade as an error, so the page waits on the terminal's state instead.
    function whenOpen(t) {
      if (!wanted) return;
      if (t.state === 'closed') { shellEnded(t.close_reason); return; }
      if (t.state !== 'pending') { connect(); return; }
      say('Opening shell.');
      root.setTimeout(function () {
        API.terminal(terminalID).then(function (r) { whenOpen(r.terminal); }, function () { connect(); });
      }, 500);
    }

    API.sessionDetail(lane).then(function (r) {
      session = r.session;
      if (session.clear_input === true) modeButton.before(clearButton);
      loadMachine(session.machine_id);
      backLink.setAttribute('href', '/' + U.sessionHref(session));
      paneLink.setAttribute('href', '/' + U.sessionPaneHref(session));
      title.textContent = U.sessionName(session) + ' · ' + session.machine_name;
      document.title = U.sessionName(session) + ' · Terminal';
      // A session the console did not start opens read-only: typing into it needs the owner's word.
      readOnly = new URLSearchParams(root.location.search).get('ro') === '1' || session.kind === 'observed';
      drawMode();
      connect();
    }, function (e) {
      say(e.status === 404 ? 'This session is not known to the console.' : UI.messageOf(e), 'bad');
    });
  }

  function boot() { fontReady().then(start); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot); else boot();
})(window);
