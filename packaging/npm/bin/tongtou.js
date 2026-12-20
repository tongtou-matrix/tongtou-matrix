#!/usr/bin/env node
"use strict";
const { spawnSync } = require("node:child_process");
const { existsSync } = require("node:fs");
const path = require("node:path");

const ext = process.platform === "win32" ? ".exe" : "";
const plat = `${process.platform}-${process.arch}`;
const packageName = `tongtou-matrix-${plat}`;
const binaryName = `tongtou${ext}`;
let bin;

try {
  bin = require.resolve(`${packageName}/bin/${binaryName}`);
} catch (error) {
  if (error.code !== "MODULE_NOT_FOUND") throw error;
  const localBin = path.join(__dirname, "..", "vendor", plat, binaryName);
  if (existsSync(localBin)) bin = localBin;
}

if (!bin) {
  console.error(`tongtou binary missing / 缺少可执行文件 (${plat}, expected package / 所需包: ${packageName}).`);
  console.error("GitHub Releases: https://github.com/tongtou-matrix/tongtou-matrix/releases/latest");
  console.error("Gitee: https://gitee.com/tongtou-matrix/tongtou-matrix");
  console.error("Installer / 安装器: https://tongtoumatrix.com/");
  process.exit(1);
}

const res = spawnSync(bin, process.argv.slice(2), { stdio: "inherit" });
if (res.error) {
  console.error(`tongtou binary for ${plat} could not be launched: ${res.error.message}`);
  process.exit(1);
}
process.exit(res.status ?? 1);
