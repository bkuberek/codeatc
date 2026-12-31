// Pure helpers of the usage charts: no DOM, so `node --test web/usage` runs them (data.test.js).
// A chart takes aligned arrays, as uPlot does: one x array and one y array per series, with null where a series
// has no value. A minute with no row is a gap, not zero (metrics.md, "Console charts").
(function (root) {
  'use strict';

  // align turns the series of /v1/usage/series (or of a stats answer) into aligned arrays on a regular grid of steps. A step that no
  // series has a point for stays null, and so does every step inside a break (a dropped rollup or an unreachable
  // machine), so the line breaks there. xs are epoch milliseconds.
  function align(response) {
    var step = response.step_ms;
    var series = response.series || [];
    var first = Infinity, last = -Infinity;
    series.forEach(function (s) {
      s.points.forEach(function (p) {
        if (p[0] < first) first = p[0];
        if (p[0] > last) last = p[0];
      });
    });
    if (!isFinite(first)) return { xs: [], ys: series.map(function () { return []; }), labels: series.map(label), keys: series.map(key) };
    // A grid of minutes or hours starts on a whole step. A grid of a zone's days (response.exact, the stats panels)
    // starts on its first point: a day starts at the zone's midnight, which is not a multiple of a day in UTC, and a
    // day of a daylight-saving change has 23 or 25 hours, so each point goes to its nearest step.
    var n;
    if (response.exact) {
      n = Math.round((last - first) / step) + 1;
    } else {
      first = Math.floor(first / step) * step;
      n = Math.floor((last - first) / step) + 1;
    }
    var xs = new Array(n);
    for (var i = 0; i < n; i++) xs[i] = first + i * step;
    var ys = series.map(function (s) {
      var col = new Array(n).fill(null);
      s.points.forEach(function (p) {
        var idx = Math.round((p[0] - first) / step);
        if (idx >= 0 && idx < n) col[idx] = p[1];
      });
      return col;
    });
    (response.breaks || []).forEach(function (b) {
      var to = b.to > 0 ? b.to : last + step;
      for (var j = 0; j < n; j++) {
        if (xs[j] >= b.from && xs[j] < to) ys.forEach(function (col) { col[j] = null; });
      }
    });
    return { xs: xs, ys: ys, labels: series.map(label), keys: series.map(key) };
  }

  function label(s) { return s.label || s.key; }
  function key(s) { return s.key; }

  // providerOf is the provider a series of a chart grouped by provider stands for: its key, or the part after the
  // metric that merge puts in front of it ("tokens:claude"), when that is claude or codex; '' otherwise.
  function providerOf(seriesKey) {
    var k = String(seriesKey || '');
    k = k.slice(k.lastIndexOf(':') + 1);
    return k === 'claude' || k === 'codex' ? k : '';
  }

  // merge puts the series of several responses (one metric each, same step) on one chart, with their labels
  // prefixed by what the response says it is.
  function merge(responses) {
    var first = responses[0];
    return {
      step_ms: first.step_ms,
      breaks: first.breaks,
      series: responses.reduce(function (all, r) {
        return all.concat((r.series || []).map(function (s) {
          return { key: r.metric + ':' + s.key, label: responses.length > 1 ? r.label + (s.key === 'all' ? '' : ' ' + s.label) : s.label, points: s.points };
        }));
      }, [])
    };
  }

  // topN keeps the n series with the largest sums, which "by project (top 10)" needs.
  function topN(response, n) {
    var sums = response.series.map(function (s) {
      return { s: s, sum: s.points.reduce(function (acc, p) { return acc + p[1]; }, 0) };
    });
    sums.sort(function (a, b) { return b.sum - a.sum; });
    return Object.assign({}, response, { series: sums.slice(0, n).map(function (x) { return x.s; }) });
  }

  // formatNumber writes a count with a unit suffix: 1.2k, 3.4M.
  function formatNumber(v) {
    if (v === null || v === undefined || isNaN(v)) return '';
    var a = Math.abs(v);
    if (a >= 1e9) return trim(v / 1e9) + 'B';
    if (a >= 1e6) return trim(v / 1e6) + 'M';
    if (a >= 1e3) return trim(v / 1e3) + 'k';
    return trim(v);
  }

  function trim(v) {
    var s = Math.abs(v) >= 100 ? v.toFixed(0) : Math.abs(v) >= 10 ? v.toFixed(1) : v.toFixed(2);
    return s.replace(/\.0+$/, '').replace(/(\.\d*?)0+$/, '$1');
  }

  // formatValue writes a value of a unit. A dollar figure is an API-equivalent estimate and says so wherever
  // it is shown by its label; here it only carries the $ sign.
  function formatValue(v, unit) {
    if (v === null || v === undefined || isNaN(v)) return '';
    switch (unit) {
      case 'usd': return '$' + (Math.abs(v) >= 100 ? v.toFixed(0) : v.toFixed(2));
      case 'ms': return formatDuration(v);
      case 'pct': return trim(v) + '%';
      case 'bytes': return formatBytes(v);
      default: return formatNumber(v);
    }
  }

  // formatBytes writes a size in GiB with one decimal, and in MiB below 1 GiB.
  function formatBytes(v) {
    var gib = 1024 * 1024 * 1024, mib = 1024 * 1024;
    if (Math.abs(v) >= gib) return (v / gib).toFixed(1) + ' GiB';
    return (v / mib).toFixed(1) + ' MiB';
  }

  function formatDuration(ms) {
    if (ms < 1000) return Math.round(ms) + ' ms';
    var s = ms / 1000;
    if (s < 60) return trim(s) + ' s';
    var m = s / 60;
    if (m < 60) return trim(m) + ' min';
    return trim(m / 60) + ' h';
  }

  // formatAge writes how long ago a time was.
  function formatAge(ms) {
    if (ms === null || ms === undefined) return '';
    var s = Math.max(0, Math.round(ms / 1000));
    if (s < 90) return s + ' s';
    var m = Math.round(s / 60);
    if (m < 90) return m + ' min';
    var h = Math.round(m / 60);
    if (h < 48) return h + ' h';
    return Math.round(h / 24) + ' d';
  }

  // subscriptionEmailNote is the line under a subscription's heading in the Subscriptions tab: the account's email
  // when the subscription shows another name (the owner renamed it), else ''.
  function subscriptionEmailNote(sub) {
    return sub.email && sub.email !== sub.name ? 'Signed in as ' + sub.email : '';
  }

  // subscriptionResetLabel is the label of the action that clears the owner's name, or '' when the subscription
  // has none to clear: it goes back to the account's email, or to a generated name when there is no email.
  function subscriptionResetLabel(sub) {
    if (!sub.owner_named) return '';
    return sub.email ? 'Use the email' : 'Use the generated name';
  }

  // plural writes a count and its noun, with an s when the count is not 1.
  function plural(n, noun) { return n + ' ' + noun + (n === 1 ? '' : 's'); }

  // taskAttemptsLabel is the ledger's line for an item (metrics.md, "Spend per task"): its attempts with their tiers
  // when any has one, its reviews, and its same-tier retries when it had some. "2 attempts (light → standard) ·
  // 1 review".
  function taskAttemptsLabel(task) {
    var tiers = (task.tiers || []).filter(function (t) { return t; });
    var parts = [plural(task.attempts, 'attempt') + (tiers.length ? ' (' + tiers.join(' → ') + ')' : '')];
    parts.push(plural(task.review_rounds, 'review'));
    if (task.same_tier_retries) parts.push(task.same_tier_retries + ' same-tier ' + (task.same_tier_retries === 1 ? 'retry' : 'retries'));
    if (task.escalations) parts.push(plural(task.escalations, 'escalation'));
    return parts.join(' · ');
  }

  // shareLabel writes a share of 0 to 1 as a whole percentage, and '' when it is unknown.
  function shareLabel(v) {
    if (v === null || v === undefined || isNaN(v)) return '';
    return Math.round(v * 100) + '%';
  }

  // windowPointsLabel writes an item's window points, each as "4.2 pts weekly", or '' with none.
  function windowPointsLabel(points) {
    return (points || []).map(function (p) { return trim(p.points) + ' pts ' + p.window; }).join(', ');
  }

  // paceLine writes a window's pace beside its use (coordinators.md, "Budget guard"): where use would be now on an
  // even pace through the window, and how far use is ahead of it or behind it. '' without a pace, or without a use.
  function paceLine(used, even) {
    if (even === null || even === undefined || used === null || used === undefined) return '';
    var gap = Math.round(used - even);
    var where = gap > 0 ? gap + (gap === 1 ? ' point' : ' points') + ' ahead' : gap < 0 ? -gap + (gap === -1 ? ' point' : ' points') + ' behind' : 'on pace';
    return 'Pace ' + Math.round(even) + '%, ' + where;
  }

  var api = { align: align, merge: merge, topN: topN, providerOf: providerOf, formatNumber: formatNumber, formatValue: formatValue, formatBytes: formatBytes, formatDuration: formatDuration, formatAge: formatAge, subscriptionEmailNote: subscriptionEmailNote, subscriptionResetLabel: subscriptionResetLabel, taskAttemptsLabel: taskAttemptsLabel, shareLabel: shareLabel, windowPointsLabel: windowPointsLabel, paceLine: paceLine };
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  else root.LabUsageData = api;
})(typeof window !== 'undefined' ? window : globalThis);
