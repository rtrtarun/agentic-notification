// The console used to be served at the site root and routes with the hash
// (#/inbox, #/rules). It now lives under console/, and the root shows these
// docs. A hash that starts with "#/" is never a heading anchor here, so it
// must be an old console link: send it on, keeping the route.
(function () {
  var hash = window.location.hash;
  if (hash.indexOf('#/') !== 0) return;
  var config = document.getElementById('__config');
  var base = config ? JSON.parse(config.textContent).base : '.';
  var root = new URL(base.replace(/\/?$/, '/'), window.location.href);
  window.location.replace(new URL('console/' + hash, root).href);
})();
