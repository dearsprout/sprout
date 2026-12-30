((request, source) => {
  "use strict";
  const stringify = JSON.stringify.bind(JSON), parse = JSON.parse.bind(JSON);
  const keys = Object.keys, own = Object.hasOwn, PromiseType = Promise;
  const tick = Promise.resolve(), enqueue = tick.then.bind(tick);
  const DateType = Date, instant = Date.parse(request.now);
  let seed = 2166136261;
  for (const char of request.id) seed = Math.imul(seed ^ char.charCodeAt(0), 16777619);
  Math.random = () => ((seed = Math.imul(1664525, seed) + 1013904223 >>> 0) / 4294967296);
  DateType.now = () => instant;
  globalThis.Date = new Proxy(DateType, {
    apply: () => new DateType(instant).toString(),
    construct: (target, args, cls) => Reflect.construct(target, args.length ? args : [instant], cls),
  });
  DateType.prototype.constructor = globalThis.Date;
  const app = Function(source)();
  const queries = app.queries || {}, actions = app.actions || {};
  if (request.kind === "inspect") {
    const list = operations => keys(operations).sort().map(name => {
      if (typeof operations[name] !== "function") throw new TypeError();
      return name;
    });
    return stringify({queries: list(queries), actions: list(actions)});
  }
  const query = request.kind === "query";
  const operations = query ? queries : actions;
  if (!own(operations, request.name)) return stringify({missing: true});
  const ctx = {state: request.state, now: request.now};
  Object.defineProperty(ctx, "version", {value: 1});
  if (query) {
    const data = operations[request.name](ctx, request.args);
    if (data && typeof data.then === "function") throw new TypeError();
    return stringify({data: data === undefined ? null : data});
  }
  // Resolve a whole wave together, even on replay. Later branches of
  // Promise.all then observe the same order on every pass.
  return new PromiseType((resolve, reject) => {
    const calls = [], answers = request.answers || [];
    const pending = [];
    function flush() {
      if (calls.length > answers.length) {
        resolve(stringify({calls, waiting:true}));
        return;
      }
      for (const [index, resume] of pending.splice(0)) resume(answers[index]);
    }
    const use = kind => (...args) => {
      const [value, options = {}] = args;
      const index = calls.length;
      if (args.length > 2 || !options || typeof options !== "object" || Array.isArray(options) ||
          typeof value !== "string") {
        reject(new TypeError());
        return;
      }
      calls.push(parse(stringify({kind,value,options})));
      return new PromiseType(resume => {
        pending.push([index, resume]);
        if (pending.length === 1) enqueue(flush);
      });
    };
    ctx.actionCallId = request.id;
    ctx.tool = {search: use("search"), fetch: use("fetch"), generateImage: use("image")};
    ctx.inference = {complete: use("inference")};
    ctx.agent = {spawnTask: use("task")};
    PromiseType.resolve(operations[request.name](ctx, request.args)).then(result => {
      if (own(result, "task")) throw new TypeError();
      resolve(stringify({calls, data: result.data === undefined ? null : result.data,
        state: result.state, invalidatedQueries: result.invalidatedQueries}));
    }).catch(reject);
  });
})
