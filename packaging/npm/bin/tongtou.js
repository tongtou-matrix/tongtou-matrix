#!/usr/bin/env node
"use strict";
const { spawnSync } = require("node:child_process");
const path = require("node:path");

const ext = process.platform === "win32" ? ".exe" : "";
const plat = `${process.platform}-${process.arch}`;
const bin = path.join(__dirname, "..", "vendor", plat, `tongtou${ext}`);

const res = spawnSync(bin, process.argv.slice(2), { stdio: "inherit" });
if (res.error) {
  console.error(`tongtou binary for ${plat} could not be launched: ${res.error.message}`);
  process.exit(1);
}
process.exit(res.status ?? 1);
