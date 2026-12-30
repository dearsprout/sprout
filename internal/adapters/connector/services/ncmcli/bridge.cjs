// Only the pinned command line program is loaded. Feed secrets via stdin
// and use Sprout's transport for HTTPS. No telemetry, updater or player.
const fs = require("node:fs");
const http = require("node:http");
const https = require("node:https");
const net = require("node:net");
const child = require("node:child_process");
const { createRequire, syncBuiltinESMExports } = require("node:module");
const { Writable } = require("node:stream");
const socketPath = process.cwd() + "/api.sock";
const args = JSON.parse(fs.readFileSync(0, "utf8"));
process.argv.push(...args);
const deny = () => { throw Error("unavailable"); };
for (const key of ["exec","spawn","execFile","fork","execSync","spawnSync","execFileSync"]) child[key] = deny;
const connect = net.Socket.prototype.connect;
net.Socket.prototype.connect = function (...options) {
  const opt = Array.isArray(options[0]) ? options[0][0] : options[0];
  if (opt?.path !== socketPath && opt !== socketPath) deny();
  return connect.apply(this, options);
};
const request = http.request.bind(http);
http.get = http.request = https.get = https.request = deny;
globalThis.fetch = async (target, options) => {
  const input = new Request(target, options);
  const url = new URL(input.url);
  if (url.origin !== "https://openncm.music.163.com") deny();
  const headers = Object.fromEntries(input.headers);
  delete headers["accept-encoding"];
  const body = input.body ? Buffer.from(await input.arrayBuffer()) : undefined;
  return new Promise((resolve, reject) => {
    const req = request({socketPath, path: url.pathname + url.search, method: input.method,
      headers, signal: input.signal, agent: false}, res => {
      const chunks = [];
      res.on("error", reject);
      res.on("data", chunk => chunks.push(chunk));
      res.on("end", () => resolve(new Response(Buffer.concat(chunks),
        {status: res.statusCode, headers: res.headers})));
    });
    req.on("error", reject);
    req.end(body);
  });
};
const stream = fs.createWriteStream;
fs.createWriteStream = (path, ...rest) => /\.log(?:\.|$)/i.test(String(path))
  ? new Writable({write(_,__,done){done();}}) : stream(path,...rest);
syncBuiltinESMExports();
if (args[0] === "login" && !args.includes("--check")) {
  // Use the link given to the official terminal renderer. Never send its
  // terminal art or any session files to web clients.
  const qr = createRequire(process.argv[1])("qrcode-terminal");
  qr.generate = (url, opts, done) => {
    process.stdout.write("\nSPROUT_QR " + url + "\n");
    if (typeof opts === "function") opts("");
    else if (typeof done === "function") done("");
  };
}
