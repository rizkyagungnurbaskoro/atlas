#!/usr/bin/env node
// Prints an ATLAS_DASHBOARD_PASSWORD_HASH value. The password is read
// from the terminal with echo off, or from stdin when piped; never from
// the command line, so it stays out of shell history and process lists.
import { randomBytes, scrypt } from "node:crypto";
import { stdin, stderr, stdout } from "node:process";

const MIN_LENGTH = 12;
const N = 131072;
const r = 8;
const p = 1;

function readHidden(prompt) {
  return new Promise((resolve, reject) => {
    stderr.write(prompt);
    stdin.setRawMode(true);
    stdin.resume();
    stdin.setEncoding("utf8");
    let value = "";
    const done = () => {
      stdin.setRawMode(false);
      stdin.pause();
      stdin.off("data", onData);
      stderr.write("\n");
    };
    const onData = (chunk) => {
      for (const c of chunk) {
        if (c === "\r" || c === "\n") {
          done();
          resolve(value);
          return;
        }
        if (c === "\u0003") {
          done();
          reject(new Error("canceled"));
          return;
        }
        if (c === "\u007f" || c === "\b") value = value.slice(0, -1);
        else value += c;
      }
    };
    stdin.on("data", onData);
  });
}

async function readPiped() {
  let data = "";
  stdin.setEncoding("utf8");
  for await (const chunk of stdin) data += chunk;
  return data.replace(/\r?\n$/, "");
}

async function main() {
  let password;
  if (stdin.isTTY) {
    password = await readHidden("Dashboard password: ");
    const again = await readHidden("Repeat password: ");
    if (password !== again) throw new Error("passwords do not match");
  } else {
    password = await readPiped();
  }
  if ([...password].length < MIN_LENGTH) {
    throw new Error(`password must be at least ${MIN_LENGTH} characters`);
  }
  const salt = randomBytes(16);
  const key = await new Promise((resolve, reject) =>
    scrypt(password, salt, 32, { N, r, p, maxmem: 256 * N * r }, (e, k) => (e ? reject(e) : resolve(k))),
  );
  stdout.write(["scrypt", `N=${N},r=${r},p=${p}`, salt.toString("base64"), key.toString("base64")].join("$") + "\n");
}

main().catch((e) => {
  stderr.write(`hash-password: ${e.message}\n`);
  process.exit(1);
});
