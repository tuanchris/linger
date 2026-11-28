"use strict";
// The trusted wrapper only exchanges JSON strings with the guest realm.
const version = process.versions.node.split(".").map(Number);
if (version[0] < 26 || (version[0] === 26 && version[1] < 5)) {
  throw new Error("UI runtime requires Node 26.5 or newer");
}
import { readFile } from "node:fs/promises";
import path from "node:path";
import { pathToFileURL } from "node:url";
const limits = JSON.parse(process.argv[1]);
const engineBase = pathToFileURL(limits.engineDirectory + path.sep);
const { QuickJS, Intrinsics } = await import(
  new URL("dist/index.js", engineBase)
);
const wasm = await WebAssembly.compile(
  await readFile(new URL("quickjs.wasm", engineBase)),
);
// Only this wrapper owns the protocol pipes. Neither VM receives host I/O,
// module loaders, native extensions, callbacks, or a shared memory object.
const wasi = () => ({ fd_write: () => 8, fd_fdstat_get: () => 8 });
let deadline = Infinity;
const options = {
  wasm,
  wasi,
  memoryLimit: limits.heapBytes,
  interruptHandler: () => performance.now() >= deadline,
};
const compiler = await QuickJS.create(options);
// QuickJS reports a promise as handled only after reporting it unhandled, and
// its promise handle is not a stable identity, so a count tracks the balance.
let unhandled = 0;
let guest = null;
const drain = compiler.compile("__uiBridge.drain()");
let execution = 0,
  waiting = 0,
  active = false,
  dead = false;
