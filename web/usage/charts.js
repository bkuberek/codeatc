// LabCharts draws one line chart from aligned arrays (see data.js). It uses uPlot when the vendored release is
// loaded (window.uPlot, from /ui/vendor/uplot/uPlot.iife.min.js), and a small canvas renderer of its own until it
// is. Both take the same input and treat null as a gap.
(function (root) {
  'use strict';

  var PALETTE = ['#2f7fd6', '#d6772f', '#2fa66a', '#a45bd6', '#c9a227', '#d63f6f', '#3fb8c9', '#7a8794', '#8a5a2b', '#5b6bd6'];

  function color(i) { return PALETTE[i % PALETTE.length]; }

  // seriesColor is the colour of series i: the one opts.colors gives it, else the palette's.
  function seriesColor(opts, i) { return (opts.colors && opts.colors[i]) || color(i); }

  // line draws a chart into a container and returns {destroy()}. opts: title, unit, xs (epoch ms), ys (arrays),
  // labels, colors (a colour per series, or null for the palette's), format(value), marks (epoch ms of vertical
  // markers such as window resets), height.
  function line(container, opts) {
    container.textContent = '';
    var head = document.createElement('div');
    head.className = 'chart-title';
    head.textContent = opts.title;
    container.appendChild(head);
    if (!opts.xs.length) {
      var empty = document.createElement('div');
      empty.className = 'chart-empty';
      empty.textContent = 'No data in this range';
      container.appendChild(empty);
      return { destroy: function () { container.textContent = ''; } };
    }
    var body = document.createElement('div');
    body.className = 'chart-body';
    container.appendChild(body);
    var impl = root.uPlot ? uplotChart : canvasChart;
    var chart = impl(body, opts);
    legend(container, opts, chart);
    return chart;
  }

  function legend(container, opts, chart) {
    var el = document.createElement('div');
    el.className = 'chart-legend';
    opts.labels.forEach(function (label, i) {
      var item = document.createElement('span');
      item.className = 'chart-legend-item';
      var swatch = document.createElement('i');
      swatch.style.background = seriesColor(opts, i);
      var text = document.createElement('span');
      text.textContent = label;
      var value = document.createElement('b');
      item.appendChild(swatch);
      item.appendChild(text);
      item.appendChild(value);
      el.appendChild(item);
    });
    container.appendChild(el);
    chart.onCursor = function (idx) {
      var values = el.querySelectorAll('b');
      opts.ys.forEach(function (col, i) {
        var v = idx === null ? null : col[idx];
        values[i].textContent = v === null || v === undefined ? '' : ' ' + opts.format(v);
      });
      head.textContent = idx === null ? opts.title : opts.title + ' · ' + new Date(opts.xs[idx]).toLocaleString();
    };
    var head = container.querySelector('.chart-title');
  }

  function uplotChart(body, opts) {
    var width = Math.max(body.clientWidth, 240);
    var series = [{}].concat(opts.ys.map(function (_, i) {
      return { label: opts.labels[i], stroke: seriesColor(opts, i), width: 1.5, spanGaps: false, points: { show: false } };
    }));
    var data = [opts.xs.map(function (t) { return t / 1000; })].concat(opts.ys);
    var chart = { onCursor: function () {} };
    var plot = new root.uPlot({
      width: width, height: opts.height || 220, series: series, legend: { show: false },
      axes: [{}, { values: function (_, ticks) { return ticks.map(opts.format); }, size: 56 }],
      cursor: { drag: { x: false, y: false } },
      hooks: { setCursor: [function (u) { chart.onCursor(u.cursor.idx === null || u.cursor.idx === undefined ? null : u.cursor.idx); }] }
    }, data, body);
    chart.destroy = function () { plot.destroy(); };
    return chart;
  }

  // canvasChart is the renderer of its own: axes, grid, lines with gaps, markers, and a cursor that reads the
  // values at a point. It follows touch as well as the mouse.
  function canvasChart(body, opts) {
    var canvas = document.createElement('canvas');
    canvas.className = 'chart-canvas';
    body.appendChild(canvas);
    var chart = { onCursor: function () {} };
    var height = opts.height || 220;
    var pad = { l: 56, r: 10, t: 8, b: 22 };
    var cursor = null;
    var observer = null;

    function range() {
      var lo = 0, hi = 0;
      opts.ys.forEach(function (col) { col.forEach(function (v) { if (v !== null && v > hi) hi = v; }); });
      return { lo: lo, hi: hi > 0 ? hi * 1.05 : 1 };
    }

    function draw() {
      var width = Math.max(body.clientWidth, 240);
      var dpr = root.devicePixelRatio || 1;
      canvas.width = Math.round(width * dpr);
      canvas.height = Math.round(height * dpr);
      canvas.style.width = width + 'px';
      canvas.style.height = height + 'px';
      var g = canvas.getContext('2d');
      g.setTransform(dpr, 0, 0, dpr, 0, 0);
      var css = getComputedStyle(body);
      var ink = css.getPropertyValue('--chart-ink').trim() || css.color;
      var grid = css.getPropertyValue('--chart-grid').trim() || 'rgba(128,128,128,0.25)';
      g.clearRect(0, 0, width, height);
      g.font = '11px system-ui, sans-serif';
      var w = width - pad.l - pad.r, h = height - pad.t - pad.b;
      var x0 = opts.xs[0], x1 = opts.xs[opts.xs.length - 1];
      var span = Math.max(x1 - x0, 1);
      var r = range();
      function px(t) { return pad.l + (opts.xs.length === 1 ? w / 2 : (t - x0) / span * w); }
      function py(v) { return pad.t + h - (v - r.lo) / (r.hi - r.lo) * h; }

      g.strokeStyle = grid;
      g.fillStyle = ink;
      g.lineWidth = 1;
      g.textAlign = 'right';
      for (var i = 0; i <= 4; i++) {
        var v = r.lo + (r.hi - r.lo) * i / 4, y = Math.round(py(v)) + 0.5;
        g.beginPath(); g.moveTo(pad.l, y); g.lineTo(pad.l + w, y); g.stroke();
        g.fillText(opts.format(v), pad.l - 6, y + 4);
      }
      g.textAlign = 'center';
      for (var k = 0; k <= 3; k++) {
        var t = x0 + span * k / 3;
        g.fillText(tick(t, span), Math.min(Math.max(px(t), pad.l + 24), pad.l + w - 24), height - 6);
      }
      (opts.marks || []).forEach(function (m) {
        if (m < x0 || m > x1) return;
        g.setLineDash([4, 3]); g.beginPath(); g.moveTo(px(m), pad.t); g.lineTo(px(m), pad.t + h); g.stroke(); g.setLineDash([]);
      });
      opts.ys.forEach(function (col, s) {
        g.strokeStyle = seriesColor(opts, s);
        g.fillStyle = seriesColor(opts, s);
        g.lineWidth = 1.5;
        var pen = false;
        g.beginPath();
        col.forEach(function (v, j) {
          if (v === null || v === undefined) { pen = false; return; }
          var x = px(opts.xs[j]), y = py(v);
          if (!pen) { g.moveTo(x, y); pen = true; } else g.lineTo(x, y);
        });
        g.stroke();
        // A lone point has no line to show it.
        col.forEach(function (v, j) {
          var lonely = v !== null && v !== undefined && (j === 0 || col[j - 1] === null) && (j === col.length - 1 || col[j + 1] === null);
          if (lonely) { g.beginPath(); g.arc(px(opts.xs[j]), py(v), 2, 0, 2 * Math.PI); g.fill(); }
        });
      });
      if (cursor !== null) {
        g.strokeStyle = ink;
        g.setLineDash([2, 2]); g.beginPath(); g.moveTo(px(opts.xs[cursor]), pad.t); g.lineTo(px(opts.xs[cursor]), pad.t + h); g.stroke(); g.setLineDash([]);
      }
      chart.px = px;
    }

    function tick(t, span) {
      var d = new Date(t);
      if (span > 2 * 86400000) return (d.getMonth() + 1) + '/' + d.getDate();
      return d.getHours() + ':' + String(d.getMinutes()).padStart(2, '0');
    }

    function at(clientX) {
      var rect = canvas.getBoundingClientRect();
      var x = clientX - rect.left;
      var best = null, dist = Infinity;
      opts.xs.forEach(function (_, j) {
        var d = Math.abs(chart.px(opts.xs[j]) - x);
        if (d < dist) { dist = d; best = j; }
      });
      return best;
    }

    function move(clientX) { cursor = at(clientX); draw(); chart.onCursor(cursor); }
    function leave() { cursor = null; draw(); chart.onCursor(null); }
    canvas.addEventListener('mousemove', function (e) { move(e.clientX); });
    canvas.addEventListener('mouseleave', leave);
    canvas.addEventListener('touchstart', function (e) { move(e.touches[0].clientX); }, { passive: true });
    canvas.addEventListener('touchmove', function (e) { move(e.touches[0].clientX); }, { passive: true });
    if (root.ResizeObserver) { observer = new root.ResizeObserver(draw); observer.observe(body); }
    draw();
    chart.destroy = function () { if (observer) observer.disconnect(); canvas.remove(); };
    return chart;
  }

  root.LabCharts = { line: line, color: color };
})(window);
