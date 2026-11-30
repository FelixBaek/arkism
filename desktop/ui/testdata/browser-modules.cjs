const path = require("node:path");
const { pathToFileURL } = require("node:url");
const UI = path.join(__dirname, "..");
// The browser entry imports these two .js files as modules. An enclosing
// CommonJS package on a developer PC can otherwise override Node's detection.
const browserModules = new Set(["app.js", "crew.js"].map((name) => pathToFileURL(path.join(UI, name)).href));
require("node:module").registerHooks?.({
  load(url, context, next) {
    return next(url, browserModules.has(url) ? { ...context, format: "module" } : context);
  }
});