function send(message) {
  const text = JSON.stringify(message);
  if (Buffer.byteLength(text) >= limits.maxProtocolBytes)
    throw new Error("UI protocol frame exceeds byte limit");
  process.stdout.write(text + "\n");
}
function fail(message) {
  if (dead) return;
  dead = true;
  try {
    send({ type: "fatal", error: message.slice(0, 4096) });
  } finally {
    process.exitCode = 1;
    process.stdin.destroy();
  }
}
// The CPU budget bounds guest work. The trusted bridge setup runs unbounded,
// so a slow host cannot fail the runtime before it is ready.
function evaluate(source, budgetMs = limits.pumpMs) {
  deadline = performance.now() + budgetMs;
  try {
    // Only bytecode produced by our own compiler enters the guest.
    const bytecode =
      source instanceof Uint8Array
        ? source
        : source === drain
          ? drain
          : compiler.compile(source);
    using value = guest.evalBytecode(bytecode);
    guest.executePendingJobs();
    if (unhandled > 0) throw new Error("UI unhandled asynchronous rejection");
    return value.typeof === "string" ? value.toString() : undefined;
  } finally {
    deadline = Infinity;
  }
}
// Functions, Promises and errors below originate inside the context. Go treats
// every bridge request as untrusted and applies its own limits and validation.
const bridgeBytecode = compiler.compile(`(() => {
  'use strict';
  const stringify = JSON.stringify, parse = JSON.parse;
  const pending = new Map();
  let queue = [], outputs = [], outputSize = 0, next = 0;
  let active = false, completed = false, finalValue = null, failure = '', epoch = 0;
  const maxCalls = ${limits.maxCalls}, maxOutput = ${limits.maxOutputBytes}, maxFrame = ${limits.maxProtocolBytes};
  const clone = value => {
    const text = stringify(value);
    if (text === undefined) return null;
    if (text.length > maxFrame) throw new Error('UI value exceeds byte limit');
    return parse(text);
  };
  const errorText = error => {
    try {
      const name = error && typeof error.name === 'string' && error.name !== 'Error' ? error.name + ': ' : '';
      return (name + String(error && error.message || error)).slice(0, 4096);
    }
    catch { return 'UI script failed'; }
  };
  const revisions = {browser:0, computer:0};
  let lastPageURL = '';
  const extractPageURL = text => {
    if (typeof text !== 'string' || !text) return '';
    const match = /^- Page URL:\\s*(\\S+)/m.exec(text);
    return match ? match[1].trim() : '';
  };
  const call = (owner, namespace, method, args) => {
    if (owner !== epoch || !active || completed) return Promise.reject(new Error('UI execution is not active'));
    // Serialize before taking an ID: a thrown argument must not leave a gap
    // in the call sequence that the Daemon validates.
    const argumentsValue = clone(args === undefined ? {} : args);
    if (++next > maxCalls) {
      failure = 'UI call limit exceeded';
      return Promise.reject(new Error(failure));
    }
    if ((namespace === 'browser' && !(method === 'take_screenshot' && !argumentsValue?.expectedObservation)) || namespace === 'computer') ++revisions[namespace];
    const id = next;
    const promise = new Promise((resolve, reject) => pending.set(id, { resolve, reject }));
    queue.push({ type: 'call', id, namespace, method, arguments: argumentsValue });
    return promise;
  };
  const namespace = (owner, name) => new Proxy(Object.create(null), {
    get(_, key) {
      if (typeof key !== 'string' || key === 'then') return undefined;
      return args => call(owner, name, key, args);
    }
  });
  const formatCandidates = items => items.length ? ' Available controls: ' + items.slice(0, 15).join(', ') + (items.length > 15 ? ' (+' + (items.length - 15) + ' more)' : '') : '';
  const resolveWindowToken = (text, role, name) => {
    const stamp = /^.*?\\bsnapshot_id=(s[0-9a-f]+)\\b/.exec(text);
    const isDiff = /\\bsince_status=diff\\b/.test(text);
    const rows = [];
    const candidates = [];
    for (const line of text.split('\\n')) {
      const match = /^\\s*(?:([-+~])\\s+)?\\[(\\d+)\\]\\s+([^\\s"]+)\\s+("(?:[^"\\\\]|\\\\.)*")(?=\\s|$)/.exec(line);
      if (!match) continue;
      if (isDiff && match[1] === '-') continue;
      if (candidates.length < 20) candidates.push(match[3] + ' ' + match[4]);
      if (match[3] === role && match[4] === stringify(name)) rows.push(match[2]);
    }
    if (!stamp || rows.length !== 1) throw new Error((rows.length > 1 ? 'Several controls match ' : 'No control matches ') + role + ' ' + stringify(name) + '; copy the role and the quoted name exactly from v.text.' + formatCandidates(candidates));
    return stamp[1] + ':' + rows[0];
  };
  const makeUI = owner => Object.freeze({
    computer: namespace(owner, 'computer'), browser: namespace(owner, 'browser'),
    text(result) {
      return result.content.filter(part => part.type === 'text').map(part => part.text).join('\\n');
    },
    ref(snapshot, role, name) {
      const prefix = '- ' + role + ' ' + stringify(name) + ' ';
      const refs = [];
      const candidates = [];
      if (role === 'generic' && typeof name === 'string' && name.length) {
        for (const row of snapshot._meta?.inlineGenericRows ?? []) {
          const match = /^- generic (?:\\[[^\\]]+\\] )*?\\[ref=([a-zA-Z0-9_-]+)\\] \\[cursor=pointer\\]: (.+)$/.exec(row);
          if (match) {
            if (candidates.length < 20) candidates.push('generic ' + (match[2].startsWith('"') ? match[2] : stringify(match[2])));
            if (match[2].startsWith('"') ? match[2] === stringify(name) : match[2] === name)
              refs.push(match[1]);
          }
        }
      }
      for (const line of this.text(snapshot).split('\\n')) {
        let row = line.trimStart();
        // Playwright quotes an entire YAML key when a name contains e.g. ": " or " #".
        if (row.startsWith("- '")) {
          const quoted = /^- '((?:[^']|'')*)'(?=:|$)/.exec(row);
          if (!quoted) continue;
          row = '- ' + quoted[1].replace(/''/g, "'");
        }
        if (candidates.length < 20) {
          const cand = /^- ([^\\s"]+) ("(?:[^"\\\\]|\\\\.)*") (?:\\[[^\\]\\n]*\\] )*\\[ref=[a-zA-Z0-9_-]+\\]/.exec(row);
          if (cand) candidates.push(cand[1] + ' ' + cand[2]);
        }
        if (!row.startsWith(prefix)) continue;
        const match = /^((?:\\[[^\\]\\n]*\\] )*)\\[ref=([a-zA-Z0-9_-]+)\\](?=[: \\t]|$)/.exec(row.slice(prefix.length));
        if (match) refs.push(match[2]);
      }
      if (refs.length !== 1) throw new Error((refs.length ? 'Several controls match ' : 'No control matches ') + role + ' ' + stringify(name) + '; copy the role and the quoted name exactly from a line such as - button "Save" [ref=e4] in v.text.' + formatCandidates(candidates));
      return refs[0];
    },
    async page(url, opts) {
      const ui = this;
      const b = ui.browser;
      const read = async () => {
        const pending = b.snapshot({});
        const revision = revisions.browser;
        return view(await pending, revision);
      };
      const view = (snapshot, revision) => {
        const snapshotText = ui.text(snapshot);
        const observedURL = extractPageURL(snapshotText);
        if (observedURL) lastPageURL = observedURL;
        const checkRevision = () => {
          if (revision !== revisions.browser) throw new Error('This page view is stale: a newer browser call (another ui.page() or ui.browser.*) replaced it; act on the latest view');
        };
        const expectedObservation = snapshot._meta?.viewportObservation;
        const capture = async () => {
          checkRevision();
          if (!expectedObservation) throw new Error('Capture requires a current viewport observation');
          const pending = b.take_screenshot({type: 'png', expectedObservation});
          const nextRevision = revisions.browser;
          const frame = await pending;
          if (nextRevision !== revisions.browser || !frame._meta?.viewportObservation || !frame.content.some(p => p.type === 'image'))
            throw new Error('Viewport capture unavailable; observe again');
          const nextSnapshot = {...snapshot, _meta: {...snapshot._meta, viewportObservation: frame._meta.viewportObservation}};
          return Object.freeze({...frame, ...view(nextSnapshot, nextRevision)});
        };
        const clickAt = async (x, y, {visual} = {}) => {
          checkRevision();
          if (!expectedObservation || !Number.isSafeInteger(x) || x < 0 || !Number.isSafeInteger(y) || y < 0)
            throw new Error('Click requires a current viewport observation and nonnegative integer CSS coordinates');
          if (visual !== undefined && visual !== 'always') throw new Error('Unsupported viewport visual mode');
          const pending = b.mouse_click_xy({x, y, expectedObservation});
          const nextRevision = revisions.browser;
          const receipt = await pending;
          const next = view(receipt, nextRevision);
          if (receipt._meta?.viewportObservation && nextRevision === revisions.browser) {
            if (!visual) return Object.freeze({...receipt, ...next});
            try {
              return await next.capture();
            } catch (error) {
              return Object.freeze({...receipt, text: next.text, visual_status: 'unavailable', visual_error: errorText(error)});
            }
          }
          return Object.freeze({...receipt, text: next.text, visual_status: 'unavailable'});
        };
        const act = async (method, argumentsForView) => {
          checkRevision();
          const pending = b[method](argumentsForView());
          const nextRevision = revisions.browser;
          const result = await pending;
          if (nextRevision !== revisions.browser) throw new Error('Page changed during action; observe again');
          // Some Playwright actions return delivery only. Read once, without replaying the input.
          const next = result.content?.some(p => p.type === 'text' && /^### Snapshot\\n\`\`\`yaml\\n/m.test(p.text))
            ? view(result, nextRevision) : await read();
          return Object.freeze({...result, ...next});
        };
        return Object.freeze({
          text: snapshotText,
          observe: read,
          capture,
          clickAt,
          screenshot: opts => b.take_screenshot(opts || {}),
          click: (role, name) => act('click', () => ({target: ui.ref(snapshot, role, name)})),
          type: (role, name, text) => act('type', () => ({target: ui.ref(snapshot, role, name), text})),
          select: (role, name, values) => act('select_option', () => ({target: ui.ref(snapshot, role, name), values})),
          fill: fields => act('fill_form', () => {
            if (!Array.isArray(fields) || !fields.length) throw new Error('Expected at least one form field');
            const targets = new Set();
            return {fields: fields.map(({type, name, value}) => {
              const target = ui.ref(snapshot, type, name);
              if (targets.has(target)) throw new Error('Form field appears more than once');
              targets.add(target);
              return {target, type, name, value};
            })};
          }),
        });
      };
      // Resume only coordinate input from a delivered frame without replacing it with a snapshot.
      if (url && typeof url === 'object' && typeof url.viewportObservation === 'string') {
        const saved = view({_meta: {viewportObservation: url.viewportObservation}, content: []}, revisions.browser);
        return Object.freeze({clickAt: saved.clickAt});
      }
      if (typeof url === 'string') {
        const target = url.trim();
        const forceReload = Boolean(opts && typeof opts === 'object' && opts.reload === true);
        const isHTTP = /^https?:\\/\\//i.test(target);
        if (!forceReload && isHTTP && target && lastPageURL && lastPageURL === target) {
          const current = await read();
          if (extractPageURL(current.text) === target) return current;
        }
        await b.navigate({url: target});
        lastPageURL = isHTTP ? target : '';
      } else if (url !== undefined) {
        await b.navigate({url});
      }
      // Return the observed page itself: scripts read v.text right after
      // navigating, and every view can observe again.
      return read();
    },
    window(pid, window_id) {
      const c = this.computer;
      if (!Number.isSafeInteger(pid) || pid <= 0 || !Number.isSafeInteger(window_id) || window_id <= 0)
        throw new Error('A window requires positive numeric process and window identifiers');
      const observe = async opts => {
        const extra = opts && typeof opts === 'object' ? opts : {};
        const pending = c.get_window_state({...extra, pid, window_id});
        const revision = revisions.computer;
        return view(await pending, revision);
      };
      const view = (result, revision) => {
        const prefix = 'window_id=' + window_id + ' pid=' + pid + ' ';
        const state = result.content?.find(part => part.type === 'text' && part.text.startsWith(prefix));
        const text = state?.text ?? 'Window tree unavailable; inspect the result or observe again.';
        const send = async (method, buildArgs) => {
          if (revision !== revisions.computer) throw new Error('Window observation expired; observe again');
          const pending = c[method](buildArgs());
          const nextRevision = revisions.computer;
          return view(await pending, nextRevision);
        };
        return Object.freeze({
          ...result,
          text,
          observe,
          screenshot: () => c.get_window_state({pid, window_id, include_screenshot: true, include_accessibility_tree: false, display_only: true}),
          click: (role, name, {visual} = {}) => send('click', () => {
            if (visual !== undefined && visual !== 'always' && visual !== 'if_changed')
              throw new Error('Unsupported window visual mode; use always or if_changed');
            const args = {pid, window_id, element_token: resolveWindowToken(text, role, name)};
            if (visual !== undefined) args.visual = visual;
            return args;
          }),
          type: (role, name, value) => send('type_text', () => ({pid, window_id, element_token: resolveWindowToken(text, role, name), text: String(value)})),
          press: (key, modifiers) => send('press_key', () => (modifiers ? {pid, window_id, key, modifiers} : {pid, window_id, key})),
          hotkey: keys => send('hotkey', () => ({pid, window_id, keys})),
        });
      };
      const unread = () => { throw new Error('Read the window first: let v = await ui.window(pid, window_id).observe()'); };
      return Object.freeze({
        observe,
        get text() { return unread(); },
        get click() { return unread(); },
        get type() { return unread(); },
        get press() { return unread(); },
        get hotkey() { return unread(); },
        get screenshot() { return unread(); },
      });
    },
    help(topic = "") {
      if (typeof topic !== 'string' || topic.length > 256) throw new Error('UI help requires a topic');
      return call(owner, 'help', topic, {});
    },
    emit(value) {
      if (owner !== epoch || !active || completed) throw new Error('UI execution is not active');
      const copy = clone(value), size = stringify(copy).length;
      if (outputSize + size > maxOutput) {
        failure = 'UI output exceeds byte limit'; throw new Error(failure);
      }
      outputSize += size; outputs.push(copy);
    }
  });
  Object.defineProperty(globalThis, 'state', { value: Object.create(null) });
  // Scripts habitually log. Console lines join this execution's output within
  // a quarter of its byte budget, so a log never crowds out the return value;
  // later lines are dropped instead of failing the script.
  const utf8Bytes = text => {
    let size = 0;
    for (let i = 0; i < text.length; i++) {
      const code = text.charCodeAt(i);
      if (code < 0x80) size += 1;
      else if (code < 0x800) size += 2;
      else if (code >= 0xd800 && code < 0xdc00 && i + 1 < text.length) { size += 4; i++; }
      else size += 3;
    }
    return size;
  };
  let consoleBytes = 0;
  const log = (...values) => {
    if (!active || completed) return;
    const line = values.map(value => {
      if (typeof value === 'string') return value;
      if (value instanceof Error) return errorText(value);
      try { return stringify(value) ?? String(value); } catch { return String(value); }
    }).join(' ');
    const size = utf8Bytes(stringify(line));
    if (consoleBytes + size > Math.floor(maxOutput / 4) || outputSize + size > maxOutput) return;
    consoleBytes += size; outputSize += size; outputs.push(line);
  };
  Object.defineProperty(globalThis, 'console', { value: Object.freeze({ log, info: log, warn: log, error: log, debug: log }) });
  Object.defineProperty(globalThis, '__uiBridge', { value: Object.freeze({
    start(fn) {
      if (active || pending.size) throw new Error('UI runtime is busy');
      queue = []; outputs = []; outputSize = 0; consoleBytes = 0; next = 0;
      completed = false; failure = ''; finalValue = null; active = true;
      fn(makeUI(++epoch)).then(value => { finalValue = value; completed = true; }, error => {
        failure = errorText(error); completed = true;
      });
    },
    reply(text) {
      const message = parse(text), item = pending.get(message.id);
      if (!item) throw new Error('Unknown UI reply');
      pending.delete(message.id);
      if (typeof message.error === 'string') item.reject(new Error(message.error));
      else item.resolve(message.value);
    },
    drain() {
      if (failure) return stringify({ type: 'done', error: failure, output: outputs });
      if (completed) {
        if (pending.size) return stringify({ type: 'done', error: 'UI calls must be awaited before execution completes' });
        const value = clone(finalValue);
        if (outputSize + stringify(value).length > maxOutput) throw new Error('UI output exceeds byte limit');
        active = false;
        return stringify({ type: 'done', value, output: outputs });
      }
      if (queue.length) return stringify(queue.shift());
      return '';
    }
  }) });
})()`);

