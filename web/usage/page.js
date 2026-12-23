// The usage page: it loads the vendored uPlot release when the console embeds it, and mounts the views either way.
// The page has no inline script or handler, so it runs under a policy of script-src 'self'.
(function () {
  'use strict';

  function load(tag, attrs) {
    return new Promise(function (resolve) {
      var node = document.createElement(tag);
      Object.keys(attrs).forEach(function (key) { node[key] = attrs[key]; });
      node.onload = function () { resolve(true); };
      node.onerror = function () { node.remove(); resolve(false); };
      document.head.appendChild(node);
    });
  }

  load('link', { rel: 'stylesheet', href: '/ui/vendor/uplot/uPlot.min.css' });
  load('script', { src: '/ui/vendor/uplot/uPlot.iife.min.js' }).then(function () {
    window.LabUsage.mount(document.getElementById('usage'));
  });
})();
