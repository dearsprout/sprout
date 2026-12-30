(() => {
  const pageNonce = document.currentScript.dataset.sproutAppNonce;
  const pending = new Map();
  const listeners = new Set();
  let port;
  let sequence = 0;
  let closed = false;

  function emit(change) {
    for (const listener of listeners) {
      try { listener(change); } catch (error) { console.error(error); }
    }
  }

  function setTheme(theme) {
    if (theme === 'light' || theme === 'dark') {
      document.documentElement.dataset.theme = theme;
      emit({ type: 'theme', theme });
    }
  }

  function receive(event) {
    const message = event.data;
    if (message?.type === 'result' || message?.type === 'error') {
      const entry = pending.get(message.id);
      if (!entry) return;
      clearTimeout(entry.timeout);
      pending.delete(message.id);
      if (message.type === 'error') {
        const code = message.code;
        entry.reject(new AppError(typeof code === 'string' && /^[a-z][a-z0-9_]{0,63}$/.test(code) ? code : 'request_failed'));
      } else {
        entry.resolve(message);
      }
    } else if (message?.type === 'theme') {
      setTheme(message.theme);
    } else if (['invalidated', 'resync', 'publication_changed'].includes(message?.type)) {
      emit(message);
    }
  }

  function connect(event) {
    if (event.source !== parent || event.data?.type !== 'sprout.app.connect' ||
        event.data.pageNonce !== pageNonce || event.ports.length !== 1) return;
    window.removeEventListener('message', connect);
    port = event.ports[0];
    port.onmessage = receive;
    setTheme(event.data.theme);
    for (const entry of pending.values()) send(entry);
  }

  class AppError extends Error {
    constructor(code) {
      super(code);
      this.name = 'AppError';
      this.code = code;
    }
  }

  function send(entry) {
    try {
      port.postMessage(entry.message);
    } catch {
      clearTimeout(entry.timeout);
      pending.delete(entry.message.id);
      entry.reject(new AppError('invalid_request'));
    }
  }

  function request(details) {
    if (closed) return Promise.reject(new AppError('page_closed'));
    if (pending.size >= 16) return Promise.reject(new AppError('too_many_requests'));
    if (details.kind === 'action' && !validID(details.actionCallId)) {
      return Promise.reject(new AppError('invalid_action_id'));
    }
    if (details.kind === 'task' && !validID(details.taskId)) return Promise.reject(new AppError('invalid_task_id'));
    const id = `call-${++sequence}`;
    return new Promise((resolve, reject) => {
      const message = { type: 'request', id, ...details };
      const timeout = setTimeout(() => {
        pending.delete(id);
        reject(new AppError('request_timeout'));
      // An action may search, ask a model or draw a picture; the service ends it after 180 seconds.
      }, details.kind === 'action' ? 205000 : 15000);
      const entry = { message, resolve, reject, timeout };
      pending.set(id, entry);
      if (port) send(entry);
    });
  }

  function validID(id) {
    return typeof id === 'string' && /^[A-Za-z0-9_-]{1,128}$/.test(id);
  }

  Object.defineProperty(window, 'sproutApp', { value: Object.freeze({
    version: 1,
    query: (name, args = {}) => request({ kind: 'query', name, args }),
    action: (name, args, actionCallId) => request({ kind: 'action', name, args, actionCallId }),
    task: (taskId) => request({ kind: 'task', taskId }),
    newActionId: () => Array.from(crypto.getRandomValues(new Uint8Array(16)),
      (byte) => byte.toString(16).padStart(2, '0')).join(''),
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  }) });
  window.addEventListener('message', connect);
  window.addEventListener('pagehide', () => {
    closed = true;
    port?.close();
    window.removeEventListener('message', connect);
    for (const entry of pending.values()) {
      clearTimeout(entry.timeout);
      entry.reject(new AppError('page_closed'));
    }
    pending.clear();
    listeners.clear();
  }, { once: true });
  window.addEventListener('load', () => {
    parent.postMessage({ type: 'sprout.app.ready', pageNonce }, '*');
  }, { once: true });
})();