async function initGuest() {
  if (guest) {
    try {
      guest.dispose();
    } catch {
      // Old VM is discarded regardless of disposal error.
    }
    guest = null;
  }
  unhandled = 0;
  guest = await QuickJS.create({
    ...options,
    intrinsics: Intrinsics.ALL & ~Intrinsics.EVAL,
    onUnhandledRejection(_promise, _reason, handled) {
      unhandled += handled ? -1 : 1;
    },
  });
  evaluate(bridgeBytecode, Infinity);
}

await initGuest();

function pump() {
  if (dead || !active || waiting) return;
  if (process.memoryUsage().rss > limits.rssBytes)
    return fail("UI RSS supervision limit exceeded");
  const text = evaluate(drain);
  if (typeof text !== "string") throw new Error("Invalid UI bridge result");
  if (!text) return;
  if (Buffer.byteLength(text) >= limits.maxProtocolBytes)
    throw new Error("UI protocol frame exceeds byte limit");
  const message = JSON.parse(text);
  if (message.type === "call") waiting = message.id;
  else if (message.type === "done") active = false;
  else throw new Error("Invalid UI bridge message");
  send({ ...message, execution });
}
async function receive(message) {
  if (dead) return;
  if (message.type === "reset") {
    if (active || waiting) throw new Error("Invalid UI reset while active");
    if (process.memoryUsage().rss > limits.rssBytes)
      return fail("UI RSS supervision limit exceeded");
    await initGuest();
    send({ type: "reset_ok" });
    return;
  }
  if (message.type === "exec") {
    if (
      active ||
      waiting ||
      typeof message.code !== "string" ||
      !Number.isSafeInteger(message.execution)
    )
      throw new Error("Invalid UI execution");
    execution = message.execution;
    active = true;
    evaluate(
      '__uiBridge.start(async function(ui) {\n"use strict";\n' +
        message.code +
        "\n})",
    );
  } else if (message.type === "reply") {
    if (
      !active ||
      !waiting ||
      message.execution !== execution ||
      message.id !== waiting
    )
      throw new Error("Invalid UI reply");
    waiting = 0;
    evaluate(
      "__uiBridge.reply(" + JSON.stringify(JSON.stringify(message)) + ")",
    );
  } else throw new Error("Invalid UI request");
  pump();
}
let input = Buffer.alloc(0);
let messageChain = Promise.resolve();
process.stdin.on("data", (chunk) => {
  if (dead) return;
  try {
    input = Buffer.concat([input, chunk]);
    const lines = [];
    for (;;) {
      const end = input.indexOf(10);
      if (end === -1) break;
      if (end >= limits.maxProtocolBytes)
        throw new Error("UI protocol frame exceeds byte limit");
      lines.push(input.subarray(0, end).toString("utf8"));
      input = input.subarray(end + 1);
    }
    if (input.length >= limits.maxProtocolBytes)
      throw new Error("UI protocol frame exceeds byte limit");
    for (const line of lines) {
      const parsed = JSON.parse(line);
      messageChain = messageChain
        .then(() => receive(parsed))
        .catch((error) =>
          fail(`UI protocol or execution failed: ${error?.message ?? error}`),
        );
    }
  } catch (error) {
    fail(`UI protocol or execution failed: ${error?.message ?? error}`);
  }
});
process.stdin.on("end", () => {
  dead = true;
  process.exitCode = 0;
});
process.on("unhandledRejection", () =>
  fail("UI unhandled asynchronous rejection"),
);
const supervision = setInterval(() => {
  if (dead) {
    clearInterval(supervision);
    return;
  }
  try {
    if (process.memoryUsage().rss > limits.rssBytes)
      return fail("UI RSS supervision limit exceeded");
    pump();
  } catch {
    fail("UI execution exceeded its CPU or serialization budget");
  }
}, 10);
supervision.unref();
send({ type: "ready" });
