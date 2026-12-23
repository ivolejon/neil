#!/usr/bin/env node
import { main } from '../lib/cli.mjs';
import { errorText } from '../lib/util.mjs';

try {
  const output = await main(process.argv.slice(2));
  if (output) process.stdout.write(`${output}\n`);
} catch (error) {
  process.stderr.write(`bassino: ${errorText(error)}\n`);
  process.exitCode = 1;
}
