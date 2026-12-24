// structuredClone, which goja lacks: a deep copy that keeps cycles, shared references,
// dates, regular expressions, maps, sets, errors and binary data.
(function structuredClone(value) {
  const copies = new Map();
  const refuse = what => { throw new TypeError("structuredClone: " + what + " cannot be cloned"); };
  const remember = (from, to) => { copies.set(from, to); return to; };
  const properties = (from, to) => {
    for (const key of Object.keys(from)) {
      // Not a plain assignment: a "__proto__" key must stay an ordinary property.
      Object.defineProperty(to, key, { value: clone(from[key]), writable: true, enumerable: true, configurable: true });
    }
    return to;
  };
  const clone = from => {
    if (typeof from === "function") refuse("a function");
    if (typeof from === "symbol") refuse("a symbol");
    if (from === null || typeof from !== "object") return from;
    if (copies.has(from)) return copies.get(from);
    if (Array.isArray(from)) return properties(from, remember(from, new Array(from.length)));
    if (from instanceof Date) return remember(from, new Date(from.getTime()));
    if (from instanceof RegExp) return remember(from, new RegExp(from.source, from.flags));
    if (from instanceof ArrayBuffer) return remember(from, from.slice(0));
    if (from instanceof DataView) return remember(from, new DataView(clone(from.buffer), from.byteOffset, from.byteLength));
    if (ArrayBuffer.isView(from)) return remember(from, new from.constructor(clone(from.buffer), from.byteOffset, from.length));
    if (from instanceof Map) {
      const to = remember(from, new Map());
      for (const [key, item] of [...from]) to.set(clone(key), clone(item));
      return to;
    }
    if (from instanceof Set) {
      const to = remember(from, new Set());
      for (const item of [...from]) to.add(clone(item));
      return to;
    }
    if (from instanceof Error) {
      const kinds = { EvalError, RangeError, ReferenceError, SyntaxError, TypeError, URIError };
      const to = remember(from, new (Object.hasOwn(kinds, from.name) ? kinds[from.name] : Error)(from.message));
      if (Object.hasOwn(from, "cause")) {
        Object.defineProperty(to, "cause", { value: clone(from.cause), writable: true, configurable: true });
      }
      return to;
    }
    if (from instanceof Promise) refuse("a promise");
    if (from instanceof WeakMap || from instanceof WeakSet) refuse("a weak collection");
    return properties(from, remember(from, {}));
  };
  return clone(value);
})
