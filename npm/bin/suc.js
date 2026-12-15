#!/usr/bin/env node
"use strict";

const fs = require("node:fs");
const path = require("node:path");
const os = require("node:os");
const crypto = require("node:crypto");
const zlib = require("node:zlib");
const { spawnSync } = require("node:child_process");

const REPO = "FerrarioChristian/svelte-unused-components";
const pkg = require("../package.json");
const VERSION = pkg.version;
const TAG = `v${VERSION}`;

function resolvePlatform() {
  const osMap = {
    darwin: "darwin",
    linux: "linux",
    win32: "windows",
  };
  const archMap = {
    x64: "amd64",
    arm64: "arm64",
  };

  const goOS = osMap[process.platform];
  const goArch = archMap[process.arch];
  if (!goOS || !goArch) {
    throw new Error(
      `Unsupported platform: ${process.platform}/${process.arch}. ` +
        `Download manually from https://github.com/${REPO}/releases/tag/${TAG}`
    );
  }
  return { goOS, goArch, isWindows: goOS === "windows" };
}

function getCacheDir() {
  if (process.platform === "win32") {
    const base = process.env.LOCALAPPDATA || path.join(os.homedir(), "AppData", "Local");
    return path.join(base, "suc", "Cache", TAG);
  }
  const base = process.env.XDG_CACHE_HOME || path.join(os.homedir(), ".cache");
  return path.join(base, "suc", TAG);
}

async function fetchBuffer(url) {
  const res = await fetch(url, { redirect: "follow" });
  if (!res.ok) {
    throw new Error(`HTTP ${res.status} downloading ${url}`);
  }
  return Buffer.from(await res.arrayBuffer());
}

async function verifyChecksum(archiveName, archiveBuf, baseUrl) {
  const checksumsBuf = await fetchBuffer(`${baseUrl}/checksums.txt`);
  const lines = checksumsBuf.toString("utf8").split(/\r?\n/);
  let expected = null;
  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const parts = trimmed.split(/\s+/);
    if (parts.length >= 2 && parts[1] === archiveName) {
      expected = parts[0].toLowerCase();
      break;
    }
  }
  if (!expected) {
    throw new Error(`Checksum for ${archiveName} not found in checksums.txt`);
  }
  const actual = crypto.createHash("sha256").update(archiveBuf).digest("hex").toLowerCase();
  if (actual !== expected) {
    throw new Error(`SHA256 mismatch for ${archiveName}: expected ${expected}, got ${actual}`);
  }
}

function extractTarGzBinary(targzBuf, targetName, destPath) {
  const tar = zlib.gunzipSync(targzBuf);
  let offset = 0;
  while (offset + 512 <= tar.length) {
    const header = tar.subarray(offset, offset + 512);
    // Two consecutive zero blocks mark end of archive.
    if (header.every((b) => b === 0)) {
      break;
    }
    const rawName = header.subarray(0, 100).toString("utf8").replace(/\0.*$/, "");
    const sizeOctal = header.subarray(124, 136).toString("utf8").replace(/\0.*$/, "").trim();
    const size = parseInt(sizeOctal || "0", 8);
    const typeFlag = String.fromCharCode(header[156] || 48);
    offset += 512;

    if ((typeFlag === "0" || typeFlag === "\0") && path.basename(rawName) === targetName) {
      const content = tar.subarray(offset, offset + size);
      fs.writeFileSync(destPath, content, { mode: 0o755 });
      fs.chmodSync(destPath, 0o755);
      return;
    }
    offset += Math.ceil(size / 512) * 512;
  }
  throw new Error(`Binary ${targetName} not found in archive`);
}

function extractZipBinary(zipBuf, targetName, destDir) {
  const tmpZip = path.join(destDir, `${targetName}.tmp.zip`);
  fs.writeFileSync(tmpZip, zipBuf);
  try {
    const res = spawnSync(
      "powershell",
      [
        "-NoProfile",
        "-NonInteractive",
        "-Command",
        `Expand-Archive -Path '${tmpZip.replace(/'/g, "''")}' -DestinationPath '${destDir.replace(/'/g, "''")}' -Force`,
      ],
      { stdio: "inherit" }
    );
    if (res.status !== 0) {
      throw new Error(`Failed to extract ${tmpZip}`);
    }
  } finally {
    fs.rmSync(tmpZip, { force: true });
  }
}

async function ensureBinary() {
  const { goOS, goArch, isWindows } = resolvePlatform();
  const binName = isWindows ? "suc.exe" : "suc";
  const cacheDir = getCacheDir();
  const binPath = path.join(cacheDir, binName);

  if (fs.existsSync(binPath)) {
    return binPath;
  }

  fs.mkdirSync(cacheDir, { recursive: true });
  const ext = isWindows ? "zip" : "tar.gz";
  const archiveName = `suc_${VERSION}_${goOS}_${goArch}.${ext}`;
  const baseUrl = `https://github.com/${REPO}/releases/download/${TAG}`;
  const archiveUrl = `${baseUrl}/${archiveName}`;

  process.stderr.write(`[suc] Downloading ${archiveName} (${TAG})...\n`);
  const archiveBuf = await fetchBuffer(archiveUrl);
  await verifyChecksum(archiveName, archiveBuf, baseUrl);

  const tmpPath = path.join(cacheDir, `${binName}.tmp-${process.pid}`);
  if (isWindows) {
    extractZipBinary(archiveBuf, binName, cacheDir);
  } else {
    extractTarGzBinary(archiveBuf, binName, tmpPath);
    fs.renameSync(tmpPath, binPath);
  }

  return binPath;
}

async function main() {
  const binPath = await ensureBinary();
  const result = spawnSync(binPath, process.argv.slice(2), {
    stdio: "inherit",
  });
  if (result.error) {
    throw result.error;
  }
  process.exit(result.status ?? 1);
}

main().catch((err) => {
  process.stderr.write(`error: ${err.message}\n`);
  process.exit(2);
});
