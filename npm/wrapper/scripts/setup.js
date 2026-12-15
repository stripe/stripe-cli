'use strict';
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const readline = require('node:readline');

function confirm(question) {
  const prompt = readline.createInterface({ input: process.stdin, output: process.stdout });
  return new Promise(resolve => {
    prompt.once('close', () => resolve(false));
    prompt.question(`${question} [y/N] `, answer => {
      resolve(/^y(es)?$/i.test(answer.trim()));
      prompt.close();
    });
  });
}

function pathEntries() {
  return (process.env.PATH || '').split(path.delimiter).filter(dir => path.isAbsolute(dir));
}

function powerShell() {
  const root = process.env.SystemRoot;
  if (root && path.isAbsolute(root)) {
    const exe = path.join(root, 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
    if (fs.existsSync(exe)) return exe;
  }
  for (const dir of pathEntries()) {
    const exe = path.join(dir, 'pwsh.exe');
    if (fs.existsSync(exe)) return exe;
  }
  throw new Error('PowerShell is required to run setup on Windows.');
}

function globalNpmPrefix(windows) {
  // Global npm shims live in <prefix> on Windows and <prefix>/bin on Unix.
  // Match the package and shim, not just a command named stripe on PATH.
  for (const entry of pathEntries()) {
    try {
      const bin = fs.realpathSync(entry);
      if (!windows && path.basename(bin) !== 'bin') continue;
      const prefix = windows ? bin : path.dirname(bin);
      const modules = windows ? path.join(prefix, 'node_modules') : path.join(prefix, 'lib', 'node_modules');
      const pkg = path.join(modules, '@stripe', 'cli');
      const shim = path.join(pkg, 'bin', 'shim.js');
      const command = path.join(bin, windows ? 'stripe.cmd' : 'stripe');
      if (!fs.statSync(shim).isFile()) continue;
      if (windows) {
        if (!fs.readFileSync(command, 'utf8').includes('"%dp0%\\node_modules\\@stripe\\cli\\bin\\shim.js"')) continue;
      } else {
        fs.accessSync(command, fs.constants.X_OK);
        if (fs.realpathSync(command) !== fs.realpathSync(shim)) continue;
      }
      if (JSON.parse(fs.readFileSync(path.join(pkg, 'package.json'), 'utf8')).name === '@stripe/cli') return prefix;
    } catch {
      // Ignore missing PATH entries, unrelated executables, and unreadable packages.
    }
  }
}

async function downloadInstaller(file) {
  const options = { redirect: 'manual', signal: AbortSignal.timeout(30000) };
  let response = await fetch(`https://cli.stripe.com/${file}`, options);
  if (response.status >= 300 && response.status < 400) {
    // The public installer URLs redirect to the corresponding source in this repository.
    const source = `https://raw.githubusercontent.com/stripe/stripe-cli/master/scripts/${file}`;
    await response.body?.cancel();
    if (response.headers.get('location') !== source) throw new Error('unexpected installer redirect');
    response = await fetch(source, options);
  }
  if (!response.ok) throw new Error(`installer download failed (HTTP ${response.status})`);
  const script = Buffer.from(await response.arrayBuffer());
  if (!script.length) throw new Error('installer download was empty');
  return script;
}

module.exports = async function setup(args) {
  const usage = 'Usage: npx @stripe/cli setup';
  if (args.length === 1 && ['--help', '-h'].includes(args[0])) {
    console.log(`${usage}\n\nInstall Stripe CLI from cli.stripe.com to enable automatic updates by default.`);
    return 0;
  }
  if (args.length) throw new Error(usage);

  const { platform, env } = process;
  const windows = platform === 'win32';
  if (!windows && platform !== 'darwin' && platform !== 'linux') {
    throw new Error(`setup is not supported on ${platform}. See https://docs.stripe.com/stripe-cli`);
  }
  const gitBash = windows && /^(MINGW|MSYS|UCRT|CLANG)/i.test(env.MSYSTEM || '');
  if (!process.stdin.isTTY || !process.stdout.isTTY) {
    const hint = gitBash ? ' Try running setup in Windows Terminal or Command Prompt.' : '';
    throw new Error(`setup needs an interactive terminal to ask for permission.${hint}`);
  }

  // Git Bash still needs the Windows installer: install.sh only supports macOS and Linux.
  const file = windows ? 'install.ps1' : 'install.sh';
  if (gitBash) console.log('Git Bash detected. Setup will use PowerShell to install the Windows CLI.');
  console.log('This installer configures PATH and enables automatic updates by default.');
  if (!await confirm(`Download and run https://cli.stripe.com/${file}?`)) {
    console.log('Installation cancelled.');
    return 0;
  }

  const command = windows ? powerShell() : '/bin/sh';
  const contents = await downloadInstaller(file);
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'stripe-setup-'));
  try {
    const script = path.join(dir, file);
    fs.writeFileSync(script, contents, { mode: 0o600 });
    const installArgs = windows ? ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'RemoteSigned', '-File', script] : [script];
    const result = spawnSync(command, installArgs, { stdio: 'inherit' });
    if (result.error) throw new Error(`could not launch the installer: ${result.error.message}`);
    if (result.status !== 0) return result.status ?? 1;
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }

  // Use npm's JS entry point so uninstall does not need a shell or a .cmd wrapper.
  const npmExec = env.npm_execpath;
  if (!npmExec || !path.isAbsolute(npmExec) || !/^(npm|npx)-cli\.js$/i.test(path.basename(npmExec))) return 0;
  const prefix = globalNpmPrefix(windows);
  if (!prefix || !await confirm('A global npm installation of @stripe/cli is on PATH. Remove it to avoid competing binaries?')) return 0;

  const npm = path.join(path.dirname(npmExec), 'npm-cli.js');
  const result = spawnSync(process.execPath, [npm, 'uninstall', '--global', '--prefix', prefix, '--ignore-scripts', '@stripe/cli'], {
    stdio: 'inherit',
  });
  if (result.status !== 0) {
    console.warn('Stripe CLI is installed, but npm cleanup failed. Retry with npm uninstall --global @stripe/cli.');
  }
  return result.status ?? 1;
};
