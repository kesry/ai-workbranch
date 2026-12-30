/*
 * 子路径适配层。
 *
 * 两个反代项目的控制台都以根路径（/api、/panel、/admin、/console ...）写死请求。
 * 网关把它们挂在 /workbuddy 与 /marvis 下，因此需要在页面里拦截运行时的根路径请求，
 * 统一加上子路径前缀。Nginx 已负责改写 HTML/CSS 里的静态资源路径。
 */
(function () {
  'use strict';

  var script = document.currentScript;
  var base = script && script.getAttribute('data-base');
  if (!base) return;
  base = base.replace(/\/+$/, '');
  if (!base) return;
  // 防止同一页面被重复注入时反复包装 API。
  if (window.__AIWG_BASE__ === base) return;
  window.__AIWG_BASE__ = base;

  function isRoot(url) {
    return typeof url === 'string' &&
      url.charAt(0) === '/' &&
      url.charAt(1) !== '/' &&
      url !== base &&
      url.indexOf(base + '/') !== 0;
  }

  function fix(url) {
    return isRoot(url) ? base + url : url;
  }

  var origFetch = window.fetch;
  if (origFetch) {
    window.fetch = function (input, init) {
      try {
        if (typeof input === 'string') {
          input = fix(input);
        } else if (input && typeof input === 'object' && input.url) {
          var u = new URL(input.url, location.href);
          if (u.origin === location.origin && isRoot(u.pathname)) {
            input = new Request(base + u.pathname + u.search + u.hash, input);
          }
        }
      } catch (e) { /* 忽略，按原样请求 */ }
      return origFetch.call(this, input, init);
    };
  }

  var origOpen = XMLHttpRequest.prototype.open;
  XMLHttpRequest.prototype.open = function (method, url) {
    if (arguments.length > 1) arguments[1] = fix(url);
    return origOpen.apply(this, arguments);
  };

  if (window.EventSource) {
    var OrigES = window.EventSource;
    var ESWrapper = function (url, config) {
      return new OrigES(fix(url), config);
    };
    ESWrapper.prototype = OrigES.prototype;
    window.EventSource = ESWrapper;
  }

  if (window.WebSocket) {
    var OrigWS = window.WebSocket;
    var WSWrapper = function (url, protocols) {
      if (typeof url === 'string') {
        try {
          var u = new URL(url, location.href);
          if (u.origin === location.origin && isRoot(u.pathname)) {
            url = u.protocol + '//' + u.host + base + u.pathname + u.search;
          }
        } catch (e) { /* 忽略 */ }
      }
      return new OrigWS(url, protocols);
    };
    WSWrapper.prototype = OrigWS.prototype;
    window.WebSocket = WSWrapper;
  }

  if (navigator.sendBeacon) {
    var origBeacon = navigator.sendBeacon.bind(navigator);
    navigator.sendBeacon = function (url, data) {
      return origBeacon(fix(url), data);
    };
  }

  if (window.open) {
    var origWinOpen = window.open;
    window.open = function (url, name, features) {
      return origWinOpen.call(window, fix(url), name, features);
    };
  }

  ['pushState', 'replaceState'].forEach(function (key) {
    var orig = history[key];
    if (typeof orig === 'function') {
      history[key] = function (state, title, url) {
        if (typeof url === 'string') url = fix(url);
        return orig.call(history, state, title, url);
      };
    }
  });

  var htmlDesc = Object.getOwnPropertyDescriptor(Element.prototype, 'innerHTML');
  if (htmlDesc && htmlDesc.set) {
    Object.defineProperty(Element.prototype, 'innerHTML', {
      get: htmlDesc.get,
      set: function (value) {
        if (typeof value === 'string' && value.indexOf('="/') >= 0) {
          value = value.replace(/(src|href|action)="\/(?!\/)/g, '$1="' + base + '/');
        }
        return htmlDesc.set.call(this, value);
      }
    });
  }

  var origSetAttr = Element.prototype.setAttribute;
  Element.prototype.setAttribute = function (name, value) {
    if (typeof value === 'string' && (name === 'src' || name === 'href' || name === 'action')) {
      value = fix(value);
    }
    return origSetAttr.call(this, name, value);
  };
})();
